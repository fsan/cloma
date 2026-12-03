const { contextBridge, ipcRenderer } = require('electron');

// Forward renderer errors/logs to the main process debug log.
contextBridge.exposeInMainWorld('clomaLog', {
  log: (msg) => { try { ipcRenderer.send('renderer-log', String(msg)); } catch (e) {} },
  error: (msg) => { try { ipcRenderer.send('renderer-error', String(msg)); } catch (e) {} },
});

// Subscribe helper: returns an unsubscribe function so listeners can be
// removed without leaking across reloads.
function subscribe(channel, cb) {
  const listener = (event, data) => cb(data);
  ipcRenderer.on(channel, listener);
  return () => ipcRenderer.removeListener(channel, listener);
}

contextBridge.exposeInMainWorld('cloma', {
  // Sandbox list and lifecycle.
  listSandboxes: () => ipcRenderer.invoke('list-sandboxes'),
  refresh: () => ipcRenderer.invoke('refresh'),
  startSandbox: (name) => ipcRenderer.invoke('start-sandbox', name),
  stopSandbox: (name) => ipcRenderer.invoke('stop-sandbox', name),
  restartSandbox: (name) => ipcRenderer.invoke('restart-sandbox', name),
  deleteSandbox: (name) => ipcRenderer.invoke('delete-sandbox', name),
  renameSandbox: (name, newName, rebuild) => ipcRenderer.invoke('rename-sandbox', name, newName, rebuild),
  bulkStart: (names) => ipcRenderer.invoke('bulk-start', names),
  bulkStop: (names) => ipcRenderer.invoke('bulk-stop', names),
  bulkRestart: (names) => ipcRenderer.invoke('bulk-restart', names),
  bulkDelete: (names) => ipcRenderer.invoke('bulk-delete', names),

  // Resource usage and leftover-data management.
  getUsage: (names) => ipcRenderer.invoke('get-usage', names),
  scanDangling: (olderThan) => ipcRenderer.invoke('scan-dangling', olderThan),
  cleanDangling: (kinds, olderThan) => ipcRenderer.invoke('clean-dangling', kinds, olderThan),

  // Network policy and published ports.
  setPolicy: (name, policy) => ipcRenderer.invoke('set-policy', name, policy),
  publishPort: (mapping) => ipcRenderer.invoke('publish-port', mapping),
  unpublishPort: (mapping) => ipcRenderer.invoke('unpublish-port', mapping),

  // Environment, notifications, updates and shell integration.
  checkPrereqs: () => ipcRenderer.invoke('check-prereqs'),
  appInfo: () => ipcRenderer.invoke('app-info'),
  checkUpdates: () => ipcRenderer.invoke('check-updates'),
  notify: (payload) => ipcRenderer.invoke('notify', payload),
  saveLog: (payload) => ipcRenderer.invoke('save-log', payload),
  openExternal: (target) => ipcRenderer.invoke('open-external', target),
  openLogs: (name) => ipcRenderer.invoke('open-logs', name),
  openNetworkMonitor: () => ipcRenderer.invoke('open-network-monitor'),
  openTerminal: (name) => ipcRenderer.invoke('open-terminal', name),
  openPath: (target) => ipcRenderer.invoke('open-path', target),
  revealPath: (target) => ipcRenderer.invoke('reveal-path', target),
  hideWindow: () => ipcRenderer.invoke('hide-window'),

  // Events from the main process.
  onSandboxesUpdated: (cb) => subscribe('sandboxes-updated', cb),
  onWindowShown: (cb) => subscribe('window-shown', cb),
  onNavigate: (cb) => subscribe('navigate', cb),

  // Log streaming (used by logs.html).
  startLogStream: (name) => ipcRenderer.invoke('start-log-stream', name),
  stopLogStream: (name) => ipcRenderer.invoke('stop-log-stream', name),
  onLogData: (cb) => subscribe('log-data', cb),
  onLogError: (cb) => subscribe('log-error', cb),
  onLogClose: (cb) => subscribe('log-close', cb),
});
