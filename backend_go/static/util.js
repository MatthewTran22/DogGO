// Shared by app.js (dashboard) and monitor.js (per-monitor analytics page).
// Both pages load util.js before their own script via index.html / monitor.html.
// Don't re-inline these into either file — they must stay in one place.

function escapeHTML(str) {
  const div = document.createElement('div');
  div.appendChild(document.createTextNode(str));
  return div.innerHTML;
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
