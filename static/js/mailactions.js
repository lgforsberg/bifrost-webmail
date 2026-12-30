// Moving mail: selecting rows, dragging them onto a folder, the Move to…
// menu, and Archive and Delete on the open message or on a selection. Every
// one of them ends in POST /messages/move (internal/handlers/move.go); the
// rows that moved leave the list without a page load, and if the open message
// was one of them the next one opens.
//
// Markup it relies on (templates/pages/mail.html, partials/sidebar.html):
//   .inbox-view[data-folder][data-folder-role][data-folder-path]  the folder listed
//   .message-row[data-uid] > .msg-check, .msg-link
//   .selection-bar [data-bulk]                    actions on the selection
//   .message-view[data-folder][data-uid] [data-action]
//   [data-drop-role] / [data-drop-folder]         sidebar drop targets
//   .folder-item[data-folder] [data-folder-action]

(function() {
  'use strict';

  var dragging = null; // { folder, uids } while a drag is under way
  var anchorRow = null; // where a Shift-click range starts
  var menu = null; // the open Move to… menu

  // --- small helpers -------------------------------------------------------

  function csrf() {
    var m = document.querySelector('meta[name="csrf-token"]');
    return m ? m.getAttribute('content') : '';
  }

  function listView() { return document.querySelector('.inbox-view[data-folder]'); }
  function currentFolder() { var v = listView(); return v ? v.dataset.folder : ''; }
  function currentRole() { var v = listView(); return v ? v.dataset.folderRole : ''; }

  function rows() {
    return Array.prototype.slice.call(document.querySelectorAll('.message-list .message-row[data-uid]'));
  }
  function selectedRows() {
    return rows().filter(function(r) { return r.classList.contains('is-checked'); });
  }
  function uidOf(row) { return row.dataset.uid; }
  function rowFor(uid) {
    return document.querySelector('.message-list .message-row[data-uid="' + uid + '"]');
  }

  function isTyping() {
    var el = document.activeElement;
    if (!el) return false;
    var tag = el.tagName.toLowerCase();
    return tag === 'input' && el.type !== 'checkbox' || tag === 'textarea' || tag === 'select' ||
      el.isContentEditable;
  }

  function plural(n, one, many) { return n === 1 ? one : n + ' ' + many; }

  // --- toasts --------------------------------------------------------------

  function toast(message, isError) {
    var region = document.querySelector('.toast-region');
    if (!region) {
      region = document.createElement('div');
      region.className = 'toast-region';
      region.setAttribute('role', 'status');
      region.setAttribute('aria-live', 'polite');
      document.body.appendChild(region);
    }
    var el = document.createElement('div');
    el.className = 'toast' + (isError ? ' toast-error' : '');
    el.textContent = message;
    region.appendChild(el);
    setTimeout(function() {
      el.classList.add('is-leaving');
      setTimeout(function() { el.remove(); }, 200);
    }, isError ? 6000 : 3500);
  }

  // A page that sends the browser elsewhere leaves what it had to say here
  // (Compose: "Message sent", and anything that went less than well). It is
  // shown once, on the page that follows.
  document.addEventListener('DOMContentLoaded', function() {
    var flash = null;
    try {
      flash = JSON.parse(sessionStorage.getItem('webmail-flash') || 'null');
      sessionStorage.removeItem('webmail-flash');
    } catch (err) {}
    if (!flash || !flash.messages) return;
    flash.messages.forEach(function(m, i) { toast(m, flash.warn && i > 0); });
  });

  // Mail arrived while the page was open (static/js/live.js).
  document.addEventListener('webmail:newmail', function() { toast('New mail in the Inbox'); });

  // --- selection -----------------------------------------------------------

  function setChecked(row, on) {
    row.classList.toggle('is-checked', on);
    var box = row.querySelector('.msg-check');
    if (box) box.checked = on;
  }

  function selectRange(toRow) {
    var all = rows();
    var from = anchorRow ? all.indexOf(anchorRow) : -1;
    var to = all.indexOf(toRow);
    if (from < 0 || to < 0) { setChecked(toRow, true); return; }
    var lo = Math.min(from, to), hi = Math.max(from, to);
    for (var i = lo; i <= hi; i++) setChecked(all[i], true);
  }

  function clearSelection() {
    selectedRows().forEach(function(r) { setChecked(r, false); });
    anchorRow = null;
    updateBar();
  }

  function updateBar() {
    var view = listView();
    var bar = document.querySelector('.selection-bar');
    if (!view || !bar) return;
    var n = selectedRows().length;
    bar.hidden = n === 0;
    view.classList.toggle('has-selection', n > 0);
    var count = bar.querySelector('.selection-count');
    if (count) count.textContent = n + ' selected';
  }

  // Checkbox: plain toggle, or a range with Shift.
  document.addEventListener('click', function(e) {
    var box = e.target.closest && e.target.closest('.msg-check');
    if (!box) return;
    var row = box.closest('.message-row');
    if (e.shiftKey && anchorRow && anchorRow !== row) selectRange(row);
  });
  document.addEventListener('change', function(e) {
    if (!e.target.classList || !e.target.classList.contains('msg-check')) return;
    var row = e.target.closest('.message-row');
    setChecked(row, e.target.checked);
    anchorRow = row;
    updateBar();
  });

  // Cmd/Ctrl-click toggles a row and Shift-click extends, as in desktop mail.
  // Capture phase, so htmx never sees the click and the reader stays put.
  document.addEventListener('click', function(e) {
    if (!(e.metaKey || e.ctrlKey || e.shiftKey)) return;
    var link = e.target.closest && e.target.closest('.message-row[data-uid] .msg-link');
    if (!link) return;
    e.preventDefault();
    e.stopPropagation();
    var row = link.closest('.message-row');
    if (e.shiftKey) selectRange(row);
    else setChecked(row, !row.classList.contains('is-checked'));
    anchorRow = row;
    updateBar();
  }, true);

  document.addEventListener('keydown', function(e) {
    if (e.ctrlKey || e.metaKey || e.altKey || isTyping()) return;
    if (e.key === 'Escape') {
      if (menu) { closeMenu(true); e.preventDefault(); return; }
      if (selectedRows().length) { clearSelection(); e.preventDefault(); }
      return;
    }
    if (e.key === 'x') {
      var row = document.querySelector('.message-row.is-focused[data-uid]') ||
        (document.activeElement && document.activeElement.closest &&
         document.activeElement.closest('.message-row[data-uid]')) ||
        document.querySelector('.message-row.is-selected[data-uid]');
      if (!row) return;
      setChecked(row, !row.classList.contains('is-checked'));
      anchorRow = row;
      updateBar();
      e.preventDefault();
    }
  });

  // --- moving --------------------------------------------------------------

  // move files uids from folder in dest, which is {role: 'archive'},
  // {folder: 'Family/Photos'}, or {role: 'trash', permanent: true} to erase
  // what is in Trash already.
  function move(folder, uids, dest) {
    if (!uids.length) return;
    var body = new URLSearchParams();
    body.set('folder', folder);
    body.set('uids', uids.join(','));
    if (dest.role) body.set('role', dest.role);
    else body.set('target', dest.folder);
    // Erasing is asked for in so many words, and only after the person
    // confirmed it; the server refuses to erase without this.
    if (dest.permanent) body.set('permanent', '1');

    var affected = uids.map(rowFor).filter(Boolean);
    affected.forEach(function(r) { r.classList.add('is-moving'); });

    fetch('/messages/move', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'X-CSRF-Token': csrf() },
      body: body
    }).then(function(res) {
      if (res.redirected && /\/login$/.test(new URL(res.url).pathname)) {
        window.location.href = '/login';
        return null;
      }
      return res.text().then(function(text) {
        var data = {};
        try { data = JSON.parse(text); } catch (err) {}
        if (!res.ok) throw new Error(data.error || 'The messages could not be moved. Please try again.');
        return data;
      });
    }).then(function(data) {
      if (!data) return;
      var moved = (data.moved || []).map(String);
      affected.forEach(function(r) { r.classList.remove('is-moving'); });
      if (!moved.length) { toast('Already in ' + data.label); return; }
      removeRows(folder, moved);
      if (data.permanent) toast(plural(moved.length, 'Message deleted permanently', 'messages deleted permanently'));
      else toast(plural(moved.length, 'Moved to ', 'messages moved to ') + data.label);
    }).catch(function(err) {
      affected.forEach(function(r) { r.classList.remove('is-moving'); });
      toast(err.message, true);
    });
  }

  // removeRows takes the moved messages out of the list and, when the open
  // message was among them, opens the next one down (or up, at the end).
  function removeRows(folder, moved) {
    var reader = document.querySelector('#reader-pane .message-view[data-uid]');
    var readerGone = reader && reader.dataset.folder === folder && moved.indexOf(reader.dataset.uid) >= 0;

    var all = rows();
    var next = null;
    if (readerGone) {
      var at = all.indexOf(rowFor(reader.dataset.uid));
      if (at < 0) at = all.findIndex(function(r) { return moved.indexOf(uidOf(r)) >= 0; });
      for (var i = at + 1; i < all.length && !next; i++) if (moved.indexOf(uidOf(all[i])) < 0) next = all[i];
      for (var j = at - 1; j >= 0 && !next; j--) if (moved.indexOf(uidOf(all[j])) < 0) next = all[j];
    }

    if (folder === currentFolder()) {
      moved.forEach(function(uid) {
        var r = rowFor(uid);
        if (r) {
          if (r === anchorRow) anchorRow = null;
          r.remove();
        }
      });
      afterRowsChanged();
    }

    if (!readerGone) return;
    if (next) {
      var link = next.querySelector('.msg-link');
      if (link) link.click();
      return;
    }
    var view = listView();
    var back = reader.querySelector('.message-back a');
    var path = (view && view.dataset.folderPath) || (back && back.getAttribute('href'));
    var pane = document.getElementById('reader-pane');
    pane.innerHTML = '<div class="reader-empty"><p class="empty-desc">Select a message to read it here</p></div>';
    if (path) history.pushState({}, '', path);
  }

  // afterRowsChanged keeps the count, the empty state and "Load more" true to
  // what is left. Load more continues from the rows on screen rather than a
  // page number, which would now skip as many messages as were moved.
  function afterRowsChanged() {
    var left = rows().length;
    var count = document.querySelector('.inbox-count');
    var more = document.querySelector('#list-more a');
    if (count) count.textContent = left + (more ? '+' : '');
    if (more) {
      var path = (more.getAttribute('hx-get') || '').split('?')[0];
      var url = path + '?offset=' + left;
      more.setAttribute('href', url);
      more.setAttribute('hx-get', url);
      if (window.htmx) htmx.process(more);
    }
    if (left === 0 && !more) {
      var list = document.getElementById('message-list');
      if (list) {
        list.outerHTML = '<div class="empty-state"><p class="empty-title">No messages</p>' +
          '<p class="empty-desc">This folder is empty</p></div>';
      }
    }
    updateBar();
  }

  function deleteMessages(folder, uids) {
    if (currentRole() === 'trash') {
      var q = uids.length === 1
        ? 'Delete this message permanently? It cannot be recovered.'
        : 'Delete ' + uids.length + ' messages permanently? They cannot be recovered.';
      if (!confirm(q)) return;
      move(folder, uids, { role: 'trash', permanent: true });
      return;
    }
    move(folder, uids, { role: 'trash' });
  }

  // --- drop targets --------------------------------------------------------

  function destOf(target) {
    return target.dataset.dropRole ? { role: target.dataset.dropRole } : { folder: target.dataset.dropFolder };
  }

  // isCurrent: dropping on the folder the messages are already in does nothing.
  function isCurrent(target) {
    if (target.dataset.dropRole) return target.dataset.dropRole === currentRole();
    return target.dataset.dropFolder === currentFolder();
  }

  function moveTargets() {
    return Array.prototype.slice.call(
      document.querySelectorAll('.sidebar [data-drop-role], .sidebar [data-drop-folder]'));
  }

  // --- drag and drop -------------------------------------------------------

  var ghost = null;
  var expandTimer = null;

  document.addEventListener('dragstart', function(e) {
    var row = e.target.closest && e.target.closest('.message-row[data-uid]');
    if (!row || !currentFolder()) return;
    var picked = row.classList.contains('is-checked') ? selectedRows() : [row];
    dragging = { folder: currentFolder(), uids: picked.map(uidOf) };

    e.dataTransfer.effectAllowed = 'move';
    e.dataTransfer.setData('application/x-bifrost-messages', JSON.stringify(dragging));
    e.dataTransfer.setData('text/plain', picked.map(function(r) {
      var s = r.querySelector('.msg-subject');
      return s ? s.textContent.trim() : '';
    }).join('\n'));

    ghost = document.createElement('div');
    ghost.className = 'drag-ghost';
    ghost.textContent = picked.length === 1
      ? (row.querySelector('.msg-subject') || row).textContent.trim()
      : picked.length + ' messages';
    document.body.appendChild(ghost);
    e.dataTransfer.setDragImage(ghost, 14, 14);

    picked.forEach(function(r) { r.classList.add('is-dragging'); });
    document.body.classList.add('is-dragging-mail');
    moveTargets().forEach(function(t) { t.classList.toggle('drop-disabled', isCurrent(t)); });
  });

  function endDrag() {
    dragging = null;
    if (ghost) { ghost.remove(); ghost = null; }
    clearTimeout(expandTimer);
    document.body.classList.remove('is-dragging-mail');
    document.querySelectorAll('.is-dragging, .drop-over, .drop-disabled').forEach(function(el) {
      el.classList.remove('is-dragging', 'drop-over', 'drop-disabled');
    });
  }
  document.addEventListener('dragend', endDrag);

  function dropTarget(e) {
    if (!dragging) return null;
    var t = e.target.closest && e.target.closest('[data-drop-role], [data-drop-folder]');
    return t && !isCurrent(t) ? t : null;
  }

  document.addEventListener('dragover', function(e) {
    var t = dropTarget(e);
    if (!t) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    document.querySelectorAll('.drop-over').forEach(function(el) { if (el !== t) el.classList.remove('drop-over'); });
    t.classList.add('drop-over');
  });

  document.addEventListener('dragleave', function(e) {
    var t = e.target.closest && e.target.closest('[data-drop-role], [data-drop-folder]');
    if (t && !t.contains(e.relatedTarget)) t.classList.remove('drop-over');
    var toggle = e.target.closest && e.target.closest('.folders-toggle');
    if (toggle && !toggle.contains(e.relatedTarget)) clearTimeout(expandTimer);
  });

  // Hovering a drag over the closed Folders section opens it.
  document.addEventListener('dragenter', function(e) {
    if (!dragging) return;
    var toggle = e.target.closest && e.target.closest('.folders-toggle');
    if (!toggle) return;
    var list = document.getElementById('custom-folders');
    if (list && list.offsetParent === null) {
      clearTimeout(expandTimer);
      expandTimer = setTimeout(function() { toggle.click(); }, 500);
    }
  });

  document.addEventListener('drop', function(e) {
    var t = dropTarget(e);
    if (!t) return;
    e.preventDefault();
    var d = dragging;
    endDrag();
    move(d.folder, d.uids, destOf(t));
  });

  // --- the Move to… menu ---------------------------------------------------

  function closeMenu(refocus) {
    if (!menu) return;
    var opener = menu._opener;
    menu.remove();
    menu = null;
    document.removeEventListener('pointerdown', outsideMenu, true);
    if (refocus && opener) opener.focus();
  }

  function outsideMenu(e) {
    if (menu && !menu.contains(e.target) && e.target !== menu._opener) closeMenu(false);
  }

  function openMenu(opener, folder, uids) {
    if (menu) { var same = menu._opener === opener; closeMenu(false); if (same) return; }

    menu = document.createElement('div');
    menu.className = 'move-menu';
    menu.setAttribute('role', 'menu');
    menu.setAttribute('aria-label', 'Move to folder');
    menu._opener = opener;

    var title = document.createElement('div');
    title.className = 'move-menu-title';
    title.textContent = uids.length === 1 ? 'Move to' : 'Move ' + uids.length + ' messages to';
    menu.appendChild(title);

    var items = [];
    moveTargets().forEach(function(t) {
      if (isCurrent(t)) return;
      var label = t.querySelector('.nav-label');
      var item = document.createElement('button');
      item.type = 'button';
      item.className = 'move-menu-item';
      item.setAttribute('role', 'menuitem');
      item.textContent = label ? label.textContent.trim() : '';
      var depth = t.closest('.folder-item');
      if (depth) {
        item.classList.add('is-folder');
        item.style.setProperty('--depth', depth.style.getPropertyValue('--depth') || 0);
      }
      item.addEventListener('click', function() {
        closeMenu(false);
        move(folder, uids, destOf(t));
      });
      menu.appendChild(item);
      items.push(item);
    });
    if (!items.length) {
      var none = document.createElement('div');
      none.className = 'move-menu-empty';
      none.textContent = 'No other folders';
      menu.appendChild(none);
    }

    document.body.appendChild(menu);
    var r = opener.getBoundingClientRect();
    var top = r.bottom + 4;
    if (top + menu.offsetHeight > window.innerHeight - 8) top = Math.max(8, r.top - menu.offsetHeight - 4);
    var left = Math.min(r.left, window.innerWidth - menu.offsetWidth - 8);
    menu.style.top = top + 'px';
    menu.style.left = Math.max(8, left) + 'px';

    menu.addEventListener('keydown', function(e) {
      var i = items.indexOf(document.activeElement);
      if (e.key === 'ArrowDown') { e.preventDefault(); if (items.length) items[(i + 1) % items.length].focus(); }
      else if (e.key === 'ArrowUp') { e.preventDefault(); if (items.length) items[(i - 1 + items.length) % items.length].focus(); }
      else if (e.key === 'Home') { e.preventDefault(); if (items.length) items[0].focus(); }
      else if (e.key === 'End') { e.preventDefault(); if (items.length) items[items.length - 1].focus(); }
      else if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); closeMenu(true); }
      else if (e.key === 'Tab') closeMenu(false);
    });
    document.addEventListener('pointerdown', outsideMenu, true);
    if (items.length) items[0].focus();
  }

  // --- buttons -------------------------------------------------------------

  document.addEventListener('click', function(e) {
    var bulk = e.target.closest && e.target.closest('[data-bulk]');
    if (bulk) {
      var folder = currentFolder();
      var uids = selectedRows().map(uidOf);
      switch (bulk.dataset.bulk) {
        case 'clear': clearSelection(); break;
        case 'move': openMenu(bulk, folder, uids); break;
        case 'archive': move(folder, uids, { role: 'archive' }); break;
        case 'delete': deleteMessages(folder, uids); break;
      }
      return;
    }

    var action = e.target.closest && e.target.closest('.message-view [data-action]');
    if (action) {
      var view = action.closest('.message-view');
      var f = view.dataset.folder, uid = [view.dataset.uid];
      switch (action.dataset.action) {
        case 'move': openMenu(action, f, uid); break;
        case 'archive': move(f, uid, { role: 'archive' }); break;
        case 'delete': deleteMessages(f, uid); break;
      }
    }
  });

  // --- folder rename and delete (sidebar) ----------------------------------

  function postForm(url, fields) {
    var body = new URLSearchParams(fields || {});
    return fetch(url, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'X-CSRF-Token': csrf(), 'HX-Request': 'true' },
      body: body
    }).then(function(res) {
      if (!res.ok) return res.text().then(function(t) { throw new Error(t.trim() || 'Something went wrong'); });
      return res;
    });
  }

  document.addEventListener('click', function(e) {
    var btn = e.target.closest && e.target.closest('[data-folder-action]');
    if (!btn) return;
    var name = btn.closest('.folder-item').dataset.folder;
    var url = '/folders/' + encodeURIComponent(name);

    if (btn.dataset.folderAction === 'rename') {
      var to = prompt('Rename folder', name);
      if (!to || to === name) return;
      postForm(url + '/rename', { name: to }).then(function() {
        if (currentFolder() === name) window.location.href = '/folder/' + encodeURIComponent(to);
        else htmx.trigger(document.body, 'folderChanged');
      }).catch(function(err) { toast('Could not rename the folder: ' + err.message, true); });
    } else if (btn.dataset.folderAction === 'delete') {
      if (!confirm('Delete the folder \u201c' + name + '\u201d and all the messages in it?')) return;
      postForm(url + '/delete').then(function() {
        if (currentFolder() === name) window.location.href = '/inbox';
        else htmx.trigger(document.body, 'folderChanged');
      }).catch(function(err) { toast('Could not delete the folder: ' + err.message, true); });
    }
  });

  // A list swapped in by htmx (Load more) keeps the bar in step.
  document.addEventListener('htmx:afterSettle', updateBar);
})();
