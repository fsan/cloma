(function () {
'use strict';

// ---- Renderer debug logging ------------------------------------------------
// Forward logs/errors to the main process debug log via the preload bridge.
const rlog = (m) => { try { window.clomaLog && window.clomaLog.log(m); } catch (e) {} };
const rerr = (m) => { try { window.clomaLog && window.clomaLog.error(m); } catch (e) {} };

window.addEventListener('error', (e) => {
  rerr(`uncaught: ${e.message} at ${e.filename}:${e.lineno}:${e.colno}`);
});
window.addEventListener('unhandledrejection', (e) => {
  rerr(`unhandled rejection: ${e.reason && e.reason.message ? e.reason.message : String(e.reason)}`);
});

const api = window.cloma;
if (!api) rerr('window.cloma is undefined — preload bridge missing!');

// ---- Small helpers ---------------------------------------------------------

const $ = (id) => document.getElementById(id);

const esc = (value) => String(value == null ? '' : value).replace(/[&<>"']/g, (c) => ({
  '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
}[c]));

function storeGet(key, fallback) {
  try {
    const v = window.localStorage.getItem(key);
    return v == null ? fallback : v;
  } catch (e) {
    return fallback;
  }
}

function storeSet(key, value) {
  try { window.localStorage.setItem(key, String(value)); } catch (e) { /* private mode */ }
}

function clamp(n, lo, hi) { return Math.min(hi, Math.max(lo, n)); }

const BYTE_UNITS = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];

function formatBytes(n) {
  n = Number(n) || 0;
  if (n < 1024) return `${Math.max(0, Math.round(n))} B`;
  let value = n;
  let i = 0;
  while (value >= 1024 && i < BYTE_UNITS.length - 1) { value /= 1024; i++; }
  return `${value >= 100 ? value.toFixed(0) : value.toFixed(1)} ${BYTE_UNITS[i]}`;
}

function pct(used, total) {
  if (!total) return 0;
  return clamp((used / total) * 100, 0, 100);
}

function relativeTime(value) {
  if (!value) return '';
  const t = new Date(value).getTime();
  if (!Number.isFinite(t) || t <= 0) return '';
  const diff = Date.now() - t;
  if (diff < 45 * 1000) return 'just now';
  if (diff < 60 * 60 * 1000) return `${Math.max(1, Math.round(diff / 60000))}m ago`;
  if (diff < 24 * 60 * 60 * 1000) return `${Math.round(diff / 3600000)}h ago`;
  if (diff < 30 * 24 * 60 * 60 * 1000) return `${Math.round(diff / 86400000)}d ago`;
  return new Date(value).toLocaleDateString();
}

// ---- Activity, history and alert helpers ----------------------------------

const STALE_AFTER_MS = 30 * 24 * 60 * 60 * 1000;
const HISTORY_MAX = 60;
const ALERT_CPU = 85;
const ALERT_MEM = 90;
const ALERT_STREAK = 2;
const ALERT_COOLDOWN_MS = 10 * 60 * 1000;
const RETENTION_OPTIONS = [
  { value: '', label: 'Any age' },
  { value: '7d', label: '7 days' },
  { value: '30d', label: '30 days' },
  { value: '90d', label: '90 days' },
];


function lastActivityMs(sb) {
  const value = sb.last_used || sb.created;
  if (!value) return 0;
  const ms = new Date(value).getTime();
  return Number.isFinite(ms) ? ms : 0;
}

function retentionLabel() {
  const option = RETENTION_OPTIONS.find((o) => o.value === state.cleanup.retention);
  return option ? option.label : 'Any age';
}

// sparklinePaths returns SVG path strings for a normalized line and area.
// fixedMax pins the vertical scale (useful for percentages); otherwise the
// series maximum is used.
function sparklinePaths(values, fixedMax) {
  const list = Array.isArray(values) ? values : [];
  if (list.length === 0) return { line: '', area: '' };
  const width = 100;
  const height = 16;
  const max = Math.max(1, fixedMax || Math.max(...list, 1));
  if (list.length === 1) {
    const y = height - (clamp(list[0], 0, max) / max) * (height - 2) - 1;
    const line = `M0 ${y.toFixed(2)} L${width} ${y.toFixed(2)}`;
    return { line, area: `${line} L${width} ${height} L0 ${height} Z` };
  }
  const step = width / (list.length - 1);
  const points = list.map((value, i) => {
    const x = i * step;
    const y = height - (clamp(Number(value) || 0, 0, max) / max) * (height - 2) - 1;
    return [x, y];
  });
  const line = points.map((p, i) => `${i === 0 ? 'M' : 'L'}${p[0].toFixed(2)} ${p[1].toFixed(2)}`).join(' ');
  const area = `${line} L${width} ${height} L0 ${height} Z`;
  return { line, area };
}

function sparklineSVG(values, fixedMax) {
  const { line, area } = sparklinePaths(values, fixedMax);
  if (!line) return '';
  return `<path class="spark-area" d="${area}"></path><path class="spark-line" d="${line}"></path>`;
}

function drawSparkline(el, values, fixedMax) {
  if (!el) return;
  el.innerHTML = sparklineSVG(values, fixedMax);
}

// aggregateCpu returns a 0-100 utilization across the sampled sandboxes,
// weighted by each sandbox's core count so a single busy VM does not read as
// 100% of a multi-sandbox fleet.
function aggregateCpu(sampled) {
  let weighted = 0;
  let cores = 0;
  let plain = 0;
  for (const u of sampled) {
    const cpu = Number(u.cpu_percent) || 0;
    const n = Number(u.cpu_cores) || 0;
    plain += cpu;
    if (n > 0) {
      weighted += cpu * n;
      cores += n;
    }
  }
  if (cores > 0) return weighted / cores;
  return sampled.length ? plain / sampled.length : 0;
}

function recordHistory(sampled, runningCount, memUsed, memTotal, diskUsed, diskTotal) {
  const h = state.history;
  h.running.push(runningCount);
  h.cpu.push(aggregateCpu(sampled));
  h.mem.push(pct(memUsed, memTotal));
  h.disk.push(pct(diskUsed, diskTotal));
  for (const key of ['running', 'cpu', 'mem', 'disk']) {
    if (h[key].length > HISTORY_MAX) h[key].splice(0, h[key].length - HISTORY_MAX);
  }

  for (const u of sampled) {
    let series = state.sandboxHistory.get(u.name);
    if (!series) {
      series = [];
      state.sandboxHistory.set(u.name, series);
    }
    series.push({
      cpu: Number(u.cpu_percent) || 0,
      mem: pct(Number(u.mem_used_bytes) || 0, Number(u.mem_total_bytes) || 0),
      disk: pct(Number(u.disk_used_bytes) || 0, Number(u.disk_total_bytes) || 0),
    });
    if (series.length > HISTORY_MAX) series.splice(0, series.length - HISTORY_MAX);
  }
}

// maybeAlert fires at most one notification per sandbox/metric per cooldown
// after the threshold has been exceeded on consecutive samples.
function maybeAlert(name, metric, value, body) {
  if (!state.alertsEnabled) return;
  const key = `${name}:${metric}`;
  const above = (metric === 'cpu' && value >= ALERT_CPU) || (metric === 'mem' && value >= ALERT_MEM);
  const streak = above ? (state.alertStreaks.get(key) || 0) + 1 : 0;
  state.alertStreaks.set(key, streak);
  if (!above || streak < ALERT_STREAK) return;

  const last = state.alertCooldowns.get(key) || 0;
  if (Date.now() - last < ALERT_COOLDOWN_MS) return;
  state.alertCooldowns.set(key, Date.now());
  state.alertStreaks.set(key, 0);

  const title = metric === 'cpu' ? 'High CPU usage' : 'High memory usage';
  if (api && typeof api.notify === 'function') {
    api.notify({ title: `cloma — ${title}`, body: `${name}: ${body}` });
  }
  toast(`${name}: ${title.toLowerCase()} (${body})`, 'error', 6500);
}

function checkUsageAlerts(sampled) {
  for (const u of sampled) {
    const cpu = Number(u.cpu_percent) || 0;
    const memPercent = pct(Number(u.mem_used_bytes) || 0, Number(u.mem_total_bytes) || 0);
    maybeAlert(u.name, 'cpu', cpu, `${cpu.toFixed(0)}%${u.cpu_cores ? ` of ${u.cpu_cores} cores` : ''}`);
    if (Number(u.mem_total_bytes) > 0) {
      maybeAlert(u.name, 'mem', memPercent,
        `${formatBytes(u.mem_used_bytes)} of ${formatBytes(u.mem_total_bytes)} (${memPercent.toFixed(0)}%)`);
    }
  }
}

function staleSandboxes() {
  const cutoff = Date.now() - STALE_AFTER_MS;
  return state.sandboxes.filter((sb) => {
    if (sb.status === 'running') return false;
    const last = lastActivityMs(sb);
    return last > 0 && last < cutoff;
  });
}

function statusInfo(sb) {
  const status = String(sb.status || 'unknown').toLowerCase();
  if (status === 'running') return { key: 'running', label: 'running' };
  if (status === 'stopped') return { key: 'stopped', label: 'stopped' };
  return { key: 'other', label: status || 'unknown' };
}

function plural(n, one, many) {
  return `${n} ${n === 1 ? one : (many || one + 's')}`;
}

function findItemEl(name) {
  return Array.from(document.querySelectorAll('#sandbox-list .sandbox-item'))
    .find((el) => el.dataset.name === name) || null;
}

// ---- Icons -----------------------------------------------------------------

const ICONS = {
  play: '<svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><path d="M8 5v14l11-7z"/></svg>',
  stop: '<svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><rect x="6" y="6" width="12" height="12" rx="2"/></svg>',
  logs: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M4 6h16"/><path d="M4 12h16"/><path d="M4 18h10"/></svg>',
  terminal: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m4 17 6-6-6-6"/><path d="M12 19h8"/></svg>',
  trash: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 6h18"/><path d="M8 6V4a1 1 0 0 1 1-1h6a1 1 0 0 1 1 1v2"/><path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6"/></svg>',
  folder: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 20h16a1 1 0 0 0 1-1V8a1 1 0 0 0-1-1h-7l-2-2H4a1 1 0 0 0-1 1v13a1 1 0 0 0 1 1Z"/></svg>',
  copy: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="9" y="9" width="12" height="12" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>',
  pencil: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>',
  check: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 6 9 17l-5-5"/></svg>',
  alert: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0Z"/><path d="M12 9v4"/><path d="M12 17h.01"/></svg>',
  info: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 11v5"/><path d="M12 8h.01"/></svg>',
  chevron: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m6 9 6 6 6-6"/></svg>',
  database: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><ellipse cx="12" cy="5" rx="8" ry="3"/><path d="M4 5v7c0 1.7 3.6 3 8 3s8-1.3 8-3V5"/><path d="M4 12v7c0 1.7 3.6 3 8 3s8-1.3 8-3v-7"/></svg>',
  layers: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m12 2 9 5-9 5-9-5 9-5Z"/><path d="m3 12 9 5 9-5"/><path d="m3 17 9 5 9-5"/></svg>',
  harddrive: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M22 12H2"/><path d="M5.5 5h13l3.5 7v6a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2v-6l3.5-7Z"/><path d="M6 16h.01"/><path d="M10 16h.01"/></svg>',
  sliders: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 6h16"/><path d="M4 12h16"/><path d="M4 18h16"/><circle cx="9" cy="6" r="2"/><circle cx="15" cy="12" r="2"/><circle cx="8" cy="18" r="2"/></svg>',
  power: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 2v10"/><path d="M18.4 6.6a9 9 0 1 1-12.8 0"/></svg>',
  sparkle: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3v4"/><path d="M12 17v4"/><path d="M3 12h4"/><path d="M17 12h4"/><path d="m5.6 5.6 2.8 2.8"/><path d="m15.6 15.6 2.8 2.8"/><path d="m18.4 5.6-2.8 2.8"/><path d="m8.4 15.6-2.8 2.8"/></svg>',
  search: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><circle cx="11" cy="11" r="7"/><path d="m21 21-4.3-4.3"/></svg>',
  restart: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/></svg>',
  bell: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M18 8a6 6 0 0 0-12 0c0 7-3 8-3 8h18s-3-1-3-8"/><path d="M13.7 21a2 2 0 0 1-3.4 0"/></svg>',
  network: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M3 12h18"/><path d="M12 3a15 15 0 0 1 0 18"/><path d="M12 3a15 15 0 0 0 0 18"/></svg>',
  download: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3v12"/><path d="m7 10 5 5 5-5"/><path d="M5 21h14"/></svg>',
  clock: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/></svg>',
  external: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M21 14v5a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5"/></svg>',
  lock: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="11" width="18" height="10" rx="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/></svg>',
  capture: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="3.5" fill="currentColor" stroke="none"/></svg>',
};

// ---- State -----------------------------------------------------------------

const state = {
  sandboxes: [],
  usage: new Map(),
  usageError: null,
  usageLoading: false,
  usageQueued: false,
  usageFetchedAt: 0,
  listError: null,
  initialized: false,
  busy: new Set(),
  selected: new Set(),
  expanded: new Set(),
  lastSelected: null,
  filter: 'all', // all | running | stopped
  query: '',
  sortBy: storeGet('cloma.sortBy', 'status'),
  groupBy: storeGet('cloma.groupBy', 'none'),
  tab: 'sandboxes',
  appInfo: null,
  lastUpdated: null,
  lastSignature: '',
  lastActivateRefresh: 0,

  // Rolling usage history for the summary and per-sandbox sparklines.
  history: { running: [], cpu: [], mem: [], disk: [] },
  sandboxHistory: new Map(),

  // Threshold alerts.
  alertsEnabled: storeGet('cloma.alertsEnabled', '1') !== '0',
  alertStreaks: new Map(),
  alertCooldowns: new Map(),

  // Idle sandbox prompt.
  staleDismissedAt: Number(storeGet('cloma.staleDismissedAt', '0')) || 0,

  updateInfo: null,

  // Policy/port editor targets.
  policyTarget: null,
  portTarget: null,
  portProtocol: 'tcp4',
  renameTarget: null,

  cleanup: {
    report: null,
    selectedKinds: new Set(),
    expandedKinds: new Set(),
    loading: false,
    scanned: false,
    error: null,
    retention: storeGet('cloma.retention', ''),
  },
  modalResolve: null,
  menuItems: [],
  popoverAnchor: null,
};

if (!RETENTION_OPTIONS.some((option) => option.value === state.cleanup.retention)) {
  state.cleanup.retention = '';
}

// ---- Element cache ---------------------------------------------------------

const els = {
  refreshBtn: $('refresh-btn'),
  menuBtn: $('menu-btn'),
  networkBtn: $('network-btn'),
  tabSandboxesBtn: $('tab-sandboxes-btn'),
  tabCleanupBtn: $('tab-cleanup-btn'),
  tabCount: $('tab-count'),
  cleanupBadge: $('cleanup-badge'),
  prereqs: $('prereqs'),
  prereqCloma: $('prereq-cloma'),
  prereqDocker: $('prereq-docker'),
  errorBanner: $('error-banner'),
  errorText: $('error-text'),
  errorDismiss: $('error-dismiss'),
  panelSandboxes: $('panel-sandboxes'),
  panelCleanup: $('panel-cleanup'),
  summaryBar: $('summary-bar'),
  statRunning: $('stat-running'),
  statRunningSub: $('stat-running-sub'),
  statRunningMeter: $('stat-running-meter'),
  statCpu: $('stat-cpu'),
  statCpuSub: $('stat-cpu-sub'),
  statCpuMeter: $('stat-cpu-meter'),
  statMem: $('stat-mem'),
  statMemSub: $('stat-mem-sub'),
  statMemMeter: $('stat-mem-meter'),
  statDisk: $('stat-disk'),
  statDiskSub: $('stat-disk-sub'),
  statDiskMeter: $('stat-disk-meter'),
  sparkRunning: $('spark-running'),
  sparkCpu: $('spark-cpu'),
  sparkMem: $('spark-mem'),
  sparkDisk: $('spark-disk'),
  staleBanner: $('stale-banner'),
  staleTitle: $('stale-title'),
  staleSub: $('stale-sub'),
  staleReview: $('stale-review'),
  staleDismiss: $('stale-dismiss'),
  search: $('search'),
  viewBtn: $('view-btn'),
  filterChips: $('filter-chips'),
  chipAll: $('chip-all'),
  chipRunning: $('chip-running'),
  chipStopped: $('chip-stopped'),
  viewHint: $('view-hint'),
  bulkBar: $('bulk-bar'),
  bulkCount: $('bulk-count'),
  bulkClear: $('bulk-clear'),
  selectAll: $('select-all'),
  listCount: $('list-count'),
  listMeta: document.querySelector('.list-meta'),
  list: $('sandbox-list'),
  loading: $('loading'),
  empty: $('empty'),
  emptyTitle: $('empty-title'),
  emptyHint: $('empty-hint'),
  emptyAction: $('empty-action'),
  cleanupScroll: $('cleanup-scroll'),
  cleanupIntro: $('cleanup-intro'),
  cleanupActionsTop: $('cleanup-actions-top'),
  retentionBtn: $('retention-btn'),
  retentionResultBtn: $('retention-result-btn'),
  stateDirNote: $('state-dir-note'),
  scanBtn: $('scan-btn'),
  openStateBtn: $('open-state-btn'),
  cleanupLoading: $('cleanup-loading'),
  cleanupScanDir: $('cleanup-scan-dir'),
  cleanupError: $('cleanup-error'),
  cleanupErrorText: $('cleanup-error-text'),
  cleanupResult: $('cleanup-result'),
  reclaimValue: $('reclaim-value'),
  reclaimSub: $('reclaim-sub'),
  rescanBtn: $('rescan-btn'),
  categoryList: $('category-list'),
  cleanBtn: $('clean-btn'),
  cleanSelectionHint: $('clean-selection-hint'),
  cleanupEmpty: $('cleanup-empty'),
  cleanupPlaceholder: $('cleanup-placeholder'),
  footerDot: $('footer-dot'),
  lastUpdated: $('last-updated'),
  versionBtn: $('version-btn'),
  popover: $('popover'),
  modal: $('modal'),
  modalTitle: $('modal-title'),
  modalMessage: $('modal-message'),
  modalDetail: $('modal-detail'),
  modalClose: $('modal-close'),
  modalCancel: $('modal-cancel'),
  modalConfirm: $('modal-confirm'),
  toasts: $('toasts'),
  policyModal: $('policy-modal'),
  policyTitle: $('policy-title'),
  policyAllowPorts: $('policy-allow-ports'),
  policyAllowDomains: $('policy-allow-domains'),
  policyBlockPorts: $('policy-block-ports'),
  policyBlockDomains: $('policy-block-domains'),
  policyError: $('policy-error'),
  policySave: $('policy-save'),
  policyCancel: $('policy-cancel'),
  policyClose: $('policy-close'),
  portModal: $('port-modal'),
  portTitle: $('port-title'),
  portHost: $('port-host'),
  portSandbox: $('port-sandbox'),
  portProtocolChips: $('port-protocol-chips'),
  portError: $('port-error'),
  portSave: $('port-save'),
  portCancel: $('port-cancel'),
  portClose: $('port-close'),
  renameModal: $('rename-modal'),
  renameTitle: $('rename-title'),
  renameInput: $('rename-input'),
  renameRebuild: $('rename-rebuild'),
  renameProgress: $('rename-progress'),
  renameError: $('rename-error'),
  renameSave: $('rename-save'),
  renameCancel: $('rename-cancel'),
  renameClose: $('rename-close'),
};

// ---- Toasts and banners ----------------------------------------------------

function toast(message, kind = 'info', timeout = 3600) {
  if (!message) return;
  const icon = kind === 'success' ? ICONS.check : kind === 'error' ? ICONS.alert : ICONS.info;
  const el = document.createElement('div');
  el.className = `toast ${kind}`;
  el.innerHTML = `${icon}<span>${esc(message)}</span>`;
  els.toasts.appendChild(el);
  while (els.toasts.children.length > 4) els.toasts.firstElementChild.remove();
  setTimeout(() => {
    el.classList.add('leaving');
    setTimeout(() => el.remove(), 200);
  }, timeout);
}

function showError(message) {
  state.listError = message || null;
  if (!message) {
    els.errorBanner.classList.add('hidden');
    els.errorText.textContent = '';
    updateFooterDot();
    return;
  }
  els.errorText.textContent = message;
  els.errorBanner.classList.remove('hidden');
  updateFooterDot();
}

function updateFooterDot() {
  const bad = !!state.listError || !!state.cleanup.error || !!state.usageError;
  els.footerDot.className = 'dot ' + (bad ? 'dot-warn' : 'dot-ok');
}

function markUpdated() {
  state.lastUpdated = new Date();
  els.lastUpdated.textContent = `Updated ${state.lastUpdated.toLocaleTimeString([], {
    hour: '2-digit', minute: '2-digit', second: '2-digit',
  })}`;
}

// ---- Prerequisites ---------------------------------------------------------

async function refreshPrereqs() {
  if (!api) return;
  try {
    const { cloma: clomaCheck, docker: sandboxCheck } = await api.checkPrereqs();
    let show = false;

    const setRow = (row, check, okText, failText) => {
      const dot = row.querySelector('.dot');
      const text = row.querySelector('.prereq-text');
      if (check.ok) {
        dot.className = 'dot dot-ok';
        text.textContent = okText(check.path);
      } else {
        dot.className = 'dot dot-warn';
        text.textContent = failText(check.path, check.error);
        show = true;
      }
    };

    setRow(els.prereqCloma, clomaCheck,
      (p) => `cloma CLI: ${p}`,
      (p, err) => `cloma CLI not found (tried ${p})${err ? ` — ${err}` : ''}`);
    setRow(els.prereqDocker, sandboxCheck,
      (p) => `sandbox CLI: ${p}`,
      (p, err) => `sandbox CLI not found (tried ${p})${err ? ` — ${err}` : ''}`);

    els.prereqs.classList.toggle('hidden', !show);
  } catch (e) {
    rerr(`checkPrereqs failed: ${e && e.message ? e.message : String(e)}`);
  }
}

// ---- App info --------------------------------------------------------------

async function loadAppInfo() {
  if (state.appInfo || !api) return;
  try {
    const info = await api.appInfo();
    state.appInfo = info;
    const version = info.cloma && info.cloma.version ? info.cloma.version : '';
    els.versionBtn.textContent = version ? `cloma ${version}` : 'cloma';
    els.versionBtn.title = [info.backend, info.stateDir].filter(Boolean).join(' · ');
    if (info.stateDir) {
      els.stateDirNote.textContent = `State: ${info.stateDir}`;
    }
    if (info.stateDir) els.cleanupScanDir.textContent = info.stateDir;
  } catch (e) {
    rerr(`app-info failed: ${e && e.message ? e.message : String(e)}`);
  }
}

// ---- Sandbox data ----------------------------------------------------------

function sandboxSignature(list) {
  return (list || []).map((sb) => [
    sb.name,
    sb.status,
    sb.workspace,
    sb.agent,
    sb.created,
    sb.last_used,
    sb.template && sb.template.hash,
    JSON.stringify(sb.network_policy || null),
    JSON.stringify(sb.ports || null),
  ].join('|')).join('\n');
}

// pruneRemovedSandboxState drops per-sandbox UI state for sandboxes that are
// gone from the latest list.
function pruneRemovedSandboxState(live) {
  for (const name of Array.from(state.selected)) if (!live.has(name)) state.selected.delete(name);
  for (const name of Array.from(state.expanded)) if (!live.has(name)) state.expanded.delete(name);
  for (const name of Array.from(state.usage.keys())) if (!live.has(name)) state.usage.delete(name);
  for (const name of Array.from(state.sandboxHistory.keys())) if (!live.has(name)) state.sandboxHistory.delete(name);
  for (const key of Array.from(state.alertStreaks.keys())) {
    if (!live.has(key.split(':')[0])) state.alertStreaks.delete(key);
  }
  for (const key of Array.from(state.alertCooldowns.keys())) {
    if (!live.has(key.split(':')[0])) state.alertCooldowns.delete(key);
  }
  if (state.lastSelected && !live.has(state.lastSelected)) state.lastSelected = null;
}

async function refreshList({ silent = false } = {}) {
  if (!api) return;
  if (!silent) els.refreshBtn.classList.add('spinning');
  try {
    const { sandboxes, error } = await api.listSandboxes();
    const list = Array.isArray(sandboxes) ? sandboxes : [];
    showError(error || null);
    state.initialized = true;

    // A failed CLI invocation comes back with an empty list. Keep showing the
    // last known sandboxes instead of blanking the panel on a transient error.
    if (error && list.length === 0 && state.sandboxes.length > 0) {
      updateTabCounts();
      markUpdated();
      return;
    }

    const previous = new Set(state.sandboxes.map((sb) => sb.name));
    state.sandboxes = list;

    // Drop selections and expansions for sandboxes that are gone.
    const live = new Set(list.map((sb) => sb.name));
    pruneRemovedSandboxState(live);

    const membershipChanged = list.length !== previous.size
      || list.some((sb) => !previous.has(sb.name));
    if (membershipChanged) markCleanupStale();

    const sig = sandboxSignature(list);
    const changed = sig !== state.lastSignature;
    state.lastSignature = sig;

    if (changed || !silent) renderSandboxArea();
    updateTabCounts();
    markUpdated();

    if (changed && !state.usageLoading && list.some((sb) => sb.status === 'running')) {
      refreshUsage();
    }
  } catch (e) {
    state.initialized = true;
    showError(`Failed to list sandboxes: ${e && e.message ? e.message : String(e)}`);
    renderSandboxArea();
  } finally {
    els.refreshBtn.classList.remove('spinning');
  }
}

async function refreshUsage() {
  if (!api) return;
  if (state.usageLoading) {
    state.usageQueued = true;
    return;
  }
  state.usageQueued = false;
  const running = state.sandboxes.filter((sb) => sb.status === 'running');
  state.usageLoading = true;
  els.summaryBar.classList.add('loading');
  try {
    if (running.length === 0) {
      state.usage.clear();
      state.usageError = null;
      // Do not record a zero sample before the first list has loaded: it would
      // draw a misleading step in the sparkline from 0 to the first real value.
      if (state.initialized) recordHistory([], 0, 0, 0, 0, 0);
    } else {
      const { usage, error } = await api.getUsage([]);
      if (error) {
        state.usageError = error;
        rerr(`usage failed: ${error}`);
      } else {
        const map = new Map();
        for (const entry of usage || []) map.set(entry.name, entry);
        state.usage = map;
        state.usageError = null;
        state.usageFetchedAt = Date.now();

        const sampled = running
          .map((sb) => map.get(sb.name))
          .filter((u) => u && !u.error);
        let memUsed = 0, memTotal = 0, diskUsed = 0, diskTotal = 0;
        for (const u of sampled) {
          memUsed += Number(u.mem_used_bytes) || 0;
          memTotal += Number(u.mem_total_bytes) || 0;
          diskUsed += Number(u.disk_used_bytes) || 0;
          diskTotal += Number(u.disk_total_bytes) || 0;
        }
        recordHistory(sampled, running.length, memUsed, memTotal, diskUsed, diskTotal);
        checkUsageAlerts(sampled);
      }
    }
  } catch (e) {
    state.usageError = e && e.message ? e.message : String(e);
    rerr(`usage failed: ${state.usageError}`);
  } finally {
    state.usageLoading = false;
    els.summaryBar.classList.remove('loading');
    updateUsageDom();
    updateFooterDot();
    if (state.usageQueued) {
      state.usageQueued = false;
      refreshUsage();
    }
  }
}

// ---- Rendering: sandbox area ----------------------------------------------

function renderSandboxArea() {
  renderSummary();
  renderList();
  renderStaleBanner();
  updateTabCounts();
}

function renderStaleBanner() {
  const stale = staleSandboxes();
  const dismissedToday = Date.now() - state.staleDismissedAt < 24 * 60 * 60 * 1000;
  if (stale.length === 0 || dismissedToday || !state.initialized) {
    els.staleBanner.classList.add('hidden');
    return;
  }
  els.staleTitle.textContent = `${plural(stale.length, 'sandbox', 'sandboxes')} not used in 30+ days`;
  els.staleSub.textContent = 'Review them, or select and delete in bulk';
  els.staleBanner.classList.remove('hidden');
}

function renderSummary() {
  drawSummarySparklines();
  const total = state.sandboxes.length;
  const running = state.sandboxes.filter((sb) => sb.status === 'running');
  const sampled = running
    .map((sb) => state.usage.get(sb.name))
    .filter((u) => u && !u.error);

  els.statRunning.textContent = String(running.length);
  els.statRunningSub.textContent = `of ${plural(total, 'sandbox', 'sandboxes')}`;
  els.statRunningMeter.style.width = `${pct(running.length, total)}%`;

  if (running.length === 0) {
    setMetric(els.statCpu, els.statCpuSub, els.statCpuMeter, '–', 'no running sandboxes', 0);
    setMetric(els.statMem, els.statMemSub, els.statMemMeter, '–', 'no running sandboxes', 0);
    setMetric(els.statDisk, els.statDiskSub, els.statDiskMeter, '–', 'no running sandboxes', 0);
    return;
  }

  if (state.usageLoading && sampled.length === 0) {
    setMetric(els.statCpu, els.statCpuSub, els.statCpuMeter, '…', 'measuring sandboxes', 0);
    setMetric(els.statMem, els.statMemSub, els.statMemMeter, '…', 'measuring sandboxes', 0);
    setMetric(els.statDisk, els.statDiskSub, els.statDiskMeter, '…', 'measuring sandboxes', 0);
    return;
  }

  if (state.usageError && sampled.length === 0) {
    const msg = 'metrics unavailable';
    setMetric(els.statCpu, els.statCpuSub, els.statCpuMeter, '–', msg, 0);
    setMetric(els.statMem, els.statMemSub, els.statMemMeter, '–', msg, 0);
    setMetric(els.statDisk, els.statDiskSub, els.statDiskMeter, '–', msg, 0);
    return;
  }

  const cpu = aggregateCpu(sampled);
  let memUsed = 0;
  let memTotal = 0;
  let diskUsed = 0;
  let diskTotal = 0;
  for (const u of sampled) {
    memUsed += Number(u.mem_used_bytes) || 0;
    memTotal += Number(u.mem_total_bytes) || 0;
    diskUsed += Number(u.disk_used_bytes) || 0;
    diskTotal += Number(u.disk_total_bytes) || 0;
  }
  const sampledLabel = sampled.length === running.length
    ? `${running.length} live`
    : `${sampled.length}/${running.length} sampled`;

  setMetric(els.statCpu, els.statCpuSub, els.statCpuMeter,
    `${cpu.toFixed(0)}%`, `${sampledLabel} · all cores`, clamp(cpu, 0, 100));
  setMetric(els.statMem, els.statMemSub, els.statMemMeter,
    formatBytes(memUsed), memTotal ? `of ${formatBytes(memTotal)}` : sampledLabel,
    pct(memUsed, memTotal));
  setMetric(els.statDisk, els.statDiskSub, els.statDiskMeter,
    formatBytes(diskUsed), diskTotal ? `of ${formatBytes(diskTotal)}` : sampledLabel,
    pct(diskUsed, diskTotal));
}

function setMetric(valueEl, subEl, meterEl, value, sub, percent) {
  valueEl.textContent = value;
  valueEl.title = value;
  subEl.textContent = sub;
  meterEl.style.width = `${clamp(Number(percent) || 0, 0, 100)}%`;
}

function drawSummarySparklines() {
  drawSparkline(els.sparkRunning, state.history.running);
  drawSparkline(els.sparkCpu, state.history.cpu, 100);
  drawSparkline(els.sparkMem, state.history.mem, 100);
  drawSparkline(els.sparkDisk, state.history.disk, 100);
}

function renderFilterCounts() {
  const total = state.sandboxes.length;
  const running = state.sandboxes.filter((sb) => sb.status === 'running').length;
  els.chipAll.textContent = String(total);
  els.chipRunning.textContent = String(running);
  els.chipStopped.textContent = String(total - running);
  for (const btn of els.filterChips.querySelectorAll('.seg')) {
    btn.classList.toggle('active', btn.dataset.filter === state.filter);
  }

  const sortLabels = { status: 'Status', name: 'Name', created: 'Newest', cpu: 'CPU', idle: 'Idle' };
  const groupLabels = { none: '', workspace: 'workspace', agent: 'agent', template: 'template' };
  const sort = sortLabels[state.sortBy] || 'Name';
  const group = groupLabels[state.groupBy];
  els.viewHint.textContent = group ? `Sort: ${sort} · ${group}` : `Sort: ${sort}`;
}

function visibleSandboxes() {
  const query = state.query.trim().toLowerCase();
  let list = state.sandboxes.slice();

  if (state.filter === 'running') list = list.filter((sb) => sb.status === 'running');
  else if (state.filter === 'stopped') list = list.filter((sb) => sb.status !== 'running');

  if (query) {
    list = list.filter((sb) => sandboxHaystack(sb).includes(query));
  }

  list.sort((a, b) => compareSandboxes(a, b));
  return list;
}

function sandboxHaystack(sb) {
  const parts = [
    sb.name, sb.workspace, sb.agent,
    sb.template && sb.template.name,
    sb.status,
  ];
  const np = sb.network_policy || {};
  for (const section of [np.allow, np.block]) {
    if (!section) continue;
    for (const port of section.host_ports || []) parts.push(String(port));
    for (const domain of section.domains || []) parts.push(domain);
  }
  return parts.filter(Boolean).join(' ').toLowerCase();
}

function compareSandboxes(a, b) {
  const aRunning = a.status === 'running';
  const bRunning = b.status === 'running';

  if (state.sortBy === 'name') {
    return String(a.name).localeCompare(String(b.name));
  }
  if (state.sortBy === 'created') {
    const at = a.created ? new Date(a.created).getTime() : 0;
    const bt = b.created ? new Date(b.created).getTime() : 0;
    if (at !== bt) return bt - at;
    return String(a.name).localeCompare(String(b.name));
  }
  if (state.sortBy === 'cpu') {
    const au = state.usage.get(a.name);
    const bu = state.usage.get(b.name);
    const av = au && !au.error ? Number(au.cpu_percent) || 0 : -1;
    const bv = bu && !bu.error ? Number(bu.cpu_percent) || 0 : -1;
    if (av !== bv) return bv - av;
    return String(a.name).localeCompare(String(b.name));
  }
  if (state.sortBy === 'idle') {
    const at = lastActivityMs(a);
    const bt = lastActivityMs(b);
    if (at !== bt) return at - bt;
    return String(a.name).localeCompare(String(b.name));
  }
  // status: running first, then name
  if (aRunning !== bRunning) return aRunning ? -1 : 1;
  return String(a.name).localeCompare(String(b.name));
}

function groupKey(sb) {
  if (state.groupBy === 'workspace') return sb.workspace || 'unknown workspace';
  if (state.groupBy === 'agent') return sb.agent ? `agent: ${sb.agent}` : 'no agent';
  if (state.groupBy === 'template') return (sb.template && sb.template.name) || 'no template';
  return '';
}

function renderList() {
  els.loading.classList.toggle('hidden', state.initialized);
  els.listMeta.classList.toggle('hidden', !state.initialized || state.sandboxes.length === 0);

  if (!state.initialized) return;

  renderFilterCounts();

  if (state.sandboxes.length === 0) {
    els.list.innerHTML = '';
    els.empty.classList.remove('hidden');
    els.emptyTitle.textContent = state.listError ? 'Unable to load sandboxes' : 'No sandboxes yet';
    els.emptyHint.textContent = state.listError
      ? 'Check the error above, then refresh.'
      : 'Run cloma run to create one.';
    els.emptyAction.classList.add('hidden');
    els.listCount.textContent = '';
    els.bulkBar.classList.add('hidden');
    return;
  }

  const visible = visibleSandboxes();

  if (visible.length === 0) {
    els.list.innerHTML = '';
    els.empty.classList.remove('hidden');
    els.emptyTitle.textContent = 'No matches';
    els.emptyHint.textContent = 'Try a different search or status filter.';
    els.emptyAction.classList.remove('hidden');
    els.listCount.textContent = `0 of ${state.sandboxes.length}`;
    els.bulkBar.classList.add('hidden');
    return;
  }

  els.empty.classList.add('hidden');
  els.emptyAction.classList.add('hidden');

  const total = state.sandboxes.length;
  els.listCount.textContent = visible.length === total
    ? plural(total, 'sandbox', 'sandboxes')
    : `${visible.length} of ${total}`;

  if (state.groupBy === 'none') {
    els.list.innerHTML = visible.map(renderSandboxItem).join('');
  } else {
    const groups = new Map();
    for (const sb of visible) {
      const key = groupKey(sb);
      if (!groups.has(key)) groups.set(key, []);
      groups.get(key).push(sb);
    }
    const html = [];
    for (const [key, items] of groups) {
      const running = items.filter((sb) => sb.status === 'running').length;
      html.push(`
        <li class="group-header">
          <span class="group-title" title="${esc(key)}">${esc(key)}</span>
          <span class="group-count">${items.length}${running ? ` · ${running} running` : ''}</span>
        </li>`);
      html.push(...items.map(renderSandboxItem));
    }
    els.list.innerHTML = html.join('');
  }

  updateSelectionDom();
}

function renderSandboxItem(sb) {
  const status = statusInfo(sb);
  const running = status.key === 'running';
  const name = String(sb.name || '');
  const selected = state.selected.has(name);
  const expanded = state.expanded.has(name);
  const busy = state.busy.has(name);
  const usage = state.usage.get(name);

  const meta = [];
  if (sb.agent) {
    meta.push(`<span class="meta-tag meta-agent" title="Agent">${esc(sb.agent)}</span>`);
  }
  if (sb.template && sb.template.name) {
    const title = [sb.template.source, sb.template.hash ? `sha256:${sb.template.hash}` : '']
      .filter(Boolean).join(' · ');
    meta.push(`<span class="meta-tag meta-template" title="${esc(title)}">${esc(sb.template.name)}</span>`);
  }
  if (sb.created) {
    meta.push(`<span class="meta-tag" title="${esc(new Date(sb.created).toLocaleString())}">${esc(relativeTime(sb.created))}</span>`);
  }
  if (status.key !== 'running' && sb.last_used) {
    const used = relativeTime(sb.last_used);
    if (used) {
      meta.push(`<span class="meta-tag meta-used" title="Last used ${esc(new Date(sb.last_used).toLocaleString())}">used ${esc(used)}</span>`);
    }
  }
  meta.push(...networkTags(sb));

  const action = running
    ? `<button class="action-btn warn" data-action="stop" ${busy ? 'disabled' : ''}>${ICONS.stop}Stop</button>`
    : `<button class="action-btn primary" data-action="start" ${busy ? 'disabled' : ''}>${ICONS.play}Start</button>`;

  return `
    <li class="sandbox-item ${status.key}${selected ? ' selected' : ''}${expanded ? ' expanded' : ''}${busy ? ' busy' : ''}"
        data-name="${esc(name)}">
      <div class="sandbox-body" data-action="toggle" tabindex="0" role="button"
           aria-expanded="${expanded ? 'true' : 'false'}" aria-label="${esc(name)} details">
        <label class="check" title="Select">
          <input type="checkbox" data-select ${selected ? 'checked' : ''} aria-label="Select ${esc(name)}" />
        </label>
        <div class="sandbox-content">
          <div class="sandbox-top">
            <span class="status-dot ${status.key}"></span>
            <span class="sandbox-name" title="${esc(name)}">${esc(name)}</span>
            <span class="status-badge ${status.key}">${esc(status.label)}</span>
          </div>
          <div class="sandbox-workspace" title="${esc(sb.workspace || 'unknown workspace')}">${esc(sb.workspace || 'unknown workspace')}</div>
          <div class="sandbox-meta">${meta.join('')}</div>
          <div class="usage-strip" data-usage-slot>${usageStripHTML(sb, usage)}</div>
        </div>
        <span class="expand-caret">${ICONS.chevron}</span>
      </div>
      <div class="sandbox-actions">
        ${action}
        <button class="action-btn" data-action="logs" ${busy ? 'disabled' : ''}>${ICONS.logs}Logs</button>
        <button class="action-btn" data-action="shell" ${busy ? 'disabled' : ''}>${ICONS.terminal}Shell</button>
        <span class="action-spacer"></span>
        <button class="action-btn icon-only" data-action="menu" title="More actions" ${busy ? 'disabled' : ''}>${ICONS.sliders}</button>
      </div>
      ${expanded ? renderDetails(sb, usage) : ''}
    </li>`;
}

function networkTags(sb) {
  const np = sb.network_policy;
  if (!np) return [];
  const tags = [];
  const allow = np.allow || {};
  const block = np.block || {};
  for (const port of allow.host_ports || []) {
    tags.push(`<span class="meta-tag meta-net-allow" title="Allowed host port (host.docker.internal:${esc(port)})">:${esc(port)}</span>`);
  }
  for (const domain of allow.domains || []) {
    tags.push(`<span class="meta-tag meta-net-allow" title="Allowed domain">+${esc(domain)}</span>`);
  }
  for (const port of block.host_ports || []) {
    tags.push(`<span class="meta-tag meta-net-block" title="Blocked host port">!${esc(port)}</span>`);
  }
  for (const domain of block.domains || []) {
    tags.push(`<span class="meta-tag meta-net-block" title="Blocked domain">-${esc(domain)}</span>`);
  }
  if (tags.length === 0) return [];
  if (tags.length > 4) {
    const hidden = tags.length - 3;
    return [...tags.slice(0, 3), `<span class="meta-tag meta-more" title="Show all in details">+${hidden}</span>`];
  }
  return tags;
}

function usageStripHTML(sb, usage) {
  if (sb.status !== 'running') {
    return '<span class="usage-idle">stopped · no live metrics</span>';
  }
  if (!usage) {
    if (state.usageError) {
      return `<span class="usage-warn" title="${esc(state.usageError)}">metrics unavailable</span>`;
    }
    return '<span class="usage-idle">measuring…</span>';
  }
  if (usage.error) {
    return `<span class="usage-warn" title="${esc(usage.error)}">metrics unavailable</span>`;
  }
  const cpu = Number(usage.cpu_percent) || 0;
  const memPercent = pct(Number(usage.mem_used_bytes) || 0, Number(usage.mem_total_bytes) || 0);
  const diskPercent = pct(Number(usage.disk_used_bytes) || 0, Number(usage.disk_total_bytes) || 0);
  const cpuTitle = usage.cpu_cores ? `${cpu.toFixed(1)}% of ${usage.cpu_cores} cores` : `${cpu.toFixed(1)}%`;
  const memTitle = usage.mem_total_bytes
    ? `${formatBytes(usage.mem_used_bytes)} of ${formatBytes(usage.mem_total_bytes)}`
    : 'memory';
  const diskTitle = usage.disk_total_bytes
    ? `${formatBytes(usage.disk_used_bytes)} of ${formatBytes(usage.disk_total_bytes)}`
    : 'disk';

  return `
    <span class="usage-chip cpu" title="${esc(cpuTitle)}">
      <span class="usage-label">cpu</span>
      <span class="usage-meter"><span style="width:${clamp(cpu, 0, 100)}%"></span></span>
      <span class="usage-value">${cpu.toFixed(0)}%</span>
    </span>
    <span class="usage-chip mem" title="${esc(memTitle)}">
      <span class="usage-label">mem</span>
      <span class="usage-meter"><span style="width:${memPercent}%"></span></span>
      <span class="usage-value">${usage.mem_total_bytes ? memPercent.toFixed(0) + '%' : '–'}</span>
    </span>
    <span class="usage-chip disk" title="${esc(diskTitle)}">
      <span class="usage-label">disk</span>
      <span class="usage-meter"><span style="width:${diskPercent}%"></span></span>
      <span class="usage-value">${usage.disk_total_bytes ? diskPercent.toFixed(0) + '%' : '–'}</span>
    </span>`;
}

function renderDetails(sb, usage) {
  const status = statusInfo(sb);
  const np = sb.network_policy;
  const policyText = np ? policySummary(np) : 'none recorded';
  const templateText = sb.template && sb.template.name
    ? `${sb.template.name}${sb.template.hash ? ` · ${String(sb.template.hash).slice(0, 12)}` : ''}`
    : 'none';
  const lastUsedText = sb.last_used
    ? `${new Date(sb.last_used).toLocaleString()} (${relativeTime(sb.last_used)})`
    : 'unknown';

  let usageText = 'not running';
  if (status.key === 'running') {
    if (!usage) usageText = 'measuring…';
    else if (usage.error) usageText = `unavailable (${usage.error})`;
    else {
      const bits = [
        `CPU ${(Number(usage.cpu_percent) || 0).toFixed(1)}%${usage.cpu_cores ? ` of ${usage.cpu_cores} cores` : ''}`,
        `load ${Number(usage.load1).toFixed(2)}`,
        `${plural(usage.processes || 0, 'process', 'processes')}`,
      ];
      usageText = bits.join(' · ');
    }
  }

  const ports = Array.isArray(sb.ports) ? sb.ports : [];
  const portsHTML = ports.length
    ? `<div class="port-list">${ports.map((port) => `
        <div class="port-row">
          <span title="Host loopback ${esc(port.host_port)} to sandbox port ${esc(port.sandbox_port)}">127.0.0.1:${esc(port.host_port)} → ${esc(port.sandbox_port)}/${esc(port.protocol || 'tcp4')}</span>
          <button class="port-remove" data-action="unpublish-port"
                  data-name="${esc(sb.name)}"
                  data-host="${esc(port.host_port)}"
                  data-sandbox="${esc(port.sandbox_port)}"
                  data-protocol="${esc(port.protocol || 'tcp4')}"
                  title="Unpublish">×</button>
        </div>`).join('')}</div>`
    : '<span class="empty-detail">No ports published.</span>';

  const history = state.sandboxHistory.get(sb.name) || [];
  const sparksHTML = history.length
    ? `<div class="detail-sparks">
        <div class="detail-spark-row">
          <span class="spark-label">CPU</span>
          <svg class="sparkline" viewBox="0 0 100 16" preserveAspectRatio="none" aria-hidden="true">${sparklineSVG(history.map((h) => h.cpu), 100)}</svg>
        </div>
        <div class="detail-spark-row">
          <span class="spark-label">MEM</span>
          <svg class="sparkline" viewBox="0 0 100 16" preserveAspectRatio="none" aria-hidden="true">${sparklineSVG(history.map((h) => h.mem), 100)}</svg>
        </div>
      </div>`
    : '<span class="empty-detail">No live samples yet.</span>';

  return `
    <div class="sandbox-details">
      <div class="details-grid">
        <div class="detail">
          <span class="detail-label">Status</span>
          <span class="detail-value">${esc(status.label)}</span>
        </div>
        <div class="detail">
          <span class="detail-label">Last used</span>
          <span class="detail-value" title="${esc(lastUsedText)}">${esc(lastUsedText)}</span>
        </div>
        <div class="detail">
          <span class="detail-label">Created</span>
          <span class="detail-value" title="${esc(sb.created || '')}">${esc(sb.created ? new Date(sb.created).toLocaleString() : 'unknown')}</span>
        </div>
        <div class="detail">
          <span class="detail-label">Agent</span>
          <span class="detail-value">${esc(sb.agent || 'unknown')}</span>
        </div>
        <div class="detail span-2">
          <span class="detail-label">Template</span>
          <span class="detail-value" title="${esc(templateText)}">${esc(templateText)}</span>
        </div>
        <div class="detail span-2">
          <span class="detail-label">Workspace</span>
          <span class="detail-value mono" title="${esc(sb.workspace || 'unknown')}">${esc(sb.workspace || 'unknown workspace')}</span>
        </div>
        <div class="detail span-2">
          <span class="detail-label">Network policy</span>
          <span class="detail-value wrap">${esc(policyText)}</span>
        </div>
        <div class="detail span-2">
          <span class="detail-label">Published ports</span>
          ${portsHTML}
        </div>
        <div class="detail span-2">
          <span class="detail-label">Usage history (last ${history.length || 0} samples)</span>
          ${sparksHTML}
        </div>
        <div class="detail span-2">
          <span class="detail-label">Live metrics</span>
          <span class="detail-value wrap">${esc(usageText)}</span>
        </div>
      </div>
      <div class="details-actions">
        <button class="btn btn-sm btn-ghost" data-action="copy" data-name="${esc(sb.name)}">${ICONS.copy}Copy name</button>
        <button class="btn btn-sm btn-ghost" data-action="reveal" data-name="${esc(sb.name)}">${ICONS.folder}Reveal</button>
        <button class="btn btn-sm btn-ghost" data-action="shell" data-name="${esc(sb.name)}">${ICONS.terminal}Shell</button>
        <button class="btn btn-sm btn-ghost" data-action="edit-policy" data-name="${esc(sb.name)}">${ICONS.network}Policy</button>
        <button class="btn btn-sm btn-ghost" data-action="publish-port" data-name="${esc(sb.name)}">${ICONS.external}Publish port</button>
      </div>
    </div>`;
}

function policySummary(np) {
  const parts = [];
  const allow = np.allow || {};
  const block = np.block || {};
  for (const port of allow.host_ports || []) parts.push(`allow :${port}`);
  for (const domain of allow.domains || []) parts.push(`allow +${domain}`);
  for (const port of block.host_ports || []) parts.push(`block !${port}`);
  for (const domain of block.domains || []) parts.push(`block -${domain}`);
  return parts.length ? parts.join(', ') : 'none';
}

function updateUsageDom() {
  renderSummary();
  // CPU-sorted views need a re-order as the numbers change; other sorts keep
  // their order and only need the usage chips refreshed in place.
  if (state.sortBy === 'cpu' && state.tab === 'sandboxes') {
    const scroll = els.list.scrollTop;
    renderList();
    els.list.scrollTop = scroll;
    return;
  }
  for (const item of els.list.querySelectorAll('.sandbox-item')) {
    const name = item.dataset.name;
    const sb = state.sandboxes.find((s) => s.name === name);
    if (!sb) continue;
    const slot = item.querySelector('[data-usage-slot]');
    if (slot) slot.innerHTML = usageStripHTML(sb, state.usage.get(name));
  }
  if (state.expanded.size > 0 && state.tab === 'sandboxes') {
    // Refresh expanded detail text as well, without disturbing the list.
    for (const name of state.expanded) {
      const sb = state.sandboxes.find((s) => s.name === name);
      const item = findItemEl(name);
      if (!sb || !item) continue;
      const details = item.querySelector('.sandbox-details');
      if (details) details.outerHTML = renderDetails(sb, state.usage.get(name));
    }
  }
}

// ---- Selection and bulk actions -------------------------------------------

function visibleNames() {
  return visibleSandboxes().map((sb) => sb.name);
}

function updateSelectionDom() {
  const visible = visibleNames();
  for (const item of els.list.querySelectorAll('.sandbox-item')) {
    const name = item.dataset.name;
    const selected = state.selected.has(name);
    item.classList.toggle('selected', selected);
    const box = item.querySelector('input[data-select]');
    if (box) box.checked = selected;
  }

  if (els.bulkBar) {
    const count = state.selected.size;
    els.bulkBar.classList.toggle('hidden', count === 0);
    els.bulkCount.textContent = `${count} selected`;
  }

  if (els.selectAll) {
    const selectedVisible = visible.filter((n) => state.selected.has(n)).length;
    els.selectAll.checked = visible.length > 0 && selectedVisible === visible.length;
    els.selectAll.indeterminate = selectedVisible > 0 && selectedVisible < visible.length;
  }

  const selected = state.sandboxes.filter((sb) => state.selected.has(sb.name));
  for (const btn of document.querySelectorAll('[data-bulk]')) {
    const kind = btn.dataset.bulk;
    if (kind === 'start') btn.disabled = !selected.some((sb) => sb.status !== 'running');
    else if (kind === 'stop') btn.disabled = !selected.some((sb) => sb.status === 'running');
    else if (kind === 'restart') btn.disabled = selected.length === 0;
  }
}

function setSelected(name, checked) {
  if (checked) state.selected.add(name);
  else state.selected.delete(name);
  state.lastSelected = name;
  updateSelectionDom();
}

function toggleExpanded(name) {
  if (state.expanded.has(name)) state.expanded.delete(name);
  else state.expanded.add(name);
  const scroll = els.list.scrollTop;
  renderList();
  els.list.scrollTop = scroll;
}

function setBusy(names, busy) {
  for (const name of names) {
    if (busy) state.busy.add(name);
    else state.busy.delete(name);
    const item = findItemEl(name);
    if (item) item.classList.toggle('busy', busy);
  }
}

// ---- Lifecycle actions -----------------------------------------------------

async function startOne(name) {
  if (!api) return;
  setBusy([name], true);
  try {
    const res = await api.startSandbox(name);
    if (res.ok) toast(`Started ${name}`, 'success');
    else toast(res.error || `Could not start ${name}`, 'error', 6000);
  } catch (e) {
    toast(`Start failed: ${e && e.message ? e.message : String(e)}`, 'error', 6000);
  } finally {
    setBusy([name], false);
    await refreshList({ silent: true });
    refreshUsage();
  }
}

async function stopOne(name) {
  if (!api) return;
  setBusy([name], true);
  try {
    const res = await api.stopSandbox(name);
    if (res.ok) toast(`Stopped ${name}`, 'success');
    else toast(res.error || `Could not stop ${name}`, 'error', 6000);
  } catch (e) {
    toast(`Stop failed: ${e && e.message ? e.message : String(e)}`, 'error', 6000);
  } finally {
    setBusy([name], false);
    await refreshList({ silent: true });
    refreshUsage();
  }
}

async function restartOne(name) {
  if (!api) return;
  setBusy([name], true);
  try {
    const res = await api.restartSandbox(name);
    if (res.ok) toast(`Restarted ${name}`, 'success');
    else toast(res.error || `Could not restart ${name}`, 'error', 6000);
  } catch (e) {
    toast(`Restart failed: ${e && e.message ? e.message : String(e)}`, 'error', 6000);
  } finally {
    setBusy([name], false);
    await refreshList({ silent: true });
    refreshUsage();
  }
}

async function deleteOne(name, force) {
  if (!api) return;
  const ok = await openModal({
    title: force ? 'Force delete sandbox?' : 'Delete sandbox?',
    message: force
      ? `This removes ${name} even if it is running. All sandbox data is lost; the host workspace is untouched.`
      : `This stops and removes ${name}. All sandbox data is lost; the host workspace is untouched.`,
    detail: name,
    confirmLabel: 'Delete',
    danger: true,
  });
  if (!ok) return;

  setBusy([name], true);
  try {
    const res = await api.deleteSandbox(name);
    if (res.ok) {
      toast(`Deleted ${name}`, 'success');
      markCleanupStale();
    } else {
      toast(res.error || `Could not delete ${name}`, 'error', 6000);
    }
  } catch (e) {
    toast(`Delete failed: ${e && e.message ? e.message : String(e)}`, 'error', 6000);
  } finally {
    setBusy([name], false);
    state.selected.delete(name);
    state.expanded.delete(name);
    await refreshList({ silent: true });
    refreshUsage();
  }
}

async function bulkAction(kind) {
  if (!api) return;
  const selected = state.sandboxes.filter((sb) => state.selected.has(sb.name));
  let names;
  if (kind === 'start') names = selected.filter((sb) => sb.status !== 'running').map((sb) => sb.name);
  else if (kind === 'stop') names = selected.filter((sb) => sb.status === 'running').map((sb) => sb.name);
  else names = selected.map((sb) => sb.name);

  if (names.length === 0) {
    toast(kind === 'start' ? 'Selected sandboxes are already running'
      : kind === 'stop' ? 'Selected sandboxes are already stopped'
        : 'Nothing selected', 'info');
    return;
  }
  await performBulk(kind, names);
}

// quickBulk runs a lifecycle action over every applicable sandbox. Used by the
// header menu's start-all / stop-all / restart-all shortcuts.
async function quickBulk(kind) {
  if (!api) return;
  let names;
  if (kind === 'start') names = state.sandboxes.filter((sb) => sb.status !== 'running').map((sb) => sb.name);
  else names = state.sandboxes.filter((sb) => sb.status === 'running').map((sb) => sb.name);

  if (names.length === 0) {
    toast(kind === 'start' ? 'Every sandbox is already running' : 'No sandboxes are running', 'info');
    return;
  }
  await performBulk(kind, names);
}

async function performBulk(kind, names) {
  if (kind === 'delete') {
    const ok = await openModal({
      title: `Delete ${plural(names.length, 'sandbox', 'sandboxes')}?`,
      message: 'They will be stopped and removed. All sandbox data is lost; host workspaces are untouched.',
      detail: names.join('\n'),
      confirmLabel: 'Delete all',
      danger: true,
    });
    if (!ok) return;
  }

  setBusy(names, true);
  try {
    let res;
    if (kind === 'start') res = await api.bulkStart(names);
    else if (kind === 'stop') res = await api.bulkStop(names);
    else if (kind === 'restart') res = await api.bulkRestart(names);
    else res = await api.bulkDelete(names);

    if (res.ok) {
      const verb = kind === 'start' ? 'Started' : kind === 'stop' ? 'Stopped'
        : kind === 'restart' ? 'Restarted' : 'Deleted';
      toast(`${verb} ${plural(names.length, 'sandbox', 'sandboxes')}`, 'success');
      if (kind === 'delete') markCleanupStale();
    } else {
      toast(res.error || `Bulk ${kind} completed with errors`, 'error', 7000);
    }
  } catch (e) {
    toast(`Bulk ${kind} failed: ${e && e.message ? e.message : String(e)}`, 'error', 7000);
  } finally {
    setBusy(names, false);
    state.selected.clear();
    state.lastSelected = null;
    if (kind === 'delete') for (const n of names) state.expanded.delete(n);
    updateSelectionDom();
    await refreshList({ silent: true });
    refreshUsage();
  }
}

// ---- Clipboard / terminal helpers -----------------------------------------

async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch (e) { /* fall through */ }
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    ta.remove();
    return ok;
  } catch (e) {
    return false;
  }
}

async function openShell(name) {
  if (!api) return;
  try {
    const res = await api.openTerminal(name);
    if (!res.ok) toast(res.error || 'Could not open a terminal', 'error', 6000);
  } catch (e) {
    toast(`Terminal failed: ${e && e.message ? e.message : String(e)}`, 'error', 6000);
  }
}

async function openNetworkMonitorWindow() {
  if (!api) return;
  try {
    const res = await api.openNetworkMonitor();
    if (!res.ok) toast(res.error || 'Could not open the network monitor', 'error', 8000);
  } catch (e) {
    toast(`Network monitor failed: ${e && e.message ? e.message : String(e)}`, 'error', 8000);
  }
}

// ---- Menus -----------------------------------------------------------------

function closePopover() {
  els.popover.classList.add('hidden');
  els.popover.innerHTML = '';
  state.menuItems = [];
  state.popoverAnchor = null;
}

function openMenu(anchor, items) {
  closePopover();
  state.menuItems = items;
  state.popoverAnchor = anchor;

  const html = items.map((item, i) => {
    if (item.type === 'sep') return '<div class="menu-sep"></div>';
    if (item.type === 'label') return `<div class="menu-label">${esc(item.label)}</div>`;
    const check = item.checked ? `<span class="menu-check">${ICONS.check}</span>` : '<span class="menu-check"></span>';
    const shortcut = item.shortcut ? `<span class="shortcut">${esc(item.shortcut)}</span>` : '';
    return `<button class="menu-item${item.danger ? ' danger' : ''}" data-index="${i}" ${item.disabled ? 'disabled' : ''}>
      ${check}${item.icon || ''}<span>${esc(item.label)}</span>${shortcut}
    </button>`;
  }).join('');

  els.popover.innerHTML = html;
  els.popover.classList.remove('hidden');

  // Measure, then place under the anchor, right-aligned; flip above if needed.
  const rect = anchor.getBoundingClientRect();
  const pw = els.popover.offsetWidth;
  const ph = els.popover.offsetHeight;
  let left = rect.right - pw;
  if (left < 8) left = Math.min(rect.left, window.innerWidth - pw - 8);
  let top = rect.bottom + 5;
  if (top + ph > window.innerHeight - 8) top = Math.max(8, rect.top - ph - 5);
  els.popover.style.left = `${Math.max(8, left)}px`;
  els.popover.style.top = `${Math.max(8, top)}px`;
}

function openViewMenu(anchor) {
  const sortItems = [
    { key: 'status', label: 'Status' },
    { key: 'name', label: 'Name' },
    { key: 'created', label: 'Newest first' },
    { key: 'cpu', label: 'CPU usage' },
    { key: 'idle', label: 'Idle first' },
  ].map((opt) => ({
    label: opt.label,
    checked: state.sortBy === opt.key,
    onSelect: () => {
      state.sortBy = opt.key;
      storeSet('cloma.sortBy', opt.key);
      renderSandboxArea();
    },
  }));

  const groupItems = [
    { key: 'none', label: 'None' },
    { key: 'workspace', label: 'Workspace' },
    { key: 'agent', label: 'Agent' },
    { key: 'template', label: 'Template' },
  ].map((opt) => ({
    label: opt.label,
    checked: state.groupBy === opt.key,
    onSelect: () => {
      state.groupBy = opt.key;
      storeSet('cloma.groupBy', opt.key);
      renderSandboxArea();
    },
  }));

  openMenu(anchor, [
    { type: 'label', label: 'Sort by' },
    ...sortItems,
    { type: 'sep' },
    { type: 'label', label: 'Group by' },
    ...groupItems,
    { type: 'sep' },
    {
      label: 'Expand all', icon: ICONS.chevron,
      onSelect: () => { state.expanded = new Set(visibleNames()); renderSandboxArea(); },
    },
    {
      label: 'Collapse all', icon: ICONS.chevron,
      onSelect: () => { state.expanded.clear(); renderSandboxArea(); },
    },
    { type: 'sep' },
    {
      label: 'Refresh metrics', icon: ICONS.power,
      onSelect: () => refreshUsage(),
    },
  ]);
}

function openHeaderMenu(anchor) {
  const running = state.sandboxes.filter((sb) => sb.status === 'running').length;
  const stopped = state.sandboxes.length - running;
  const update = state.updateInfo;
  openMenu(anchor, [
    { type: 'label', label: 'Quick actions' },
    {
      label: 'Start all stopped', icon: ICONS.play,
      disabled: stopped === 0,
      onSelect: () => quickBulk('start'),
    },
    {
      label: 'Stop all running', icon: ICONS.stop,
      disabled: running === 0,
      onSelect: () => quickBulk('stop'),
    },
    {
      label: 'Restart all running', icon: ICONS.restart,
      disabled: running === 0,
      onSelect: () => quickBulk('restart'),
    },
    { type: 'sep' },
    {
      label: 'Network monitor', icon: ICONS.network,
      onSelect: () => openNetworkMonitorWindow(),
    },
    {
      label: 'Scan for leftover data', icon: ICONS.trash,
      onSelect: () => switchTab('cleanup', true),
    },
    {
      label: 'Open state folder', icon: ICONS.folder,
      onSelect: () => {
        if (state.appInfo && state.appInfo.stateDir) api.openPath(state.appInfo.stateDir);
      },
    },
    {
      label: 'Open debug log', icon: ICONS.logs,
      onSelect: () => {
        if (state.appInfo && state.appInfo.logFile) api.revealPath(state.appInfo.logFile);
      },
    },
    { type: 'sep' },
    {
      label: 'Usage alerts', icon: ICONS.bell, checked: state.alertsEnabled,
      onSelect: () => {
        state.alertsEnabled = !state.alertsEnabled;
        state.alertStreaks.clear();
        storeSet('cloma.alertsEnabled', state.alertsEnabled ? '1' : '0');
        toast(`Usage alerts ${state.alertsEnabled ? 'enabled' : 'disabled'}`,
          state.alertsEnabled ? 'success' : 'info');
      },
    },
    {
      label: update && update.update_available
        ? `Update available (${update.latest})`
        : 'Check for updates',
      icon: ICONS.download,
      onSelect: () => checkForUpdates(),
    },
    { type: 'sep' },
    { label: 'Keyboard shortcuts', icon: ICONS.info, onSelect: showShortcuts },
    { label: 'About cloma', icon: ICONS.info, onSelect: showAbout },
  ]);
}

function openSandboxMenu(anchor, name) {
  const sb = state.sandboxes.find((s) => s.name === name);
  if (!sb) return;
  const running = sb.status === 'running';
  openMenu(anchor, [
    { label: running ? 'Stop sandbox' : 'Start sandbox', icon: running ? ICONS.stop : ICONS.play,
      onSelect: () => (running ? stopOne(name) : startOne(name)) },
    { label: 'Restart sandbox', icon: ICONS.restart, onSelect: () => restartOne(name) },
    { label: 'Open logs', icon: ICONS.logs, onSelect: () => api.openLogs(name) },
    { label: 'Open shell', icon: ICONS.terminal, onSelect: () => openShell(name) },
    { type: 'sep' },
    { label: 'Edit network policy', icon: ICONS.network, onSelect: () => openPolicyEditor(name) },
    { label: 'Publish a port', icon: ICONS.external, onSelect: () => openPortModal(name) },
    { label: 'Rename sandbox', icon: ICONS.pencil, disabled: state.busy.has(name), onSelect: () => openRenameModal(name) },
    { type: 'sep' },
    { label: 'Copy name', icon: ICONS.copy, onSelect: async () => {
      if (await copyText(name)) toast('Copied sandbox name', 'success');
      else toast('Could not copy name', 'error');
    } },
    {
      label: 'Reveal workspace', icon: ICONS.folder,
      disabled: !sb.workspace,
      onSelect: () => { if (sb.workspace) api.revealPath(sb.workspace); },
    },
    { type: 'sep' },
    { label: 'Delete sandbox', icon: ICONS.trash, danger: true, onSelect: () => deleteOne(name, false) },
    { label: 'Force delete', icon: ICONS.trash, danger: true, onSelect: () => deleteOne(name, true) },
  ]);
}

els.popover.addEventListener('click', (event) => {
  const btn = event.target.closest('.menu-item');
  if (!btn || btn.disabled) return;
  const item = state.menuItems[Number(btn.dataset.index)];
  closePopover();
  if (item && typeof item.onSelect === 'function') item.onSelect();
});

document.addEventListener('mousedown', (event) => {
  if (els.popover.classList.contains('hidden')) return;
  if (els.popover.contains(event.target)) return;
  if (state.popoverAnchor && state.popoverAnchor.contains(event.target)) return;
  closePopover();
});

// ---- Modal -----------------------------------------------------------------

function openModal({ title, message, detail, confirmLabel = 'Confirm', cancelLabel = 'Cancel', danger = false, hideCancel = false }) {
  if (state.modalResolve) {
    const prev = state.modalResolve;
    state.modalResolve = null;
    prev(false);
  }
  return new Promise((resolve) => {
    state.modalResolve = resolve;
    els.modalTitle.textContent = title || 'Confirm';
    els.modalMessage.textContent = message || '';
    if (detail) {
      els.modalDetail.textContent = detail;
      els.modalDetail.classList.remove('hidden');
    } else {
      els.modalDetail.textContent = '';
      els.modalDetail.classList.add('hidden');
    }
    els.modalCancel.textContent = cancelLabel;
    els.modalCancel.classList.toggle('hidden', hideCancel);
    els.modalConfirm.textContent = confirmLabel;
    els.modalConfirm.className = `btn ${danger ? 'btn-danger-solid' : 'btn-primary'}`;
    els.modal.classList.remove('hidden');
    setTimeout(() => els.modalConfirm.focus(), 20);
  });
}

function closeModal(result) {
  if (!state.modalResolve) return;
  els.modal.classList.add('hidden');
  const resolve = state.modalResolve;
  state.modalResolve = null;
  resolve(!!result);
}

els.modalConfirm.addEventListener('click', () => closeModal(true));
els.modalCancel.addEventListener('click', () => closeModal(false));
els.modalClose.addEventListener('click', () => closeModal(false));
els.modal.addEventListener('mousedown', (event) => {
  if (event.target === els.modal) closeModal(false);
});

function showShortcuts() {
  openModal({
    title: 'Keyboard shortcuts',
    message: 'Quick ways to move around the panel.',
    detail: [
      '⌘R        Refresh sandboxes and usage',
      '⌘1        Sandboxes tab',
      '⌘2        Cleanup tab',
      '⌘3        Network monitor window',
      '/         Focus search',
      'Esc       Close menu / modal / window',
      'Enter     Expand the focused sandbox',
      'Shift-click  Select a range of sandboxes',
      '⌘-click      Toggle one sandbox in the selection',
    ].join('\n'),
    confirmLabel: 'Close',
    hideCancel: true,
  });
}

function showAbout() {
  const info = state.appInfo || {};
  const cloma = info.cloma || {};
  const lines = [
    `cloma ${cloma.version || 'unknown'}${cloma.gitCommit ? ` (${cloma.gitCommit})` : ''}`,
    `app ${info.appVersion || 'unknown'}`,
    `backend ${info.backend || 'unknown'}`,
    `state ${info.stateDir || 'unknown'}`,
    '',
    'A menu bar manager for cloma sandboxes.',
  ];
  openModal({
    title: 'About cloma',
    message: 'Manage sandboxes, watch resource usage, and reclaim leftover data.',
    detail: lines.join('\n'),
    confirmLabel: 'Close',
    hideCancel: true,
  });
}

// ---- Network policy editor ------------------------------------------------

function showFormError(el, message) {
  if (!message) {
    el.textContent = '';
    el.classList.add('hidden');
    return;
  }
  el.textContent = message;
  el.classList.remove('hidden');
}

function parsePortsInput(text) {
  const tokens = String(text || '').split(/[,\s]+/).map((t) => t.trim()).filter(Boolean);
  const ports = [];
  const seen = new Set();
  for (const token of tokens) {
    const port = Number(token);
    if (!Number.isInteger(port) || port < 1 || port > 65535) {
      throw new Error(`Invalid host port "${token}" (expected 1-65535)`);
    }
    if (!seen.has(port)) {
      seen.add(port);
      ports.push(port);
    }
  }
  return ports;
}

function parseDomainsInput(text) {
  const tokens = String(text || '').split(/[,\s]+/).map((t) => t.trim()).filter(Boolean);
  const domains = [];
  const seen = new Set();
  for (const domain of tokens) {
    if (/[\/:\s]/.test(domain)) {
      throw new Error(`Invalid domain "${domain}" (use a bare hostname, no scheme or path)`);
    }
    if (!seen.has(domain)) {
      seen.add(domain);
      domains.push(domain);
    }
  }
  return domains;
}

function openPolicyEditor(name) {
  const sb = state.sandboxes.find((s) => s.name === name);
  if (!sb) return;
  const np = sb.network_policy || {};
  const allow = np.allow || {};
  const block = np.block || {};
  state.policyTarget = name;
  els.policyTitle.textContent = `Network policy — ${name}`;
  els.policyAllowPorts.value = (allow.host_ports || []).join(', ');
  els.policyAllowDomains.value = (allow.domains || []).join(', ');
  els.policyBlockPorts.value = (block.host_ports || []).join(', ');
  els.policyBlockDomains.value = (block.domains || []).join(', ');
  showFormError(els.policyError, '');
  els.policySave.disabled = false;
  els.policyModal.classList.remove('hidden');
  setTimeout(() => els.policyAllowPorts.focus(), 30);
}

function closePolicyEditor() {
  els.policyModal.classList.add('hidden');
  state.policyTarget = null;
}

async function savePolicyEditor() {
  if (!api || !state.policyTarget) return;
  const name = state.policyTarget;
  let policy;
  try {
    policy = {
      allowPorts: parsePortsInput(els.policyAllowPorts.value),
      allowDomains: parseDomainsInput(els.policyAllowDomains.value),
      blockPorts: parsePortsInput(els.policyBlockPorts.value),
      blockDomains: parseDomainsInput(els.policyBlockDomains.value),
    };
  } catch (e) {
    showFormError(els.policyError, e.message);
    return;
  }

  const allowSet = new Set(policy.allowPorts);
  const overlapPort = policy.blockPorts.find((port) => allowSet.has(port));
  if (overlapPort) {
    showFormError(els.policyError, `Host port ${overlapPort} is in both the allow and block lists.`);
    return;
  }
  const allowDomainSet = new Set(policy.allowDomains);
  const overlapDomain = policy.blockDomains.find((domain) => allowDomainSet.has(domain));
  if (overlapDomain) {
    showFormError(els.policyError, `Domain ${overlapDomain} is in both the allow and block lists.`);
    return;
  }

  showFormError(els.policyError, '');
  els.policySave.disabled = true;
  els.policySave.textContent = 'Applying…';
  try {
    const res = await api.setPolicy(name, policy);
    if (!res.ok) {
      showFormError(els.policyError, res.error || 'Failed to set network policy');
      return;
    }
    closePolicyEditor();
    if (res.applied) toast('Network policy applied', 'success');
    else toast('Policy saved; it will be applied on the next launch', 'info', 5000);
    for (const warning of res.warnings || []) toast(warning, 'error', 8000);
    await refreshList({ silent: true });
  } catch (e) {
    showFormError(els.policyError, `Failed to set network policy: ${e && e.message ? e.message : e}`);
  } finally {
    els.policySave.disabled = false;
    els.policySave.textContent = 'Save & apply';
  }
}

// ---- Port publisher -------------------------------------------------------

function setPortProtocol(protocol) {
  state.portProtocol = protocol;
  for (const chip of els.portProtocolChips.querySelectorAll('[data-protocol]')) {
    chip.classList.toggle('active', chip.dataset.protocol === protocol);
  }
}

function openPortModal(name) {
  const sb = state.sandboxes.find((s) => s.name === name);
  if (!sb) return;
  state.portTarget = name;
  els.portTitle.textContent = `Publish a port — ${name}`;
  els.portHost.value = '';
  els.portSandbox.value = '';
  setPortProtocol('tcp4');
  showFormError(els.portError, '');
  els.portSave.disabled = false;
  els.portModal.classList.remove('hidden');
  setTimeout(() => els.portHost.focus(), 30);
}

function closePortModal() {
  els.portModal.classList.add('hidden');
  state.portTarget = null;
}

async function savePortModal() {
  if (!api || !state.portTarget) return;
  const hostPort = Number(els.portHost.value);
  const sandboxPort = Number(els.portSandbox.value);
  if (!Number.isInteger(hostPort) || hostPort < 1 || hostPort > 65535) {
    showFormError(els.portError, 'Host port must be an integer between 1 and 65535.');
    return;
  }
  if (!Number.isInteger(sandboxPort) || sandboxPort < 1 || sandboxPort > 65535) {
    showFormError(els.portError, 'Sandbox port must be an integer between 1 and 65535.');
    return;
  }

  const name = state.portTarget;
  showFormError(els.portError, '');
  els.portSave.disabled = true;
  els.portSave.textContent = 'Publishing…';
  try {
    const res = await api.publishPort({
      name, hostPort, sandboxPort, protocol: state.portProtocol,
    });
    if (!res.ok) {
      showFormError(els.portError, res.error || 'Failed to publish port');
      return;
    }
    closePortModal();
    toast(`Published 127.0.0.1:${hostPort} → ${sandboxPort}/${state.portProtocol}`, 'success', 5000);
    await refreshList({ silent: true });
  } catch (e) {
    showFormError(els.portError, `Failed to publish port: ${e && e.message ? e.message : e}`);
  } finally {
    els.portSave.disabled = false;
    els.portSave.textContent = 'Publish';
  }
}

async function unpublishPort(name, hostPort, sandboxPort, protocol) {
  if (!api) return;
  try {
    const res = await api.unpublishPort({ name, hostPort, sandboxPort, protocol });
    if (res.ok) toast(`Unpublished 127.0.0.1:${hostPort} → ${sandboxPort}/${protocol}`, 'success');
    else toast(res.error || 'Failed to unpublish port', 'error', 6000);
    await refreshList({ silent: true });
  } catch (e) {
    toast(`Unpublish failed: ${e && e.message ? e.message : e}`, 'error', 6000);
  }
}

// ---- Rename sandbox -------------------------------------------------------

// normalizeSandboxLabel mirrors the CLI's --name normalization closely enough
// to validate input in the dialog: lowercase, non-alphanumerics to hyphens,
// collapse/trim hyphens, and add the cloma- prefix.
function normalizeSandboxLabel(value) {
  let slug = String(value || '')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '');
  if (!slug) return '';
  return slug.startsWith('cloma-') ? slug : `cloma-${slug}`;
}

function openRenameModal(name) {
  const sb = state.sandboxes.find((s) => s.name === name);
  if (!sb || !api || state.busy.has(name)) return;
  state.renameTarget = name;
  els.renameTitle.textContent = `Rename sandbox — ${name}`;
  els.renameInput.value = '';
  els.renameInput.placeholder = name.replace(/^cloma-/, '');
  els.renameRebuild.checked = false;
  showFormError(els.renameError, '');
  els.renameProgress.classList.add('hidden');
  els.renameSave.disabled = false;
  els.renameSave.textContent = 'Rename';
  els.renameCancel.disabled = false;
  els.renameClose.disabled = false;
  els.renameModal.classList.remove('hidden');
  setTimeout(() => els.renameInput.focus(), 30);
}

// hideRenameModal closes the dialog unconditionally. closeRenameModal refuses
// while a rename is in flight so the user cannot lose the only progress/error
// surface for a potentially long rebuild.
function hideRenameModal() {
  els.renameModal.classList.add('hidden');
  state.renameTarget = null;
}

function closeRenameModal() {
  if (els.renameSave.disabled) return;
  hideRenameModal();
}

async function saveRenameModal() {
  if (!api || !state.renameTarget || els.renameSave.disabled) return;
  const oldName = state.renameTarget;
  const input = els.renameInput.value.trim();
  const rebuild = els.renameRebuild.checked;
  const normalized = normalizeSandboxLabel(input);
  if (!normalized) {
    showFormError(els.renameError, 'Enter a name with at least one letter or number.');
    return;
  }
  if (normalized === oldName) {
    showFormError(els.renameError, 'The sandbox already has that name.');
    return;
  }

  showFormError(els.renameError, '');
  els.renameSave.disabled = true;
  els.renameSave.textContent = 'Renaming…';
  els.renameCancel.disabled = true;
  els.renameClose.disabled = true;
  els.renameProgress.classList.remove('hidden');
  setBusy([oldName], true);

  try {
    const res = await api.renameSandbox(oldName, input, rebuild);
    const result = res.result || null;
    const newName = result && result.new_name ? result.new_name : normalized;
    for (const warning of res.warnings || []) toast(warning, 'error', 9000);

    if (res.ok) {
      // Carry per-sandbox UI state to the new name before the refresh prunes
      // entries that no longer exist.
      if (state.expanded.has(oldName)) {
        state.expanded.delete(oldName);
        state.expanded.add(newName);
      }
      if (state.selected.has(oldName)) {
        state.selected.delete(oldName);
        state.selected.add(newName);
      }
      if (state.lastSelected === oldName) state.lastSelected = newName;
      if (state.sandboxHistory.has(oldName)) {
        state.sandboxHistory.set(newName, state.sandboxHistory.get(oldName));
        state.sandboxHistory.delete(oldName);
      }
      hideRenameModal();
      const detail = result && result.data_preserved ? 'sandbox files preserved' : 'rebuilt from scratch';
      toast(`Renamed ${oldName} → ${newName} (${detail})`, 'success', 5000);
    } else if (result) {
      // The replacement exists but the old sandbox could not be removed (or a
      // non-fatal step failed); the result is still actionable.
      hideRenameModal();
      toast(res.error || `Renamed ${oldName} → ${newName}, but cleanup was incomplete`, 'error', 10000);
    } else {
      showFormError(els.renameError, res.error || 'Failed to rename sandbox');
    }
  } catch (e) {
    showFormError(els.renameError, `Failed to rename sandbox: ${e && e.message ? e.message : e}`);
  } finally {
    setBusy([oldName], false);
    els.renameSave.disabled = false;
    els.renameSave.textContent = 'Rename';
    els.renameCancel.disabled = false;
    els.renameClose.disabled = false;
    els.renameProgress.classList.add('hidden');
    await refreshList({ silent: true });
    refreshUsage();
  }
}

// ---- Retention and update check ------------------------------------------

function openRetentionMenu(anchor) {
  openMenu(anchor, RETENTION_OPTIONS.map((option) => ({
    label: option.label,
    checked: state.cleanup.retention === option.value,
    onSelect: () => {
      state.cleanup.retention = option.value;
      storeSet('cloma.retention', option.value);
      els.retentionBtn.textContent = `Retention: ${retentionLabel()}`;
      els.retentionResultBtn.textContent = `Retention: ${retentionLabel()}`;
      if (state.cleanup.scanned) {
        state.cleanup.scanned = false;
        scanDangling();
      }
    },
  })));
}

async function checkForUpdates() {
  if (!api) return;
  toast('Checking for cloma updates…', 'info', 2500);
  try {
    const { info, error } = await api.checkUpdates();
    if (error || !info) {
      toast(error || 'Update check failed', 'error', 8000);
      return;
    }
    state.updateInfo = info;
    els.menuBtn.classList.toggle('has-update', !!info.update_available);
    if (info.update_available) {
      const open = await openModal({
        title: 'Update available',
        message: `cloma ${info.latest || 'release'} is available. You are running ${info.current || 'an older build'}.`,
        detail: 'Upgrade the CLI with `cloma update` in a terminal. Rebuild the menu bar app with `make install-app` to pick up UI changes.',
        confirmLabel: 'Open releases',
        cancelLabel: 'Close',
      });
      if (open) api.openExternal('https://github.com/fsan/cloma/releases');
    } else {
      openModal({
        title: 'Up to date',
        message: 'cloma is running the latest release.',
        detail: `Current: ${info.current || 'unknown'}\nLatest: ${info.latest || 'unknown'}`,
        confirmLabel: 'OK',
        hideCancel: true,
      });
    }
  } catch (e) {
    toast(`Update check failed: ${e && e.message ? e.message : e}`, 'error', 8000);
  }
}

// ---- Tabs ------------------------------------------------------------------

function switchTab(tab, scan) {
  state.tab = tab;
  els.tabSandboxesBtn.classList.toggle('active', tab === 'sandboxes');
  els.tabCleanupBtn.classList.toggle('active', tab === 'cleanup');
  els.panelSandboxes.classList.toggle('hidden', tab !== 'sandboxes');
  els.panelCleanup.classList.toggle('hidden', tab !== 'cleanup');
  if (tab === 'cleanup') {
    if (scan || !state.cleanup.scanned) scanDangling();
    else renderCleanup();
  } else {
    renderSandboxArea();
  }
}

function updateTabCounts() {
  els.tabCount.textContent = String(state.sandboxes.length);
  const report = state.cleanup.report;
  // Count only cleanable leftovers; unverified VM state is intentionally not
  // something the badge suggests the user can delete.
  const count = report && Array.isArray(report.categories)
    ? report.categories.reduce((sum, cat) => cat.cleanable === false
      ? sum
      : sum + (Number(cat.count) || 0), 0)
    : 0;
  els.cleanupBadge.textContent = String(count);
  els.cleanupBadge.classList.toggle('hidden', count === 0);
}

// A sandbox appearing or disappearing can make the last cleanup scan stale
// (its registry entry or scratch workspace may now be orphaned). Clear the
// cached report so the next visit rescans instead of showing a stale count.
function markCleanupStale() {
  state.cleanup.scanned = false;
  state.cleanup.report = null;
  state.cleanup.selectedKinds.clear();
  state.cleanup.expandedKinds.clear();
  updateTabCounts();
  if (state.tab === 'cleanup') renderCleanup();
}

// ---- Cleanup ---------------------------------------------------------------

const CATEGORY_ICONS = {
  registry: ICONS.database,
  workspace: ICONS.folder,
  tmpfs: ICONS.layers,
  capture: ICONS.capture,
  vm: ICONS.harddrive,
  'vm-unverified': ICONS.lock,
};

async function scanDangling() {
  if (!api || state.cleanup.loading) return;
  state.cleanup.loading = true;
  state.cleanup.error = null;
  renderCleanup();
  if (state.appInfo && state.appInfo.stateDir) {
    els.cleanupScanDir.textContent = state.appInfo.stateDir;
  }

  try {
    const { report, error } = await api.scanDangling(state.cleanup.retention);
    if (error) {
      state.cleanup.error = error;
      state.cleanup.report = null;
    } else {
      state.cleanup.report = report;
      state.cleanup.selectedKinds = initialSelectedKinds(report, state.cleanup.selectedKinds);
    }
    state.cleanup.scanned = true;
  } catch (e) {
    state.cleanup.error = e && e.message ? e.message : String(e);
    state.cleanup.report = null;
    state.cleanup.scanned = true;
  } finally {
    state.cleanup.loading = false;
    updateTabCounts();
    updateFooterDot();
    renderCleanup();
  }
}

function initialSelectedKinds(report, previous) {
  const available = new Set(
    ((report && report.categories) || [])
      .filter((cat) => cat.count > 0 && cat.cleanable !== false)
      .map((cat) => cat.kind)
  );
  if (!report || available.size === 0) return new Set();
  // Keep the user's earlier selection when it still applies; otherwise select
  // every non-empty category so "Clean selected" is immediately useful.
  const kept = new Set([...previous].filter((kind) => available.has(kind)));
  return kept.size ? kept : available;
}

function renderCleanup() {
  const c = state.cleanup;
  const showLoading = c.loading;
  const showError = !c.loading && !!c.error;
  const showPlaceholder = !c.loading && !c.error && !c.scanned;
  const showResult = !c.loading && !c.error && c.scanned;

  els.cleanupLoading.classList.toggle('hidden', !showLoading);
  els.cleanupError.classList.toggle('hidden', !showError);
  els.cleanupPlaceholder.classList.toggle('hidden', !showPlaceholder);
  els.cleanupResult.classList.toggle('hidden', !showResult);
  els.scanBtn.disabled = c.loading;
  els.retentionBtn.disabled = c.loading;
  els.retentionResultBtn.disabled = c.loading;

  // Once there is a result the intro collapses to a title + state path and the
  // big actions row is replaced by the rescan control in the reclaim card. That
  // keeps the detected-items list visible in the compact popover.
  els.cleanupIntro.classList.toggle('scanned', showResult);
  els.cleanupActionsTop.classList.toggle('hidden', showResult);
  els.retentionBtn.textContent = `Retention: ${retentionLabel()}`;
  els.retentionResultBtn.textContent = `Retention: ${retentionLabel()}`;
  els.retentionBtn.title = state.cleanup.retention
    ? `Only items untouched for at least ${retentionLabel()} are included`
    : 'Include items of any age';
  els.retentionResultBtn.title = els.retentionBtn.title;

  if (showError) {
    els.cleanupErrorText.textContent = c.error || 'Scan failed';
    return;
  }
  if (!showResult) {
    if (showLoading) {
      els.cleanupPlaceholder.classList.add('hidden');
    }
    updateFooterDot();
    return;
  }

  const report = c.report;
  if (!report) {
    els.cleanupResult.classList.add('hidden');
    els.cleanupPlaceholder.classList.remove('hidden');
    return;
  }

  const items = report.items || [];
  const categories = report.categories || [];
  const activeCats = categories.filter((cat) => cat.count > 0);
  const reclaimable = Number(report.reclaimable_bytes ?? report.total_size_bytes ?? 0);
  const unverifiedBytes = Number(report.unverified_bytes || 0);

  els.reclaimValue.textContent = formatBytes(reclaimable);
  const retentionNote = state.cleanup.retention ? ` · older than ${retentionLabel()}` : '';
  const unverifiedNote = unverifiedBytes > 0
    ? ` · ${formatBytes(unverifiedBytes)} unverified, kept`
    : '';
  els.reclaimSub.textContent = items.length === 0
    ? 'everything is accounted for'
    : `${plural(items.length, 'item')} across ${plural(activeCats.length, 'category', 'categories')} · ${plural((report.live_sandboxes || []).length, 'live sandbox', 'live sandboxes')} checked${retentionNote}${unverifiedNote}`;

  const byKind = new Map();
  for (const item of items) {
    if (!byKind.has(item.kind)) byKind.set(item.kind, []);
    byKind.get(item.kind).push(item);
  }

  els.categoryList.innerHTML = categories.map((cat) => {
    const count = cat.count || 0;
    const cleanable = cat.cleanable !== false;
    const selected = cleanable && c.selectedKinds.has(cat.kind);
    const disabled = count === 0 || !cleanable;
    const catItems = byKind.get(cat.kind) || [];
    const expanded = c.expandedKinds.has(cat.kind) && catItems.length > 0;
    const detail = expanded
      ? `<div class="category-detail" data-detail-for="${esc(cat.kind)}">${renderCategoryDetailItems(catItems)}</div>`
      : '';
    return `
      <div class="category-row${selected && !disabled ? ' checked' : ''}${disabled ? ' empty' : ''}${!cleanable ? ' unverified' : ''}${expanded ? ' expanded' : ''}" data-kind="${esc(cat.kind)}">
        <label class="category-main">
          <input type="checkbox" data-kind="${esc(cat.kind)}" ${selected && !disabled ? 'checked' : ''} ${disabled ? 'disabled' : ''} />
          <span class="category-icon">${CATEGORY_ICONS[cat.kind] || ICONS.database}</span>
          <span class="category-body">
            <span class="category-name">${esc(cat.label || cat.kind)}</span>
            <span class="category-desc" title="${esc(cat.description || '')}">${esc(cat.description || '')}</span>
          </span>
          <span class="category-stats">
            <span class="category-count">${plural(count, 'item')}${cleanable ? '' : ' · kept'}</span>
            <span class="category-size">${formatBytes(cat.size_bytes || 0)}</span>
          </span>
        </label>
        <button class="category-detail-btn${expanded ? ' expanded' : ''}" type="button"
                data-detail-kind="${esc(cat.kind)}"
                ${count === 0 ? 'disabled' : ''}
                aria-expanded="${expanded ? 'true' : 'false'}"
                title="${expanded ? 'Hide items' : 'Show items'}"><span class="category-detail-label">Details</span>${ICONS.chevron}</button>
      </div>
      ${detail}`;
  }).join('');

  const selectedCats = categories.filter((cat) => cat.cleanable !== false
    && c.selectedKinds.has(cat.kind) && cat.count > 0);
  const selectedItems = selectedCats.reduce((sum, cat) => sum + (cat.count || 0), 0);
  const selectedBytes = selectedCats.reduce((sum, cat) => sum + (cat.size_bytes || 0), 0);
  els.cleanBtn.disabled = selectedItems === 0 || c.loading;
  els.cleanSelectionHint.textContent = selectedItems === 0
    ? 'Select a category to clean'
    : `${plural(selectedItems, 'item')} · ${formatBytes(selectedBytes)} selected`;

  els.cleanupEmpty.classList.toggle('hidden', items.length !== 0);
}

// renderCategoryDetailItems renders the items inside one expanded cleanup
// category, including the ownership evidence and a reveal action.
function renderCategoryDetailItems(items) {
  return items.map((item) => {
    const verified = item.verified !== false;
    const meta = [];
    if (item.mounted) meta.push('mounted');
    if (item.modified) meta.push(`modified ${relativeTime(item.modified)}`);
    if (item.files) meta.push(plural(item.files, 'file'));
    if (item.reason) meta.push(item.reason);
    if (item.evidence) meta.push(`evidence: ${item.evidence}`);
    if (!verified) meta.push('not cloma-owned, not removed');
    return `
      <div class="category-detail-item${verified ? '' : ' unverified'}">
        <div class="category-detail-head">
          <span class="category-detail-name" title="${esc(item.name || '')}">${esc(item.name || '')}</span>
          <span class="dangling-head-right">
            ${verified ? '' : '<span class="dangling-badge">unverified</span>'}
            <span class="category-detail-size">${formatBytes(item.size_bytes || 0)}</span>
          </span>
        </div>
        <div class="category-detail-path" title="${esc(item.path || '')}">${esc(item.path || '')}</div>
        <div class="category-detail-meta">${esc(meta.join(' · '))}</div>
        <button class="category-detail-reveal" type="button"
                data-action="reveal-dangling"
                data-path="${esc(item.path || '')}"
                title="Reveal in Finder">${ICONS.folder}<span>Reveal</span></button>
      </div>`;
  }).join('');
}

els.categoryList.addEventListener('change', (event) => {
  const input = event.target.closest('input[data-kind]');
  if (!input || input.disabled) return;
  const kind = input.dataset.kind;
  if (input.checked) state.cleanup.selectedKinds.add(kind);
  else state.cleanup.selectedKinds.delete(kind);
  renderCleanup();
});

els.categoryList.addEventListener('click', (event) => {
  const detailBtn = event.target.closest('[data-detail-kind]');
  if (detailBtn) {
    if (detailBtn.disabled) return;
    event.preventDefault();
    event.stopPropagation();
    const kind = detailBtn.dataset.detailKind;
    if (state.cleanup.expandedKinds.has(kind)) state.cleanup.expandedKinds.delete(kind);
    else state.cleanup.expandedKinds.add(kind);
    renderCleanup();
    return;
  }
  const reveal = event.target.closest('[data-action="reveal-dangling"]');
  if (reveal) {
    event.preventDefault();
    event.stopPropagation();
    if (api && reveal.dataset.path) api.revealPath(reveal.dataset.path);
  }
});

async function cleanDangling() {
  if (!api) return;
  const report = state.cleanup.report;
  if (!report) return;
  const categories = (report.categories || []).filter(
    (cat) => cat.cleanable !== false && state.cleanup.selectedKinds.has(cat.kind) && cat.count > 0
  );
  if (categories.length === 0) return;

  const totalItems = categories.reduce((sum, cat) => sum + cat.count, 0);
  const totalBytes = categories.reduce((sum, cat) => sum + (cat.size_bytes || 0), 0);
  const detail = categories
    .map((cat) => `${cat.label}: ${plural(cat.count, 'item')} · ${formatBytes(cat.size_bytes || 0)}`)
    .join('\n');

  const retentionText = state.cleanup.retention
    ? ` Only items untouched for at least ${retentionLabel()} are included.`
    : '';
  const ok = await openModal({
    title: 'Clean leftover data?',
    message: `This permanently deletes ${plural(totalItems, 'item')} (${formatBytes(totalBytes)}) from the selected categories.${retentionText} Scratch workspaces may still contain files created inside sandboxes.`,
    detail,
    confirmLabel: 'Clean',
    danger: true,
  });
  if (!ok) return;

  els.cleanBtn.disabled = true;
  try {
    const res = await api.cleanDangling(categories.map((cat) => cat.kind), state.cleanup.retention);
    if (res.error) {
      const summary = res.result
        ? `Removed ${plural(res.result.removed_count, 'item')}, freed ${formatBytes(res.result.freed_bytes || 0)}; ${plural((res.result.errors || []).length, 'item')} failed`
        : res.error;
      toast(summary, 'error', 8000);
      if (res.result && res.result.errors && res.result.errors.length) {
        rerr(`cleanup errors: ${JSON.stringify(res.result.errors)}`);
      }
    } else if (res.result) {
      toast(`Removed ${plural(res.result.removed_count, 'item')}, freed ${formatBytes(res.result.freed_bytes || 0)}`, 'success', 5000);
    } else {
      toast('Cleanup finished', 'success');
    }
  } catch (e) {
    toast(`Cleanup failed: ${e && e.message ? e.message : String(e)}`, 'error', 7000);
  } finally {
    // Always rescan: it reflects partial failures and updates the badge.
    state.cleanup.scanned = false;
    await scanDangling();
    refreshList({ silent: true });
  }
}

// ---- Event wiring ----------------------------------------------------------

els.refreshBtn.addEventListener('click', () => refreshList());
els.menuBtn.addEventListener('click', () => openHeaderMenu(els.menuBtn));
els.networkBtn.addEventListener('click', () => openNetworkMonitorWindow());
els.viewBtn.addEventListener('click', () => openViewMenu(els.viewBtn));
els.versionBtn.addEventListener('click', showAbout);

els.tabSandboxesBtn.addEventListener('click', () => switchTab('sandboxes'));
els.tabCleanupBtn.addEventListener('click', () => switchTab('cleanup'));

els.search.addEventListener('input', () => {
  state.query = els.search.value;
  renderList();
});
els.search.addEventListener('keydown', (event) => {
  if (event.key === 'Escape') {
    els.search.value = '';
    state.query = '';
    renderList();
    els.search.blur();
  }
});

els.filterChips.addEventListener('click', (event) => {
  const btn = event.target.closest('.seg[data-filter]');
  if (!btn) return;
  state.filter = btn.dataset.filter;
  renderList();
});

els.selectAll.addEventListener('change', () => {
  const names = visibleNames();
  if (els.selectAll.checked) for (const name of names) state.selected.add(name);
  else for (const name of names) state.selected.delete(name);
  state.lastSelected = null;
  updateSelectionDom();
});

// Cmd/Ctrl-click toggles one sandbox; Shift-click extends the selection from
// the last clicked checkbox across the currently visible order.
els.list.addEventListener('click', (event) => {
  const check = event.target.closest('.check');
  if (!check) return;
  if (!(event.shiftKey || event.metaKey || event.ctrlKey)) return;
  event.preventDefault();
  event.stopPropagation();

  const item = check.closest('.sandbox-item');
  if (!item) return;
  const name = item.dataset.name;
  const names = visibleNames();

  if (event.shiftKey && state.lastSelected) {
    const anchor = names.indexOf(state.lastSelected);
    const target = names.indexOf(name);
    if (anchor >= 0 && target >= 0) {
      const from = Math.min(anchor, target);
      const to = Math.max(anchor, target);
      for (let i = from; i <= to; i++) state.selected.add(names[i]);
      updateSelectionDom();
      return;
    }
  }

  if (state.selected.has(name)) state.selected.delete(name);
  else state.selected.add(name);
  state.lastSelected = name;
  updateSelectionDom();
});

els.list.addEventListener('change', (event) => {
  const box = event.target.closest('input[data-select]');
  if (!box) return;
  const item = box.closest('.sandbox-item');
  if (!item) return;
  setSelected(item.dataset.name, box.checked);
});

els.list.addEventListener('click', (event) => {
  if (event.target.closest('.check')) return;
  const actionEl = event.target.closest('[data-action]');
  if (!actionEl) return;
  const item = actionEl.closest('.sandbox-item');
  if (!item) return;
  const name = item.dataset.name;
  const action = actionEl.dataset.action;
  if (actionEl.disabled) return;

  switch (action) {
    case 'toggle':
      toggleExpanded(name);
      break;
    case 'start':
      startOne(name);
      break;
    case 'stop':
      stopOne(name);
      break;
    case 'restart':
      restartOne(name);
      break;
    case 'logs':
      if (api) api.openLogs(name);
      break;
    case 'shell':
      openShell(name);
      break;
    case 'menu':
      openSandboxMenu(actionEl, name);
      break;
    case 'copy':
      copyText(name).then((ok) => toast(ok ? 'Copied sandbox name' : 'Could not copy name', ok ? 'success' : 'error'));
      break;
    case 'reveal': {
      const sb = state.sandboxes.find((s) => s.name === name);
      if (sb && sb.workspace) api.revealPath(sb.workspace);
      break;
    }
    case 'edit-policy':
      openPolicyEditor(name);
      break;
    case 'publish-port':
      openPortModal(name);
      break;
    case 'unpublish-port':
      unpublishPort(
        actionEl.dataset.name || name,
        Number(actionEl.dataset.host),
        Number(actionEl.dataset.sandbox),
        actionEl.dataset.protocol || 'tcp4',
      );
      break;
    default:
      break;
  }
});

els.list.addEventListener('keydown', (event) => {
  if (event.key !== 'Enter' && event.key !== ' ') return;
  const body = event.target.closest('.sandbox-body');
  if (!body || event.target.closest('button, input, label')) return;
  event.preventDefault();
  const item = body.closest('.sandbox-item');
  if (item) toggleExpanded(item.dataset.name);
});

els.bulkClear.addEventListener('click', () => {
  state.selected.clear();
  state.lastSelected = null;
  updateSelectionDom();
});
for (const btn of document.querySelectorAll('[data-bulk]')) {
  btn.addEventListener('click', () => bulkAction(btn.dataset.bulk));
}

els.emptyAction.addEventListener('click', () => {
  state.filter = 'all';
  state.query = '';
  els.search.value = '';
  renderList();
});

els.errorDismiss.addEventListener('click', () => showError(null));
els.scanBtn.addEventListener('click', () => scanDangling());
els.rescanBtn.addEventListener('click', () => scanDangling());
els.cleanBtn.addEventListener('click', () => cleanDangling());
els.openStateBtn.addEventListener('click', () => {
  if (state.appInfo && state.appInfo.stateDir) api.openPath(state.appInfo.stateDir);
});
els.stateDirNote.addEventListener('click', () => {
  if (state.appInfo && state.appInfo.stateDir) api.openPath(state.appInfo.stateDir);
});
els.retentionBtn.addEventListener('click', () => openRetentionMenu(els.retentionBtn));
els.retentionResultBtn.addEventListener('click', () => openRetentionMenu(els.retentionResultBtn));

els.staleReview.addEventListener('click', () => {
  const stale = staleSandboxes();
  state.filter = 'stopped';
  state.sortBy = 'idle';
  storeSet('cloma.sortBy', 'idle');
  state.query = '';
  els.search.value = '';
  state.selected = new Set(stale.map((sb) => sb.name));
  state.lastSelected = null;
  state.staleDismissedAt = Date.now();
  storeSet('cloma.staleDismissedAt', String(state.staleDismissedAt));
  renderSandboxArea();
  toast(`Selected ${plural(stale.length, 'idle sandbox', 'idle sandboxes')}`, 'info', 4000);
});
els.staleDismiss.addEventListener('click', () => {
  state.staleDismissedAt = Date.now();
  storeSet('cloma.staleDismissedAt', String(state.staleDismissedAt));
  renderStaleBanner();
});

// Policy editor controls.
els.policySave.addEventListener('click', () => savePolicyEditor());
els.policyCancel.addEventListener('click', () => closePolicyEditor());
els.policyClose.addEventListener('click', () => closePolicyEditor());
els.policyModal.addEventListener('mousedown', (event) => {
  if (event.target === els.policyModal) closePolicyEditor();
});

// Port editor controls.
els.portSave.addEventListener('click', () => savePortModal());
els.portCancel.addEventListener('click', () => closePortModal());
els.portClose.addEventListener('click', () => closePortModal());
els.portModal.addEventListener('mousedown', (event) => {
  if (event.target === els.portModal) closePortModal();
});
els.portProtocolChips.addEventListener('click', (event) => {
  const chip = event.target.closest('[data-protocol]');
  if (!chip) return;
  setPortProtocol(chip.dataset.protocol);
});

// Rename dialog controls.
els.renameSave.addEventListener('click', () => saveRenameModal());
els.renameCancel.addEventListener('click', () => closeRenameModal());
els.renameClose.addEventListener('click', () => closeRenameModal());
els.renameModal.addEventListener('mousedown', (event) => {
  if (event.target === els.renameModal) closeRenameModal();
});
els.renameInput.addEventListener('keydown', (event) => {
  if (event.key === 'Enter') {
    event.preventDefault();
    saveRenameModal();
  }
});

// ---- Keyboard --------------------------------------------------------------

function isTypingTarget(target) {
  if (!target) return false;
  const tag = target.tagName;
  return tag === 'INPUT' || tag === 'TEXTAREA' || target.isContentEditable;
}

window.addEventListener('keydown', (event) => {
  const mod = event.metaKey || event.ctrlKey;

  if (mod && event.key.toLowerCase() === 'r') {
    event.preventDefault();
    refreshList();
    return;
  }
  if (mod && event.key === '1') {
    event.preventDefault();
    switchTab('sandboxes');
    return;
  }
  if (mod && event.key === '2') {
    event.preventDefault();
    switchTab('cleanup');
    return;
  }
  if (mod && event.key === '3') {
    event.preventDefault();
    openNetworkMonitorWindow();
    return;
  }
  if (event.key === '/' && !isTypingTarget(event.target)) {
    event.preventDefault();
    switchTab('sandboxes');
    els.search.focus();
    return;
  }
  if (event.key === 'Escape') {
    if (!els.renameModal.classList.contains('hidden')) {
      closeRenameModal();
      event.preventDefault();
      return;
    }
    if (!els.policyModal.classList.contains('hidden')) {
      closePolicyEditor();
      event.preventDefault();
      return;
    }
    if (!els.portModal.classList.contains('hidden')) {
      closePortModal();
      event.preventDefault();
      return;
    }
    if (!els.modal.classList.contains('hidden')) {
      closeModal(false);
      event.preventDefault();
      return;
    }
    if (!els.popover.classList.contains('hidden')) {
      closePopover();
      event.preventDefault();
      return;
    }
    if (event.target === els.search) {
      els.search.value = '';
      state.query = '';
      renderList();
      els.search.blur();
      event.preventDefault();
      return;
    }
    if (api) api.hideWindow();
  }
});

// ---- Main-process events ---------------------------------------------------

// The main process emits both `show` and a focus event when the popover is
// opened. Coalesce them so a single open does not fire two list + usage
// refreshes in quick succession.
function refreshOnActivate() {
  const now = Date.now();
  if (now - state.lastActivateRefresh < 800) return;
  state.lastActivateRefresh = now;
  closePopover();
  loadAppInfo();
  refreshPrereqs();
  refreshList({ silent: true });
  if (state.tab === 'sandboxes') refreshUsage();
}

if (api) {
  api.onSandboxesUpdated((data) => {
    if (!data) return;
    const list = Array.isArray(data.sandboxes) ? data.sandboxes : [];
    showError(data.error || null);
    state.initialized = true;

    // Ignore an error-shaped empty response when we already have sandboxes;
    // the banner communicates the failure and the previous data stays useful.
    if (data.error && list.length === 0 && state.sandboxes.length > 0) {
      updateTabCounts();
      markUpdated();
      return;
    }

    const previous = new Set(state.sandboxes.map((sb) => sb.name));
    state.sandboxes = list;
    const live = new Set(list.map((sb) => sb.name));
    pruneRemovedSandboxState(live);
    const membershipChanged = list.length !== previous.size
      || list.some((sb) => !previous.has(sb.name));
    if (membershipChanged) markCleanupStale();

    const sig = sandboxSignature(list);
    if (sig !== state.lastSignature) {
      state.lastSignature = sig;
      renderSandboxArea();
      if (list.some((sb) => sb.status === 'running')) refreshUsage();
    }
    updateTabCounts();
    markUpdated();
  });

  api.onWindowShown(refreshOnActivate);

  api.onNavigate((data) => {
    if (!data) return;
    if (data.tab) switchTab(data.tab, !!data.scan);
  });
}

window.addEventListener('focus', () => {
  if (!document.hidden) refreshOnActivate();
});

// ---- Polling ---------------------------------------------------------------

setInterval(() => {
  if (document.hidden) return;
  if (state.tab === 'sandboxes') refreshUsage();
}, 15000);

// ---- Initial load ----------------------------------------------------------

rlog('renderer app.js loaded');
renderList();
loadAppInfo();
refreshPrereqs();
refreshList();
refreshUsage();
})();
