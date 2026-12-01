// cloma network inspector — web UI.
//
// Plain ES2017, no build step. Data comes from the same-origin JSON API and
// a Server-Sent Events stream; all dynamic text is inserted with
// textContent, never innerHTML.

(function () {
  'use strict';

  var MAX_LOG_LINES = 600;
  var MAX_TABLE_ROWS = 500;
  var REFRESH_MS = 3000;

  var state = {
    sandbox: '',
    direction: '',
    query: '',
    paused: false,
    autoscroll: true,
    tab: 'flows',
    sandboxes: [],
    flows: [],
    hosts: [],
    captures: [],
    captureSelection: new Set(),
    captureBusy: new Set(),
    captureSandboxSignature: '',
    selectedCaptureID: '',
    capturePackets: null,
    view: 'overview',
    inspectorCaptureID: '',
    inspectorCaptureSignature: 'unset',
    inspectorFilter: '',
    inspectorPackets: [],
    inspectorTotal: 0,
    inspectorMatched: 0,
    inspectorSelected: 0,
    inspectorDetail: null,
    inspectorLoadedFor: '',
    inspectorRequest: 0,
    inspectorDetailRequest: 0,
    lastSeq: 0,
    eventCount: 0,
    policyEnabled: true,
    stream: null,
    errorsShown: {},
  };

  var token = new URLSearchParams(window.location.search).get('token') || '';
  var els = {};

  // ---- DOM helpers ------------------------------------------------------

  function el(tag, className, text) {
    var node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = String(text);
    return node;
  }

  function chip(text, className) {
    return el('span', 'chip ' + className, text);
  }

  function clear(node) {
    while (node.firstChild) node.removeChild(node.firstChild);
  }

  function setConn(status, label) {
    els.connState.className = 'conn conn-' + status;
    els.connLabel.textContent = label;
  }

  // ---- Formatting -------------------------------------------------------

  function fmtTime(value) {
    var date = value ? new Date(value) : null;
    if (!date || isNaN(date.getTime())) return '--:--:--';
    return date.toLocaleTimeString([], { hour12: false });
  }

  function fmtBytes(n) {
    n = Number(n) || 0;
    if (n < 1000) return n + 'B';
    var units = ['kB', 'MB', 'GB', 'TB'];
    var value = n;
    var i = -1;
    do {
      value /= 1000;
      i++;
    } while (value >= 1000 && i < units.length - 1);
    return (value >= 100 ? value.toFixed(0) : value.toFixed(1)) + units[i];
  }

  function fmtAgo(value) {
    var date = value ? new Date(value) : null;
    if (!date || isNaN(date.getTime())) return '—';
    var seconds = Math.max(0, Math.round((Date.now() - date.getTime()) / 1000));
    if (seconds < 2) return 'just now';
    if (seconds < 60) return seconds + 's ago';
    var minutes = Math.round(seconds / 60);
    if (minutes < 60) return minutes + 'm ago';
    var hours = Math.round(minutes / 60);
    if (hours < 48) return hours + 'h ago';
    return date.toLocaleDateString();
  }

  function fmtEndpoint(ep) {
    if (!ep) return '*:*';
    var host = ep.host || '*';
    if (host.indexOf(':') !== -1 && host.charAt(0) !== '[') host = '[' + host + ']';
    return host + ':' + (ep.port || '*');
  }

  // Prefer the annotated hostname (host.docker.internal, localhost) over the
  // raw peer IP when showing a remote endpoint.
  function fmtRemote(flow) {
    if (!flow.remote) return '*:*';
    if (flow.host && flow.host !== flow.remote.host) {
      var host = flow.host;
      if (host.indexOf(':') !== -1 && host.charAt(0) !== '[') host = '[' + host + ']';
      return host + ':' + (flow.remote.port || '*');
    }
    return fmtEndpoint(flow.remote);
  }

  function dirLabel(direction) {
    switch (direction) {
      case 'inbound': return 'IN';
      case 'outbound': return 'OUT';
      case 'listen': return 'LISTEN';
      case 'loopback': return 'LOOP';
      default: return String(direction || 'FLOW').toUpperCase();
    }
  }

  function dirChip(direction) {
    return chip(dirLabel(direction), 'chip-' + (direction || 'loopback'));
  }

  function verdictChip(verdict) {
    return chip(verdict === 'blocked' ? 'BLOCKED' : 'ALLOWED',
      verdict === 'blocked' ? 'chip-blocked' : 'chip-allowed');
  }

  // ---- API --------------------------------------------------------------

  function withParams(path, params) {
    var url = new URL(path, window.location.origin);
    Object.keys(params || {}).forEach(function (key) {
      var value = params[key];
      if (value === undefined || value === null || value === '') return;
      url.searchParams.set(key, value);
    });
    return url.toString();
  }

  function authFetch(path, params, init) {
    var headers = Object.assign({}, (init && init.headers) || {});
    if (token) headers.Authorization = 'Bearer ' + token;
    var options = Object.assign({ cache: 'no-store' }, init || {});
    options.headers = headers;
    return fetch(withParams(path, params), options);
  }

  function filterParams() {
    var params = {};
    if (state.sandbox) params.sandbox = state.sandbox;
    if (state.direction) params.direction = state.direction;
    if (state.query) params.q = state.query;
    if (token) params.token = token;
    return params;
  }

  function getJSON(path, params) {
    return authFetch(path, params).then(function (response) {
      if (response.status === 401) {
        var err = new Error('unauthorized');
        err.status = 401;
        throw err;
      }
      if (!response.ok) {
        return response.json().catch(function () { return {}; }).then(function (data) {
          var failure = new Error((data && data.error) || ('HTTP ' + response.status));
          failure.status = response.status;
          failure.data = data;
          throw failure;
        });
      }
      return response.json();
    });
  }

  function postJSON(path, body) {
    return authFetch(path, {}, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }).then(function (response) {
      if (response.status === 401) {
        var err = new Error('unauthorized');
        err.status = 401;
        throw err;
      }
      return response.json().catch(function () { return {}; }).then(function (data) {
        if (!response.ok) {
          var failure = new Error((data && data.error) || ('HTTP ' + response.status));
          failure.status = response.status;
          failure.data = data;
          throw failure;
        }
        return data;
      });
    });
  }

  // ---- Data refresh -----------------------------------------------------

  var refreshing = false;

  function refreshData() {
    if (refreshing) return Promise.resolve();
    refreshing = true;
    var params = filterParams();
    return Promise.all([
      getJSON('/api/flows', params),
      getJSON('/api/hosts', params),
      getJSON('/api/sandboxes', {}),
      getJSON('/api/captures', {}),
    ]).then(function (results) {
      state.flows = results[0].flows || [];
      state.hosts = results[1].hosts || [];
      state.sandboxes = results[2].sandboxes || [];
      state.captures = results[3].captures || [];
      renderAll();
    }).catch(function (err) {
      if (err && err.status === 401) {
        setConn('error', 'unauthorized');
        noteError('unauthorized', 'API token missing or invalid — open the URL printed by `cloma net serve`.');
      }
    }).then(function () {
      refreshing = false;
    });
  }

  function noteError(key, message) {
    if (state.errorsShown[key]) return;
    state.errorsShown[key] = true;
    appendLog({
      time: new Date().toISOString(),
      kind: 'error',
      message: message,
    });
  }

  // ---- Rendering: sidebar ----------------------------------------------

  function renderSidebar() {
    clear(els.sandboxList);

    var all = el('button', 'sandbox-item');
    all.type = 'button';
    all.setAttribute('aria-pressed', state.sandbox === '' ? 'true' : 'false');
    var allTop = el('div', 'sandbox-top');
    allTop.appendChild(el('span', 'status-dot status-running'));
    allTop.appendChild(el('span', 'sandbox-name', 'All sandboxes'));
    all.appendChild(allTop);
    var allMeta = el('div', 'sandbox-meta');
    allMeta.appendChild(el('span', null, state.sandboxes.length + ' observed'));
    all.appendChild(allMeta);
    all.addEventListener('click', function () { selectSandbox(''); });
    els.sandboxList.appendChild(all);

    var sorted = state.sandboxes.slice().sort(function (a, b) {
      var ar = a.status === 'running' ? 0 : 1;
      var br = b.status === 'running' ? 0 : 1;
      if (ar !== br) return ar - br;
      return a.name.localeCompare(b.name);
    });

    sorted.forEach(function (sb) {
      var button = el('button', 'sandbox-item');
      button.type = 'button';
      button.setAttribute('aria-pressed', state.sandbox === sb.name ? 'true' : 'false');
      button.title = sb.name + (sb.error ? '\n' + sb.error : '');

      var top = el('div', 'sandbox-top');
      var dotClass = 'status-dot ';
      if (sb.error) dotClass += 'status-error';
      else if (sb.status === 'running') dotClass += 'status-running';
      else dotClass += 'status-stopped';
      top.appendChild(el('span', dotClass));
      top.appendChild(el('span', 'sandbox-name', sb.name));
      button.appendChild(top);

      var meta = el('div', 'sandbox-meta');
      if (sb.agent) meta.appendChild(el('span', null, sb.agent));
      if (sb.status && sb.status !== 'running') meta.appendChild(el('span', null, sb.status));
      if (sb.connections || sb.listeners) {
        meta.appendChild(el('span', null, sb.connections + ' conn'));
        if (sb.listeners) meta.appendChild(el('span', null, sb.listeners + ' listen'));
      }
      if (sb.bytes_sent || sb.bytes_received) {
        meta.appendChild(el('span', null, '↑' + fmtBytes(sb.bytes_sent) + ' ↓' + fmtBytes(sb.bytes_received)));
      }
      if (sb.blocked_hosts) {
        meta.appendChild(el('span', 'blocked', sb.blocked_hosts + ' blocked'));
      }
      button.appendChild(meta);

      button.addEventListener('click', function () { selectSandbox(sb.name); });
      els.sandboxList.appendChild(button);
    });

    var policyMissing = state.sandboxes.length > 0 && state.sandboxes.every(function (sb) {
      return sb.policy_supported === false;
    });
    els.policyNote.classList.toggle('hidden', !policyMissing);
    if (policyMissing) {
      els.policyNote.textContent = state.policyEnabled === false
        ? 'Host-level decisions are disabled (--no-policy). Live connections are still shown.'
        : 'Host-level decisions unavailable: the installed sandbox CLI has no network policy log. Live connections are still shown.';
    }
  }

  function selectSandbox(name) {
    if (state.sandbox === name) return;
    state.sandbox = name;
    renderSidebar();
    refreshData();
    clearLog('Waiting for network events…');
    connectStream(true);
  }

  // ---- Rendering: KPIs --------------------------------------------------

  function renderKPIs() {
    var connections = 0;
    var inbound = 0;
    var outbound = 0;
    var listeners = 0;
    var sent = 0;
    var received = 0;

    state.flows.forEach(function (flow) {
      if (flow.direction === 'listen') {
        listeners++;
        return;
      }
      connections++;
      if (flow.direction === 'inbound') inbound++;
      if (flow.direction === 'outbound') outbound++;
      sent += Number(flow.bytes_sent) || 0;
      received += Number(flow.bytes_received) || 0;
    });

    var blocked = state.hosts.filter(function (h) { return h.verdict === 'blocked'; }).length;

    els.kpiConnections.textContent = connections;
    els.kpiConnectionsSub.textContent = listeners + (listeners === 1 ? ' listener' : ' listeners');
    els.kpiInbound.textContent = inbound;
    els.kpiOutbound.textContent = outbound;
    els.kpiSent.textContent = fmtBytes(sent);
    els.kpiRecv.textContent = fmtBytes(received);
    els.kpiBlocked.textContent = blocked;
    els.kpiBlockedSub.textContent = blocked ? 'review the Hosts tab' : 'no denials recorded';
    els.blockedTile.classList.toggle('has-alert', blocked > 0);
  }

  // ---- Rendering: tables ------------------------------------------------

  function renderFlows() {
    var body = els.flowsBody;
    clear(body);
    var flows = state.flows.slice(0, MAX_TABLE_ROWS);

    flows.forEach(function (flow) {
      var row = document.createElement('tr');

      var dirCell = document.createElement('td');
      dirCell.appendChild(dirChip(flow.direction));
      row.appendChild(dirCell);

      var sandboxCell = el('td', 'sandbox-cell', flow.sandbox || '—');
      sandboxCell.title = flow.sandbox || '';
      row.appendChild(sandboxCell);

      row.appendChild(el('td', 'dim', flow.protocol || ''));
      row.appendChild(el('td', 'dim', flow.state || '—'));
      row.appendChild(el('td', null, fmtEndpoint(flow.local)));
      row.appendChild(el('td', null, flow.direction === 'listen' ? '—' : fmtRemote(flow)));

      var proc = flow.process || '—';
      if (flow.pid) proc += ' (' + flow.pid + ')';
      row.appendChild(el('td', 'dim', proc));
      row.appendChild(el('td', 'dim', flow.service || '—'));
      row.appendChild(el('td', 'num', fmtBytes(flow.bytes_sent)));
      row.appendChild(el('td', 'num', fmtBytes(flow.bytes_received)));

      body.appendChild(row);
    });

    els.flowsEmpty.classList.toggle('hidden', flows.length > 0);
    els.flowsCount.textContent = String(state.flows.length);
  }

  function renderHosts() {
    var body = els.hostsBody;
    clear(body);
    var hosts = state.hosts.slice(0, MAX_TABLE_ROWS);

    hosts.forEach(function (host) {
      var row = document.createElement('tr');

      var verdictCell = document.createElement('td');
      verdictCell.appendChild(verdictChip(host.verdict));
      row.appendChild(verdictCell);

      var sandboxCell = el('td', 'sandbox-cell', host.sandbox || '—');
      sandboxCell.title = host.sandbox || '';
      row.appendChild(sandboxCell);

      row.appendChild(el('td', null, host.host));
      row.appendChild(el('td', 'dim', host.proxy_type || '—'));
      row.appendChild(el('td', 'wrap dim', host.rule || '—'));
      row.appendChild(el('td', 'wrap dim', host.reason || '—'));
      row.appendChild(el('td', 'num', String(host.count || 0)));

      var seenCell = el('td', 'dim', fmtAgo(host.last_seen));
      if (host.last_seen) seenCell.title = new Date(host.last_seen).toLocaleString();
      row.appendChild(seenCell);

      body.appendChild(row);
    });

    els.hostsEmpty.classList.toggle('hidden', hosts.length > 0);
    els.hostsCount.textContent = String(state.hosts.length);
  }

  // ---- Rendering: packet captures --------------------------------------

  function captureStatusChip(status) {
    var labels = { starting: 'STARTING', running: 'RUNNING', stopping: 'STOPPING', completed: 'DONE', error: 'ERROR' };
    var classes = { starting: 'chip-warning', running: 'chip-allowed', stopping: 'chip-warning', completed: 'chip-host', error: 'chip-blocked' };
    return chip(labels[status] || String(status || 'unknown').toUpperCase(), classes[status] || 'chip-host');
  }

  function captureDuration(capture) {
    var start = new Date(capture.started_at);
    if (isNaN(start.getTime())) return '—';
    var end = capture.stopped_at ? new Date(capture.stopped_at) : new Date();
    var seconds = Math.max(0, Math.round((end.getTime() - start.getTime()) / 1000));
    if (seconds < 60) return seconds + 's';
    var minutes = Math.floor(seconds / 60);
    if (minutes < 60) return minutes + 'm' + ('0' + (seconds % 60)).slice(-2) + 's';
    return Math.floor(minutes / 60) + 'h' + ('0' + (minutes % 60)).slice(-2) + 'm';
  }

  function fmtPacketTime(value) {
    var date = value ? new Date(value) : null;
    if (!date || isNaN(date.getTime())) return '—';
    return date.toLocaleTimeString([], { hour12: false }) + '.' + ('00' + date.getMilliseconds()).slice(-3);
  }

  function packetEndpoint(host, port) {
    if (!host) host = '*';
    if (!port) return host;
    if (host.indexOf(':') !== -1 && host.charAt(0) !== '[') host = '[' + host + ']';
    return host + ':' + port;
  }

  function captureSandboxSignature() {
    return state.sandboxes.map(function (sb) { return sb.name + ':' + sb.status; }).join('|');
  }

  function renderCaptureSandboxes() {
    var signature = captureSandboxSignature();
    if (signature === state.captureSandboxSignature) return;
    state.captureSandboxSignature = signature;

    var known = {};
    state.sandboxes.forEach(function (sb) {
      known[sb.name] = true;
      if (sb.status !== 'running') state.captureSelection.delete(sb.name);
    });
    state.captureSelection.forEach(function (name) {
      if (!known[name]) state.captureSelection.delete(name);
    });

    clear(els.captureSandboxes);
    if (state.sandboxes.length === 0) {
      els.captureSandboxes.appendChild(el('span', 'muted', 'No sandboxes observed'));
      return;
    }
    state.sandboxes.forEach(function (sb) {
      var running = sb.status === 'running';
      var label = el('label', 'capture-sandbox-check' + (running ? '' : ' is-stopped'));
      var input = document.createElement('input');
      input.type = 'checkbox';
      input.disabled = !running;
      input.checked = state.captureSelection.has(sb.name);
      input.addEventListener('change', function () {
        if (input.checked) state.captureSelection.add(sb.name);
        else state.captureSelection.delete(sb.name);
      });
      label.appendChild(input);
      label.appendChild(el('span', null, sb.name));
      if (!running) label.appendChild(el('span', 'capture-sandbox-status', sb.status || 'stopped'));
      els.captureSandboxes.appendChild(label);
    });
  }

  function renderCaptures() {
    renderCaptureSandboxes();
    var body = els.capturesBody;
    clear(body);
    var captures = state.captures || [];

    captures.forEach(function (capture) {
      var row = document.createElement('tr');
      row.appendChild(el('td', 'capture-id', capture.id));
      row.appendChild(el('td', 'sandbox-cell', capture.sandbox || '—'));

      var statusCell = document.createElement('td');
      statusCell.appendChild(captureStatusChip(capture.status));
      row.appendChild(statusCell);

      row.appendChild(el('td', 'dim', capture.started_at ? new Date(capture.started_at).toLocaleString() : '—'));
      row.appendChild(el('td', 'dim', captureDuration(capture)));
      row.appendChild(el('td', 'num', capture.size ? fmtBytes(capture.size) : (capture.status === 'running' ? '—' : '0B')));
      row.appendChild(el('td', 'num', capture.status === 'completed' || capture.packets > 0 ? String(capture.packets || 0) : '—'));

      var filter = el('td', 'wrap dim', capture.filter || '—');
      filter.title = ['iface ' + (capture.interface || 'any'), 'snaplen ' + (capture.snaplen || 0), capture.error || '']
        .filter(Boolean).join(' · ');
      row.appendChild(filter);

      var actions = el('td');
      var box = el('div', 'capture-actions');
      if (capture.status === 'running' || capture.status === 'starting' || capture.status === 'stopping') {
        var busy = state.captureBusy.has(capture.id);
        var stopButton = el('button', 'btn btn-xs', busy ? 'Stopping…' : 'Stop');
        stopButton.type = 'button';
        stopButton.disabled = capture.status !== 'running' || busy;
        stopButton.addEventListener('click', function () { stopCapture(capture.id, stopButton); });
        box.appendChild(stopButton);
      }
      if (capture.size > 0 && capture.status !== 'running') {
        var inspect = el('button', 'btn btn-xs', 'Inspect');
        inspect.type = 'button';
        inspect.addEventListener('click', function () { openInspector(capture.id); });
        box.appendChild(inspect);

        var download = document.createElement('a');
        download.className = 'btn btn-xs';
        download.textContent = 'Download';
        download.href = withParams('/api/captures/' + encodeURIComponent(capture.id) + '/pcap',
          token ? { token: token } : {});
        download.setAttribute('download', capture.id + '.pcap');
        box.appendChild(download);

        var packetsButton = el('button', 'btn btn-xs', 'Packets');
        packetsButton.type = 'button';
        packetsButton.addEventListener('click', function () { showCapturePackets(capture.id); });
        box.appendChild(packetsButton);
      }
      if (capture.status !== 'running' && capture.status !== 'starting' && capture.status !== 'stopping') {
        var deleteButton = el('button', 'btn btn-xs', 'Delete');
        deleteButton.type = 'button';
        deleteButton.addEventListener('click', function () { deleteCapture(capture.id); });
        box.appendChild(deleteButton);
      }
      actions.appendChild(box);
      row.appendChild(actions);
      if (capture.error) row.title = capture.error;
      body.appendChild(row);
    });

    els.capturesEmpty.classList.toggle('hidden', captures.length > 0);
    els.capturesCount.textContent = String(captures.length);

    if (state.selectedCaptureID && !captures.some(function (c) { return c.id === state.selectedCaptureID; })) {
      hidePackets();
    }
    if (state.view === 'inspector') {
      renderInspectorCaptures();
    }
  }

  function renderPackets() {
    var data = state.capturePackets;
    if (!data) return;
    var body = els.capturePacketsBody;
    clear(body);
    els.capturePacketsTitle.textContent = 'Packets — ' + data.capture.id + ' (' + data.capture.sandbox + ') — showing ' +
      data.packets.length + ' of ' + (data.total || data.packets.length);

    data.packets.forEach(function (packet) {
      var row = document.createElement('tr');
      row.appendChild(el('td', 'num', String(packet.index)));
      row.appendChild(el('td', 'dim', fmtPacketTime(packet.time)));
      row.appendChild(el('td', null, packetEndpoint(packet.src, packet.src_port)));
      row.appendChild(el('td', null, packetEndpoint(packet.dst, packet.dst_port)));
      row.appendChild(el('td', null, packet.protocol || '—'));
      row.appendChild(el('td', 'num', String(packet.length || 0)));
      row.appendChild(el('td', 'wrap dim', packet.info || ''));
      body.appendChild(row);
    });

    els.capturePacketsEmpty.classList.toggle('hidden', data.packets.length > 0);
    els.capturePacketsPanel.classList.remove('hidden');
  }

  function hidePackets() {
    state.selectedCaptureID = '';
    state.capturePackets = null;
    if (els.capturePacketsPanel) els.capturePacketsPanel.classList.add('hidden');
  }

  function showCaptureMessage(message, kind) {
    if (!els.captureStatus) return;
    if (!message) {
      els.captureStatus.textContent = '';
      els.captureStatus.classList.add('hidden');
      els.captureStatus.classList.remove('is-error', 'is-warning');
      return;
    }
    els.captureStatus.textContent = message;
    els.captureStatus.classList.remove('hidden', 'is-error', 'is-warning');
    if (kind === 'error') els.captureStatus.classList.add('is-error');
    if (kind === 'warning') els.captureStatus.classList.add('is-warning');
  }

  function captureErrorMessage(err) {
    if (err && err.data) {
      if (Array.isArray(err.data.errors) && err.data.errors.length) return err.data.errors.join('; ');
      if (err.data.error) return err.data.error;
    }
    return err && err.message ? err.message : 'capture request failed';
  }

  function setCaptureBusy(button, busy, busyLabel) {
    if (!button) return;
    if (!button.dataset.label) button.dataset.label = button.textContent;
    button.disabled = busy;
    button.textContent = busy ? busyLabel : button.dataset.label;
  }

  function startCaptures() {
    var names = Array.from(state.captureSelection);
    if (names.length === 0) {
      showCaptureMessage('Select at least one running sandbox.', 'error');
      return;
    }
    setCaptureBusy(els.captureStart, true, 'Starting…');
    showCaptureMessage('Starting capture… tcpdump is installed on first use.', '');
    postJSON('/api/captures/start', {
      sandboxes: names,
      filter: els.captureFilter.value.trim(),
      interface: els.captureInterface.value.trim() || 'any',
    }).then(function (data) {
      var errors = (data && data.errors) || [];
      if (errors.length) showCaptureMessage(errors.join('; '), 'error');
      else showCaptureMessage('Capture started.', '');
      setTab('captures');
      return refreshData();
    }).catch(function (err) {
      showCaptureMessage(captureErrorMessage(err), 'error');
      refreshData();
    }).then(function () {
      setCaptureBusy(els.captureStart, false, 'Start capture');
    });
  }

  function stopCapture(id, button) {
    state.captureBusy.add(id);
    setCaptureBusy(button, true, 'Stopping…');
    showCaptureMessage('Stopping capture and downloading pcap…', '');
    postJSON('/api/captures/stop', { ids: [id] }).then(function (data) {
      var errors = (data && data.errors) || [];
      var capture = (data && data.captures && data.captures[0]) || null;
      if (errors.length) showCaptureMessage(errors.join('; '), 'error');
      else if (capture && capture.error) showCaptureMessage(capture.error, 'warning');
      else showCaptureMessage('Capture stopped. Download the pcap or view its packets.', '');
      return refreshData();
    }).catch(function (err) {
      showCaptureMessage(captureErrorMessage(err), 'error');
      refreshData();
    }).then(function () {
      state.captureBusy.delete(id);
      setCaptureBusy(button, false, 'Stop');
      refreshData();
    });
  }

  function showCapturePackets(id) {
    showCaptureMessage('Loading packets…', '');
    getJSON('/api/captures/' + encodeURIComponent(id) + '/packets', { limit: 500 }).then(function (data) {
      state.selectedCaptureID = id;
      state.capturePackets = data;
      showCaptureMessage('', '');
      renderPackets();
    }).catch(function (err) {
      showCaptureMessage(captureErrorMessage(err), 'error');
    });
  }

  function deleteCapture(id) {
    if (!window.confirm('Delete capture ' + id + ' and its pcap?')) return;
    authFetch('/api/captures/' + encodeURIComponent(id), {}, { method: 'DELETE' }).then(function (response) {
      if (!response.ok) {
        return response.json().catch(function () { return {}; }).then(function (data) {
          throw new Error((data && data.error) || ('HTTP ' + response.status));
        });
      }
      if (state.selectedCaptureID === id) hidePackets();
      showCaptureMessage('Capture deleted.', '');
      return refreshData();
    }).catch(function (err) {
      showCaptureMessage(captureErrorMessage(err), 'error');
    });
  }

  // ---- Packet inspector view -------------------------------------------

  function completedCaptures() {
    return (state.captures || []).filter(function (capture) {
      return capture.status === 'completed' && capture.size > 0;
    });
  }

  function setView(view) {
    state.view = view;
    var inspector = view === 'inspector';
    document.body.classList.toggle('inspector-mode', inspector);
    els.overviewView.classList.toggle('hidden', inspector);
    els.inspectorView.classList.toggle('hidden', !inspector);
    els.viewOverview.setAttribute('aria-pressed', inspector ? 'false' : 'true');
    els.viewInspector.setAttribute('aria-pressed', inspector ? 'true' : 'false');
    if (inspector) renderInspectorCaptures();
  }

  function openInspector(captureID) {
    if (captureID && captureID !== state.inspectorCaptureID) {
      state.inspectorFilter = '';
      state.inspectorSelected = 0;
    }
    if (captureID) state.inspectorCaptureID = captureID;
    setView('inspector');

    var captures = completedCaptures();
    if (!state.inspectorCaptureID && captures.length) {
      state.inspectorCaptureID = captures[0].id;
    }
    renderInspectorCaptures();
    if (els.inspectorFilter) els.inspectorFilter.value = state.inspectorFilter;
    loadInspectorPackets();
  }

  function clearInspector() {
    state.inspectorPackets = [];
    state.inspectorTotal = 0;
    state.inspectorMatched = 0;
    state.inspectorSelected = 0;
    state.inspectorDetail = null;
    state.inspectorLoadedFor = '';
    state.inspectorRequest++;
    state.inspectorDetailRequest++;
    if (!els.inspectorPacketsBody) return;
    clear(els.inspectorPacketsBody);
    els.inspectorEmpty.classList.remove('hidden');
    els.inspectorListMeta.textContent = '';
    els.inspectorCount.textContent = '';
    els.inspectorDetailTitle.textContent = 'Packet details';
    els.inspectorDetailMeta.textContent = '';
    els.inspectorDetail.textContent = '';
    els.inspectorDetail.appendChild(el('div', 'detail-empty', 'Select a packet to inspect its headers and bytes.'));
    els.inspectorHex.textContent = '';
    els.inspectorHexMeta.textContent = '';
    setCopyButtons(false);
  }

  function setCopyButtons(enabled) {
    if (!els.copyHex) return;
    els.copyHex.disabled = !enabled;
    els.copyAscii.disabled = !enabled;
    els.copyDetails.disabled = !enabled;
  }

  function renderInspectorSelected(captures) {
    if (!state.inspectorCaptureID) {
      els.inspectorDownload.classList.add('hidden');
      return;
    }
    els.inspectorCapture.value = state.inspectorCaptureID;
    var selected = captures.find(function (capture) { return capture.id === state.inspectorCaptureID; });
    if (!selected) {
      els.inspectorDownload.classList.add('hidden');
      return;
    }
    els.inspectorMeta.textContent = selected.id + ' · ' + selected.sandbox + ' · ' +
      fmtBytes(selected.size) + ' · ' + (selected.packets || 0) + ' packets' +
      (selected.filter ? ' · capture filter: ' + selected.filter : '');
    els.inspectorDownload.href = withParams('/api/captures/' + encodeURIComponent(selected.id) + '/pcap',
      token ? { token: token } : {});
    els.inspectorDownload.setAttribute('download', selected.id + '.pcap');
    els.inspectorDownload.classList.remove('hidden');
  }

  function renderInspectorCaptures() {
    var captures = completedCaptures();
    var signature = captures.map(function (capture) { return capture.id; }).join('|');
    if (signature === state.inspectorCaptureSignature) {
      renderInspectorSelected(captures);
      return;
    }
    state.inspectorCaptureSignature = signature;
    clear(els.inspectorCapture);

    if (captures.length === 0) {
      state.inspectorCaptureSignature = 'none';
      var empty = document.createElement('option');
      empty.value = '';
      empty.textContent = 'No completed captures';
      els.inspectorCapture.appendChild(empty);
      els.inspectorCapture.disabled = true;
      els.inspectorApply.disabled = true;
      els.inspectorClear.disabled = true;
      state.inspectorCaptureID = '';
      els.inspectorMeta.textContent = 'No completed captures. Start one from the Captures tab.';
      els.inspectorDownload.classList.add('hidden');
      clearInspector();
      return;
    }

    els.inspectorCapture.disabled = false;
    els.inspectorApply.disabled = false;
    els.inspectorClear.disabled = false;
    captures.forEach(function (capture) {
      var option = document.createElement('option');
      option.value = capture.id;
      option.textContent = capture.id + ' — ' + capture.sandbox + ' — ' + (capture.packets || 0) + ' pkts' +
        (capture.filter ? ' — ' + capture.filter : '');
      els.inspectorCapture.appendChild(option);
    });

    if (!captures.some(function (capture) { return capture.id === state.inspectorCaptureID; })) {
      state.inspectorCaptureID = captures[0].id;
      state.inspectorSelected = 0;
      state.inspectorFilter = '';
      els.inspectorFilter.value = '';
    }
    renderInspectorSelected(captures);
    if (state.view === 'inspector' && state.inspectorCaptureID &&
      state.inspectorLoadedFor !== state.inspectorCaptureID) {
      loadInspectorPackets();
    }
  }

  function loadInspectorPackets() {
    var id = state.inspectorCaptureID;
    if (!id) {
      clearInspector();
      return;
    }
    var request = ++state.inspectorRequest;
    els.inspectorCount.textContent = 'Loading…';
    clearInspectorError();
    var params = { limit: 5000 };
    if (state.inspectorFilter) params.filter = state.inspectorFilter;

    getJSON('/api/captures/' + encodeURIComponent(id) + '/packets', params).then(function (data) {
      if (request !== state.inspectorRequest) return;
      state.inspectorPackets = data.packets || [];
      state.inspectorTotal = data.total || 0;
      state.inspectorMatched = data.matched || 0;
      state.inspectorFilter = data.filter || state.inspectorFilter;
      state.inspectorLoadedFor = id;
      renderInspectorPackets();
    }).catch(function (err) {
      if (request !== state.inspectorRequest) return;
      showInspectorError(err && err.message ? err.message : 'failed to load packets');
      renderInspectorCount();
    });
  }

  function renderInspectorPackets() {
    var body = els.inspectorPacketsBody;
    clear(body);
    var packets = state.inspectorPackets || [];

    packets.forEach(function (packet) {
      var row = document.createElement('tr');
      row.dataset.number = String(packet.index);
      row.appendChild(el('td', 'num', String(packet.index)));
      row.appendChild(el('td', 'dim', fmtPacketTime(packet.time)));
      row.appendChild(el('td', null, packetEndpoint(packet.src, packet.src_port)));
      row.appendChild(el('td', null, packetEndpoint(packet.dst, packet.dst_port)));
      row.appendChild(el('td', null, packet.protocol || '—'));
      row.appendChild(el('td', 'num', String(packet.length || 0)));
      row.appendChild(el('td', 'wrap dim', packet.info || ''));
      row.addEventListener('click', function () { selectInspectorPacket(packet.index); });
      body.appendChild(row);
    });

    els.inspectorEmpty.classList.toggle('hidden', packets.length > 0);
    renderInspectorCount();

    var selected = state.inspectorSelected;
    if (!packets.some(function (packet) { return packet.index === selected; })) {
      selected = packets.length ? packets[0].index : 0;
    }
    state.inspectorSelected = selected;
    Array.prototype.forEach.call(body.rows, function (row) {
      row.classList.toggle('is-selected', Number(row.dataset.number) === selected);
    });

    if (selected) {
      loadInspectorDetail(selected);
    } else {
      state.inspectorDetail = null;
      els.inspectorDetail.textContent = '';
      els.inspectorDetail.appendChild(el('div', 'detail-empty', 'Select a packet to inspect its headers and bytes.'));
      els.inspectorDetailTitle.textContent = 'Packet details';
      els.inspectorDetailMeta.textContent = '';
      els.inspectorHex.textContent = '';
      els.inspectorHexMeta.textContent = '';
      setCopyButtons(false);
    }
  }

  function renderInspectorCount() {
    var shown = state.inspectorPackets.length;
    var text;
    if (!state.inspectorCaptureID) {
      text = '';
    } else if (state.inspectorFilter) {
      text = state.inspectorMatched + ' matched of ' + state.inspectorTotal + ' · showing ' + shown;
    } else {
      text = state.inspectorTotal + ' packets · showing ' + shown;
    }
    els.inspectorCount.textContent = text;
    els.inspectorListMeta.textContent = state.inspectorTotal ? state.inspectorTotal + ' total' : '';
  }

  function selectInspectorPacket(number) {
    state.inspectorSelected = number;
    Array.prototype.forEach.call(els.inspectorPacketsBody.rows, function (row) {
      row.classList.toggle('is-selected', Number(row.dataset.number) === number);
    });
    loadInspectorDetail(number);
  }

  function loadInspectorDetail(number) {
    var id = state.inspectorCaptureID;
    if (!id || !number) return;
    var request = ++state.inspectorDetailRequest;
    getJSON('/api/captures/' + encodeURIComponent(id) + '/packets/' + number).then(function (detail) {
      if (request !== state.inspectorDetailRequest) return;
      state.inspectorDetail = detail;
      renderInspectorDetail(detail);
    }).catch(function (err) {
      if (request !== state.inspectorDetailRequest) return;
      showInspectorError(err && err.message ? err.message : 'failed to load packet');
    });
  }

  function renderInspectorDetail(detail) {
    var packet = detail.packet || {};
    els.inspectorDetailTitle.textContent = 'Packet #' + (packet.index || '?') + ' details';
    els.inspectorDetailMeta.textContent = fmtPacketTime(packet.time) + ' · ' + (packet.length || 0) + ' bytes';
    clear(els.inspectorDetail);

    var layers = detail.layers || [];
    if (!layers.length) {
      els.inspectorDetail.appendChild(el('div', 'detail-empty', 'No protocol layers decoded.'));
    }
    layers.forEach(function (layer) {
      var node = document.createElement('details');
      node.className = 'detail-layer';
      node.open = true;
      node.appendChild(el('summary', null, layer.name));
      var fields = el('div', 'detail-fields');
      (layer.fields || []).forEach(function (field) {
        var button = document.createElement('button');
        button.type = 'button';
        button.className = 'detail-field';
        button.appendChild(el('span', 'detail-field-name', field.name));
        button.appendChild(el('span', 'detail-field-value', field.value));
        button.addEventListener('click', function () { selectDetailField(button, field); });
        fields.appendChild(button);
      });
      node.appendChild(fields);
      els.inspectorDetail.appendChild(node);
    });

    renderHexDump(detail);
    setCopyButtons(!!detail.hex);
    els.copyDetails.disabled = false;
  }

  function selectDetailField(button, field) {
    Array.prototype.forEach.call(els.inspectorDetail.querySelectorAll('.detail-field'), function (node) {
      node.classList.remove('is-selected');
    });
    button.classList.add('is-selected');
    highlightBytes(field.offset || 0, field.length || 0);
  }

  function renderHexDump(detail) {
    var hex = detail.hex || '';
    var totalBytes = Math.floor(hex.length / 2);
    var maxBytes = Math.min(totalBytes, 8192);
    var container = els.inspectorHex;
    clear(container);

    for (var start = 0; start < maxBytes; start += 16) {
      var line = el('div', 'hex-line');
      line.appendChild(el('span', 'hex-offset', padHex(start)));
      var bytes = el('span', 'hex-bytes');
      var ascii = '';
      for (var i = 0; i < 16 && start + i < maxBytes; i++) {
        var offset = start + i;
        var byteHex = hex.substr(offset * 2, 2).toUpperCase();
        var value = parseInt(byteHex, 16);
        var byteSpan = el('span', 'hex-byte', byteHex);
        byteSpan.dataset.offset = String(offset);
        bytes.appendChild(byteSpan);
        if (i < 15 && start + i + 1 < maxBytes) bytes.appendChild(document.createTextNode(' '));
        ascii += value >= 0x20 && value < 0x7f ? String.fromCharCode(value) : '.';
      }
      line.appendChild(bytes);
      line.appendChild(el('span', 'hex-ascii', ascii));
      container.appendChild(line);
    }
    if (totalBytes > maxBytes) {
      container.appendChild(el('div', 'hex-note', '… browser view truncated; download the pcap for the full frame.'));
    }
    els.inspectorHexMeta.textContent = (detail.packet && detail.packet.captured || totalBytes) + ' bytes' +
      (detail.truncated ? ' (truncated)' : '');
  }

  function padHex(n) {
    var value = n.toString(16).toUpperCase();
    while (value.length < 4) value = '0' + value;
    return value;
  }

  function highlightBytes(offset, length) {
    var bytes = els.inspectorHex.querySelectorAll('.hex-byte');
    var first = null;
    var end = offset + (length || 0);
    Array.prototype.forEach.call(bytes, function (node) {
      var value = Number(node.dataset.offset);
      var inside = length > 0 && value >= offset && value < end;
      node.classList.toggle('hl', inside);
      if (inside && !first) first = node;
    });
    if (first) first.scrollIntoView({ block: 'nearest' });
  }

  function copyText(text, button) {
    if (!text) return;
    var done = function () { flashCopied(button); };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(done).catch(function () {
        fallbackCopy(text);
        done();
      });
    } else {
      fallbackCopy(text);
      done();
    }
  }

  function fallbackCopy(text) {
    var area = document.createElement('textarea');
    area.className = 'copy-source';
    area.value = text;
    area.setAttribute('readonly', '');
    document.body.appendChild(area);
    area.select();
    try { document.execCommand('copy'); } catch (err) { /* clipboard unavailable */ }
    document.body.removeChild(area);
  }

  function flashCopied(button) {
    if (!button) return;
    if (!button.dataset.originalTitle) {
      button.dataset.originalTitle = button.getAttribute('title') || '';
    }
    button.classList.add('is-copied');
    button.setAttribute('title', 'Copied');
    window.setTimeout(function () {
      button.classList.remove('is-copied');
      button.setAttribute('title', button.dataset.originalTitle);
    }, 1200);
  }

  function copyHexBytes() {
    var detail = state.inspectorDetail;
    if (!detail || !detail.hex) return;
    copyText(detail.hex.toUpperCase(), els.copyHex);
  }

  function decodedBytesText() {
    var detail = state.inspectorDetail;
    if (!detail || !detail.hex) return '';
    var hex = detail.hex;
    var total = Math.floor(hex.length / 2);
    var lines = [];
    for (var start = 0; start < total; start += 16) {
      var line = '';
      for (var i = 0; i < 16 && start + i < total; i++) {
        var value = parseInt(hex.substr((start + i) * 2, 2), 16);
        line += value >= 0x20 && value < 0x7f ? String.fromCharCode(value) : '.';
      }
      lines.push(line);
    }
    return lines.join('\n');
  }

  function copyDecodedBytes() {
    copyText(decodedBytesText(), els.copyAscii);
  }

  function packetDetailsText() {
    var detail = state.inspectorDetail;
    if (!detail) return '';
    var packet = detail.packet || {};
    var lines = [];
    lines.push('Packet #' + (packet.index || '?') + '  ' + fmtPacketTime(packet.time) + '  ' +
      (packet.length || 0) + ' bytes');
    if (packet.src || packet.dst) {
      lines.push(packetEndpoint(packet.src, packet.src_port) + ' -> ' +
        packetEndpoint(packet.dst, packet.dst_port) + '  ' + (packet.protocol || '') +
        '  ' + (packet.info || ''));
    }
    (detail.layers || []).forEach(function (layer) {
      lines.push('');
      lines.push(layer.name);
      (layer.fields || []).forEach(function (field) {
        lines.push('  ' + field.name + ': ' + field.value);
      });
    });
    return lines.join('\n');
  }

  function copyPacketDetails() {
    copyText(packetDetailsText(), els.copyDetails);
  }

  function showInspectorError(message) {
    els.inspectorFilterError.textContent = message;
    els.inspectorFilterError.classList.remove('hidden');
  }

  function clearInspectorError() {
    els.inspectorFilterError.textContent = '';
    els.inspectorFilterError.classList.add('hidden');
  }

  function applyInspectorFilter() {
    state.inspectorFilter = els.inspectorFilter.value.trim();
    state.inspectorSelected = 0;
    loadInspectorPackets();
  }

  function clearInspectorFilter() {
    state.inspectorFilter = '';
    state.inspectorSelected = 0;
    els.inspectorFilter.value = '';
    clearInspectorError();
    loadInspectorPackets();
  }

  function renderAll() {
    renderSidebar();
    renderKPIs();
    renderFlows();
    renderHosts();
    renderCaptures();
  }

  // ---- Rendering: live log ---------------------------------------------

  function appendLog(event) {
    var log = els.log;
    var placeholder = log.querySelector('.log-empty');
    if (placeholder) placeholder.remove();

    var line = el('div', 'log-line');
    var kind = event.kind || 'event';

    line.appendChild(el('span', 'log-time', fmtTime(event.time)));

    var sandbox = el('span', 'log-sandbox', event.sandbox || '—');
    sandbox.title = event.sandbox || '';
    line.appendChild(sandbox);

    var kindCell = el('span', 'log-kind');
    kindCell.appendChild(kindChip(event));
    line.appendChild(kindCell);

    var body = el('span', 'log-body');
    fillLogBody(body, event);
    line.appendChild(body);

    if (kind === 'snapshot') line.classList.add('is-quiet');
    if (kind === 'error') line.classList.add('is-error');
    if (kind === 'warning') line.classList.add('is-warning');

    log.appendChild(line);
    while (log.children.length > MAX_LOG_LINES) {
      log.removeChild(log.firstChild);
    }

    state.eventCount++;
    els.eventCount.textContent = state.eventCount + (state.eventCount === 1 ? ' event' : ' events');

    if (state.autoscroll) log.scrollTop = log.scrollHeight;
  }

  function kindChip(event) {
    switch (event.kind) {
      case 'flow.open':
      case 'flow.accept':
      case 'flow.listen':
        return dirChip(event.flow && event.flow.direction ? event.flow.direction : 'outbound');
      case 'flow.state': return chip('STATE', 'chip-host');
      case 'flow.close': return chip('CLOSE', 'chip-host');
      case 'host.allowed': return chip('ALLOW', 'chip-allowed');
      case 'host.blocked': return chip('BLOCK', 'chip-blocked');
      case 'snapshot': return chip('SNAP', 'chip-host');
      case 'warning': return chip('WARN', 'chip-warning');
      case 'error': return chip('ERROR', 'chip-error');
      default: return chip(String(event.kind || 'EVENT').toUpperCase(), 'chip-host');
    }
  }

  function fillLogBody(body, event) {
    if (event.flow) {
      fillFlowBody(body, event);
      return;
    }
    if (event.host) {
      fillHostBody(body, event);
      return;
    }
    body.appendChild(el('span', null, event.message || ''));
  }

  function fillFlowBody(body, event) {
    var flow = event.flow;

    if (flow.direction === 'listen') {
      body.appendChild(el('span', 'peer', fmtEndpoint(flow.local)));
    } else if (flow.direction === 'inbound') {
      body.appendChild(el('span', 'peer', fmtRemote(flow)));
      body.appendChild(el('span', 'arrow', '→'));
      body.appendChild(el('span', 'peer', fmtEndpoint(flow.local)));
    } else {
      body.appendChild(el('span', 'peer', fmtEndpoint(flow.local)));
      body.appendChild(el('span', 'arrow', '→'));
      body.appendChild(el('span', 'peer', fmtRemote(flow)));
    }

    if (flow.protocol) {
      body.appendChild(document.createTextNode('  '));
      body.appendChild(el('span', 'proc', flow.protocol));
    }
    if (flow.process) {
      body.appendChild(document.createTextNode('  '));
      body.appendChild(el('span', 'proc', flow.process + (flow.pid ? '(' + flow.pid + ')' : '')));
    }
    if (flow.service) {
      body.appendChild(document.createTextNode('  '));
      body.appendChild(el('span', 'note', flow.service));
    }
    if (event.kind === 'flow.close' || flow.bytes_sent || flow.bytes_received) {
      body.appendChild(el('span', 'bytes',
        '  ↑' + fmtBytes(flow.bytes_sent) + ' ↓' + fmtBytes(flow.bytes_received)));
    }
    if (event.message) {
      body.appendChild(el('span', 'note', '  ' + event.message));
    }
    if (event.kind === 'flow.close' && !event.message) {
      body.appendChild(el('span', 'note', '  closed'));
    }
  }

  function fillHostBody(body, event) {
    var host = event.host;
    body.appendChild(el('span', 'peer', host.host));
    body.appendChild(el('span', 'note', '  ' + (host.verdict || 'seen')));
    if (host.proxy_type) body.appendChild(el('span', 'proc', '  ' + host.proxy_type));
    if (host.rule) body.appendChild(el('span', 'note', '  rule=' + host.rule));
    if (host.reason) body.appendChild(el('span', 'note', '  ' + host.reason));
    if (host.delta) body.appendChild(el('span', 'bytes', '  ×' + host.delta));
    if (host.count) body.appendChild(el('span', 'note', ' (' + host.count + ' total)'));
  }

  // ---- SSE stream -------------------------------------------------------

  // "error" is deliberately absent: EventSource uses that event name for
  // connection failures, so inspection errors are handled in the same
  // listener with a data payload check.
  var STREAM_KINDS = [
    'snapshot', 'flow.open', 'flow.accept', 'flow.listen', 'flow.state',
    'flow.close', 'host.allowed', 'host.blocked', 'warning',
  ];

  function handleStreamEvent(message) {
    var event;
    try { event = JSON.parse(message.data); } catch (e) { return; }
    if (message.lastEventId) {
      var seq = Number(message.lastEventId);
      if (seq > state.lastSeq) state.lastSeq = seq;
    } else if (event.seq && event.seq > state.lastSeq) {
      state.lastSeq = event.seq;
    }
    appendLog(event);
    scheduleRefresh();
  }

  // connectStream (re)opens the SSE stream. replay=true asks the server for
  // the recent event history (used on first load and after filter changes, so
  // the console starts with context); replay=false resumes after the last
  // delivered event (used after pausing).
  function connectStream(replay) {
    if (state.stream) {
      state.stream.close();
      state.stream = null;
    }
    if (state.paused) {
      setConn('connecting', 'paused');
      return;
    }

    var params = filterParams();
    if (replay) {
      params.since = '0';
    } else if (state.lastSeq > 0) {
      params.since = String(state.lastSeq);
    }

    var stream;
    try {
      stream = new EventSource(withParams('/api/stream', params));
    } catch (e) {
      setConn('error', 'stream failed');
      return;
    }
    state.stream = stream;
    setConn('connecting', 'connecting');

    stream.addEventListener('open', function () {
      setConn('live', 'live');
    });

    stream.addEventListener('error', function (message) {
      if (message && message.data) {
        // A server-sent inspection error (sandbox CLI failure, parse error,
        // ...), not a transport failure.
        handleStreamEvent(message);
        return;
      }
      // EventSource retries automatically; reflect the state and let it.
      setConn('connecting', 'reconnecting');
    });

    stream.addEventListener('hello', function (message) {
      var data;
      try { data = JSON.parse(message.data); } catch (e) { return; }
      if (data && Array.isArray(data.sandboxes)) {
        state.sandboxes = data.sandboxes;
        renderSidebar();
      }
      if (data && data.policy === false) {
        state.policyEnabled = false;
      }
    });

    STREAM_KINDS.forEach(function (kind) {
      stream.addEventListener(kind, handleStreamEvent);
    });
  }

  var refreshTimer = null;
  function scheduleRefresh() {
    if (refreshTimer) return;
    refreshTimer = window.setTimeout(function () {
      refreshTimer = null;
      refreshData();
    }, 1200);
  }

  // ---- UI events --------------------------------------------------------

  function setDirection(direction) {
    state.direction = direction;
    Array.prototype.forEach.call(els.segButtons, function (button) {
      button.setAttribute('aria-pressed', button.dataset.direction === direction ? 'true' : 'false');
    });
    refreshData();
    clearLog('Waiting for network events…');
    connectStream(true);
  }

  function setTab(tab) {
    state.tab = tab;
    var flows = tab === 'flows';
    var hosts = tab === 'hosts';
    var captures = tab === 'captures';
    els.tabFlows.setAttribute('aria-selected', flows ? 'true' : 'false');
    els.tabHosts.setAttribute('aria-selected', hosts ? 'true' : 'false');
    els.tabCaptures.setAttribute('aria-selected', captures ? 'true' : 'false');
    els.flowsView.classList.toggle('hidden', !flows);
    els.hostsView.classList.toggle('hidden', !hosts);
    els.capturesView.classList.toggle('hidden', !captures);
  }

  function togglePause() {
    state.paused = !state.paused;
    els.pause.setAttribute('aria-pressed', state.paused ? 'true' : 'false');
    els.pause.textContent = state.paused ? 'Resume' : 'Pause';
    if (state.paused) {
      if (state.stream) { state.stream.close(); state.stream = null; }
      setConn('connecting', 'paused');
    } else {
      connectStream(false);
      refreshData();
    }
  }

  function clearLog(message) {
    clear(els.log);
    els.log.appendChild(el('div', 'log-empty', message || 'Waiting for network events…'));
    state.eventCount = 0;
    els.eventCount.textContent = '0 events';
  }

  function init() {
    els = {
      connState: document.getElementById('conn-state'),
      connLabel: document.getElementById('conn-label'),
      endpoint: document.getElementById('endpoint'),
      sandboxList: document.getElementById('sandbox-list'),
      policyNote: document.getElementById('policy-note'),
      overviewView: document.getElementById('overview-view'),
      inspectorView: document.getElementById('inspector-view'),
      viewOverview: document.getElementById('view-overview'),
      viewInspector: document.getElementById('view-inspector'),
      inspectorBack: document.getElementById('inspector-back'),
      inspectorCaptures: document.getElementById('inspector-captures'),
      inspectorDownload: document.getElementById('inspector-download'),
      inspectorMeta: document.getElementById('inspector-meta'),
      inspectorCapture: document.getElementById('inspector-capture'),
      inspectorFilter: document.getElementById('inspector-filter'),
      inspectorApply: document.getElementById('inspector-apply'),
      inspectorClear: document.getElementById('inspector-clear'),
      inspectorCount: document.getElementById('inspector-count'),
      inspectorFilterError: document.getElementById('inspector-filter-error'),
      inspectorListWrap: document.getElementById('inspector-list-wrap'),
      inspectorListMeta: document.getElementById('inspector-list-meta'),
      inspectorPacketsBody: document.getElementById('inspector-packets-body'),
      inspectorEmpty: document.getElementById('inspector-empty'),
      inspectorDetailTitle: document.getElementById('inspector-detail-title'),
      inspectorDetailMeta: document.getElementById('inspector-detail-meta'),
      inspectorDetail: document.getElementById('inspector-detail'),
      inspectorHex: document.getElementById('inspector-hex'),
      inspectorHexMeta: document.getElementById('inspector-hex-meta'),
      copyHex: document.getElementById('copy-hex'),
      copyAscii: document.getElementById('copy-ascii'),
      copyDetails: document.getElementById('copy-details'),
      refresh: document.getElementById('refresh'),
      search: document.getElementById('search'),
      pause: document.getElementById('pause'),
      autoscroll: document.getElementById('autoscroll'),
      clear: document.getElementById('clear'),
      log: document.getElementById('log'),
      eventCount: document.getElementById('event-count'),
      tabFlows: document.getElementById('tab-flows'),
      tabHosts: document.getElementById('tab-hosts'),
      tabCaptures: document.getElementById('tab-captures'),
      flowsView: document.getElementById('flows-view'),
      hostsView: document.getElementById('hosts-view'),
      capturesView: document.getElementById('captures-view'),
      flowsBody: document.getElementById('flows-body'),
      hostsBody: document.getElementById('hosts-body'),
      capturesBody: document.getElementById('captures-body'),
      flowsEmpty: document.getElementById('flows-empty'),
      hostsEmpty: document.getElementById('hosts-empty'),
      capturesEmpty: document.getElementById('captures-empty'),
      flowsCount: document.getElementById('flows-count'),
      hostsCount: document.getElementById('hosts-count'),
      capturesCount: document.getElementById('captures-count'),
      captureSandboxes: document.getElementById('capture-sandboxes'),
      captureFilter: document.getElementById('capture-filter'),
      captureInterface: document.getElementById('capture-interface'),
      captureStart: document.getElementById('capture-start'),
      captureStatus: document.getElementById('capture-status'),
      capturePacketsPanel: document.getElementById('capture-packets-panel'),
      capturePacketsTitle: document.getElementById('capture-packets-title'),
      capturePacketsBody: document.getElementById('capture-packets-body'),
      capturePacketsEmpty: document.getElementById('capture-packets-empty'),
      capturePacketsClose: document.getElementById('capture-packets-close'),
      kpiConnections: document.getElementById('kpi-connections'),
      kpiConnectionsSub: document.getElementById('kpi-connections-sub'),
      kpiInbound: document.getElementById('kpi-inbound'),
      kpiOutbound: document.getElementById('kpi-outbound'),
      kpiSent: document.getElementById('kpi-sent'),
      kpiRecv: document.getElementById('kpi-recv'),
      kpiBlocked: document.getElementById('kpi-blocked'),
      kpiBlockedSub: document.getElementById('kpi-blocked-sub'),
      blockedTile: document.querySelector('.stat-alert'),
      segButtons: document.querySelectorAll('.seg button[data-direction]'),
    };

    els.endpoint.textContent = window.location.host;
    els.log.appendChild(el('div', 'log-empty', 'Waiting for network events…'));

    els.refresh.addEventListener('click', function () { refreshData(); });

    var searchTimer = null;
    els.search.addEventListener('input', function () {
      window.clearTimeout(searchTimer);
      searchTimer = window.setTimeout(function () {
        state.query = els.search.value.trim();
        refreshData();
        clearLog('Waiting for network events…');
        connectStream(true);
      }, 250);
    });

    Array.prototype.forEach.call(els.segButtons, function (button) {
      button.addEventListener('click', function () { setDirection(button.dataset.direction || ''); });
    });

    els.pause.addEventListener('click', togglePause);

    els.autoscroll.addEventListener('change', function () {
      state.autoscroll = els.autoscroll.checked;
      if (state.autoscroll) els.log.scrollTop = els.log.scrollHeight;
    });

    els.clear.addEventListener('click', function () {
      clearLog('Log cleared. New events will appear here.');
    });

    els.tabFlows.addEventListener('click', function () { setTab('flows'); });
    els.tabHosts.addEventListener('click', function () { setTab('hosts'); });
    els.tabCaptures.addEventListener('click', function () { setTab('captures'); });
    els.captureStart.addEventListener('click', startCaptures);
    els.capturePacketsClose.addEventListener('click', hidePackets);

    els.viewOverview.addEventListener('click', function () { setView('overview'); });
    els.viewInspector.addEventListener('click', function () { openInspector(state.inspectorCaptureID || ''); });
    els.inspectorBack.addEventListener('click', function () { setView('overview'); });
    els.inspectorCaptures.addEventListener('click', function () {
      setView('overview');
      setTab('captures');
    });
    els.inspectorApply.addEventListener('click', applyInspectorFilter);
    els.inspectorClear.addEventListener('click', clearInspectorFilter);
    els.copyHex.addEventListener('click', copyHexBytes);
    els.copyAscii.addEventListener('click', copyDecodedBytes);
    els.copyDetails.addEventListener('click', copyPacketDetails);
    els.inspectorFilter.addEventListener('keydown', function (event) {
      if (event.key === 'Enter') {
        event.preventDefault();
        applyInspectorFilter();
      }
    });
    els.inspectorCapture.addEventListener('change', function () {
      state.inspectorCaptureID = els.inspectorCapture.value;
      state.inspectorFilter = '';
      state.inspectorSelected = 0;
      els.inspectorFilter.value = '';
      clearInspectorError();
      loadInspectorPackets();
    });
    els.inspectorListWrap.addEventListener('keydown', function (event) {
      if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
      var packets = state.inspectorPackets;
      if (!packets.length) return;
      var current = packets.findIndex(function (packet) { return packet.index === state.inspectorSelected; });
      if (current < 0) current = 0;
      var next = event.key === 'ArrowDown' ? Math.min(current + 1, packets.length - 1) : Math.max(current - 1, 0);
      event.preventDefault();
      selectInspectorPacket(packets[next].index);
      var row = els.inspectorPacketsBody.querySelector('tr[data-number="' + packets[next].index + '"]');
      if (row) row.scrollIntoView({ block: 'nearest' });
    });
    els.inspectorDetail.appendChild(el('div', 'detail-empty', 'Select a packet to inspect its headers and bytes.'));

    refreshData();
    connectStream(true);

    window.setInterval(function () {
      if (document.hidden) return;
      refreshData();
    }, REFRESH_MS);
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
