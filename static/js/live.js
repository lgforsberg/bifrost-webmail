// Live updates: how much is unread in the Inbox and how many drafts wait
// for approval, kept current while the page is open.
//
// One stream per page (GET /events, internal/handlers/events.go). The
// server sends "counts" events: { inbox, approvals, uidnext }. The badges in
// the sidebar and the dot on the phone's menu button follow them. uidnext
// grows when mail arrives, so a rise since the last event means new mail,
// and the page says so.
//
// The browser reconnects by itself after a dropped connection. When the
// session has ended the server answers with the login page instead of a
// stream, which the browser treats as final, and the updates stop.

(function() {
  'use strict';

  var counts = null;
  var source = null;

  function badge(id, n) {
    var el = document.getElementById(id);
    if (!el) return;
    el.textContent = n > 0 ? String(n) : '';
    el.style.display = n > 0 ? '' : 'none';
  }

  function show() {
    if (!counts) return;
    badge('badge-inbox', counts.inbox);
    badge('badge-approvals', counts.approvals);
    var dot = document.getElementById('badge-menu');
    if (dot) dot.hidden = !(counts.inbox > 0);
  }

  function onCounts(e) {
    var next;
    try { next = JSON.parse(e.data); } catch (err) { return; }
    var arrived = counts && next.uidnext > counts.uidnext && next.inbox > 0;
    counts = next;
    show();
    if (arrived) {
      document.dispatchEvent(new CustomEvent('webmail:newmail', { detail: next }));
    }
  }

  function connect() {
    // Only pages behind the login have a sidebar to update.
    if (source || !window.EventSource || !document.getElementById('sidebar')) return;
    source = new EventSource('/events');
    source.addEventListener('counts', onCounts);
    source.addEventListener('error', function() {
      // CLOSED means the browser has given up (the session ended, or the
      // server refused). Otherwise it is already reconnecting.
      if (source && source.readyState === 2) source = null;
    });
  }

  document.addEventListener('DOMContentLoaded', connect);
  // The sidebar is redrawn by some navigation; put the numbers back.
  document.addEventListener('htmx:afterSettle', show);
  // A page restored from the back/forward cache has lost its stream.
  window.addEventListener('pageshow', function(e) {
    if (e.persisted) { if (source) source.close(); source = null; connect(); }
  });
  window.addEventListener('pagehide', function() {
    if (source) { source.close(); source = null; }
  });
})();
