const { app, BrowserWindow, Tray, Menu, ipcMain, nativeImage, shell, dialog, Notification } = require('electron');
const path = require('path');
const fs = require('fs');
const os = require('os');
const http = require('http');
const { spawn } = require('child_process');

let tray = null;
let window = null;
let logWindows = new Map(); // name -> BrowserWindow
let netMonitorWindow = null;
let netServer = null;       // { proc, url, owned }
let netServerPromise = null;

// Menu bar popover dimensions. Kept in one place because showWindow() clamps
// the window to the screen work area.
const WINDOW_WIDTH = 460;
const WINDOW_HEIGHT = 660;

// ---- Debug logging ----
// Write to ~/Library/Logs/cloma-app.log on macOS so issues can be diagnosed.
const LOG_FILE = path.join(
  process.env.HOME || os.homedir() || '/tmp',
  'Library', 'Logs', 'cloma-app.log'
);
let _logStream = null;
function logFile() {
  if (_logStream) return _logStream;
  try {
    fs.mkdirSync(path.dirname(LOG_FILE), { recursive: true });
    _logStream = fs.createWriteStream(LOG_FILE, { flags: 'a' });
  } catch (e) {
    _logStream = null;
  }
  return _logStream;
}
function debug(msg) {
  const line = `[${new Date().toISOString()}] ${msg}`;
  try { const s = logFile(); if (s) s.write(line + '\n'); } catch (e) {}
  if (process.env.CLOMA_DEBUG) console.log(line);
}

// Common install locations for cloma, the sbx sandbox CLI, and docker on
// macOS. GUI apps get a minimal PATH (/usr/bin:/bin:/usr/sbin:/sbin) that
// excludes /usr/local/bin and /opt/homebrew/bin, so we search these
// explicitly.
const CLOMA_SEARCH_PATHS = [
  '/usr/local/bin/cloma',
  '/opt/homebrew/bin/cloma',
  path.join(process.env.HOME || '', '.local', 'bin', 'cloma'),
  path.join(process.resourcesPath || '', 'bin', 'cloma'),
];
// sbx is the standalone Docker Sandboxes CLI that replaced the
// `docker sandbox` plugin.
const SANDBOX_SEARCH_PATHS = [
  '/usr/local/bin/sbx',
  '/opt/homebrew/bin/sbx',
  path.join(process.env.HOME || '', '.local', 'bin', 'sbx'),
  '/Applications/Docker.app/Contents/Resources/bin/sbx',
];
// Docker is only needed as the legacy `docker sandbox` fallback.
const DOCKER_SEARCH_PATHS = [
  '/usr/local/bin/docker',
  '/opt/homebrew/bin/docker',
  '/Applications/Docker.app/Contents/Resources/bin/docker',
];

let _clomaBin = null;
let _dockerBin = null;
let _sandboxBin = null;

// Resolve the cloma binary path. Search known locations, then PATH.
function clomaBin() {
  if (_clomaBin) return _clomaBin;
  const dev = process.env.CLOMA_BIN;
  if (dev) { _clomaBin = dev; return dev; }
  for (const p of CLOMA_SEARCH_PATHS) {
    try { if (fs.existsSync(p) && fs.statSync(p).isFile()) { _clomaBin = p; return p; } } catch (e) {}
  }
  _clomaBin = 'cloma'; // last resort: rely on PATH
  return 'cloma';
}

// Resolve the docker binary path. Search known locations, then PATH.
function dockerBin() {
  if (_dockerBin) return _dockerBin;
  const dev = process.env.DOCKER_BIN;
  if (dev) { _dockerBin = dev; return dev; }
  for (const p of DOCKER_SEARCH_PATHS) {
    try { if (fs.existsSync(p) && fs.statSync(p).isFile()) { _dockerBin = p; return p; } } catch (e) {}
  }
  _dockerBin = 'docker';
  return 'docker';
}

// Resolve the sandbox command backend: { bin, prefix }. The standalone sbx CLI
// is preferred; older Docker Desktop installs fall back to `docker sandbox`.
function sandboxBin() {
  if (_sandboxBin) return _sandboxBin;
  const dev = process.env.SBX_BIN;
  if (dev) { _sandboxBin = { bin: dev, prefix: [] }; return _sandboxBin; }
  for (const p of SANDBOX_SEARCH_PATHS) {
    try { if (fs.existsSync(p) && fs.statSync(p).isFile()) { _sandboxBin = { bin: p, prefix: [] }; return _sandboxBin; } } catch (e) {}
  }
  _sandboxBin = { bin: dockerBin(), prefix: ['sandbox'] };
  return _sandboxBin;
}

// Run a sandbox subcommand against the resolved backend.
function runSandbox(args, opts = {}) {
  const b = sandboxBin();
  return runCmd(b.bin, b.prefix.concat(args), opts);
}

// Run a command and return { stdout, stderr, code }. Times out after 15s.
//
// Uses spawn with detached: true so the child runs in its own process group.
// This is critical because cloma spawns docker as a grandchild — if we only
// kill cloma on timeout, the orphaned docker process keeps the stdout pipe
// open and Node's execFile callback never fires, hanging the UI forever.
// With detached mode we can kill the entire process group (-pid) on timeout.
function runCmd(bin, args, opts = {}) {
  return new Promise((resolve) => {
    const timeout = opts.timeout || 15000;
    const env = augmentedEnv();
    let settled = false;
    let stdout = '';
    let stderr = '';
    let timer = null;

    debug(`runCmd: ${bin} ${args.join(' ')} (timeout=${timeout}ms)`);
    const child = spawn(bin, args, {
      env,
      detached: true,
      stdio: ['ignore', 'pipe', 'pipe'],
      cwd: opts.cwd || undefined,
    });
    debug(`runCmd: spawned pid=${child.pid}`);

    child.stdout.on('data', (data) => { stdout += data.toString(); });
    child.stderr.on('data', (data) => { stderr += data.toString(); });

    const done = (code, err) => {
      if (settled) return;
      settled = true;
      if (timer) { clearTimeout(timer); timer = null; }
      debug(`runCmd: ${bin} ${args.join(' ')} -> code=${code} stderr=${(stderr || '').slice(0, 200)}`);
      resolve({ stdout: stdout || '', stderr: stderr || '', code: code != null ? code : (err ? 1 : 0), err });
    };

    child.on('error', (err) => {
      // ENOENT etc.
      debug(`runCmd: ${bin} error: ${err.message}`);
      done(1, err);
    });

    child.on('close', (code, signal) => {
      if (signal) {
        done(1, new Error(`process killed by ${signal}`));
      } else {
        done(code, null);
      }
    });

    timer = setTimeout(() => {
      if (settled) return;
      debug(`runCmd: TIMEOUT killing process group -${child.pid}`);
      // Kill the entire process group so grandchild processes (docker) die too.
      try { process.kill(-child.pid, 'SIGKILL'); } catch (e) {
        try { child.kill('SIGKILL'); } catch (e2) {}
      }
      // Give the kill a moment to close stdio, then resolve regardless.
      setTimeout(() => {
        done(1, new Error(`command timed out after ${timeout}ms: ${bin} ${args.join(' ')}`));
      }, 500);
    }, timeout);
  });
}

// Build an environment with a PATH that includes common macOS bin locations.
// GUI apps inherit a minimal PATH (/usr/bin:/bin:/usr/sbin:/sbin) that excludes
// /usr/local/bin, /opt/homebrew/bin, and Docker's bundled bin directory. Both
// cloma and docker (and cloma's own `exec.Command("docker", ...)`) need these.
function augmentedEnv() {
  const extra = [
    '/usr/local/bin',
    '/opt/homebrew/bin',
    '/Applications/Docker.app/Contents/Resources/bin',
    path.join(process.env.HOME || '', '.local', 'bin'),
  ];
  const base = process.env.PATH || '/usr/bin:/bin:/usr/sbin:/sbin';
  const parts = base.split(':').filter(Boolean);
  for (const e of extra) {
    if (!parts.includes(e)) parts.push(e);
  }
  return { ...process.env, PATH: parts.join(':') };
}

// Run cloma with the given args.
async function cloma(args, opts = {}) {
  const bin = clomaBin();
  const res = await runCmd(bin, args, opts);
  return res;
}

// List cloma-managed sandboxes. Returns [] on error.
async function listSandboxes() {
  const res = await cloma(['list', '--json']);
  if (res.code !== 0) {
    debug(`listSandboxes: cloma list failed code=${res.code} stderr=${(res.stderr || '').slice(0, 300)}`);
    return { error: res.stderr || res.stdout || 'failed to list sandboxes', sandboxes: [] };
  }
  try {
    const arr = JSON.parse(res.stdout);
    debug(`listSandboxes: parsed ${Array.isArray(arr) ? arr.length : 0} sandboxes`);
    return { sandboxes: Array.isArray(arr) ? arr : [], error: null };
  } catch (e) {
    debug(`listSandboxes: JSON parse error: ${e.message} stdout=${(res.stdout || '').slice(0, 300)}`);
    return { error: 'failed to parse cloma list output: ' + e.message, sandboxes: [] };
  }
}

// Check whether the cloma binary is available.
async function checkCloma() {
  const bin = clomaBin();
  const res = await runCmd(bin, ['version']);
  debug(`checkCloma: bin=${bin} code=${res.code} stderr=${(res.stderr || '').slice(0, 200)}`);
  return { ok: res.code === 0, path: bin, error: res.code !== 0 ? (res.stderr || res.stdout || 'failed to run') : null };
}

// Check whether a sandbox CLI is available.
async function checkSandboxCLI() {
  const res = await runSandbox(['version']);
  const b = sandboxBin();
  const path = b.prefix.length ? `${b.bin} ${b.prefix.join(' ')}` : b.bin;
  debug(`checkSandboxCLI: bin=${path} code=${res.code} stderr=${(res.stderr || '').slice(0, 200)}`);
  return { ok: res.code === 0, path, error: res.code !== 0 ? (res.stderr || res.stdout || 'failed to run') : null };
}

// Start a sandbox through the cloma CLI. `cloma start` boots the sandbox with
// a trivial exec, starts it without launching an agent, and knows how to
// resolve labels.
async function startSandbox(name) {
  return cloma(['start', name], { timeout: 30000 });
}

// Stop a sandbox through the cloma CLI.
async function stopSandbox(name) {
  return cloma(['stop', name], { timeout: 30000 });
}

// Restart a sandbox through the cloma CLI.
async function restartSandbox(name) {
  return cloma(['restart', name], { timeout: 60000 });
}

// Remove a sandbox through `cloma clean --force`. This is important: removing
// with `sbx rm` directly would leave cloma's registry entry and any --tempfs
// workspace behind. `cloma clean` stops the sandbox, removes it, clears the
// registry, and unmounts a tmpfs workspace.
async function removeSandbox(name) {
  return cloma(['clean', '--name', name, '--force'], { timeout: 45000 });
}

// Rename a sandbox through `cloma rename --force --json`. The sandbox backend
// cannot rename in place, so cloma recreates the sandbox under the new name.
// By default it snapshots the old filesystem and preserves in-sandbox files;
// when rebuild is true it recreates from scratch (--rebuild). --force is
// required because the app has no TTY for cloma's confirmation prompt, and
// provisioning/snapshotting can take several minutes, hence the long timeout.
async function renameSandbox(name, newName, rebuild) {
  const args = ['rename', '--force', '--json'];
  if (rebuild) args.push('--rebuild');
  args.push(String(name), String(newName));
  return cloma(args, { timeout: 1800000 });
}

// Bulk start/stop: one cloma invocation, which loops over names internally.
async function bulkSandboxAction(action, names) {
  if (!Array.isArray(names) || names.length === 0) return { ok: true, error: null };
  const res = await cloma([action, ...names], { timeout: 90000 });
  return {
    ok: res.code === 0,
    error: res.code === 0 ? null : (res.stderr || res.stdout || `${action} failed`).trim(),
  };
}

// Bulk delete uses one `cloma clean` invocation, which checks existence once,
// then stops and removes each sandbox in sequence. This also clears registry
// entries and --tempfs workspaces for every sandbox.
async function bulkDelete(names) {
  if (!Array.isArray(names) || names.length === 0) {
    return { ok: true, error: null, results: [] };
  }
  const res = await cloma(['clean', '--force', ...names], { timeout: 180000 });
  return {
    ok: res.code === 0,
    error: res.code === 0 ? null : (res.stderr || res.stdout || 'delete failed').trim(),
    results: names.map((name) => ({ name, ok: res.code === 0 })),
  };
}

// Parse the JSON that a cloma command writes to stdout. cloma may print
// informational lines to stderr, which callers surface separately.
function parseClomaJSON(stdout) {
  const text = String(stdout || '').trim();
  if (!text) throw new Error('empty response');
  return JSON.parse(text);
}

// Get logs for a sandbox.
//
// sbx exposes no log command: exec sessions stream to their caller rather than
// into a sandbox-wide log. Under sbx we therefore stream the system journal as
// a best effort. The legacy plugin kept its containers in Docker's namespace,
// so `docker logs` is still used there.
async function getLogProcess(name) {
  const env = augmentedEnv();
  const b = sandboxBin();

  if (b.prefix.length === 0) {
    return spawn(b.bin, ['exec', name, 'journalctl', '--no-pager', '-n', '500', '-f'], { env });
  }

  // Legacy `docker sandbox`: the container name is usually prefixed.
  const candidates = [name, `docker-sandbox-${name}`, `sandbox-${name}`];
  for (const candidate of candidates) {
    const check = await runCmd(dockerBin(), ['inspect', candidate]);
    if (check.code === 0) {
      return spawn(dockerBin(), ['logs', '-f', '--tail', '500', candidate], { env });
    }
  }
  return spawn(b.bin, b.prefix.concat(['logs', '-f', name]), { env });
}

function createTrayIcon() {
  const iconPath = path.join(__dirname, 'build', 'trayIconTemplate.png');
  const icon2x = path.join(__dirname, 'build', 'trayIconTemplate@2x.png');
  let image = nativeImage.createFromPath(iconPath);
  if (process.platform === 'darwin') {
    image.setTemplateImage(true);
  }
  return image;
}

function createWindow() {
  window = new BrowserWindow({
    width: WINDOW_WIDTH,
    height: WINDOW_HEIGHT,
    show: false,
    frame: false,
    resizable: false,
    movable: false,
    minimizable: false,
    maximizable: false,
    fullscreenable: false,
    skipTaskbar: true,
    transparent: true,
    hasShadow: true,
    backgroundColor: '#00000000',
    ...(process.platform === 'darwin'
      ? { vibrancy: 'popover', visualEffectState: 'active' }
      : {}),
    webPreferences: {
      preload: path.join(__dirname, 'preload.js'),
      contextIsolation: true,
      nodeIntegration: false,
    },
  });

  window.loadFile(path.join(__dirname, 'renderer', 'index.html'));

  // Capture renderer console messages and load failures in the debug log.
  window.webContents.on('console-message', (_e, level, message, line, source) => {
    const lvl = ['LOG', 'WARN', 'ERROR'][level] || `L${level}`;
    debug(`renderer-console[${lvl}] ${source}:${line} ${message}`);
  });
  window.webContents.on('did-fail-load', (_e, code, desc, url) => {
    debug(`renderer did-fail-load: code=${code} desc=${desc} url=${url}`);
  });
  window.webContents.on('preload-error', (_e, preloadPath, error) => {
    debug(`renderer preload-error: ${preloadPath} ${error}`);
  });

  window.on('show', () => {
    if (window && window.webContents) {
      window.webContents.send('window-shown');
    }
  });

  window.on('blur', () => {
    if (window && window.isVisible()) {
      window.hide();
    }
  });

  window.on('closed', () => {
    window = null;
  });
}

function showWindow() {
  if (!window) createWindow();
  const trayBounds = tray.getBounds();
  const screen = require('electron').screen;
  const display = screen.getDisplayNearestPoint({ x: trayBounds.x, y: trayBounds.y });
  const workArea = display.workArea;

  const width = WINDOW_WIDTH;
  const height = Math.min(WINDOW_HEIGHT, workArea.height - 16);
  let x = Math.round(trayBounds.x + trayBounds.width / 2 - width / 2);
  let y = Math.round(trayBounds.y + trayBounds.height + 4);

  // Clamp to work area.
  if (x < workArea.x) x = workArea.x;
  if (x + width > workArea.x + workArea.width) x = workArea.x + workArea.width - width;
  if (y + height > workArea.y + workArea.height) {
    // If it would overflow the bottom, show above the tray icon.
    y = Math.round(trayBounds.y - height - 4);
  }
  if (y < workArea.y) y = workArea.y;

  window.setBounds({ x, y, width, height });
  window.show();
  window.focus();
}

function hideWindow() {
  if (window) window.hide();
}

function toggleWindow() {
  if (window && window.isVisible()) {
    hideWindow();
  } else {
    showWindow();
  }
}

function sendToRenderer(channel, payload) {
  if (window && window.webContents && !window.webContents.isDestroyed()) {
    window.webContents.send(channel, payload);
  }
}

// Show the popover and ask the renderer to switch to a tab (optionally
// triggering a scan there). Used by the tray menu.
function showTab(tab, scan) {
  showWindow();
  setTimeout(() => sendToRenderer('navigate', { tab, scan: !!scan }), 60);
}

// Cap the menu bar counter so a large fleet does not widen the tray item.
const maxTrayCount = 99;

// Reflect the running sandbox count in the macOS menu bar: a small number
// beside the template icon, and a descriptive tooltip. Other platforms keep
// the plain tooltip.
function updateTrayTitle(sandboxes) {
  if (!tray) return;
  const list = Array.isArray(sandboxes) ? sandboxes : [];
  const running = list.filter((sb) => sb && sb.status === 'running').length;
  const total = list.length;
  tray.setToolTip(total ? `cloma — ${running} running / ${total} total` : 'cloma');
  if (process.platform === 'darwin' && typeof tray.setTitle === 'function') {
    tray.setTitle(running > maxTrayCount ? ' 99+' : (running > 0 ? ` ${running}` : ''));
  }
}

function createTray() {
  const icon = createTrayIcon();
  tray = new Tray(icon);
  tray.setToolTip('cloma');

  const menu = Menu.buildFromTemplate([
    { label: 'Show cloma', click: () => showWindow() },
    {
      label: 'Network Monitor…',
      click: () => { openNetworkMonitorFromMenu(); },
    },
    { type: 'separator' },
    {
      label: 'Scan for Leftover Data',
      click: () => showTab('cleanup', true),
    },
    {
      label: 'Open State Folder (~/.cloma)',
      click: () => {
        shell.openPath(path.join(os.homedir(), '.cloma'));
      },
    },
    {
      label: 'Open Debug Log',
      click: () => {
        // Ensure the log file exists, then reveal it in Finder.
        try { fs.closeSync(fs.openSync(LOG_FILE, 'a')); } catch (e) {}
        shell.showItemInFolder(LOG_FILE);
      },
    },
    { type: 'separator' },
    {
      label: 'Quit',
      accelerator: 'Command+Q',
      click: () => {
        app.quit();
      },
    },
  ]);
  tray.setContextMenu(menu);
  tray.on('click', toggleWindow);
}

// ---- IPC handlers ----

// Renderer → main debug logging (forwarded from preload's clomaLog bridge).
ipcMain.on('renderer-log', (_event, msg) => debug(`renderer: ${msg}`));
ipcMain.on('renderer-error', (_event, msg) => debug(`renderer ERROR: ${msg}`));

ipcMain.handle('list-sandboxes', async () => {
  const { sandboxes, error } = await listSandboxes();
  if (!error) updateTrayTitle(sandboxes);
  return { sandboxes, error };
});

ipcMain.handle('check-prereqs', async () => {
  const clomaCheck = await checkCloma();
  const sandboxCheck = await checkSandboxCLI();
  // The `docker` key is kept so the renderer's existing prerequisite row keeps
  // working; it now reports the resolved sandbox CLI.
  return { cloma: clomaCheck, docker: sandboxCheck };
});

ipcMain.handle('start-sandbox', async (event, name) => {
  const res = await startSandbox(name);
  return { ok: res.code === 0, error: (res.stderr || res.stdout || '').trim() };
});

ipcMain.handle('stop-sandbox', async (event, name) => {
  const res = await stopSandbox(name);
  return { ok: res.code === 0, error: (res.stderr || res.stdout || '').trim() };
});

ipcMain.handle('restart-sandbox', async (event, name) => {
  const res = await restartSandbox(name);
  return { ok: res.code === 0, error: (res.stderr || res.stdout || '').trim() };
});

ipcMain.handle('delete-sandbox', async (event, name) => {
  const res = await removeSandbox(name);
  return { ok: res.code === 0, error: (res.stderr || res.stdout || '').trim() };
});

ipcMain.handle('rename-sandbox', async (event, name, newName, rebuild) => {
  if (!name || !newName) {
    return { ok: false, error: 'sandbox name and new name are required' };
  }
  const res = await renameSandbox(name, newName, !!rebuild);
  let result = null;
  try { result = parseClomaJSON(res.stdout); } catch (e) { /* handled below */ }
  if (!result) {
    return { ok: false, error: renameErrorText(res) };
  }
  return {
    ok: res.code === 0,
    result,
    warnings: Array.isArray(result.warnings) ? result.warnings : [],
    // A nonzero exit with a result means the new sandbox exists but a
    // non-fatal step (usually removing the old one) failed; result.warnings
    // carries the details.
    error: res.code === 0 ? null : 'rename completed with warnings',
  };
});

// renameErrorText extracts the useful failure message. cloma prints
// "Using config file: …" to stderr on every run when a config file exists, so
// that line is dropped before falling back to the process error.
function renameErrorText(res) {
  const lines = String(res.stderr || '')
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean)
    .filter((line) => !line.startsWith('Using config file:'));
  if (lines.length) return lines.join(' ');
  const stdout = String(res.stdout || '').trim();
  if (stdout) return stdout;
  if (res.err && res.err.message) return String(res.err.message);
  return 'rename failed';
}

ipcMain.handle('bulk-start', async (event, names) => bulkSandboxAction('start', names));
ipcMain.handle('bulk-stop', async (event, names) => bulkSandboxAction('stop', names));
ipcMain.handle('bulk-restart', async (event, names) => bulkSandboxAction('restart', names));
ipcMain.handle('bulk-delete', async (event, names) => bulkDelete(names));

ipcMain.handle('get-usage', async (event, names) => {
  const args = ['usage', '--json'];
  if (Array.isArray(names) && names.length) args.push(...names);
  const res = await cloma(args, { timeout: 30000 });
  if (res.code !== 0) {
    return { usage: [], error: (res.stderr || res.stdout || 'failed to read usage').trim() };
  }
  try {
    const data = parseClomaJSON(res.stdout);
    return { usage: Array.isArray(data.usage) ? data.usage : [], error: null };
  } catch (e) {
    return { usage: [], error: 'failed to parse usage output: ' + e.message };
  }
});

// Accept only the retention values the app produces. This keeps arbitrary
// user input out of the CLI argument list.
function safeOlderThan(value) {
  const text = String(value || '').trim();
  if (!text) return '';
  return /^(?:\d+(?:\.\d+)?[dw]|\d+[smh])$/.test(text) ? text : '';
}

ipcMain.handle('scan-dangling', async (event, olderThan) => {
  const args = ['prune', '--json'];
  const retention = safeOlderThan(olderThan);
  if (retention) args.push('--older-than', retention);
  const res = await cloma(args, { timeout: 120000 });
  if (res.code !== 0) {
    return { report: null, error: (res.stderr || res.stdout || 'scan failed').trim() };
  }
  try {
    const data = parseClomaJSON(res.stdout);
    return { report: data.report || null, error: null };
  } catch (e) {
    return { report: null, error: 'failed to parse scan output: ' + e.message };
  }
});

ipcMain.handle('clean-dangling', async (event, kinds, olderThan) => {
  const flagFor = {
    registry: '--registry',
    workspace: '--workspaces',
    tmpfs: '--tmpfs',
    vm: '--vm',
  };
  const flags = (Array.isArray(kinds) ? kinds : []).map((kind) => flagFor[kind]).filter(Boolean);
  if (flags.length === 0) return { report: null, result: null, error: 'no categories selected' };

  const args = ['prune', '--json', '--force', ...flags];
  const retention = safeOlderThan(olderThan);
  if (retention) args.push('--older-than', retention);

  const res = await cloma(args, { timeout: 180000 });
  let data = null;
  try { data = parseClomaJSON(res.stdout); } catch (e) { /* handled below */ }
  if (!data) {
    return { report: null, result: null, error: (res.stderr || res.stdout || 'cleanup failed').trim() };
  }
  return {
    report: data.report || null,
    result: data.result || null,
    error: res.code === 0 ? null : (res.stderr || 'some leftover items could not be removed').trim(),
  };
});

// ---- Network policy and ports ------------------------------------------------

function intListArg(values) {
  return (Array.isArray(values) ? values : [])
    .map((value) => Number(value))
    .filter((value) => Number.isInteger(value) && value >= 1 && value <= 65535)
    .join(',');
}

function stringListArg(values) {
  return (Array.isArray(values) ? values : [])
    .map((value) => String(value || '').trim())
    .filter(Boolean)
    .join(',');
}

ipcMain.handle('set-policy', async (event, name, policy) => {
  if (!name) return { ok: false, error: 'no sandbox name given' };
  const args = ['policy', 'set', '--json', '--name', String(name)];
  const p = policy || {};
  const allowPorts = intListArg(p.allowPorts);
  const allowDomains = stringListArg(p.allowDomains);
  const blockPorts = intListArg(p.blockPorts);
  const blockDomains = stringListArg(p.blockDomains);

  if (allowPorts) args.push('--allow-ports', allowPorts);
  if (allowDomains) args.push('--allow-domains', allowDomains);
  if (blockPorts) args.push('--block-ports', blockPorts);
  if (blockDomains) args.push('--block-domains', blockDomains);

  const res = await cloma(args, { timeout: 30000 });
  let data = null;
  try { data = parseClomaJSON(res.stdout); } catch (e) { /* handled below */ }
  if (!data) {
    return { ok: false, error: (res.stderr || res.stdout || 'failed to set network policy').trim() };
  }
  return {
    ok: res.code === 0,
    policy: data.effective || data.policy || null,
    warnings: Array.isArray(data.warnings) ? data.warnings : [],
    applied: !!data.applied,
    error: res.code === 0 ? null : (res.stderr || 'failed to set network policy').trim(),
  };
});

ipcMain.handle('publish-port', async (event, mapping) => {
  const m = mapping || {};
  const hostPort = Number(m.hostPort);
  const sandboxPort = Number(m.sandboxPort);
  const protocol = String(m.protocol || 'tcp4');
  if (!m.name) return { ok: false, error: 'no sandbox name given' };
  const args = [
    'ports', 'publish', '--json',
    '--name', String(m.name),
    '--host', String(hostPort),
    '--sandbox', String(sandboxPort),
    '--protocol', protocol,
  ];
  const res = await cloma(args, { timeout: 30000 });
  let data = null;
  try { data = parseClomaJSON(res.stdout); } catch (e) { /* handled below */ }
  if (!data) {
    return { ok: false, error: (res.stderr || res.stdout || 'failed to publish port').trim() };
  }
  return { ok: res.code === 0, port: data.port || null, error: res.code === 0 ? null : (res.stderr || '').trim() };
});

ipcMain.handle('unpublish-port', async (event, mapping) => {
  const m = mapping || {};
  if (!m.name) return { ok: false, error: 'no sandbox name given' };
  const args = [
    'ports', 'unpublish', '--json',
    '--name', String(m.name),
    '--host', String(Number(m.hostPort)),
    '--sandbox', String(Number(m.sandboxPort)),
    '--protocol', String(m.protocol || 'tcp4'),
  ];
  const res = await cloma(args, { timeout: 30000 });
  return { ok: res.code === 0, error: res.code === 0 ? null : (res.stderr || res.stdout || '').trim() };
});

// ---- Update check, notifications and log export -----------------------------

ipcMain.handle('check-updates', async () => {
  const res = await cloma(['update', '--check', '--json'], { timeout: 30000 });
  if (res.code !== 0) {
    return { info: null, error: (res.stderr || res.stdout || 'update check failed').trim() };
  }
  try {
    return { info: parseClomaJSON(res.stdout), error: null };
  } catch (e) {
    return { info: null, error: 'failed to parse update check: ' + e.message };
  }
});

const activeNotifications = new Set();

ipcMain.handle('notify', async (event, payload) => {
  if (!Notification.isSupported()) return { ok: false, error: 'notifications are not supported' };
  const title = String((payload && payload.title) || 'cloma');
  const body = String((payload && payload.body) || '');
  try {
    const notification = new Notification({ title, body, silent: false });
    activeNotifications.add(notification);
    notification.on('close', () => activeNotifications.delete(notification));
    notification.on('failed', () => activeNotifications.delete(notification));
    notification.show();
    return { ok: true };
  } catch (e) {
    return { ok: false, error: e.message || String(e) };
  }
});

ipcMain.handle('save-log', async (event, payload) => {
  const text = payload && typeof payload.text === 'string' ? payload.text : '';
  const name = String((payload && payload.name) || 'sandbox').replace(/[^A-Za-z0-9._-]+/g, '-');
  const stamp = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19);
  const parent = BrowserWindow.fromWebContents(event.sender) || window || undefined;
  const options = {
    title: 'Save sandbox log',
    defaultPath: path.join(app.getPath('downloads'), `${name}-${stamp}.log`),
    filters: [{ name: 'Log files', extensions: ['log', 'txt'] }],
  };
  try {
    const result = parent
      ? await dialog.showSaveDialog(parent, options)
      : await dialog.showSaveDialog(options);
    if (result.canceled || !result.filePath) return { ok: false, canceled: true };
    await fs.promises.writeFile(result.filePath, text, 'utf8');
    return { ok: true, path: result.filePath };
  } catch (e) {
    return { ok: false, error: e.message || String(e) };
  }
});

ipcMain.handle('open-external', async (event, target) => {
  let url;
  try {
    url = new URL(String(target || ''));
  } catch (e) {
    return { ok: false, error: 'invalid URL' };
  }
  if (url.protocol !== 'https:' || url.hostname !== 'github.com') {
    return { ok: false, error: 'only https://github.com links are allowed' };
  }
  await shell.openExternal(url.toString());
  return { ok: true };
});

ipcMain.handle('app-info', async () => {
  let clomaInfo = null;
  try {
    const res = await cloma(['version', '--json'], { timeout: 10000 });
    if (res.code === 0) clomaInfo = parseClomaJSON(res.stdout);
  } catch (e) { /* version info is best-effort */ }
  const sb = sandboxBin();
  return {
    appVersion: app.getVersion(),
    cloma: clomaInfo,
    stateDir: path.join(os.homedir(), '.cloma'),
    logFile: LOG_FILE,
    backend: sb.prefix.length ? `${sb.bin} ${sb.prefix.join(' ')}` : sb.bin,
  };
});

ipcMain.handle('open-path', async (event, target) => {
  if (!target) return { ok: false, error: 'no path given' };
  const err = await shell.openPath(String(target));
  return { ok: !err, error: err || null };
});

ipcMain.handle('reveal-path', async (event, target) => {
  if (!target) return { ok: false, error: 'no path given' };
  shell.showItemInFolder(String(target));
  return { ok: true, error: null };
});

ipcMain.handle('hide-window', async () => {
  hideWindow();
  return { ok: true };
});

ipcMain.handle('open-logs', async (event, name) => {
  openLogWindow(name);
  return { ok: true };
});

ipcMain.handle('open-network-monitor', async () => openNetworkMonitor());

ipcMain.handle('refresh', async () => {
  const { sandboxes, error } = await listSandboxes();
  if (!error) updateTrayTitle(sandboxes);
  return { sandboxes, error };
});

ipcMain.handle('open-terminal', async (event, name) => {
  // Open Terminal running `cloma shell <name>`. Use the resolved binary path
  // because Terminal's login environment may not include /usr/local/bin or
  // ~/.local/bin. Escape the AppleScript string's quotes and backslashes.
  const safeBin = clomaBin().replace(/\\/g, '\\\\').replace(/"/g, '\\"');
  const safeName = String(name).replace(/\\/g, '\\\\').replace(/"/g, '\\"');
  const script = `tell application "Terminal" to do script "${safeBin} shell ${safeName}"`;
  const res = await runCmd('osascript', ['-e', script]);
  return { ok: res.code === 0, error: (res.stderr || res.stdout || '').trim() };
});

// ---- Log windows ----

function openLogWindow(name) {
  if (logWindows.has(name)) {
    const w = logWindows.get(name);
    if (!w.isDestroyed()) {
      w.show();
      w.focus();
      return;
    }
    logWindows.delete(name);
  }

  const logWin = new BrowserWindow({
    width: 880,
    height: 560,
    minWidth: 640,
    minHeight: 320,
    title: `Logs — ${name}`,
    webPreferences: {
      preload: path.join(__dirname, 'preload.js'),
      contextIsolation: true,
      nodeIntegration: false,
      additionalArguments: [`--log-window=${name}`],
    },
  });

  logWin.loadFile(path.join(__dirname, 'renderer', 'logs.html'), { query: { name } });

  logWin.on('closed', () => {
    logWindows.delete(name);
  });

  logWindows.set(name, logWin);
}

// The log renderer asks for a log stream; we spawn it and pipe output.
const logStreams = new Map(); // name -> ChildProcess

ipcMain.handle('start-log-stream', async (event, name) => {
  // Kill any existing stream for this name.
  if (logStreams.has(name)) {
    try { logStreams.get(name).kill(); } catch (e) {}
    logStreams.delete(name);
  }

  const proc = await getLogProcess(name);
  logStreams.set(name, proc);

  const sender = event.sender;

  proc.stdout.on('data', (data) => {
    if (!sender.isDestroyed()) {
      sender.send('log-data', { name, data: data.toString(), stream: 'stdout' });
    }
  });
  proc.stderr.on('data', (data) => {
    if (!sender.isDestroyed()) {
      sender.send('log-data', { name, data: data.toString(), stream: 'stderr' });
    }
  });
  proc.on('error', (err) => {
    if (!sender.isDestroyed()) {
      sender.send('log-error', { name, error: err.message });
    }
  });
  proc.on('close', (code) => {
    if (!sender.isDestroyed()) {
      sender.send('log-close', { name, code });
    }
    logStreams.delete(name);
  });

  return { ok: true };
});

ipcMain.handle('stop-log-stream', async (event, name) => {
  if (logStreams.has(name)) {
    try { logStreams.get(name).kill(); } catch (e) {}
    logStreams.delete(name);
  }
  return { ok: true };
});

// ---- Network monitor ------------------------------------------------------
//
// The network inspector is the embedded web UI served by `cloma net serve`.
// The app opens it in a normal resizable window and manages the server: prefer
// an already-running instance on the default loopback port, otherwise start
// one on an ephemeral port. A server this app started is stopped when the
// monitor window closes or the app quits; an external one is left alone.

function probeNetServer(baseUrl = 'http://127.0.0.1:8787') {
  return new Promise((resolve) => {
    const req = http.get(`${baseUrl}/api/health`, { timeout: 900 }, (res) => {
      let body = '';
      res.setEncoding('utf8');
      res.on('data', (chunk) => {
        body += chunk;
        if (body.length > 64 * 1024) req.destroy();
      });
      res.on('end', () => {
        if (res.statusCode !== 200) return resolve(null);
        try {
          const data = JSON.parse(body);
          const looksLikeCloma = data && (data.ok === true || data.version !== undefined);
          const hasStore = data
            && (typeof data.sandboxes === 'number'
              || typeof data.events === 'number'
              || typeof data.subscribers === 'number');
          return resolve(looksLikeCloma && hasStore ? baseUrl.replace(/\/$/, '') : null);
        } catch (e) {
          return resolve(null);
        }
      });
    });
    req.on('timeout', () => { req.destroy(); resolve(null); });
    req.on('error', () => resolve(null));
    req.end();
  });
}

function spawnNetServer() {
  return new Promise((resolve, reject) => {
    const bin = clomaBin();
    const args = ['net', 'serve', '--addr', '127.0.0.1:0'];
    debug(`net: starting ${bin} ${args.join(' ')}`);
    const proc = spawn(bin, args, {
      env: augmentedEnv(),
      detached: true,
      stdio: ['ignore', 'pipe', 'pipe'],
    });

    let stdout = '';
    let stderr = '';
    let settled = false;
    let timer = null;

    const clearTimer = () => {
      if (timer) { clearTimeout(timer); timer = null; }
    };
    const fail = (message) => {
      if (settled) return;
      settled = true;
      clearTimer();
      try { process.kill(-proc.pid, 'SIGKILL'); } catch (e) {
        try { proc.kill('SIGKILL'); } catch (e2) {}
      }
      reject(new Error(message));
    };
    const succeed = (url) => {
      if (settled) return;
      settled = true;
      clearTimer();
      debug(`net: server ready at ${url}`);
      resolve({ proc, url, owned: true });
    };

    proc.stdout.setEncoding('utf8');
    proc.stderr.setEncoding('utf8');
    proc.stdout.on('data', (chunk) => {
      stdout += chunk;
      const match = stdout.match(/Web UI:\s+(https?:\/\/\S+)/)
        || stdout.match(/Network inspector API:\s+(https?:\/\/\S+)/);
      if (match) succeed(match[1].replace(/\/$/, ''));
    });
    proc.stderr.on('data', (chunk) => {
      stderr += chunk;
      const line = String(chunk).trim();
      if (line) debug(`net: ${line}`);
    });
    proc.on('error', (err) => fail(`failed to start the network inspector: ${err.message}`));
    proc.on('exit', (code, signal) => {
      if (!settled) {
        const detail = stderr.trim() || stdout.trim() || `exit ${code}${signal ? ` (${signal})` : ''}`;
        fail(`network inspector exited before it was ready: ${detail}`);
        return;
      }
      debug(`net: server exited code=${code} signal=${signal || ''}`);
      if (netServer && netServer.proc === proc) netServer = null;
    });

    timer = setTimeout(() => fail('network inspector did not start within 12s'), 12000);
  });
}

async function ensureNetServer() {
  if (netServer && netServer.proc && netServer.proc.exitCode === null) return netServer;
  if (netServer && !netServer.proc) return netServer; // reused external server
  if (netServerPromise) return netServerPromise;

  netServerPromise = (async () => {
    const external = await probeNetServer();
    if (external) {
      debug(`net: reusing existing server at ${external}`);
      return { proc: null, url: external, owned: false };
    }
    return spawnNetServer();
  })();

  try {
    netServer = await netServerPromise;
    return netServer;
  } finally {
    netServerPromise = null;
  }
}

function stopNetServer() {
  const server = netServer;
  netServer = null;
  if (!server || !server.owned || !server.proc) return;
  const proc = server.proc;
  try {
    process.kill(-proc.pid, 'SIGTERM');
  } catch (e) {
    try { proc.kill('SIGTERM'); } catch (e2) {}
  }
  setTimeout(() => {
    try { process.kill(-proc.pid, 'SIGKILL'); } catch (e) {}
  }, 1500);
}

function createNetworkMonitorWindow(url) {
  if (netMonitorWindow && !netMonitorWindow.isDestroyed()) {
    netMonitorWindow.show();
    netMonitorWindow.focus();
    return;
  }

  debug(`net: opening monitor at ${url}`);
  netMonitorWindow = new BrowserWindow({
    width: 1280,
    height: 860,
    minWidth: 900,
    minHeight: 600,
    show: false,
    title: 'cloma — Network Monitor',
    backgroundColor: '#101014',
    autoHideMenuBar: true,
    webPreferences: {
      // This page is served by cloma over loopback. Keep it isolated from the
      // Electron bridge: it needs no Node APIs.
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
    },
  });

  netMonitorWindow.setMenuBarVisibility(false);
  netMonitorWindow.loadURL(url);
  const show = () => {
    if (netMonitorWindow && !netMonitorWindow.isDestroyed()) {
      netMonitorWindow.show();
      netMonitorWindow.focus();
    }
  };
  netMonitorWindow.once('ready-to-show', show);
  netMonitorWindow.webContents.on('did-finish-load', show);
  // Fallback for environments where ready-to-show does not fire.
  setTimeout(show, 2000);

  netMonitorWindow.webContents.on('did-fail-load', (_e, code, desc, failedUrl) => {
    debug(`net: monitor failed to load code=${code} desc=${desc} url=${failedUrl}`);
  });
  netMonitorWindow.webContents.setWindowOpenHandler(({ url: target }) => {
    if (/^https?:\/\//i.test(target)) shell.openExternal(target);
    return { action: 'deny' };
  });
  netMonitorWindow.on('closed', () => {
    netMonitorWindow = null;
    // Stop a server this app started; leave an external `cloma net serve`
    // instance running.
    stopNetServer();
  });
}

async function openNetworkMonitor() {
  if (netMonitorWindow && !netMonitorWindow.isDestroyed()) {
    // If a server this app owned died, restart it and reload the page. An
    // external server has no proc handle and is assumed to still be running.
    const serverAlive = netServer ? (!netServer.proc || netServer.proc.exitCode === null) : false;
    if (!serverAlive) {
      try {
        const server = await ensureNetServer();
        netMonitorWindow.loadURL(server.url);
      } catch (e) {
        return { ok: false, error: e.message || String(e) };
      }
    }
    netMonitorWindow.show();
    netMonitorWindow.focus();
    return { ok: true };
  }
  try {
    const server = await ensureNetServer();
    createNetworkMonitorWindow(server.url);
    return { ok: true, url: server.url };
  } catch (e) {
    debug(`net: opening monitor failed: ${e.message || e}`);
    return { ok: false, error: e.message || String(e) };
  }
}

async function openNetworkMonitorFromMenu() {
  const res = await openNetworkMonitor();
  if (!res.ok) {
    dialog.showErrorBox('cloma network monitor', res.error || 'Failed to start the network monitor.');
  }
}

// ---- App lifecycle ----

app.whenReady().then(() => {
  debug('app ready — creating tray and window');
  const sb = sandboxBin();
  debug(`clomaBin=${clomaBin()} sandboxBin=${sb.bin} sandboxPrefix=${sb.prefix.join(' ')}`);
  debug(`PATH=${augmentedEnv().PATH}`);
  createTray();
  createWindow();

  // Refresh periodically in the background. While the popover is visible the
  // renderer gets a fresh list every 5s. While hidden we still refresh the tray
  // status counter, but only every 25s to avoid needless CLI work.
  let lastTrayRefresh = 0;
  setInterval(async () => {
    const visible = !!(window && window.isVisible());
    const now = Date.now();
    if (!visible && now - lastTrayRefresh < 25000) return;
    lastTrayRefresh = now;

    const { sandboxes, error } = await listSandboxes();
    if (!error) updateTrayTitle(sandboxes);
    if (visible && window && window.webContents) {
      // The renderer keeps its last known list when an error arrives with no
      // sandboxes, so this surfaces the failure without blanking the panel.
      window.webContents.send('sandboxes-updated', { sandboxes, error });
    }
  }, 5000);
});

app.on('activate', () => {
  // Clicking the dock icon (or Cmd-tabbing back) reopens the popover.
  if (app.isReady()) showWindow();
});

app.on('window-all-closed', () => {
  // Stay alive in the menu bar when every window is closed.
});

app.on('before-quit', () => {
  // Kill any lingering log streams and a network inspector this app started.
  for (const [, proc] of logStreams) {
    try { proc.kill(); } catch (e) {}
  }
  stopNetServer();
});