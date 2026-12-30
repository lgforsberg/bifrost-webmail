// Phones: the sidebar is a drawer opened from the menu button in the top
// bar (templates/layouts/base.html, styles in static/css/layout.css).
// Open, the page behind it is inert and a backdrop covers it; the backdrop,
// the close button, Esc and following a link all close it again. Wider
// screens never see any of this, and widening the window closes it.

(function() {
  'use strict';

  var phone = window.matchMedia('(max-width: 768px)');

  function shell() { return document.querySelector('.app-shell'); }
  function isOpen() { var s = shell(); return !!s && s.classList.contains('nav-open'); }

  function setOpen(open, returnFocus) {
    var s = shell();
    if (!s || open === isOpen()) return;
    s.classList.toggle('nav-open', open);

    var toggle = document.querySelector('[data-nav-toggle]');
    if (toggle) toggle.setAttribute('aria-expanded', String(open));
    var backdrop = document.querySelector('.nav-backdrop');
    if (backdrop) backdrop.hidden = !open;
    var main = document.getElementById('main-content');
    if (main) main.inert = open;
    var bar = document.querySelector('.mobile-bar');
    if (bar) bar.inert = open;

    if (open) {
      var first = document.querySelector('#sidebar .sidebar-close');
      if (first) first.focus();
    } else if (returnFocus && toggle) {
      toggle.focus();
    }
  }

  document.addEventListener('click', function(e) {
    var t = e.target;
    if (!t.closest) return;
    if (t.closest('[data-nav-toggle]')) { setOpen(!isOpen()); return; }
    if (t.closest('[data-nav-close]')) { setOpen(false, true); return; }
    // A link in the drawer navigates away; close it so that coming Back
    // (bfcache) doesn't find it still open.
    if (isOpen() && t.closest('#sidebar a[href]')) setOpen(false);
  });

  // Capture phase, so Esc closes the drawer without also clearing the
  // selection or reaching the keyboard shortcuts.
  window.addEventListener('keydown', function(e) {
    if (e.key === 'Escape' && isOpen()) {
      e.preventDefault();
      e.stopPropagation();
      setOpen(false, true);
    }
  }, true);

  phone.addEventListener('change', function(e) { if (!e.matches) setOpen(false); });
  window.addEventListener('pageshow', function() { setOpen(false); });
})();
