// Times in the reader's own time zone and language.
//
// The server writes each time as <time datetime="…" data-when="short|full">
// with a UTC text inside for a browser that runs no script. Here the text
// is replaced: "short" (lists) is the time for today, the day for this
// year and the full date before that; "full" (the open message) is the
// whole date and time. The tooltip always has the whole of it, zone named.

(function() {
  'use strict';

  function fmt(options) {
    try { return new Intl.DateTimeFormat(undefined, options); } catch (e) { return null; }
  }
  var timeOnly = fmt({ hour: '2-digit', minute: '2-digit' });
  var dayOnly = fmt({ month: 'short', day: 'numeric' });
  var dateOnly = fmt({ year: 'numeric', month: 'short', day: 'numeric' });
  var full = fmt({ weekday: 'short', year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
  var tooltip = fmt({ dateStyle: 'full', timeStyle: 'long' });
  if (!timeOnly || !dayOnly || !dateOnly || !full) return;

  function rewrite(el) {
    var when = new Date(el.getAttribute('datetime'));
    if (isNaN(when.getTime())) return;
    var now = new Date();
    var text;
    if (el.dataset.when === 'full') {
      text = full.format(when);
    } else if (when.toDateString() === now.toDateString()) {
      text = timeOnly.format(when);
    } else if (when.getFullYear() === now.getFullYear()) {
      text = dayOnly.format(when);
    } else {
      text = dateOnly.format(when);
    }
    if (el.textContent !== text) el.textContent = text;
    if (tooltip) el.title = tooltip.format(when);
  }

  function rewriteAll() {
    document.querySelectorAll('time[datetime][data-when]').forEach(rewrite);
  }

  document.addEventListener('DOMContentLoaded', rewriteAll);
  document.addEventListener('htmx:afterSettle', rewriteAll);
  // A page left open overnight: "14:05" becomes yesterday's date.
  window.addEventListener('pageshow', rewriteAll);
  document.addEventListener('visibilitychange', function() { if (!document.hidden) rewriteAll(); });
})();
