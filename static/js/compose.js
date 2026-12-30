// Compose: sending, saving a draft, and the list of attached files.
//
// Send and Save draft post the form to /compose/send and /compose/draft
// (internal/handlers/compose.go) and read JSON back:
//   { ok, redirect, notice, warnings }                      after Send
//   { ok, notice, warnings, draft_folder, draft_uid, attachments }  after Save
// The form names a draft by its number alone (draft_uid); the folder in the
// answer is only where the saved draft's attachments are now read from.
//   { error, field }                                        when it failed
// A failure is shown and the form stays as it was.
//
// One list holds the files to attach, whether they were picked or dropped,
// and that list is both what is shown and what is uploaded.

(function() {
  'use strict';

  var FLASH_KEY = 'webmail-flash';

  function init(form) {
    if (form.dataset.composeInit) return;
    form.dataset.composeInit = '1';

    var maxBytes = parseInt(form.dataset.maxBytes, 10) || 0;
    var input = form.querySelector('#attachment-input');
    var drop = form.querySelector('#attachment-drop');
    var pickedList = form.querySelector('#picked-attachments');
    var carriedList = form.querySelector('#carried-attachments');
    var status = form.querySelector('#compose-status');
    var errorBox = document.getElementById('compose-error');
    var sendBtn = form.querySelector('#compose-send');
    var saveBtn = form.querySelector('#compose-save');
    var picked = [];
    var busy = false;
    // Every change to the message is counted, and `kept` is the count that
    // the last save or send covered. Anything typed or attached while a
    // save was on its way is past that count, and so still unsaved.
    var changes = 0;
    var kept = 0;
    function touch() { changes++; }
    function dirty() { return changes !== kept; }

    // The files travel in `picked`, not in the input, so the input must not
    // submit a second copy of whatever it last held.
    input.removeAttribute('name');

    form.addEventListener('input', touch);

    // --- attached files ----------------------------------------------------

    function sizeLabel(n) {
      if (n >= 1048576) return (n / 1048576).toFixed(1) + ' MB';
      if (n >= 1024) return Math.round(n / 1024) + ' KB';
      return n + ' bytes';
    }

    function renderPicked() {
      pickedList.textContent = '';
      picked.forEach(function(file, i) {
        var li = document.createElement('li');
        var name = document.createElement('span');
        name.className = 'attachment-name';
        name.textContent = file.name;
        var size = document.createElement('span');
        size.className = 'attachment-size';
        size.textContent = sizeLabel(file.size);
        var remove = document.createElement('button');
        remove.type = 'button';
        remove.className = 'attachment-remove';
        remove.setAttribute('aria-label', 'Remove ' + file.name);
        remove.textContent = '\u00d7';
        remove.addEventListener('click', function() {
          picked.splice(i, 1);
          touch();
          renderPicked();
        });
        li.appendChild(name);
        li.appendChild(document.createTextNode(' '));
        li.appendChild(size);
        li.appendChild(remove);
        pickedList.appendChild(li);
      });
      pickedList.hidden = picked.length === 0;
      checkSize();
    }

    function checkSize() {
      var total = picked.reduce(function(sum, f) { return sum + f.size; }, 0);
      var over = maxBytes > 0 && total > maxBytes;
      fieldError('attachments', over
        ? 'These files add up to ' + sizeLabel(total) + '. One message can carry ' + sizeLabel(maxBytes) + '.'
        : '');
      return !over;
    }

    function addFiles(list) {
      Array.prototype.forEach.call(list, function(file) {
        // A folder dropped by mistake arrives as a nameless, typeless,
        // zero-byte entry in some browsers; a real empty file has a name.
        if (!file || (!file.size && !file.type && !/\./.test(file.name))) return;
        picked.push(file);
      });
      touch();
      renderPicked();
    }

    input.addEventListener('change', function() {
      addFiles(input.files);
      input.value = '';
    });
    ['dragenter', 'dragover'].forEach(function(type) {
      drop.addEventListener(type, function(e) { e.preventDefault(); drop.classList.add('drag-over'); });
    });
    ['dragleave', 'dragend'].forEach(function(type) {
      drop.addEventListener(type, function() { drop.classList.remove('drag-over'); });
    });
    drop.addEventListener('drop', function(e) {
      e.preventDefault();
      drop.classList.remove('drag-over');
      if (e.dataTransfer && e.dataTransfer.files) addFiles(e.dataTransfer.files);
    });

    // After a save the draft holds every attachment, uploaded ones too, so
    // they move from "files to attach" to "attachments it has".
    function renderCarried(attachments) {
      carriedList.textContent = '';
      (attachments || []).forEach(function(a) {
        var li = document.createElement('li');
        var label = document.createElement('label');
        var box = document.createElement('input');
        box.type = 'checkbox';
        box.name = 'att_keep';
        box.value = String(a.index);
        box.checked = true;
        var name = document.createElement('span');
        name.className = 'attachment-name';
        name.textContent = a.filename;
        var size = document.createElement('span');
        size.className = 'attachment-size';
        size.textContent = a.size;
        label.appendChild(box);
        label.appendChild(document.createTextNode(' '));
        label.appendChild(name);
        label.appendChild(document.createTextNode(' '));
        label.appendChild(size);
        li.appendChild(label);
        carriedList.appendChild(li);
      });
      carriedList.hidden = !(attachments && attachments.length);
    }

    // --- errors --------------------------------------------------------------

    function fieldError(field, message) {
      var el = form.querySelector('[data-error-for="' + field + '"]');
      if (!el) return false;
      el.textContent = message || '';
      el.hidden = !message;
      var control = form.querySelector('[name="' + field + '"]');
      if (control) control.setAttribute('aria-invalid', message ? 'true' : 'false');
      return true;
    }

    function clearErrors() {
      errorBox.hidden = true;
      errorBox.textContent = '';
      ['to', 'cc', 'bcc'].forEach(function(f) { fieldError(f, ''); });
      checkSize();
    }

    function showError(message, field) {
      status.textContent = '';
      if (field && fieldError(field, message)) {
        var control = form.querySelector('[name="' + field + '"]');
        if (control && control.focus) control.focus();
        else form.querySelector('[data-error-for="' + field + '"]').scrollIntoView({ block: 'center' });
        return;
      }
      errorBox.textContent = message;
      errorBox.hidden = false;
      errorBox.focus();
      errorBox.scrollIntoView({ block: 'center' });
    }

    // --- send and save -------------------------------------------------------

    function setBusy(on, what) {
      busy = on;
      sendBtn.disabled = on;
      saveBtn.disabled = on;
      sendBtn.textContent = on && what === 'send' ? 'Sending\u2026' : 'Send';
      saveBtn.textContent = on && what === 'draft' ? 'Saving\u2026' : 'Save draft';
    }

    function post(what) {
      if (busy) return;
      clearErrors();
      if (!checkSize()) {
        showError(form.querySelector('[data-error-for="attachments"]').textContent, 'attachments');
        return;
      }

      var data = new FormData(form);
      data.delete('initial_html');
      // What this request carries: the message as it is now, and these
      // files. Whatever is added while it is under way is not part of it.
      var mark = changes;
      var uploaded = picked.slice();
      uploaded.forEach(function(file) { data.append('attachments', file, file.name); });

      setBusy(true, what);
      fetch(what === 'send' ? '/compose/send' : '/compose/draft', {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'X-CSRF-Token': form.querySelector('[name="_csrf"]').value },
        body: data
      }).catch(function() {
        // No answer at all: the connection dropped on the way there or on
        // the way back, and which of the two cannot be known from here.
        throw new Error(what === 'send'
          ? 'The connection was lost before the mail server answered, so it is not known whether the message was sent. Look in Sent before trying again. Your message is still on this page.'
          : 'The connection was lost, so the draft may not have been saved. Your message is still on this page. Please try again.');
      }).then(function(res) {
        if (res.redirected && /\/login$/.test(new URL(res.url).pathname)) {
          throw new Error('You have been signed out. Sign in again in another tab, then come back here and try again: your message is still on this page.');
        }
        if (res.status === 413) {
          var e = new Error('That is too much to send in one message. Remove an attachment and try again.');
          e.field = 'attachments';
          throw e;
        }
        return res.text().then(function(text) {
          var body = {};
          try { body = JSON.parse(text); } catch (err) {}
          if (!res.ok || !body.ok) {
            var e = new Error(body.error || (what === 'send'
              ? 'The message could not be sent. Please try again.'
              : 'The draft could not be saved. Please try again.'));
            e.field = body.field;
            throw e;
          }
          return body;
        });
      }).then(function(body) {
        var notes = [body.notice].concat(body.warnings || []).filter(Boolean);
        if (what === 'send') {
          kept = changes;
          try {
            sessionStorage.setItem(FLASH_KEY, JSON.stringify({ messages: notes, warn: (body.warnings || []).length > 0 }));
          } catch (err) {}
          window.location.href = body.redirect || '/inbox';
          return;
        }
        setBusy(false);
        kept = mark;
        form.querySelector('[name="draft_uid"]').value = body.draft_uid || '';
        if (body.attachments) {
          // The saved draft is now where the attachments live: the ones it
          // had and the files this save uploaded. Files added since then
          // stay in the list of files to attach.
          form.querySelector('[name="att_folder"]').value = body.draft_folder || '';
          form.querySelector('[name="att_uid"]').value = body.draft_uid || '';
          renderCarried(body.attachments);
          picked = picked.filter(function(file) { return uploaded.indexOf(file) === -1; });
          renderPicked();
        }
        var at = new Date().toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
        var said = (body.warnings && body.warnings.length) ? body.warnings.join(' ') : 'Draft saved at ' + at;
        if (dirty()) said += ' Changes made since are not in it yet.';
        status.textContent = said;
        status.classList.toggle('is-warning', !!(body.warnings && body.warnings.length));
      }).catch(function(err) {
        setBusy(false);
        showError(err.message || 'Something went wrong. Please try again.', err.field);
      });
    }

    form.addEventListener('submit', function(e) {
      e.preventDefault();
      post('send');
    });
    saveBtn.addEventListener('click', function() { post('draft'); });

    // Enter in a one-line field would send the message. Sending is the
    // button's job, or Ctrl/Cmd+Enter's.
    form.addEventListener('keydown', function(e) {
      if (e.key !== 'Enter') return;
      if (e.ctrlKey || e.metaKey) { e.preventDefault(); post('send'); return; }
      if (e.target.tagName === 'INPUT' && e.target.type === 'text') e.preventDefault();
    });

    form.querySelector('#compose-discard').addEventListener('click', function(e) {
      if (dirty() && !confirm('Discard this message?')) e.preventDefault();
      else kept = changes;
    });
    window.addEventListener('beforeunload', function(e) {
      // Leaving while a send or save is under way abandons it, so that
      // asks too.
      if (!(dirty() || busy) || !document.body.contains(form)) return;
      e.preventDefault();
      e.returnValue = '';
    });
  }

  function initAll() {
    var form = document.getElementById('compose-form');
    if (form) init(form);
  }

  document.addEventListener('DOMContentLoaded', initAll);
  document.addEventListener('htmx:afterSettle', initAll);
})();
