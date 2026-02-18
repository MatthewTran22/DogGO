let currentUser = null;

// ── Initialization ──

async function init() {
  const params = new URLSearchParams(window.location.search);
  const token = params.get('token');

  if (token) {
    window.history.replaceState({}, '', '/');
    document.getElementById('login-status').textContent = 'Verifying...';

    try {
      const res = await fetch('/auth/verify?token=' + encodeURIComponent(token));
      if (!res.ok) throw new Error('Token invalid or expired');
    } catch {
      document.getElementById('login-status').textContent = 'Login failed — token invalid or expired';
      return;
    }
  }

  try {
    const res = await fetch('/api/me');
    if (res.ok) {
      currentUser = await res.json();
      showDashboard();
    } else {
      showLogin();
    }
  } catch {
    showLogin();
  }
}

// ── View Switching ──

function showLogin() {
  document.getElementById('login-status').textContent = '';
  document.getElementById('login-view').classList.remove('hidden');
  document.getElementById('dashboard-view').classList.add('hidden');
}

function showDashboard() {
  document.getElementById('login-view').classList.add('hidden');
  document.getElementById('dashboard-view').classList.remove('hidden');

  document.getElementById('dash-user-name').textContent = currentUser.name || 'User';
  const avatar = document.getElementById('dash-avatar');
  if (currentUser.avatar_url) {
    avatar.src = currentUser.avatar_url;
    avatar.style.display = '';
  } else {
    avatar.style.display = 'none';
  }

  const provider = currentUser.provider || 'google';
  document.getElementById('dash-logout').href = '/auth/' + provider + '/logout';

  fetchServers();
}

// ── Server List ──

async function fetchServers() {
  const listEl = document.getElementById('server-list');
  const errorEl = document.getElementById('server-error');
  errorEl.innerHTML = '';
  listEl.innerHTML = '<div class="empty-state"><span class="spinner"></span></div>';

  try {
    const res = await fetch('/api/servers');

    if (res.status === 401) {
      showLogin();
      return;
    }

    if (!res.ok) {
      throw new Error('Server returned ' + res.status);
    }

    const servers = await res.json();

    if (!servers || servers.length === 0) {
      listEl.innerHTML = '<div class="empty-state"><p>No servers yet.</p><p>Add one to get started monitoring.</p></div>';
      return;
    }

    listEl.innerHTML = '';
    servers.forEach(function(s) { listEl.appendChild(renderServerCard(s)); });
  } catch {
    listEl.innerHTML = '';
    errorEl.innerHTML =
      '<div class="error-banner">Could not load servers. The API may still be under development.' +
      '<button onclick="fetchServers()">Retry</button></div>';
  }
}

function renderServerCard(server) {
  const card = document.createElement('div');
  card.className = 'server-card';

  const status = server.status || 'pending';
  const interval = formatInterval(server.interval_sec || 60);
  const lastPing = server.last_ping_at ? timeAgo(server.last_ping_at) : 'never';
  const heartbeatURL = buildHeartbeatURL(server.token);
  const urlID = 'url-' + server.id;

  card.innerHTML =
    '<div class="server-row">' +
      '<span class="status-dot ' + status + '"></span>' +
      '<span class="server-name">' + escapeHTML(server.name) + '</span>' +
      '<span class="status-badge ' + status + '">' + status + '</span>' +
      '<div class="server-meta">' +
        '<span>' + interval + '</span>' +
        '<span>' + lastPing + '</span>' +
      '</div>' +
    '</div>' +
    '<div class="server-url-row">' +
      '<span class="server-url" id="' + urlID + '">' + escapeHTML(heartbeatURL) + '</span>' +
      '<button class="btn-copy" onclick="copyText(\'' + urlID + '\')">Copy</button>' +
    '</div>';

  return card;
}

// ── Add Server Modal ──

function openAddModal() {
  document.getElementById('modal-form').style.display = '';
  document.getElementById('modal-result').style.display = 'none';
  document.getElementById('form-error').classList.remove('show');
  document.getElementById('srv-name').value = '';
  document.getElementById('srv-interval').value = '60';
  document.getElementById('srv-grace').value = '3';
  document.getElementById('srv-email').value = '';
  document.getElementById('btn-create').disabled = false;
  document.getElementById('modal-overlay').classList.add('show');
}

function closeModal() {
  document.getElementById('modal-overlay').classList.remove('show');
}

function onOverlayClick(e) {
  if (e.target === document.getElementById('modal-overlay')) closeModal();
}

async function submitAddServer() {
  const name = document.getElementById('srv-name').value.trim();
  const interval = parseInt(document.getElementById('srv-interval').value, 10);
  const grace = parseInt(document.getElementById('srv-grace').value, 10);
  const email = document.getElementById('srv-email').value.trim();
  const errorEl = document.getElementById('form-error');

  // Client-side validation
  if (!name) return showFormError('Server name is required.');
  if (!interval || interval < 10) return showFormError('Interval must be at least 10 seconds.');
  if (!grace || grace < 1) return showFormError('Grace period must be at least 1.');
  if (!email || !email.includes('@')) return showFormError('A valid email address is required.');

  errorEl.classList.remove('show');
  document.getElementById('btn-create').disabled = true;

  try {
    const res = await fetch('/api/servers', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        name: name,
        interval_sec: interval,
        grace_period: grace,
        notify_email: email
      })
    });

    if (res.status === 401) {
      closeModal();
      showLogin();
      return;
    }

    if (!res.ok) {
      const text = await res.text();
      throw new Error(text || 'Failed to create server');
    }

    const server = await res.json();
    showTokenResult(server);
  } catch (err) {
    showFormError(err.message || 'Could not create server. The API may still be under development.');
    document.getElementById('btn-create').disabled = false;
  }
}

function showFormError(msg) {
  const el = document.getElementById('form-error');
  el.textContent = msg;
  el.classList.add('show');
}

function showTokenResult(server) {
  document.getElementById('modal-form').style.display = 'none';
  document.getElementById('modal-result').style.display = '';

  const heartbeatURL = buildHeartbeatURL(server.token);
  const cronInterval = buildCronSchedule(server.interval_sec || 60);

  document.getElementById('result-title').textContent = 'Server "' + escapeHTML(server.name) + '" created';
  document.getElementById('result-url').textContent = heartbeatURL;
  document.getElementById('result-cron').textContent = cronInterval + ' curl -s ' + heartbeatURL;
}

// ── Utilities ──

function buildHeartbeatURL(token) {
  return window.location.origin + '/api/heartbeat/' + token;
}

function buildCronSchedule(intervalSec) {
  if (intervalSec <= 60) return '* * * * *';
  var minutes = Math.round(intervalSec / 60);
  if (minutes <= 1) return '* * * * *';
  if (minutes < 60) return '*/' + minutes + ' * * * *';
  return '0 * * * *';
}

function formatInterval(sec) {
  if (sec < 60) return sec + 's';
  if (sec < 3600) return Math.round(sec / 60) + 'm';
  return Math.round(sec / 3600) + 'h';
}

function timeAgo(timestamp) {
  var now = Date.now();
  var then = new Date(timestamp).getTime();
  var diff = Math.floor((now - then) / 1000);
  if (diff < 0) return 'just now';
  if (diff < 60) return diff + 's ago';
  if (diff < 3600) return Math.floor(diff / 60) + 'm ago';
  if (diff < 86400) return Math.floor(diff / 3600) + 'h ago';
  return Math.floor(diff / 86400) + 'd ago';
}

function copyText(elementId) {
  var el = document.getElementById(elementId);
  var text = el.textContent || el.innerText;
  navigator.clipboard.writeText(text).then(function() {
    var btn = el.parentElement.querySelector('.btn-copy');
    if (btn) {
      var original = btn.textContent;
      btn.textContent = 'Copied!';
      setTimeout(function() { btn.textContent = original; }, 1500);
    }
  });
}

function escapeHTML(str) {
  var div = document.createElement('div');
  div.appendChild(document.createTextNode(str));
  return div.innerHTML;
}

// ── Start ──
init();
