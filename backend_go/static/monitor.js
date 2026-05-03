const params = new URLSearchParams(window.location.search);
const monitorID = params.get('id');

let events = [];
let nextBefore = null;
let nextBeforeID = null;
let loadingMore = false;

function formatDuration(ms) {
  if (ms < 1000) return '<1s';
  const sec = Math.floor(ms / 1000);
  if (sec < 60) return sec + 's';
  const min = Math.floor(sec / 60);
  if (min < 60) return min + 'm ' + (sec % 60) + 's';
  const hr = Math.floor(min / 60);
  if (hr < 24) return hr + 'h ' + (min % 60) + 'm';
  const day = Math.floor(hr / 24);
  return day + 'd ' + (hr % 24) + 'h';
}

function eventLabel(type) {
  if (type === 'first_ping') return 'First ping';
  if (type === 'recovery')   return 'Recovered';
  if (type === 'down')       return 'Down';
  return type;
}

function renderEvents() {
  const container = document.getElementById('events-container');
  if (events.length === 0) {
    container.innerHTML = '<div class="events-empty">No events recorded yet.</div>';
    return;
  }
  const rows = events.map((e, i) => {
    // Walk pairwise newest→older. The "since previous" cell shows the gap
    // between this row and the *next-older* event, or blank for the oldest.
    const next = events[i + 1];
    const since = next
      ? formatDuration(new Date(e.occurred_at).getTime() - new Date(next.occurred_at).getTime())
      : '';
    const abs = new Date(e.occurred_at).toLocaleString();
    return '<tr>' +
      '<td class="col-when"><span title="' + escapeHTML(abs) + '">' + escapeHTML(timeAgo(e.occurred_at)) + '</span></td>' +
      '<td class="col-event"><span class="event-pill ' + escapeHTML(e.event_type) + '">' + escapeHTML(eventLabel(e.event_type)) + '</span></td>' +
      '<td class="col-since">' + escapeHTML(since) + '</td>' +
      '</tr>';
  }).join('');
  container.innerHTML =
    '<table class="events-table">' +
      '<thead><tr><th>When</th><th>Event</th><th>Time since previous</th></tr></thead>' +
      '<tbody>' + rows + '</tbody>' +
    '</table>';
}

function showError(msg) {
  const el = document.getElementById('page-error');
  el.textContent = msg;
  el.style.display = '';
}

async function fetchJSON(url) {
  const res = await fetch(url, { credentials: 'same-origin' });
  if (res.status === 401) {
    window.location.href = '/';
    throw new Error('unauthenticated');
  }
  if (!res.ok) {
    const text = await res.text();
    throw new Error(text || ('HTTP ' + res.status));
  }
  return res.json();
}

async function loadMonitor() {
  try {
    const m = await fetchJSON('/api/servers/' + encodeURIComponent(monitorID));
    document.getElementById('monitor-name').textContent = m.name;
    const badge = document.getElementById('monitor-status');
    badge.textContent = m.status;
    badge.classList.add(m.status);
    document.title = m.name + ' — DogGO';
  } catch (err) {
    document.getElementById('monitor-name').textContent = 'Monitor';
    showError('Could not load monitor: ' + err.message);
  }
}

async function loadEvents(append) {
  try {
    const cursor = (nextBefore && nextBeforeID)
      ? '&before=' + encodeURIComponent(nextBefore) + '&before_id=' + encodeURIComponent(nextBeforeID)
      : '';
    const url = '/api/servers/' + encodeURIComponent(monitorID) + '/events?limit=50' + cursor;
    const data = await fetchJSON(url);
    if (append) {
      events = events.concat(data.events);
    } else {
      events = data.events;
    }
    nextBefore = data.next_before;
    nextBeforeID = data.next_before_id;
    renderEvents();
    const loadMore = document.getElementById('btn-load-more');
    loadMore.style.display = (nextBefore && nextBeforeID) ? '' : 'none';
    loadMore.disabled = false;
  } catch (err) {
    showError('Could not load events: ' + err.message);
  }
}

async function loadMoreEvents() {
  if (loadingMore || !nextBefore) return;
  loadingMore = true;
  document.getElementById('btn-load-more').disabled = true;
  await loadEvents(true);
  loadingMore = false;
}

if (!monitorID) {
  showError('Missing monitor id in URL.');
} else {
  loadMonitor();
  loadEvents(false);
}
