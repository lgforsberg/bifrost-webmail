// Keyboard shortcuts for Bifrost Webmail
// Vim-inspired navigation, Gmail-compatible where reasonable

(function() {
  'use strict';

  var shortcuts = {
    'c': function() { window.location.href = '/compose'; },
    '/': function(e) {
      e.preventDefault();
      window.location.href = '/search';
    },
    'g i': function() { window.location.href = '/inbox'; },
    'g d': function() { window.location.href = '/drafts'; },
    'g s': function() { window.location.href = '/folder/Sent'; },
    'g a': function() { window.location.href = '/folder/Archive'; },
    'g t': function() { window.location.href = '/folder/Trash'; },
    'g p': function() { window.location.href = '/approvals'; },
    '?': function() { toggleShortcutsHelp(); },
  };

  var msgShortcuts = {
    'r': 'reply',
    'a': 'reply-all',
    'f': 'forward',
    'e': 'archive',
    '#': 'delete',
    'u': 'mark-unread',
  };

  var sequence = '';
  var seqTimer = null;

  function isInputFocused() {
    var el = document.activeElement;
    if (!el) return false;
    var tag = el.tagName.toLowerCase();
    if (tag === 'input' || tag === 'textarea' || tag === 'select') return true;
    if (el.isContentEditable) return true;
    if (el.closest('.tiptap-content')) return true;
    return false;
  }

  document.addEventListener('keydown', function(e) {
    if (isInputFocused()) return;
    if (e.ctrlKey || e.metaKey || e.altKey) return;

    var key = e.key;

    if (seqTimer) {
      clearTimeout(seqTimer);
      seqTimer = null;
    }

    sequence += key;

    if (shortcuts[sequence]) {
      shortcuts[sequence](e);
      sequence = '';
      return;
    }

    var hasPrefix = false;
    for (var k in shortcuts) {
      if (k.indexOf(sequence) === 0 && k !== sequence) {
        hasPrefix = true;
        break;
      }
    }

    if (hasPrefix) {
      seqTimer = setTimeout(function() { sequence = ''; }, 800);
      return;
    }

    // Single-key message actions (only on message view page)
    if (sequence.length === 1 && msgShortcuts[sequence]) {
      var action = msgShortcuts[sequence];
      var btn = document.querySelector('[data-shortcut="' + action + '"]');
      if (btn) {
        btn.click();
        sequence = '';
        return;
      }
    }

    // Navigate message list with j/k
    if (key === 'j' || key === 'k') {
      navigateList(key === 'j' ? 1 : -1);
      sequence = '';
      return;
    }

    if (key === 'Escape') {
      var help = document.getElementById('shortcuts-help');
      if (help && help.style.display !== 'none') {
        help.style.display = 'none';
      }
    }

    sequence = '';
  });

  function navigateList(direction) {
    var rows = document.querySelectorAll('.message-row a, .message-row');
    if (!rows.length) return;

    var current = document.querySelector('.message-row.is-focused') ||
                  document.querySelector('.message-row.is-selected');
    var idx = -1;
    if (current) {
      idx = Array.prototype.indexOf.call(rows, current);
    }

    idx += direction;
    if (idx < 0) idx = 0;
    if (idx >= rows.length) idx = rows.length - 1;

    rows.forEach(function(r) { r.classList.remove('is-focused'); });
    rows[idx].classList.add('is-focused');
    rows[idx].scrollIntoView({ block: 'nearest' });

    // Enter to open
    rows[idx].addEventListener('keydown', function handler(e) {
      if (e.key === 'Enter') {
        var link = rows[idx].querySelector('a');
        if (link) link.click();
        rows[idx].removeEventListener('keydown', handler);
      }
    });
    rows[idx].focus();
  }

  function toggleShortcutsHelp() {
    var existing = document.getElementById('shortcuts-help');
    if (existing) {
      existing.style.display = existing.style.display === 'none' ? 'flex' : 'none';
      return;
    }

    var overlay = document.createElement('div');
    overlay.id = 'shortcuts-help';
    overlay.className = 'shortcuts-overlay';
    overlay.innerHTML = [
      '<div class="shortcuts-dialog">',
      '  <h3>Keyboard Shortcuts</h3>',
      '  <div class="shortcuts-grid">',
      '    <div class="shortcuts-col">',
      '      <h4>Navigation</h4>',
      '      <dl>',
      '        <dt><kbd>g</kbd> <kbd>i</kbd></dt><dd>Go to Inbox</dd>',
      '        <dt><kbd>g</kbd> <kbd>d</kbd></dt><dd>Go to Drafts</dd>',
      '        <dt><kbd>g</kbd> <kbd>s</kbd></dt><dd>Go to Sent</dd>',
      '        <dt><kbd>g</kbd> <kbd>a</kbd></dt><dd>Go to Archive</dd>',
      '        <dt><kbd>g</kbd> <kbd>t</kbd></dt><dd>Go to Trash</dd>',
      '        <dt><kbd>g</kbd> <kbd>p</kbd></dt><dd>Go to Approvals</dd>',
      '        <dt><kbd>c</kbd></dt><dd>Compose</dd>',
      '        <dt><kbd>/</kbd></dt><dd>Search</dd>',
      '      </dl>',
      '    </div>',
      '    <div class="shortcuts-col">',
      '      <h4>Message List</h4>',
      '      <dl>',
      '        <dt><kbd>j</kbd></dt><dd>Next message</dd>',
      '        <dt><kbd>k</kbd></dt><dd>Previous message</dd>',
      '        <dt><kbd>Enter</kbd></dt><dd>Open message</dd>',
      '      </dl>',
      '      <h4>Message Actions</h4>',
      '      <dl>',
      '        <dt><kbd>r</kbd></dt><dd>Reply</dd>',
      '        <dt><kbd>a</kbd></dt><dd>Reply all</dd>',
      '        <dt><kbd>f</kbd></dt><dd>Forward</dd>',
      '        <dt><kbd>e</kbd></dt><dd>Archive</dd>',
      '        <dt><kbd>#</kbd></dt><dd>Delete</dd>',
      '        <dt><kbd>u</kbd></dt><dd>Mark unread</dd>',
      '      </dl>',
      '    </div>',
      '  </div>',
      '  <p class="shortcuts-footer">Press <kbd>?</kbd> to toggle &middot; <kbd>Esc</kbd> to close</p>',
      '</div>',
    ].join('\n');

    overlay.addEventListener('click', function(e) {
      if (e.target === overlay) overlay.style.display = 'none';
    });

    document.body.appendChild(overlay);
  }
})();
