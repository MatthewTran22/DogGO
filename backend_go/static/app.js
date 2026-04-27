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
let appConfig = {};
const POLL_INTERVAL = 10000;

function getCsrfToken() {
  var match = document.cookie.match(new RegExp('(^| )__Host-csrf_token=([^;]+)'));
  return match ? decodeURIComponent(match[2]) : '';
}

// ── Initialization ──

async function init() {
  const params = new URLSearchParams(window.location.search);
  const linked = params.get('linked');
  const linkError = params.get('link_error');
  const returnTo = params.get('return_to');

  if (linked || linkError) {
    window.history.replaceState({}, '', '/');
  }

  try {
    const [meRes, cfgRes] = await Promise.all([
      fetch('/api/me'),
      fetch('/api/config'),
    ]);
    if (cfgRes.ok) appConfig = await cfgRes.json();
    if (meRes.ok) {
      currentUser = await meRes.json();
      var fetchPromise = showDashboard();
      if (returnTo === 'monitors') {
        // User came from the add/edit-monitor modal — re-open it instead
        // of bouncing to the settings modal. fetchServers() runs from
        // showDashboard(); reuse its promise instead of fetching again.
        await reopenPendingMonitorModal(linkError, fetchPromise);
      } else if (linked) {
        openSettingsModal('accounts');
      } else if (linkError === 'provider_taken') {
        openSettingsModal('accounts');
        var errEl = document.getElementById('settings-error');
        errEl.textContent = 'That account is already linked to a different user.';
        errEl.classList.add('show');
      }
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
  if (currentUser.avatar_url && currentUser.avatar_url.startsWith('https://')) {
    avatar.src = currentUser.avatar_url;
    avatar.style.display = '';
  } else {
    avatar.style.display = 'none';
  }

  const provider = currentUser.provider || 'google';
  document.getElementById('dash-logout').onclick = function(e) {
    e.stopPropagation();
    window.location.href = '/auth/' + provider + '/logout';
  };

  document.getElementById('sort-select').value = currentSort;

  currentSearch = '';
  document.getElementById('search-input').value = '';

  return fetchServers();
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
      'rotate-confirm-overlay', 'rotate-overlay', 'quickstart-overlay', 'settings-overlay'];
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
  const newWorkspaceName = s.slack_workspace_name || '';
  const intervalChanged = card.dataset.interval !== newInterval;
  const graceChanged = card.dataset.grace !== newGrace;
  const nameChanged = card.dataset.name !== s.name;
  const pingChanged = card.dataset.lastPing !== newLastPing;
  const workspaceChanged = card.dataset.slackWorkspaceName !== newWorkspaceName;

  // Update data attributes
  card.dataset.interval = newInterval;
  card.dataset.grace = newGrace;
  card.dataset.name = s.name;
  card.dataset.lastPing = newLastPing;
  card.dataset.slackWorkspaceName = newWorkspaceName;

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
    if (intervalChanged || graceChanged || nameChanged || pingChanged || workspaceChanged) {
      const lastPing = s.last_ping_at ? timeAgo(s.last_ping_at) : 'never';
      const interval = formatInterval(s.interval_sec || 60);
      const grace = s.grace_period || 3;
      const created = s.created_at ? formatDate(s.created_at) : '\u2014';
      details.innerHTML =
        '<span class="server-detail-item"><span class="server-detail-label">Interval:</span> ' + escapeHTML(interval) + '</span>' +
        '<span class="server-detail-item"><span class="server-detail-label">Grace:</span> ' + escapeHTML(String(grace)) + ' missed</span>' +
        '<span class="server-detail-item"><span class="server-detail-label">Last ping:</span> <span class="last-ping-value">' + escapeHTML(lastPing) + '</span></span>' +
        '<span class="server-detail-item"><span class="server-detail-label">Created:</span> ' + escapeHTML(created) + '</span>' +
        renderNotifyBadges(s);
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

function renderNotifyBadges(server) {
  var parts = [];
  if (server.notify_slack && server.slack_workspace_name) {
    parts.push('<span class="server-detail-item"><span class="server-detail-label">Slack:</span> ' + escapeHTML(server.slack_workspace_name) + '</span>');
  } else if (server.notify_slack && server.slack_workspace_id) {
    parts.push('<span class="server-detail-item"><span class="server-detail-label">Slack:</span> ' + escapeHTML(server.slack_workspace_id) + '</span>');
  }
  return parts.join('');
}

function renderServerCard(server) {
  const card = document.createElement('div');
  card.className = 'server-card';
  card.dataset.id = server.id;
  card.dataset.name = server.name;
  card.dataset.interval = server.interval_sec || 60;
  card.dataset.grace = server.grace_period || 3;
  var channels = [];
  if (server.notify_email) channels.push('email');
  if (server.notify_discord) channels.push('discord');
  if (server.notify_slack) channels.push('slack');
  card.dataset.channels = JSON.stringify(channels);
  card.dataset.discordChannelId = server.discord_channel_id || '';
  card.dataset.slackChannelId = server.slack_channel_id || '';
  card.dataset.slackWorkspaceId = server.slack_workspace_id || '';
  card.dataset.slackWorkspaceName = server.slack_workspace_name || '';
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
          '<button onclick="openAnalytics(this)">Analytics</button>' +
          '<button onclick="openEditModal(this)">Edit</button>' +
          '<button onclick="rotateKey(this)">Rotate Key</button>' +
          '<button class="danger" onclick="openDeleteModal(this)">Delete</button>' +
        '</div>' +
      '</div>' +
    '</div>' +
    '<div class="server-details">' +
      '<span class="server-detail-item"><span class="server-detail-label">Interval:</span> ' + escapeHTML(interval) + '</span>' +
      '<span class="server-detail-item"><span class="server-detail-label">Grace:</span> ' + escapeHTML(String(grace)) + ' missed</span>' +
      '<span class="server-detail-item"><span class="server-detail-label">Last ping:</span> <span class="last-ping-value">' + escapeHTML(lastPing) + '</span></span>' +
      '<span class="server-detail-item"><span class="server-detail-label">Created:</span> ' + escapeHTML(created) + '</span>' +
      renderNotifyBadges(server) +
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
  discordGuilds = null; // Clear cache so fresh data is fetched.
  slackWorkspaces = null;
  slackChannelsByWorkspace = {};
  setDiscordChannelID('srv', '');
  setSlackWorkspaceID('srv', '');
  setSlackChannelID('srv', '');
  toggleDiscordConfig('srv');
  toggleSlackConfig('srv');

  try {
    var raw = sessionStorage.getItem('wemgo_pending_monitor');
    var stash = raw ? JSON.parse(raw) : null;
    if (stash && stash.channel) {
      var cb = document.getElementById('srv-ch-' + stash.channel);
      if (cb && !cb.checked) {
        cb.checked = true;
        if (stash.channel === 'discord') toggleDiscordConfig('srv');
        if (stash.channel === 'slack') toggleSlackConfig('srv');
      }
      if (stash.name) document.getElementById('srv-name').value = stash.name;
    }
  } catch (e) { /* best-effort */ }

  document.getElementById('btn-create').disabled = false;
  document.getElementById('modal-overlay').classList.add('show');
}

function closeModal() {
  document.getElementById('modal-overlay').classList.remove('show');
  sessionStorage.removeItem('wemgo_pending_monitor');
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
  const discord_channel_id = readDiscordChannelID('srv');
  const slack_channel_id = readSlackChannelID('srv');

  try {
    const res = await fetch('/api/servers', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': getCsrfToken() },
      body: JSON.stringify({
        name: name,
        interval_sec: interval,
        grace_period: grace,
        notify_channels: notify_channels,
        discord_channel_id: discord_channel_id,
        slack_channel_id: slack_channel_id,
        slack_workspace_id: readSlackWorkspaceID('srv')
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
    sessionStorage.removeItem('wemgo_pending_monitor');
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

function openAnalytics(btn) {
  const card = btn.closest('.server-card');
  if (!card) return;
  closeAllMenus();
  window.open('/monitor.html?id=' + encodeURIComponent(card.dataset.id), '_blank', 'noopener');
}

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
    channels: channels,
    discordChannelId: card.dataset.discordChannelId || '',
    slackChannelId: card.dataset.slackChannelId || '',
    slackWorkspaceId: card.dataset.slackWorkspaceId || '',
    slackWorkspaceName: card.dataset.slackWorkspaceName || ''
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
    const res = await fetch('/api/servers/' + pendingDelete.id, { method: 'DELETE', headers: { 'X-CSRF-Token': getCsrfToken() } });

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
    const res = await fetch('/api/servers/' + pendingRotate.id + '/rotate', { method: 'POST', headers: { 'X-CSRF-Token': getCsrfToken() } });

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
  discordGuilds = null; // Clear cache so fresh data is fetched.
  slackWorkspaces = null;
  slackChannelsByWorkspace = {};
  setDiscordChannelID('edit', data.discordChannelId);
  setSlackWorkspaceID('edit', data.slackWorkspaceId);
  setSlackChannelID('edit', data.slackChannelId);
  document.getElementById('edit-error').classList.remove('show');
  document.getElementById('btn-save-edit').disabled = false;
  document.getElementById('edit-overlay').classList.add('show');
}

function closeEditModal() {
  document.getElementById('edit-overlay').classList.remove('show');
  pendingEdit = null;
  sessionStorage.removeItem('wemgo_pending_monitor');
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
    const discord_channel_id = readDiscordChannelID('edit');
    const slack_channel_id = readSlackChannelID('edit');

    const res = await fetch('/api/servers/' + pendingEdit.id, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': getCsrfToken() },
      body: JSON.stringify({
        name: name,
        interval_sec: interval,
        grace_period: grace,
        notify_channels: notify_channels,
        discord_channel_id: discord_channel_id,
        slack_channel_id: slack_channel_id,
        slack_workspace_id: readSlackWorkspaceID('edit')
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
  toggleDiscordConfig(prefix);
  toggleSlackConfig(prefix);
}

let discordGuilds = null; // cached guild+channel data

function toggleDiscordConfig(prefix) {
  const checked = document.getElementById(prefix + '-ch-discord').checked;
  const config = document.getElementById(prefix + '-discord-config');
  if (checked) {
    config.classList.remove('hidden');
    loadDiscordPicker(prefix);
  } else {
    config.classList.add('hidden');
  }
}

async function loadDiscordPicker(prefix) {
  const picker = document.getElementById(prefix + '-discord-picker');
  if (!picker) return;

  // Show loading state.
  picker.innerHTML = '<div class="hint">Loading servers...</div>';

  try {
    if (!discordGuilds) {
      const res = await fetch('/api/discord/channels');
      if (res.status === 403) {
        // No Discord tokens — check if Discord is linked at all.
        picker.innerHTML = '<div class="hint">Connect your Discord account to enable notifications.</div>' +
          '<a href="/auth/discord?return_to=monitors" onclick="stashPendingMonitorEdit(\'discord\')" class="btn-link-provider" style="margin-top: 8px; display: inline-flex;">' +
          '<span class="settings-provider-icon">' + providerIcons.discord + '</span> Connect Discord</a>';
        return;
      }
      if (!res.ok) throw new Error('Failed to fetch');
      discordGuilds = await res.json();
    }
    renderDiscordPicker(prefix, discordGuilds);
  } catch {
    picker.innerHTML = '<div class="hint" style="color: var(--accent-red)">Failed to load Discord servers.</div>';
  }
}

function renderDiscordPicker(prefix, guilds) {
  const picker = document.getElementById(prefix + '-discord-picker');
  if (!guilds || guilds.length === 0) {
    // No servers — show invite button.
    picker.innerHTML = buildInviteButton() +
      '<div class="hint">The bot is not in any servers yet. Add it to a server first, then re-open this dialog.</div>';
    return;
  }

  // Build server select.
  let html = '<select id="' + prefix + '-discord-guild" class="sort-select discord-select" onchange="onGuildChange(\'' + prefix + '\')">' +
    '<option value="">DM me (no channel)</option>';
  for (const gc of guilds) {
    html += '<option value="' + escapeHTML(gc.guild.id) + '">' + escapeHTML(gc.guild.name) + '</option>';
  }
  html += '</select>';

  // Channel select (hidden until guild is picked).
  html += '<select id="' + prefix + '-discord-channel" class="sort-select discord-select hidden">' +
    '<option value="">Select a channel</option></select>';

  // Invite link for adding to more servers.
  html += '<div class="discord-invite-row">' + buildInviteButton() + '</div>';

  picker.innerHTML = html;

  // If there's a pre-selected channel ID, try to select it.
  const currentChannelId = picker.dataset.selectedChannelId || '';
  if (currentChannelId) {
    preselectChannel(prefix, guilds, currentChannelId);
  }
}

function buildInviteButton() {
  if (!appConfig.discord_client_id) return '';
  const url = 'https://discord.com/oauth2/authorize?client_id='
    + encodeURIComponent(appConfig.discord_client_id)
    + '&permissions=2048&integration_type=0&scope=bot';
  return '<a href="' + url + '" target="_blank" rel="noopener noreferrer" class="discord-invite-btn">' +
    '<svg viewBox="0 0 24 24" width="14" height="14"><path fill="currentColor" d="M20.317 4.37a19.791 19.791 0 0 0-4.885-1.515.074.074 0 0 0-.079.037c-.21.375-.444.864-.608 1.25a18.27 18.27 0 0 0-5.487 0 12.64 12.64 0 0 0-.617-1.25.077.077 0 0 0-.079-.037A19.736 19.736 0 0 0 3.677 4.37a.07.07 0 0 0-.032.027C.533 9.046-.32 13.58.099 18.057a.082.082 0 0 0 .031.057 19.9 19.9 0 0 0 5.993 3.03.078.078 0 0 0 .084-.028c.462-.63.874-1.295 1.226-1.994a.076.076 0 0 0-.041-.106 13.107 13.107 0 0 1-1.872-.892.077.077 0 0 1-.008-.128 10.2 10.2 0 0 0 .372-.292.074.074 0 0 1 .077-.01c3.928 1.793 8.18 1.793 12.062 0a.074.074 0 0 1 .078.01c.12.098.246.198.373.292a.077.077 0 0 1-.006.127 12.299 12.299 0 0 1-1.873.892.077.077 0 0 0-.041.107c.36.698.772 1.362 1.225 1.993a.076.076 0 0 0 .084.028 19.839 19.839 0 0 0 6.002-3.03.077.077 0 0 0 .032-.054c.5-5.177-.838-9.674-3.549-13.66a.061.061 0 0 0-.031-.03zM8.02 15.33c-1.183 0-2.157-1.085-2.157-2.419 0-1.333.956-2.419 2.157-2.419 1.21 0 2.176 1.096 2.157 2.42 0 1.333-.956 2.418-2.157 2.418zm7.975 0c-1.183 0-2.157-1.085-2.157-2.419 0-1.333.956-2.419 2.157-2.419 1.21 0 2.176 1.096 2.157 2.42 0 1.333-.946 2.418-2.157 2.418z"/></svg>' +
    'Add Bot to Server</a>';
}

function onGuildChange(prefix) {
  const guildSelect = document.getElementById(prefix + '-discord-guild');
  const channelSelect = document.getElementById(prefix + '-discord-channel');
  const guildId = guildSelect.value;

  if (!guildId) {
    channelSelect.classList.add('hidden');
    channelSelect.value = '';
    return;
  }

  // Find channels for this guild.
  const guild = discordGuilds.find(function(g) { return g.guild.id === guildId; });
  let options = '<option value="">Select a channel</option>';
  if (guild && guild.channels) {
    for (const ch of guild.channels) {
      options += '<option value="' + escapeHTML(ch.id) + '"># ' + escapeHTML(ch.name) + '</option>';
    }
  }
  channelSelect.innerHTML = options;
  channelSelect.classList.remove('hidden');
}

function preselectChannel(prefix, guilds, channelId) {
  // Find which guild owns this channel.
  for (const gc of guilds) {
    for (const ch of gc.channels) {
      if (ch.id === channelId) {
        document.getElementById(prefix + '-discord-guild').value = gc.guild.id;
        onGuildChange(prefix);
        document.getElementById(prefix + '-discord-channel').value = channelId;
        return;
      }
    }
  }
}

function readDiscordChannelID(prefix) {
  const channelSelect = document.getElementById(prefix + '-discord-channel');
  if (!channelSelect) return null;
  const val = channelSelect.value;
  return val || null;
}

function setDiscordChannelID(prefix, channelID) {
  const picker = document.getElementById(prefix + '-discord-picker');
  if (picker) {
    picker.dataset.selectedChannelId = channelID || '';
  }
}

let slackWorkspaces = null; // cached workspace list
let slackChannelsByWorkspace = {}; // cached channels keyed by workspace_id

function toggleSlackConfig(prefix) {
  var checked = document.getElementById(prefix + '-ch-slack').checked;
  var config = document.getElementById(prefix + '-slack-config');
  if (checked) {
    config.classList.remove('hidden');
    loadSlackWorkspaces(prefix);
  } else {
    config.classList.add('hidden');
  }
}

function buildSlackInstallButton() {
  var slackSvg = '<svg viewBox="0 0 24 24" width="14" height="14"><path fill="currentColor" d="M5.042 15.165a2.528 2.528 0 0 1-2.52 2.523A2.528 2.528 0 0 1 0 15.165a2.527 2.527 0 0 1 2.522-2.52h2.52v2.52zm1.271 0a2.527 2.527 0 0 1 2.521-2.52 2.527 2.527 0 0 1 2.521 2.52v6.313A2.528 2.528 0 0 1 8.834 24a2.528 2.528 0 0 1-2.521-2.522v-6.313zM8.834 5.042a2.528 2.528 0 0 1-2.521-2.52A2.528 2.528 0 0 1 8.834 0a2.528 2.528 0 0 1 2.521 2.522v2.52H8.834zm0 1.271a2.528 2.528 0 0 1 2.521 2.521 2.528 2.528 0 0 1-2.521 2.521H2.522A2.528 2.528 0 0 1 0 8.834a2.528 2.528 0 0 1 2.522-2.521h6.312zm10.122 2.521a2.528 2.528 0 0 1 2.522-2.521A2.528 2.528 0 0 1 24 8.834a2.528 2.528 0 0 1-2.522 2.521h-2.522V8.834zm-1.268 0a2.528 2.528 0 0 1-2.523 2.521 2.527 2.527 0 0 1-2.52-2.521V2.522A2.527 2.527 0 0 1 15.165 0a2.528 2.528 0 0 1 2.523 2.522v6.312zm-2.523 10.122a2.528 2.528 0 0 1 2.523 2.522A2.528 2.528 0 0 1 15.165 24a2.527 2.527 0 0 1-2.52-2.522v-2.522h2.52zm0-1.268a2.527 2.527 0 0 1-2.52-2.523 2.526 2.526 0 0 1 2.52-2.52h6.313A2.527 2.527 0 0 1 24 15.165a2.528 2.528 0 0 1-2.522 2.523h-6.313z"/></svg>';
  return '<a href="/api/slack/install?return_to=monitors" onclick="stashPendingMonitorEdit(\'slack\')" class="slack-install-btn">' + slackSvg + 'Add to Slack</a>' +
    '<div class="slack-team-hint">' +
      '<details><summary>Wrong workspace?</summary>' +
        '<div class="slack-team-input-row">' +
          '<input type="text" class="slack-team-input" placeholder="workspace-name.slack.com" />' +
          '<a href="#" class="slack-install-btn" onclick="return slackInstallWithTeam(this);">' + slackSvg + 'Install</a>' +
        '</div>' +
      '</details>' +
    '</div>';
}

function slackInstallWithTeam(el) {
  var input = el.closest('.slack-team-input-row').querySelector('.slack-team-input');
  var val = (input.value || '').trim().toLowerCase();
  // Accept "workspace-name.slack.com" or just "workspace-name" or a team ID like "T12345".
  var team = val.replace(/\.slack\.com\/?$/, '').replace(/^https?:\/\//, '');
  if (!team) { input.focus(); return false; }
  stashPendingMonitorEdit('slack');
  window.location.href = '/api/slack/install?return_to=monitors&team=' + encodeURIComponent(team);
  return false;
}

// reopenPendingMonitorModal re-opens the add or edit monitor modal that the
// user had open before they were sent through the OAuth link flow. The
// in-progress state was saved to sessionStorage by stashPendingMonitorEdit.
async function reopenPendingMonitorModal(linkError, fetchPromise) {
  var raw = sessionStorage.getItem('wemgo_pending_monitor');
  var stash = null;
  try { stash = raw ? JSON.parse(raw) : null; } catch (e) { stash = null; }
  sessionStorage.removeItem('wemgo_pending_monitor');

  // Wait for the initial monitor list fetch kicked off by showDashboard().
  await fetchPromise;

  function showLinkErrorOn(prefix) {
    if (linkError !== 'provider_taken') return;
    var el = document.getElementById(prefix + '-error');
    if (el) {
      el.textContent = 'That account is already linked to a different user.';
      el.classList.add('show');
    }
  }

  var uuidRegex = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
  if (stash && stash.editId && uuidRegex.test(stash.editId)) {
    var card = document.querySelector('.server-card[data-id="' + stash.editId + '"]');
    if (card) {
      var btn = card.querySelector('.kebab-menu-btn') || card;
      openEditModal(btn);
      // Pre-check the channel the user was enabling.
      if (stash.channel) {
        var cb = document.getElementById('edit-ch-' + stash.channel);
        if (cb && !cb.checked) {
          cb.checked = true;
          if (stash.channel === 'discord') toggleDiscordConfig('edit');
          if (stash.channel === 'slack') toggleSlackConfig('edit');
        }
      }
      showLinkErrorOn('edit');
      return;
    }
  }
  // Fall back to the add-service modal.
  openAddModal();
  if (stash && stash.channel) {
    var addCb = document.getElementById('srv-ch-' + stash.channel);
    if (addCb) {
      addCb.checked = true;
      if (stash.channel === 'discord') toggleDiscordConfig('srv');
      if (stash.channel === 'slack') toggleSlackConfig('srv');
    }
  }
  if (stash && stash.name) {
    var nameInput = document.getElementById('srv-name');
    if (nameInput) nameInput.value = stash.name;
  }
  showLinkErrorOn('form');
}

// stashPendingMonitorEdit records the in-progress add/edit-monitor modal
// state in sessionStorage right before navigating to an OAuth flow, so the
// post-link handler in init() can re-open the same modal with the channel
// the user was enabling pre-checked.
function stashPendingMonitorEdit(channel) {
  try {
    var payload = { channel: channel };
    if (pendingEdit && pendingEdit.id) {
      payload.editId = pendingEdit.id;
    } else if (document.getElementById('modal-overlay').classList.contains('show')) {
      payload.add = true;
      payload.name = (document.getElementById('srv-name').value || '').trim();
    }
    sessionStorage.setItem('wemgo_pending_monitor', JSON.stringify(payload));
  } catch (e) { /* best-effort */ }
}

async function loadSlackWorkspaces(prefix) {
  var picker = document.getElementById(prefix + '-slack-picker');
  if (!picker) return;

  picker.innerHTML = '<div class="hint">Loading workspaces...</div>';

  try {
    if (!slackWorkspaces) {
      var res = await fetch('/api/slack/workspaces');
      if (!res.ok) throw new Error('Failed to fetch');
      slackWorkspaces = await res.json();
    }
    renderSlackPicker(prefix, slackWorkspaces);
  } catch (e) {
    picker.innerHTML = '<div class="hint" style="color: var(--accent-red)">Failed to load Slack workspaces.</div>';
  }
}

function renderSlackPicker(prefix, workspaces) {
  var picker = document.getElementById(prefix + '-slack-picker');

  if (!workspaces || workspaces.length === 0) {
    picker.innerHTML = buildSlackInstallButton() +
      '<div class="hint">Install the bot to a Slack workspace first, then re-open this dialog.</div>';
    return;
  }

  // Build workspace select.
  var html = '<select id="' + prefix + '-slack-workspace" class="sort-select slack-select" onchange="onSlackWorkspaceChange(\'' + prefix + '\')">' +
    '<option value="">Select a workspace</option>';
  for (var i = 0; i < workspaces.length; i++) {
    var ws = workspaces[i];
    html += '<option value="' + escapeHTML(ws.team_id) + '">' + escapeHTML(ws.team_name || ws.team_id) + '</option>';
  }
  html += '</select>';

  // Channel select (hidden until workspace is picked).
  html += '<select id="' + prefix + '-slack-channel" class="sort-select slack-select hidden">' +
    '<option value="">Select a channel</option></select>';

  // Always show install button for adding more workspaces.
  html += '<div class="slack-invite-row">' + buildSlackInstallButton() + '</div>';

  picker.innerHTML = html;

  // If there's a pre-selected workspace ID, try to select it.
  var currentWorkspaceId = picker.dataset.selectedWorkspaceId || '';
  if (currentWorkspaceId) {
    var wsSelect = document.getElementById(prefix + '-slack-workspace');
    if (wsSelect) {
      wsSelect.value = currentWorkspaceId;
      onSlackWorkspaceChange(prefix);
    }
  }
}

async function onSlackWorkspaceChange(prefix) {
  var wsSelect = document.getElementById(prefix + '-slack-workspace');
  var channelSelect = document.getElementById(prefix + '-slack-channel');
  var workspaceId = wsSelect.value;

  if (!workspaceId) {
    channelSelect.classList.add('hidden');
    channelSelect.innerHTML = '<option value="">Select a channel</option>';
    return;
  }

  // Show loading state in the channel dropdown.
  channelSelect.innerHTML = '<option value="">Loading channels...</option>';
  channelSelect.classList.remove('hidden');

  try {
    var channels;
    if (slackChannelsByWorkspace[workspaceId]) {
      channels = slackChannelsByWorkspace[workspaceId];
    } else {
      var res = await fetch('/api/slack/channels?workspace_id=' + encodeURIComponent(workspaceId));
      if (!res.ok) throw new Error('Failed to fetch');
      var data = await res.json();
      channels = data.channels || [];
      slackChannelsByWorkspace[workspaceId] = channels;
    }

    var options = '<option value="">Select a channel</option>';
    for (var i = 0; i < channels.length; i++) {
      var ch = channels[i];
      options += '<option value="' + escapeHTML(ch.id) + '"># ' + escapeHTML(ch.name) + '</option>';
    }
    channelSelect.innerHTML = options;

    if (channels.length === 0) {
      channelSelect.innerHTML = '<option value="">No channels found</option>';
    }

    // If there's a pre-selected channel ID, try to select it.
    var picker = document.getElementById(prefix + '-slack-picker');
    var currentChannelId = picker ? picker.dataset.selectedChannelId || '' : '';
    if (currentChannelId) {
      channelSelect.value = currentChannelId;
    }
  } catch (e) {
    channelSelect.innerHTML = '<option value="">Failed to load channels</option>';
  }
}

function readSlackChannelID(prefix) {
  var channelSelect = document.getElementById(prefix + '-slack-channel');
  if (!channelSelect) return null;
  var val = channelSelect.value;
  return val || null;
}

function readSlackWorkspaceID(prefix) {
  var wsSelect = document.getElementById(prefix + '-slack-workspace');
  if (!wsSelect) return null;
  var val = wsSelect.value;
  return val || null;
}

function setSlackChannelID(prefix, channelID) {
  var picker = document.getElementById(prefix + '-slack-picker');
  if (picker) {
    picker.dataset.selectedChannelId = channelID || '';
  }
}

function setSlackWorkspaceID(prefix, workspaceID) {
  var picker = document.getElementById(prefix + '-slack-picker');
  if (picker) {
    picker.dataset.selectedWorkspaceId = workspaceID || '';
  }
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
  const text = el.dataset.fullKey || el.textContent || el.innerText;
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

// ── User Menu ──

function toggleUserMenu(e) {
  e.stopPropagation();
  var menu = document.getElementById('user-menu');
  menu.classList.toggle('show');
}

function closeUserMenu() {
  document.getElementById('user-menu').classList.remove('show');
}

// ── Settings Modal ──

const providerIcons = {
  google: '<svg viewBox="0 0 24 24"><path fill="#4285F4" d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92a5.06 5.06 0 0 1-2.2 3.32v2.77h3.57c2.08-1.92 3.28-4.74 3.28-8.1z"/><path fill="#34A853" d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84C3.99 20.53 7.7 23 12 23z"/><path fill="#FBBC05" d="M5.84 14.09c-.22-.66-.35-1.36-.35-2.09s.13-1.43.35-2.09V7.07H2.18C1.43 8.55 1 10.22 1 12s.43 3.45 1.18 4.93l2.85-2.22.81-.62z"/><path fill="#EA4335" d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1 7.7 1 3.99 3.47 2.18 7.07l3.66 2.84c.87-2.6 3.3-4.53 6.16-4.53z"/></svg>',
  github: '<svg viewBox="0 0 24 24"><path fill="#fff" d="M12 .297c-6.63 0-12 5.373-12 12 0 5.303 3.438 9.8 8.205 11.385.6.113.82-.258.82-.577 0-.285-.01-1.04-.015-2.04-3.338.724-4.042-1.61-4.042-1.61C4.422 18.07 3.633 17.7 3.633 17.7c-1.087-.744.084-.729.084-.729 1.205.084 1.838 1.236 1.838 1.236 1.07 1.835 2.809 1.305 3.495.998.108-.776.417-1.305.76-1.605-2.665-.3-5.466-1.332-5.466-5.93 0-1.31.465-2.38 1.235-3.22-.135-.303-.54-1.523.105-3.176 0 0 1.005-.322 3.3 1.23.96-.267 1.98-.399 3-.405 1.02.006 2.04.138 3 .405 2.28-1.552 3.285-1.23 3.285-1.23.645 1.653.24 2.873.12 3.176.765.84 1.23 1.91 1.23 3.22 0 4.61-2.805 5.625-5.475 5.92.42.36.81 1.096.81 2.22 0 1.606-.015 2.896-.015 3.286 0 .315.21.69.825.57C20.565 22.092 24 17.592 24 12.297c0-6.627-5.373-12-12-12"/></svg>',
  discord: '<svg viewBox="0 0 24 24"><path fill="#5865F2" d="M20.317 4.37a19.791 19.791 0 0 0-4.885-1.515.074.074 0 0 0-.079.037c-.21.375-.444.864-.608 1.25a18.27 18.27 0 0 0-5.487 0 12.64 12.64 0 0 0-.617-1.25.077.077 0 0 0-.079-.037A19.736 19.736 0 0 0 3.677 4.37a.07.07 0 0 0-.032.027C.533 9.046-.32 13.58.099 18.057a.082.082 0 0 0 .031.057 19.9 19.9 0 0 0 5.993 3.03.078.078 0 0 0 .084-.028c.462-.63.874-1.295 1.226-1.994a.076.076 0 0 0-.041-.106 13.107 13.107 0 0 1-1.872-.892.077.077 0 0 1-.008-.128 10.2 10.2 0 0 0 .372-.292.074.074 0 0 1 .077-.01c3.928 1.793 8.18 1.793 12.062 0a.074.074 0 0 1 .078.01c.12.098.246.198.373.292a.077.077 0 0 1-.006.127 12.299 12.299 0 0 1-1.873.892.077.077 0 0 0-.041.107c.36.698.772 1.362 1.225 1.993a.076.076 0 0 0 .084.028 19.839 19.839 0 0 0 6.002-3.03.077.077 0 0 0 .032-.054c.5-5.177-.838-9.674-3.549-13.66a.061.061 0 0 0-.031-.03zM8.02 15.33c-1.183 0-2.157-1.085-2.157-2.419 0-1.333.956-2.419 2.157-2.419 1.21 0 2.176 1.096 2.157 2.42 0 1.333-.956 2.418-2.157 2.418zm7.975 0c-1.183 0-2.157-1.085-2.157-2.419 0-1.333.956-2.419 2.157-2.419 1.21 0 2.176 1.096 2.157 2.42 0 1.333-.946 2.418-2.157 2.418z"/></svg>',
};

const allProviders = ['google', 'github', 'discord'];

var settingsEmail = ''; // Track current email for delete confirmation

async function openSettingsModal(tab) {
  tab = tab || 'profile';
  closeUserMenu();
  document.getElementById('settings-error').classList.remove('show');
  document.getElementById('settings-profile-error').classList.remove('show');
  document.getElementById('settings-profile-success').classList.remove('show');

  document.querySelectorAll('.settings-tab-btn').forEach(function(item) { 
    item.classList.remove('active'); 
  });
  var activeBtn = document.querySelector('.settings-tab-btn[data-tab="' + tab + '"]');
  if (activeBtn) activeBtn.classList.add('active');
  document.querySelectorAll('.settings-tab').forEach(function(panel) { panel.classList.remove('active'); });
  var activePanel = document.querySelector('.settings-tab[data-tab="' + tab + '"]');
  if (activePanel) activePanel.classList.add('active');
  document.getElementById('delete-account-input').value = '';
  document.getElementById('btn-confirm-delete-account').disabled = true;

  document.getElementById('settings-overlay').classList.add('show');
  await Promise.all([loadProfile(), renderSettingsProviders()]);
}

async function loadProfile() {
  try {
    var res = await fetch('/api/user');
    if (!res.ok) throw new Error('Failed to load profile');
    var data = await res.json();
    document.getElementById('settings-name').value = data.name || '';
    document.getElementById('settings-email').value = data.email || '';
    settingsEmail = data.email || '';
  } catch {
    document.getElementById('settings-profile-error').textContent = 'Failed to load profile.';
    document.getElementById('settings-profile-error').classList.add('show');
  }
}

async function saveProfile() {
  var name = document.getElementById('settings-name').value.trim();
  var email = document.getElementById('settings-email').value.trim();
  var errEl = document.getElementById('settings-profile-error');
  var successEl = document.getElementById('settings-profile-success');
  errEl.classList.remove('show');
  successEl.classList.remove('show');

  if (!email) {
    errEl.textContent = 'Email is required.';
    errEl.classList.add('show');
    return;
  }

  var btn = document.getElementById('btn-save-profile');
  btn.disabled = true;
  btn.textContent = 'Saving...';

  try {
    var res = await fetch('/api/user', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': getCsrfToken() },
      body: JSON.stringify({ name: name, email: email }),
    });
    if (!res.ok) {
      var text = await res.text();
      throw new Error(text || 'Failed to save profile');
    }
    var data = await res.json();
    settingsEmail = data.email;
    // Update the dashboard header name.
    document.getElementById('dash-user-name').textContent = data.name || 'User';
    currentUser.name = data.name;
    currentUser.email = data.email;
    successEl.textContent = 'Profile saved.';
    successEl.classList.add('show');
  } catch (err) {
    errEl.textContent = err.message;
    errEl.classList.add('show');
  } finally {
    btn.disabled = false;
    btn.textContent = 'Save';
  }
}

function closeSettingsModal() {
  document.getElementById('settings-overlay').classList.remove('show');
}

function onSettingsOverlayClick(e) {
  if (e.target === document.getElementById('settings-overlay')) closeSettingsModal();
}

async function renderSettingsProviders() {
  const container = document.getElementById('settings-providers');
  const linkContainer = document.getElementById('settings-link-buttons');
  container.innerHTML = '<div class="spinner"></div>';
  linkContainer.innerHTML = '';

  try {
    const res = await fetch('/api/user/providers');
    if (!res.ok) throw new Error('Failed to load providers');
    const providers = await res.json();

    const linkedSet = new Set(providers.map(function(p) { return p.provider; }));
    const isOnly = providers.length === 1;

    container.innerHTML = '';
    providers.forEach(function(p) {
      var row = document.createElement('div');
      row.className = 'settings-provider-row';
      row.innerHTML =
        '<div class="settings-provider-info">' +
          '<span class="settings-provider-icon">' + (providerIcons[p.provider] || '') + '</span>' +
          '<span class="settings-provider-name">' + escapeHTML(p.provider) + '</span>' +
        '</div>' +
        '<button class="btn-unlink" ' + (isOnly ? 'disabled title="Cannot disconnect your only provider"' : '') +
          ' onclick="confirmUnlinkProvider(\'' + escapeHTML(p.provider) + '\')">Disconnect</button>';
      container.appendChild(row);
    });

    // Show link buttons for unlinked providers
    var unlinked = allProviders.filter(function(p) { return !linkedSet.has(p); });
    if (unlinked.length === 0) {
      document.getElementById('settings-link-section').style.display = 'none';
    } else {
      document.getElementById('settings-link-section').style.display = '';
      unlinked.forEach(function(p) {
        var a = document.createElement('a');
        a.href = '/auth/' + p;
        a.className = 'btn-link-provider';
        a.innerHTML = '<span class="settings-provider-icon">' + (providerIcons[p] || '') + '</span> ' + p.charAt(0).toUpperCase() + p.slice(1);
        linkContainer.appendChild(a);
      });
    }
  } catch {
    container.innerHTML = '<div class="form-error show">Failed to load providers.</div>';
  }
}

function confirmUnlinkProvider(provider) {
  var name = provider.charAt(0).toUpperCase() + provider.slice(1);
  document.getElementById('unlink-provider-name').textContent = name;
  closeSettingsModal();
  document.getElementById('unlink-confirm-overlay').dataset.provider = provider;
  document.getElementById('unlink-confirm-overlay').classList.add('show');
}

function closeUnlinkConfirmModal() {
  document.getElementById('unlink-confirm-overlay').classList.remove('show');
  // Re-show settings on the Accounts tab.
  document.getElementById('settings-overlay').classList.add('show');
}

function onUnlinkConfirmOverlayClick(e) {
  if (e.target === document.getElementById('unlink-confirm-overlay')) closeUnlinkConfirmModal();
}

async function executeUnlink() {
  var provider = document.getElementById('unlink-confirm-overlay').dataset.provider;
  closeUnlinkConfirmModal();
  await unlinkProvider(provider);
}

async function unlinkProvider(provider) {
  var errEl = document.getElementById('settings-error');
  errEl.classList.remove('show');

  try {
    var res = await fetch('/api/user/providers/' + encodeURIComponent(provider), { method: 'DELETE', headers: { 'X-CSRF-Token': getCsrfToken() } });
    if (res.status === 204) {
      // Clear cached data for the unlinked provider.
      if (provider === 'discord') discordGuilds = null;
      if (provider === 'slack') { slackWorkspaces = null; slackChannelsByWorkspace = {}; }
      await renderSettingsProviders();
      return;
    }
    var text = await res.text();
    if (res.status === 409) {
      errEl.textContent = 'Cannot unlink your only provider.';
    } else if (res.status === 404) {
      errEl.textContent = 'Provider is not linked.';
    } else {
      errEl.textContent = text || 'Failed to unlink provider.';
    }
    errEl.classList.add('show');
  } catch {
    errEl.textContent = 'Network error. Please try again.';
    errEl.classList.add('show');
  }
}

// ── Settings Tabs ──

function switchSettingsTab(e, tab) {
  // Update tab buttons (only for profile/accounts — delete has no tab button)
  document.querySelectorAll('.settings-tab-btn').forEach(function(item) {
    item.classList.remove('active');
  });
  if (e && e.currentTarget) {
    e.currentTarget.classList.add('active');
  }

  // Update content panels
  document.querySelectorAll('.settings-tab').forEach(function(panel) {
    panel.classList.remove('active');
  });
  document.querySelector('.settings-tab[data-tab="' + tab + '"]').classList.add('active');

  // Reset delete tab state when switching away
  if (tab !== 'delete') {
    document.getElementById('delete-account-input').value = '';
    document.getElementById('btn-confirm-delete-account').disabled = true;
    document.getElementById('delete-account-error').classList.remove('show');
  } else {
    document.getElementById('delete-account-input').placeholder = settingsEmail;
  }
}

// ── Delete Account ──

function goBackFromDelete() {
  switchSettingsTab(null, 'profile');
  document.querySelector('.settings-tab-btn[data-tab="profile"]').classList.add('active');
}

function validateDeleteAccountInput() {
  var input = document.getElementById('delete-account-input').value;
  document.getElementById('btn-confirm-delete-account').disabled = (input !== settingsEmail);
}

async function confirmDeleteAccount() {
  var btn = document.getElementById('btn-confirm-delete-account');
  btn.disabled = true;
  btn.textContent = 'Deleting...';

  try {
    var res = await fetch('/api/user', { method: 'DELETE', headers: { 'X-CSRF-Token': getCsrfToken() } });
    if (!res.ok) {
      var text = await res.text();
      throw new Error(text || 'Failed to delete account');
    }
    closeSettingsModal();
    currentUser = null;
    showLogin();
  } catch (err) {
    var errEl = document.getElementById('delete-account-error');
    errEl.textContent = err.message;
    errEl.classList.add('show');
    btn.disabled = false;
    btn.textContent = 'Delete Account';
  }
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
  if (!e.target.closest('.user-pill')) {
    closeUserMenu();
  }
});

// Escape to close modals
document.addEventListener('keydown', function(e) {
  if (e.key === 'Escape') {
    if (document.getElementById('delete-overlay').classList.contains('show')) return closeDeleteModal();
    if (document.getElementById('rotate-confirm-overlay').classList.contains('show')) return closeRotateConfirmModal();
    if (document.getElementById('rotate-overlay').classList.contains('show')) return closeRotateModal();
    if (document.getElementById('edit-overlay').classList.contains('show')) return closeEditModal();
    if (document.getElementById('unlink-confirm-overlay').classList.contains('show')) return closeUnlinkConfirmModal();
    if (document.getElementById('settings-overlay').classList.contains('show')) return closeSettingsModal();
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
