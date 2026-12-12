// Mail view: keep the message list in step with the reading pane.
// See templates/pages/mail.html and static/css/mail-view.css.

(function() {
  'use strict';

  function isReader(el) {
    return el && el.id === 'reader-pane';
  }

  // Mark the clicked row as open and read straight away, before the server
  // answers. Opening a message sets \Seen on the server too.
  document.addEventListener('htmx:beforeRequest', function(e) {
    var row = e.detail.elt;
    if (!isReader(e.detail.target) || !row.classList.contains('message-row')) return;

    document.querySelectorAll('.message-row.is-selected').forEach(function(r) {
      r.classList.remove('is-selected');
      r.removeAttribute('aria-current');
    });
    row.classList.add('is-selected');
    row.setAttribute('aria-current', 'true');
    row.classList.remove('unread');
    var dot = row.querySelector('.unread-dot');
    if (dot) dot.remove();
  });

  // A newly opened message starts at its top, whichever element scrolls:
  // the reader when split, the whole content area when stacked.
  document.addEventListener('htmx:afterSwap', function(e) {
    if (!isReader(e.detail.target)) return;
    e.detail.target.scrollTop = 0;
    var main = document.getElementById('main-content');
    if (main) main.scrollTop = 0;
  });
})();

// Resizable list: drag the separator between the panes, or focus it and use
// the arrow keys. The width lives in --list-width on :root, so it survives
// htmx swapping the mail view, and in localStorage, so base.html restores it
// before first paint. Double-click returns to the default. CSS clamps the
// value, so a width saved on a bigger screen can't crowd out the reader.
(function() {
  'use strict';

  var KEY = 'webmail-list-width';
  var root = document.documentElement;

  function setWidth(px) {
    var w = Math.round(px);
    root.style.setProperty('--list-width', w + 'px');
    try { localStorage.setItem(KEY, w); } catch (e) {}
  }

  function resetWidth() {
    root.style.removeProperty('--list-width');
    try { localStorage.removeItem(KEY); } catch (e) {}
  }

  function listPane(resizer) {
    return resizer.parentElement.querySelector('.list-pane');
  }

  document.addEventListener('pointerdown', function(e) {
    var resizer = e.target.closest && e.target.closest('.pane-resizer');
    if (!resizer || e.button !== 0) return;
    e.preventDefault();

    var view = resizer.parentElement;
    var left = view.getBoundingClientRect().left;
    resizer.setPointerCapture(e.pointerId);
    document.body.classList.add('is-resizing');

    function move(ev) { setWidth(ev.clientX - left); }
    function end() {
      resizer.removeEventListener('pointermove', move);
      resizer.removeEventListener('pointerup', end);
      resizer.removeEventListener('pointercancel', end);
      document.body.classList.remove('is-resizing');
      // Store what CSS actually rendered, not where the pointer let go.
      setWidth(listPane(resizer).getBoundingClientRect().width);
    }
    resizer.addEventListener('pointermove', move);
    resizer.addEventListener('pointerup', end);
    resizer.addEventListener('pointercancel', end);
  });

  document.addEventListener('dblclick', function(e) {
    if (e.target.closest && e.target.closest('.pane-resizer')) resetWidth();
  });

  document.addEventListener('keydown', function(e) {
    var resizer = e.target.closest && e.target.closest('.pane-resizer');
    if (!resizer) return;
    var step = e.shiftKey ? 64 : 16;
    var width = listPane(resizer).getBoundingClientRect().width;
    if (e.key === 'ArrowLeft') setWidth(width - step);
    else if (e.key === 'ArrowRight') setWidth(width + step);
    else if (e.key === 'Home' || e.key === 'Enter') resetWidth();
    else return;
    e.preventDefault();
  });
})();
