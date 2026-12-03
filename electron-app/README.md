# Cloma

A macOS menu bar app for [cloma](https://github.com/fsan/cloma).

## What it does

Cloma lives in the macOS menu bar and lets you manage your cloma
Docker sandboxes without opening a terminal:

- **Overview** — running count plus live CPU, memory and disk usage sampled
  from inside each running sandbox, with sparklines of recent samples
- **View** all cloma-managed sandboxes with their status, workspace path, agent, template and creation/last-used time
- **Search** across names, workspaces, agents, templates and network policies
- **Filter** by running/stopped and **sort** by status, name, creation time, CPU or idle time
- **Group** sandboxes by workspace, agent or template
- **Bulk actions** — start, stop, restart or delete several sandboxes at once;
  ⌘-click toggles one, shift-click selects a range
- **Quick actions** — start all stopped, stop all running, restart all running
- **Expand** a sandbox for details: network policy, published ports, template
  hash, load average, process count and usage history
- **Usage alerts** — optional notifications above sustained CPU/memory thresholds
- **Idle prompt** — a dismissible banner for stopped sandboxes unused 30+ days
- **Network policy editor** — change allow/block port and domain rules in place
- **Port publishing** — map host loopback ports to sandbox ports and unpublish
- **Rename** — rename a sandbox from its context menu. By default cloma
  snapshots the sandbox filesystem so in-sandbox files are preserved; a
  checkbox opts into a from-scratch rebuild, which is required on the legacy
  backend.
- **Start / stop / restart** sandboxes and **view logs** in a streaming window
  with search, highlighting, match-only filtering, buffer limits and file export
- **Network monitor window** — a normal, resizable window that loads the
  embedded `cloma net serve` web UI (live flows, host decisions, captures,
  packet inspector). The app starts the server on an ephemeral loopback port or
  reuses one already on `127.0.0.1:8787`, and stops it when the window closes if
  it started it. Open it with the globe button, header/tray menu, or `⌘3`.
- **Delete** a sandbox safely through `cloma clean` (clears metadata and
  `--tempfs` workspaces)
- **Cleanup tab** — scan for orphaned registry entries, scratch workspaces,
  ephemeral workspaces, completed network captures and Docker sandbox VM state,
  with a retention filter (7/30/90 days); expand any category to inspect its
  exact paths, sizes, age, ownership evidence and reveal them in Finder. Scans
  are dry runs and deletion requires confirmation. Docker VM folders are only
  cleanable with a cloma registry entry or ownership tombstone; unverified
  `cloma-*` VM folders are shown with their size but kept; active network
  captures are never listed for deletion
- **Menu bar counter** — the tray icon shows the number of running sandboxes
- **Update check** — query the latest cloma release from the header menu

It shells out to the `cloma` and `sbx` CLIs for all operations, so both
must be on your `PATH` (`docker sandbox` is used when `sbx` is not installed).

## Architecture

```
electron-app/
├── main.js                 # Electron main process: tray, window, IPC, lifecycle
├── preload.js              # Context-isolated IPC bridge (window.cloma API)
├── renderer/
│   ├── index.html          # Main popover UI (sandboxes + cleanup tabs)
│   ├── app.js              # UI state, rendering, menus, modals, polling
│   ├── styles.css          # Design tokens, dark/light themes, components
│   ├── logs.html           # Log viewer window
│   ├── logs.js             # Log streaming, auto-scroll and wrap controls
│   └── log-styles.css      # Log viewer styles
├── build/
│   ├── icon.png            # 1024×1024 app icon (generated)
│   ├── trayIconTemplate.png        # 22×22 menu bar template icon (generated)
│   └── trayIconTemplate@2x.png     # 44×44 menu bar template icon (generated)
├── scripts/
│   ├── generate_icon.py    # Python (Pillow) icon generator
│   └── build_bundle.py     # Python .app bundle assembler (replaces electron-builder)
├── build-app.sh            # Build + install script
└── package.json            # App metadata (no npm dependencies)
```

The renderer talks to the Go CLI exclusively through the preload bridge:

| IPC channel | CLI command |
| --- | --- |
| `list-sandboxes`, `refresh` | `cloma list --json` |
| `get-usage` | `cloma usage --json` |
| `scan-dangling` | `cloma prune --json [--older-than …]` |
| `clean-dangling` | `cloma prune --json --force --<categories> [--older-than …]` |
| `start-sandbox`, `bulk-start` | `cloma start …` |
| `stop-sandbox`, `bulk-stop` | `cloma stop …` |
| `restart-sandbox`, `bulk-restart` | `cloma restart …` |
| `delete-sandbox`, `bulk-delete` | `cloma clean --name <name> --force` |
| `rename-sandbox` | `cloma rename --force --json [--rebuild] <old> <new>` |
| `set-policy` | `cloma policy set --name … --allow-ports …` |
| `publish-port`, `unpublish-port` | `cloma ports publish|unpublish …` |
| `check-updates` | `cloma update --check --json` |
| `open-network-monitor` | `cloma net serve --addr 127.0.0.1:0` (or reuse `127.0.0.1:8787`) |
| `notify` | Electron `Notification` |
| `save-log` | native save dialog + `fs.writeFile` |

The app uses a template tray icon (black "C" with alpha) so macOS renders it
correctly in both light and dark menu bars.

## Building

The build does **not** use npm or electron-builder. It downloads the official
Electron release directly and assembles the `.app` bundle by hand, avoiding
deprecated transitive npm dependencies.

```bash
# From the electron-app directory:
./build-app.sh              # build (generates icons + assembles .app)
./build-app.sh --install    # build and install to /Applications
./build-app.sh --uninstall  # remove the app from /Applications
./build-app.sh --clean      # remove build artifacts

# Or from the cloma root:
make build-app      # build only
make install-app    # build and install
make clean-app      # remove build artifacts
make uninstall      # remove both the CLI and the app
```

Requirements: Python 3 (with Pillow for icon generation) and curl.

## macOS “cannot be opened” / “Launch failed” / Gatekeeper

The bundle is assembled from the official Electron release and then modified
(swapped `Info.plist`, app files, and icon), which invalidates Electron's
original code signature. On Apple Silicon the kernel kills unsigned or
invalidly-signed executables on launch, producing errors like
`"Cloma" cannot be opened` or `Launchd job spawn failed` (POSIX 111).

Two things are required for the bundle to launch:

1. **Intact framework symlinks.** macOS frameworks use a versioned directory
   layout with symlinks (`Versions/Current -> A`, and top-level `Resources`,
   `Helpers`, etc. are symlinks into `Versions/Current/`). The build script
   extracts the Electron zip with a custom symlink-preserving extractor. If
   the symlinks are broken (e.g. extracted with a tool that writes symlinks as
   regular text files), `codesign` reports "embedded framework contains
   modified or invalid version" and macOS refuses to launch. Run
   `./build-app.sh --clean` (or `make clean-app`) to clear the cache and
   rebuild if you ever see that error.

2. **Inside-out ad-hoc signing with JIT entitlements.** A simple
   `codesign --force --deep --sign -` is **not sufficient** for Electron on
   Apple Silicon because:
   - `--deep` does not apply entitlements to nested code.
   - Electron's V8 engine requires JIT entitlements
     (`com.apple.security.cs.allow-jit`,
      `com.apple.security.cs.allow-unsigned-executable-memory`) — without them
      the kernel kills the process immediately on spawn.
   - Frameworks and helper executables must be signed individually (inside-out).

The build/install script handles signing automatically when run on macOS by
signing each nested framework/helper first, then the main bundle, all with the
entitlements plist (`scripts/entitlements.plist`). If you build inside the
Linux sandbox and copy the bundle to the host manually, run on the host:

```bash
# Inside-out ad-hoc signing with Electron JIT entitlements:
./scripts/sign-app.sh "/Applications/Cloma.app"
# Clear the quarantine attribute:
xattr -cr "/Applications/Cloma.app"
```

## Debugging

The app writes a debug log to `~/Library/Logs/cloma-app.log` on macOS. It
records:

- every command invocation (with pid, timeout, exit code, and truncated stderr)
- JSON parse errors and the resolved `cloma`/`docker` binary paths at startup
- renderer console messages (`renderer-console[...]`) and load failures
  (`renderer did-fail-load` / `renderer preload-error`)
- renderer-side log/error messages forwarded via the preload bridge
  (`renderer: ...` / `renderer ERROR: ...`), including uncaught exceptions and
  unhandled promise rejections

If the app is stuck on "Loading sandboxes…", check this log first —
right-click the tray icon → **Open Debug Log** to reveal it in Finder. The
renderer log lines will show exactly where `app.js` is failing (e.g. a missing
preload bridge, a thrown error before `refresh()`, or a failed IPC call).

## Development

To run the app in dev mode you need Electron installed locally (e.g. via
`npm install electron`), then:

```bash
npx electron .    # launch the app in dev mode
```