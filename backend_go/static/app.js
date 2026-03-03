let currentUser = null;
let pendingDelete = null;
let pendingEdit = null;
let pendingRotate = null;
let currentPage = 1;
let totalServers = 0;
let pollTimer = null;
let currentSort = localStorage.getItem('watchemgo_sort') || 'created';
let currentSearch = '';
let searchDebounce = null;
const POLL_INTERVAL = 10000;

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
  stopPolling();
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

  document.getElementById('sort-select').value = currentSort;

  currentSearch = '';
  document.getElementById('search-input').value = '';

  fetchServers();
}

function onSortChange() {
  currentSort = document.getElementById('sort-select').value;
  localStorage.setItem('watchemgo_sort', currentSort);
  currentPage = 1;
  fetchServers();
}

function onSearchInput() {
  if (searchDebounce) clearTimeout(searchDebounce);
  searchDebounce = setTimeout(function() {
    currentSearch = document.getElementById('search-input').value.trim();
    currentPage = 1;
    fetchServers();
  }, 300);
}

function serverListURL() {
  var url = '/api/servers?page=' + currentPage + '&sort=' + encodeURIComponent(currentSort);
  if (currentSearch) url += '&search=' + encodeURIComponent(currentSearch);
  return url;
}

// ── Polling ──

function startPolling() {
  stopPolling();
  pollTimer = setInterval(function() {
    // Skip poll if any modal or kebab menu is open
    const overlays = ['modal-overlay', 'edit-overlay', 'delete-overlay',
      'rotate-confirm-overlay', 'rotate-overlay', 'quickstart-overlay'];
    for (let i = 0; i < overlays.length; i++) {
      if (document.getElementById(overlays[i]).classList.contains('show')) return;
    }
    if (document.querySelector('.kebab-menu.show')) return;
    pollAndDiff();
  }, POLL_INTERVAL);
}

async function pollAndDiff() {
  try {
    const res = await fetch(serverListURL());
    if (res.status === 401) { stopPolling(); showLogin(); return; }
    if (!res.ok) return;

    const data = await res.json();
    updateMonitorUsage(data);
    const servers = data.servers || [];
    const listEl = document.getElementById('server-list');

    // Build a map of server id → server data from the response
    const serverMap = {};
    servers.forEach(function(s) { serverMap[s.id] = s; });

    // Build a map of existing card id → card element
    const cards = listEl.querySelectorAll('.server-card');
    const cardMap = {};
    cards.forEach(function(card) { cardMap[card.dataset.id] = card; });

    // Remove cards that no longer exist on this page
    cards.forEach(function(card) {
      if (!serverMap[card.dataset.id]) card.remove();
    });

    // Clear empty-state placeholder if servers came back
    const emptyState = listEl.querySelector('.empty-state');
    if (emptyState && servers.length > 0) emptyState.remove();

    // Update existing cards or append new ones
    servers.forEach(function(s) {
      const card = cardMap[s.id];
      if (card) {
        updateCardInPlace(card, s);
      } else {
        listEl.appendChild(renderServerCard(s));
      }
    });

    // Handle empty state
    if (servers.length === 0) {
      if (currentPage > 1) {
        currentPage = Math.max(1, currentPage - 1);
        stopPolling();
        fetchServers();
        return;
      }
      listEl.innerHTML = '<div class="empty-state"><p>No services yet.</p><p>Add one to get started monitoring.</p></div>';
    }

    // Update total and pagination (skip rebuild if unchanged)
    const oldTotal = totalServers;
    totalServers = data.total;
    if (data.total !== oldTotal) {
      const oldPag = document.getElementById('pagination');
      if (oldPag) oldPag.remove();
      renderPagination(data.total, data.page, data.per_page);
    }
  } catch {
    // Silently skip failed polls
  }
}

function updateCardInPlace(card, s) {
  const status = safeStatus(s.status || 'pending');
  const badgeEl = card.querySelector('.status-badge');
  const oldStatus = badgeEl ? badgeEl.textContent : '';

  const newInterval = String(s.interval_sec || 60);
  const newGrace = String(s.grace_period || 3);
  const newLastPing = s.last_ping_at || '';
  const intervalChanged = card.dataset.interval !== newInterval;
  const graceChanged = card.dataset.grace !== newGrace;
  const nameChanged = card.dataset.name !== s.name;
  const pingChanged = card.dataset.lastPing !== newLastPing;

  // Update data attributes
  card.dataset.interval = newInterval;
  card.dataset.grace = newGrace;
  card.dataset.name = s.name;
  card.dataset.lastPing = newLastPing;

  // Update status dot + badge (only if changed)
  if (status !== oldStatus) {
    const dot = card.querySelector('.status-dot');
    if (dot) dot.className = 'status-dot ' + status;
    if (badgeEl) { badgeEl.className = 'status-badge ' + status; badgeEl.textContent = status; }
  }

  // Update name
  if (nameChanged) {
    const nameEl = card.querySelector('.server-name');
    if (nameEl) nameEl.textContent = s.name;
  }

  // Update details row: rebuild fully if structure changed, otherwise just refresh last-ping
  const details = card.querySelector('.server-details');
  if (details) {
    if (intervalChanged || graceChanged || nameChanged || pingChanged) {
      const lastPing = s.last_ping_at ? timeAgo(s.last_ping_at) : 'never';
      const interval = formatInterval(s.interval_sec || 60);
      const grace = s.grace_period || 3;
      const created = s.created_at ? formatDate(s.created_at) : '\u2014';
      details.innerHTML =
        '<span class="server-detail-item"><span class="server-detail-label">Interval:</span> ' + escapeHTML(interval) + '</span>' +
        '<span class="server-detail-item"><span class="server-detail-label">Grace:</span> ' + escapeHTML(String(grace)) + ' missed</span>' +
        '<span class="server-detail-item"><span class="server-detail-label">Last ping:</span> <span class="last-ping-value">' + escapeHTML(lastPing) + '</span></span>' +
        '<span class="server-detail-item"><span class="server-detail-label">Created:</span> ' + escapeHTML(created) + '</span>';
    } else {
      // Only refresh the relative last-ping text (timeAgo changes every poll)
      const pingEl = details.querySelector('.last-ping-value');
      if (pingEl) {
        const freshPing = s.last_ping_at ? timeAgo(s.last_ping_at) : 'never';
        if (pingEl.textContent !== freshPing) pingEl.textContent = freshPing;
      }
    }
  }
}

function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer);
    pollTimer = null;
  }
}

// ── Server List ──

async function fetchServers(page) {
  if (page !== undefined) currentPage = page;
  stopPolling();

  const listEl = document.getElementById('server-list');
  const errorEl = document.getElementById('server-error');

  errorEl.innerHTML = '';
  listEl.innerHTML = '<div class="empty-state"><span class="spinner"></span></div>';

  // Remove existing pagination
  const oldPag = document.getElementById('pagination');
  if (oldPag) oldPag.remove();

  try {
    const res = await fetch(serverListURL());

    if (res.status === 401) {
      stopPolling();
      showLogin();
      return;
    }

    if (!res.ok) {
      throw new Error('Service returned ' + res.status);
    }

    const data = await res.json();
    totalServers = data.total;
    updateMonitorUsage(data);
    const servers = data.servers;

    if (!servers || servers.length === 0) {
      if (currentPage > 1) {
        // User is on a page with no results (e.g. deleted the last item on page 2).
        currentPage = Math.max(1, currentPage - 1);
        fetchServers();
        return;
      }
      listEl.innerHTML = '<div class="empty-state"><p>No services yet.</p><p>Add one to get started monitoring.</p></div>';
      return;
    }

    listEl.innerHTML = '';
    servers.forEach(function(s) { listEl.appendChild(renderServerCard(s)); });

    renderPagination(data.total, data.page, data.per_page);
  } catch {
    listEl.innerHTML = '';
    errorEl.innerHTML =
      '<div class="error-banner">Could not load services. The API may still be under development.' +
      '<button onclick="fetchServers()">Retry</button></div>';
  }
  startPolling();
}

function renderPagination(total, page, perPage) {
  const totalPages = Math.ceil(total / perPage);
  const listEl = document.getElementById('server-list');
  if (totalPages <= 1) {
    listEl.style.minHeight = '';
    return;
  }

  // Lock the list height so pagination doesn't jump when a partial page has fewer items.
  if (!listEl.style.minHeight) {
    listEl.style.minHeight = listEl.offsetHeight + 'px';
  }

  const pag = document.createElement('div');
  pag.id = 'pagination';
  pag.className = 'pagination';

  const prev = document.createElement('button');
  prev.className = 'btn-page';
  prev.textContent = '\u2190 Prev';
  prev.disabled = (page <= 1);
  prev.onclick = function() { fetchServers(page - 1); };

  const info = document.createElement('span');
  info.className = 'page-info';
  info.textContent = 'Page ' + page + ' of ' + totalPages;

  const next = document.createElement('button');
  next.className = 'btn-page';
  next.textContent = 'Next \u2192';
  next.disabled = (page >= totalPages);
  next.onclick = function() { fetchServers(page + 1); };

  pag.appendChild(prev);
  pag.appendChild(info);
  pag.appendChild(next);

  document.getElementById('server-list').after(pag);
}

const VALID_STATUSES = ['active', 'pending', 'down', 'paused'];

function safeStatus(raw) {
  return VALID_STATUSES.indexOf(raw) !== -1 ? raw : 'pending';
}

function renderServerCard(server) {
  const card = document.createElement('div');
  card.className = 'server-card';
  card.dataset.id = server.id;
  card.dataset.name = server.name;
  card.dataset.interval = server.interval_sec || 60;
  card.dataset.grace = server.grace_period || 3;
  card.dataset.channels = JSON.stringify(server.notify_email ? ['email'] : []);
  card.dataset.lastPing = server.last_ping_at || '';

  const status = safeStatus(server.status || 'pending');
  const interval = formatInterval(server.interval_sec || 60);
  const lastPing = server.last_ping_at ? timeAgo(server.last_ping_at) : 'never';
  const grace = server.grace_period || 3;
  const created = server.created_at ? formatDate(server.created_at) : '\u2014';
  card.innerHTML =
    '<div class="server-row">' +
      '<span class="status-dot ' + status + '"></span>' +
      '<span class="server-name">' + escapeHTML(server.name) + '</span>' +
      '<span class="status-badge ' + status + '">' + status + '</span>' +
      '<div class="server-meta"></div>' +
      '<div class="kebab-wrapper">' +
        '<button class="btn-kebab" onclick="toggleMenu(this)">&#8942;</button>' +
        '<div class="kebab-menu">' +
          '<button onclick="openEditModal(this)">Edit</button>' +
          '<button onclick="rotateKey(this)">Rotate Key</button>' +
          '<button class="danger" onclick="openDeleteModal(this)">Delete</button>' +
        '</div>' +
      '</div>' +
    '</div>' +
    '<div class="server-details">' +
      '<span class="server-detail-item"><span class="server-detail-label">Interval:</span> ' + interval + '</span>' +
      '<span class="server-detail-item"><span class="server-detail-label">Grace:</span> ' + grace + ' missed</span>' +
      '<span class="server-detail-item"><span class="server-detail-label">Last ping:</span> <span class="last-ping-value">' + lastPing + '</span></span>' +
      '<span class="server-detail-item"><span class="server-detail-label">Created:</span> ' + created + '</span>' +
    '</div>';

  return card;
}

// ── Add Server Modal ──

function openAddModal() {
  document.getElementById('modal-form').style.display = '';
  document.getElementById('modal-result').style.display = 'none';
  document.getElementById('form-error').classList.remove('show');
  document.getElementById('srv-name').value = '';
  setIntervalInputs('srv-interval', 60);
  document.getElementById('srv-grace').value = '3';
  document.getElementById('srv-ch-email').checked = true;
  document.getElementById('srv-ch-discord').checked = false;
  document.getElementById('srv-ch-slack').checked = false;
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
  const interval = readIntervalInputs('srv-interval');
  const grace = parseInt(document.getElementById('srv-grace').value, 10);
  const errorEl = document.getElementById('form-error');

  // Client-side validation
  if (!name) return showFormError('Service name is required.');
  if (!interval || interval < 10) return showFormError('Total interval must be at least 10 seconds.');
  if (!grace || grace < 1) return showFormError('Grace period must be at least 1.');

  errorEl.classList.remove('show');
  document.getElementById('btn-create').disabled = true;

  const notify_channels = readChannelCheckboxes('srv');

  try {
    const res = await fetch('/api/servers', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        name: name,
        interval_sec: interval,
        grace_period: grace,
        notify_channels: notify_channels
      })
    });

    if (res.status === 401) {
      closeModal();
      showLogin();
      return;
    }

    if (!res.ok) {
      const text = await res.text();
      throw new Error(text || 'Failed to create service');
    }

    const server = await res.json();
    fetchServers(1);
    showTokenResult(server);
  } catch (err) {
    showFormError(err.message || 'Could not create service. The API may still be under development.');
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

  document.getElementById('result-title').textContent = 'Service "' + escapeHTML(server.name) + '" created';
  document.getElementById('result-url').textContent = server.api_key;
}

// ── Kebab Menu ──

function toggleMenu(btn) {
  const menu = btn.nextElementSibling;
  const isOpen = menu.classList.contains('show');
  closeAllMenus();
  if (!isOpen) menu.classList.add('show');
}

function closeAllMenus() {
  document.querySelectorAll('.kebab-menu.show').forEach(function(m) {
    m.classList.remove('show');
  });
}

function getCardData(el) {
  const card = el.closest('.server-card');
  let channels;
  try { channels = JSON.parse(card.dataset.channels); } catch (e) { channels = ['email']; }
  return {
    id: card.dataset.id,
    name: card.dataset.name,
    interval: parseInt(card.dataset.interval, 10),
    grace: parseInt(card.dataset.grace, 10),
    channels: channels
  };
}

// ── Delete Server ──

function openDeleteModal(btn) {
  closeAllMenus();
  const data = getCardData(btn);
  pendingDelete = data;
  document.getElementById('delete-server-name').textContent = data.name;
  document.getElementById('delete-confirm-input').value = '';
  document.getElementById('delete-confirm-input').placeholder = data.name;
  document.getElementById('btn-confirm-delete').disabled = true;
  document.getElementById('delete-error').classList.remove('show');
  document.getElementById('delete-overlay').classList.add('show');
  document.getElementById('delete-confirm-input').focus();
}

function closeDeleteModal() {
  document.getElementById('delete-overlay').classList.remove('show');
  pendingDelete = null;
}

function onDeleteOverlayClick(e) {
  if (e.target === document.getElementById('delete-overlay')) closeDeleteModal();
}

function validateDeleteInput() {
  if (!pendingDelete) return;
  const input = document.getElementById('delete-confirm-input').value;
  document.getElementById('btn-confirm-delete').disabled = (input !== pendingDelete.name);
}

async function confirmDeleteServer() {
  if (!pendingDelete) return;
  const btn = document.getElementById('btn-confirm-delete');
  btn.disabled = true;
  btn.textContent = 'Deleting...';

  try {
    const res = await fetch('/api/servers/' + pendingDelete.id, { method: 'DELETE' });

    if (res.status === 401) {
      closeDeleteModal();
      showLogin();
      return;
    }

    if (!res.ok) {
      const text = await res.text();
      throw new Error(text || 'Failed to delete service');
    }

    closeDeleteModal();
    fetchServers();
  } catch (err) {
    const errorEl = document.getElementById('delete-error');
    errorEl.textContent = err.message;
    errorEl.classList.add('show');
    btn.disabled = false;
    btn.textContent = 'Delete';
  }
}

// ── Rotate Key ──

function rotateKey(btn) {
  closeAllMenus();
  const data = getCardData(btn);
  pendingRotate = data;
  document.getElementById('rotate-confirm-name').textContent = data.name;
  document.getElementById('rotate-confirm-error').classList.remove('show');
  document.getElementById('btn-confirm-rotate').disabled = false;
  document.getElementById('btn-confirm-rotate').textContent = 'Rotate Key';
  document.getElementById('rotate-confirm-overlay').classList.add('show');
}

function closeRotateConfirmModal() {
  document.getElementById('rotate-confirm-overlay').classList.remove('show');
  pendingRotate = null;
}

function onRotateConfirmOverlayClick(e) {
  if (e.target === document.getElementById('rotate-confirm-overlay')) closeRotateConfirmModal();
}

async function confirmRotateKey() {
  if (!pendingRotate) return;
  const btn = document.getElementById('btn-confirm-rotate');
  btn.disabled = true;
  btn.textContent = 'Rotating...';

  try {
    const res = await fetch('/api/servers/' + pendingRotate.id + '/rotate', { method: 'POST' });

    if (res.status === 401) {
      closeRotateConfirmModal();
      showLogin();
      return;
    }

    if (!res.ok) {
      const text = await res.text();
      throw new Error(text || 'Failed to rotate API key');
    }

    const result = await res.json();
    const name = pendingRotate.name;
    closeRotateConfirmModal();

    document.getElementById('rotate-title').textContent =
      'Key rotated for "' + escapeHTML(name) + '"';
    document.getElementById('rotate-key').textContent = result.api_key;
    document.getElementById('rotate-overlay').classList.add('show');
  } catch (err) {
    const errorEl = document.getElementById('rotate-confirm-error');
    errorEl.textContent = err.message;
    errorEl.classList.add('show');
    btn.disabled = false;
    btn.textContent = 'Rotate Key';
  }
}

function closeRotateModal() {
  document.getElementById('rotate-overlay').classList.remove('show');
}

function onRotateOverlayClick(e) {
  if (e.target === document.getElementById('rotate-overlay')) closeRotateModal();
}

// ── Edit Server ──

function openEditModal(btn) {
  closeAllMenus();
  const data = getCardData(btn);
  pendingEdit = data;
  document.getElementById('edit-name').value = data.name;
  setIntervalInputs('edit-interval', data.interval);
  document.getElementById('edit-grace').value = data.grace;
  setChannelCheckboxes('edit', data.channels);
  document.getElementById('edit-error').classList.remove('show');
  document.getElementById('btn-save-edit').disabled = false;
  document.getElementById('edit-overlay').classList.add('show');
}

function closeEditModal() {
  document.getElementById('edit-overlay').classList.remove('show');
  pendingEdit = null;
}

function onEditOverlayClick(e) {
  if (e.target === document.getElementById('edit-overlay')) closeEditModal();
}

async function submitEditServer() {
  if (!pendingEdit) return;

  const name = document.getElementById('edit-name').value.trim();
  const interval = readIntervalInputs('edit-interval');
  const grace = parseInt(document.getElementById('edit-grace').value, 10);
  const errorEl = document.getElementById('edit-error');

  if (!name) return showEditError('Service name is required.');
  if (!interval || interval < 10) return showEditError('Total interval must be at least 10 seconds.');
  if (!grace || grace < 1) return showEditError('Grace period must be at least 1.');

  errorEl.classList.remove('show');
  document.getElementById('btn-save-edit').disabled = true;

  try {
    const notify_channels = readChannelCheckboxes('edit');

    const res = await fetch('/api/servers/' + pendingEdit.id, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        name: name,
        interval_sec: interval,
        grace_period: grace,
        notify_channels: notify_channels
      })
    });

    if (res.status === 401) {
      closeEditModal();
      showLogin();
      return;
    }

    if (!res.ok) {
      const text = await res.text();
      throw new Error(text || 'Failed to update service');
    }

    closeEditModal();
    fetchServers();
  } catch (err) {
    showEditError(err.message || 'Could not update service.');
    document.getElementById('btn-save-edit').disabled = false;
  }
}

function showEditError(msg) {
  const el = document.getElementById('edit-error');
  el.textContent = msg;
  el.classList.add('show');
}

// ── Quick Start Modal ──

function openQuickstartModal() {
  // Reset to cURL tab
  document.querySelectorAll('.quickstart-tab').forEach(function(t) { t.classList.remove('active'); });
  document.querySelectorAll('.quickstart-panel').forEach(function(p) { p.classList.remove('active'); });
  document.querySelector('.quickstart-tab').classList.add('active');
  document.querySelector('.quickstart-panel[data-lang="curl"]').classList.add('active');
  document.getElementById('quickstart-overlay').classList.add('show');
}

function closeQuickstartModal() {
  document.getElementById('quickstart-overlay').classList.remove('show');
}

function onQuickstartOverlayClick(e) {
  if (e.target === document.getElementById('quickstart-overlay')) closeQuickstartModal();
}

function switchQuickstartTab(e, lang) {
  document.querySelectorAll('.quickstart-tab').forEach(function(t) { t.classList.remove('active'); });
  document.querySelectorAll('.quickstart-panel').forEach(function(p) { p.classList.remove('active'); });
  e.currentTarget.classList.add('active');
  document.querySelector('.quickstart-panel[data-lang="' + lang + '"]').classList.add('active');
}

// ── Channel Checkbox Helpers ──

function readChannelCheckboxes(prefix) {
  const channels = [];
  if (document.getElementById(prefix + '-ch-email').checked) channels.push('email');
  if (document.getElementById(prefix + '-ch-discord').checked) channels.push('discord');
  if (document.getElementById(prefix + '-ch-slack').checked) channels.push('slack');
  return channels;
}

function setChannelCheckboxes(prefix, channels) {
  const list = Array.isArray(channels) ? channels : ['email'];
  document.getElementById(prefix + '-ch-email').checked = list.indexOf('email') !== -1;
  document.getElementById(prefix + '-ch-discord').checked = list.indexOf('discord') !== -1;
  document.getElementById(prefix + '-ch-slack').checked = list.indexOf('slack') !== -1;
}

// ── Utilities ──

function secondsToHms(totalSec) {
  const h = Math.floor(totalSec / 3600);
  const m = Math.floor((totalSec % 3600) / 60);
  const s = totalSec % 60;
  return { h: h, m: m, s: s };
}

function hmsToSeconds(h, m, s) {
  return (h * 3600) + (m * 60) + s;
}

function readIntervalInputs(id) {
  const raw = document.getElementById(id).value.trim();
  const parts = raw.split(':');
  let h = 0, m = 0, s = 0;
  if (parts.length === 3) {
    h = parseInt(parts[0], 10) || 0;
    m = parseInt(parts[1], 10) || 0;
    s = parseInt(parts[2], 10) || 0;
  } else if (parts.length === 2) {
    m = parseInt(parts[0], 10) || 0;
    s = parseInt(parts[1], 10) || 0;
  } else if (parts.length === 1) {
    s = parseInt(parts[0], 10) || 0;
  }
  return hmsToSeconds(h, m, s);
}

function setIntervalInputs(id, totalSec) {
  const parts = secondsToHms(totalSec);
  const hh = String(parts.h).padStart(2, '0');
  const mm = String(parts.m).padStart(2, '0');
  const ss = String(parts.s).padStart(2, '0');
  document.getElementById(id).value = hh + ':' + mm + ':' + ss;
}

function setupIntervalMask(id) {
  const input = document.getElementById(id);

  function getDigits() {
    const val = input.value;
    return [val[0], val[1], val[3], val[4], val[6], val[7]];
  }

  function digitsToFormatted(digits) {
    return digits[0] + digits[1] + ':' + digits[2] + digits[3] + ':' + digits[4] + digits[5];
  }

  function ensureFormat() {
    if (!/^\d{2}:\d{2}:\d{2}$/.test(input.value)) {
      input.value = '00:00:00';
    }
  }

  input.addEventListener('keydown', function(e) {
    if (e.key === 'Tab' || e.key === 'Escape' || e.key === 'Enter') return;
    if ((e.ctrlKey || e.metaKey) && (e.key === 'a' || e.key === 'c')) return;
    if ((e.ctrlKey || e.metaKey) && e.key === 'v') return;

    e.preventDefault();
    ensureFormat();

    if (e.key >= '0' && e.key <= '9') {
      // Shift all digits left and insert new digit at rightmost position
      const digits = getDigits();
      digits.shift();
      digits.push(e.key);
      input.value = digitsToFormatted(digits);
      input.setSelectionRange(8, 8);

    } else if (e.key === 'Backspace') {
      // If entire value is selected, clear to 00:00:00
      if (input.selectionStart === 0 && input.selectionEnd === input.value.length) {
        input.value = '00:00:00';
        input.setSelectionRange(8, 8);
        return;
      }
      // Shift all digits right (remove rightmost), insert 0 at left
      const digits = getDigits();
      digits.pop();
      digits.unshift('0');
      input.value = digitsToFormatted(digits);
      input.setSelectionRange(8, 8);

    } else if (e.key === 'Delete') {
      input.value = '00:00:00';
      input.setSelectionRange(8, 8);
    }
  });

  input.addEventListener('paste', function(e) {
    e.preventDefault();
    const pasted = (e.clipboardData || window.clipboardData).getData('text');
    const rawDigits = pasted.replace(/[^0-9]/g, '');
    if (!rawDigits.length) return;

    // Take last 6 digits, pad left with zeros
    const trimmed = rawDigits.slice(-6);
    const digits = ('000000' + trimmed).slice(-6).split('');
    input.value = digitsToFormatted(digits);
    input.setSelectionRange(8, 8);
  });

  input.addEventListener('input', function() { ensureFormat(); });
  input.addEventListener('focus', function() {
    ensureFormat();
    input.setSelectionRange(8, 8);
  });
  input.addEventListener('click', function() {
    input.setSelectionRange(8, 8);
  });
  input.addEventListener('drop', function(e) { e.preventDefault(); });
}

function formatInterval(sec) {
  if (sec <= 0) return '0s';
  const parts = secondsToHms(sec);
  let result = '';
  if (parts.h > 0) result += parts.h + 'h';
  if (parts.m > 0) result += (result ? ' ' : '') + parts.m + 'm';
  if (parts.s > 0) result += (result ? ' ' : '') + parts.s + 's';
  return result || '0s';
}

function formatDate(timestamp) {
  const d = new Date(timestamp);
  const months = ['Jan','Feb','Mar','Apr','May','Jun','Jul','Aug','Sep','Oct','Nov','Dec'];
  return months[d.getMonth()] + ' ' + d.getDate() + ', ' + d.getFullYear();
}

function timeAgo(timestamp) {
  const now = Date.now();
  const then = new Date(timestamp).getTime();
  const diff = Math.floor((now - then) / 1000);
  if (diff < 0) return 'just now';
  if (diff < 60) return diff + 's ago';
  if (diff < 3600) {
    const m = Math.floor(diff / 60);
    const s = diff % 60;
    return s > 0 ? m + 'm ' + s + 's ago' : m + 'm ago';
  }
  if (diff < 86400) {
    const h = Math.floor(diff / 3600);
    const m = Math.floor((diff % 3600) / 60);
    return m > 0 ? h + 'h ' + m + 'm ago' : h + 'h ago';
  }
  const d = Math.floor(diff / 86400);
  const h = Math.floor((diff % 86400) / 3600);
  return h > 0 ? d + 'd ' + h + 'h ago' : d + 'd ago';
}

function updateMonitorUsage(data) {
  const el = document.getElementById('monitor-usage');
  const addBtn = document.getElementById('btn-add-service');
  const count = data.monitor_count;
  el.classList.remove('warn', 'full');
  if (data.monitor_limit == null) {
    el.textContent = count + (count === 1 ? ' monitor' : ' monitors');
    addBtn.disabled = false;
    addBtn.title = '';
  } else {
    const limit = data.monitor_limit;
    el.textContent = count + ' / ' + limit + ' monitors';
    if (count >= limit) {
      el.classList.add('full');
      addBtn.disabled = true;
      addBtn.title = 'Monitor limit reached (' + limit + '/' + limit + ')';
    } else {
      addBtn.disabled = false;
      addBtn.title = '';
      if (count >= limit * 0.8) {
        el.classList.add('warn');
      }
    }
  }
  el.classList.add('show');
}

function copyText(elementId) {
  const el = document.getElementById(elementId);
  const text = el.textContent || el.innerText;
  navigator.clipboard.writeText(text).then(function() {
    const container = el.closest('.code-block, .quickstart-code-block');
    const btn = container ? container.querySelector('.btn-copy') : null;
    if (btn) {
      const original = btn.textContent;
      btn.textContent = 'Copied!';
      setTimeout(function() { btn.textContent = original; }, 1500);
    }
  });
}

function escapeHTML(str) {
  const div = document.createElement('div');
  div.appendChild(document.createTextNode(str));
  return div.innerHTML;
}

// ── Start ──
init();
setupIntervalMask('srv-interval');
setupIntervalMask('edit-interval');

// Close kebab menus on outside click
document.addEventListener('click', function(e) {
  if (!e.target.closest('.kebab-wrapper')) {
    closeAllMenus();
  }
});

// Escape to close modals
document.addEventListener('keydown', function(e) {
  if (e.key === 'Escape') {
    if (document.getElementById('delete-overlay').classList.contains('show')) return closeDeleteModal();
    if (document.getElementById('rotate-confirm-overlay').classList.contains('show')) return closeRotateConfirmModal();
    if (document.getElementById('rotate-overlay').classList.contains('show')) return closeRotateModal();
    if (document.getElementById('edit-overlay').classList.contains('show')) return closeEditModal();
    if (document.getElementById('modal-overlay').classList.contains('show')) return closeModal();
    if (document.getElementById('quickstart-overlay').classList.contains('show')) return closeQuickstartModal();
  }
});

// Enter to submit in form modals
document.getElementById('modal-overlay').addEventListener('keydown', function(e) {
  if (e.key === 'Enter' && !document.getElementById('btn-create').disabled) {
    e.preventDefault();
    submitAddServer();
  }
});

document.getElementById('edit-overlay').addEventListener('keydown', function(e) {
  if (e.key === 'Enter' && !document.getElementById('btn-save-edit').disabled) {
    e.preventDefault();
    submitEditServer();
  }
});

document.getElementById('delete-overlay').addEventListener('keydown', function(e) {
  if (e.key === 'Enter' && !document.getElementById('btn-confirm-delete').disabled) {
    e.preventDefault();
    confirmDeleteServer();
  }
});

// Pause polling when tab is hidden, resume + immediate fetch when visible
document.addEventListener('visibilitychange', function() {
  if (document.hidden) {
    stopPolling();
  } else if (currentUser) {
    pollAndDiff();
    startPolling();
  }
});
