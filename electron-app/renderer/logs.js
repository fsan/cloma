(function () {
'use strict';
const { cloma } = window;

const params = new URLSearchParams(window.location.search);
const name = params.get('name') || 'sandbox';

const output = document.getElementById('log-output');
const status = document.getElementById('log-status');
const statusDot = document.getElementById('log-dot');
const title = document.getElementById('log-title');
const scrollBtn = document.getElementById('scroll-btn');
const wrapBtn = document.getElementById('wrap-btn');
const saveBtn = document.getElementById('save-btn');
const copyBtn = document.getElementById('copy-btn');
const clearBtn = document.getElementById('clear-btn');
const search = document.getElementById('log-search');
const matchesEl = document.getElementById('log-matches');
const onlyBtn = document.getElementById('only-btn');
const bufferSelect = document.getElementById('buffer-size');

title.textContent = `Logs — ${name}`;

let autoScroll = true;
let wrapped = true;
let onlyMatches = false;
let query = '';
let atBottom = true;
let maxLines = 2000;
let lines = [];              // { text, stream }
const pending = { stdout: '', stderr: '' };
let renderQueued = false;
let renderedCount = 0;
let renderedQuery = '';
let renderedOnly = false;
let forceRender = false;

try {
  const saved = Number(window.localStorage.getItem('cloma.logBuffer'));
  if ([500, 2000, 10000].includes(saved)) {
    maxLines = saved;
    bufferSelect.value = String(saved);
  }
} catch (e) { /* storage unavailable */ }

function setStatus(text, cls) {
  status.textContent = text;
  statusDot.className = 'log-dot ' + (cls || '');
}

function escapeHtml(text) {
  return String(text == null ? '' : text).replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[c]));
}

function countMatches(text, needle) {
  if (!needle) return 0;
  const lower = text.toLowerCase();
  let count = 0;
  let from = 0;
  while (true) {
    const idx = lower.indexOf(needle, from);
    if (idx === -1) break;
    count++;
    from = idx + needle.length;
  }
  return count;
}

function highlight(text, needle) {
  if (!needle) return escapeHtml(text);
  const lower = text.toLowerCase();
  let from = 0;
  let out = '';
  while (true) {
    const idx = lower.indexOf(needle, from);
    if (idx === -1) break;
    out += escapeHtml(text.slice(from, idx));
    out += `<mark>${escapeHtml(text.slice(idx, idx + needle.length))}</mark>`;
    from = idx + needle.length;
  }
  out += escapeHtml(text.slice(from));
  return out;
}

function visibleLines() {
  if (!query || !onlyMatches) return lines;
  return lines.filter((line) => line.text.toLowerCase().includes(query));
}

function updateMatchCount() {
  if (!query) {
    matchesEl.textContent = `${lines.length.toLocaleString()} lines`;
    return;
  }
  let total = 0;
  let matching = 0;
  for (const line of lines) {
    const count = countMatches(line.text, query);
    if (count > 0) {
      matching++;
      total += count;
    }
  }
  matchesEl.textContent = `${total.toLocaleString()} match${total === 1 ? '' : 'es'} in ${matching.toLocaleString()} line${matching === 1 ? '' : 's'}`;
}

function scrollToBottom() {
  output.scrollTop = output.scrollHeight;
}

function renderLogs() {
  renderQueued = false;
  const full = forceRender || query !== renderedQuery || onlyMatches !== renderedOnly
    || lines.length < renderedCount || !query && !onlyMatches && output.childElementCount > renderedCount;
  forceRender = false;

  if (!query && !onlyMatches && !full) {
    // Fast path: append only new lines when no filter or search is active.
    if (lines.length > renderedCount) {
      const frag = document.createDocumentFragment();
      for (let i = renderedCount; i < lines.length; i++) {
        const span = document.createElement('span');
        if (lines[i].stream === 'stderr') span.className = 'log-line-stderr';
        span.textContent = lines[i].text;
        frag.appendChild(span);
      }
      output.appendChild(frag);
      renderedCount = lines.length;
    }
  } else {
    const visible = visibleLines();
    output.innerHTML = visible
      .map((line) => `<span class="${line.stream === 'stderr' ? 'log-line-stderr' : ''}">${highlight(line.text, query)}</span>`)
      .join('');
    renderedCount = lines.length;
  }

  renderedQuery = query;
  renderedOnly = onlyMatches;
  updateMatchCount();
  if (autoScroll && atBottom) scrollToBottom();
}

function scheduleRender() {
  if (renderQueued) return;
  renderQueued = true;
  // setTimeout rather than requestAnimationFrame: a log window can be hidden
  // or occluded, where animation frames stop but new output must still land.
  setTimeout(renderLogs, 16);
}

function trimLines() {
  if (lines.length > maxLines) {
    lines.splice(0, lines.length - maxLines);
    forceRender = true;
  }
}

function appendData(data, stream) {
  const key = stream === 'stderr' ? 'stderr' : 'stdout';
  pending[key] += data;
  const parts = pending[key].split('\n');
  pending[key] = parts.pop();
  if (parts.length === 0) return;
  for (const text of parts) {
    lines.push({ text: text + '\n', stream: key });
  }
  trimLines();
  scheduleRender();
}

function flushPending(stream) {
  const key = stream === 'stderr' ? 'stderr' : 'stdout';
  if (!pending[key]) return;
  lines.push({ text: pending[key], stream: key });
  pending[key] = '';
  trimLines();
  scheduleRender();
}

output.addEventListener('scroll', () => {
  atBottom = output.scrollHeight - output.scrollTop - output.clientHeight < 30;
});

scrollBtn.addEventListener('click', () => {
  autoScroll = !autoScroll;
  scrollBtn.classList.toggle('active', autoScroll);
  if (autoScroll) scrollToBottom();
});

wrapBtn.addEventListener('click', () => {
  wrapped = !wrapped;
  wrapBtn.classList.toggle('active', wrapped);
  output.classList.toggle('nowrap', !wrapped);
});

clearBtn.addEventListener('click', () => {
  lines = [];
  pending.stdout = '';
  pending.stderr = '';
  output.innerHTML = '';
  renderedCount = 0;
  forceRender = true;
  updateMatchCount();
});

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

copyBtn.addEventListener('click', async () => {
  const ok = await copyText(visibleLines().map((line) => line.text).join(''));
  copyBtn.textContent = ok ? 'Copied' : 'Copy failed';
  setTimeout(() => { copyBtn.textContent = 'Copy'; }, 1400);
});

saveBtn.addEventListener('click', async () => {
  const text = visibleLines().map((line) => line.text).join('');
  saveBtn.textContent = 'Saving…';
  try {
    const res = await cloma.saveLog({ name, text });
    if (res.ok) {
      saveBtn.textContent = 'Saved';
      setStatus(`saved ${res.path}`, 'connected');
    } else if (res.canceled) {
      saveBtn.textContent = 'Save';
    } else {
      saveBtn.textContent = 'Save failed';
      setStatus('save failed: ' + (res.error || 'unknown error'), 'error');
    }
  } catch (e) {
    saveBtn.textContent = 'Save failed';
    setStatus('save failed: ' + (e && e.message ? e.message : e), 'error');
  }
  setTimeout(() => { saveBtn.textContent = 'Save'; }, 1800);
});

search.addEventListener('input', () => {
  query = search.value.trim().toLowerCase();
  scheduleRender();
});

search.addEventListener('keydown', (event) => {
  if (event.key === 'Escape') {
    search.value = '';
    query = '';
    scheduleRender();
    search.blur();
    event.preventDefault();
    return;
  }
  if (event.key === 'Enter') {
    // Jump to the first match in the rendered output.
    const mark = output.querySelector('mark');
    if (mark) {
      mark.scrollIntoView({ block: 'center' });
      atBottom = false;
    }
    event.preventDefault();
  }
});

onlyBtn.addEventListener('click', () => {
  onlyMatches = !onlyMatches;
  onlyBtn.classList.toggle('active', onlyMatches);
  atBottom = false;
  scheduleRender();
});

bufferSelect.addEventListener('change', () => {
  maxLines = Number(bufferSelect.value) || 2000;
  trimLines();
  scheduleRender();
  try { window.localStorage.setItem('cloma.logBuffer', String(maxLines)); } catch (e) { /* ignore */ }
});

window.addEventListener('keydown', (event) => {
  const mod = event.metaKey || event.ctrlKey;
  if (mod && event.key.toLowerCase() === 'f') {
    event.preventDefault();
    search.focus();
    search.select();
    return;
  }
  if (mod && event.key.toLowerCase() === 's') {
    event.preventDefault();
    saveBtn.click();
  }
});

// Listen for log data.
cloma.onLogData((data) => {
  if (data.name !== name) return;
  appendData(data.data, data.stream);
  setStatus('streaming', 'connected');
});

cloma.onLogError((data) => {
  if (data.name !== name) return;
  appendData(`\n[error] ${data.error}\n`, 'stderr');
  setStatus('error: ' + data.error, 'error');
});

cloma.onLogClose((data) => {
  if (data.name !== name) return;
  flushPending('stdout');
  flushPending('stderr');
  appendData(`\n[stream closed, exit code ${data.code}]\n`, 'stderr');
  setStatus('disconnected', 'disconnected');
});

// Start streaming.
(async () => {
  setStatus('connecting…', 'disconnected');
  try {
    const res = await cloma.startLogStream(name);
    if (!res.ok) setStatus('failed to start stream', 'error');
  } catch (e) {
    setStatus('error: ' + (e && e.message ? e.message : e), 'error');
  }
})();

// Stop the stream when the window is closed.
window.addEventListener('beforeunload', () => {
  cloma.stopLogStream(name);
});
})();
