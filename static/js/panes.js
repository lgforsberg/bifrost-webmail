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
