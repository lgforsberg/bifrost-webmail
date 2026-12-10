// Tiptap editor initialization for compose view
// Depends on tiptap-bundle.js (TiptapEditor, TiptapExtensions globals)

(function() {
  'use strict';

  function initEditor(el) {
    var textArea = el.querySelector('textarea[name="text_body"]');
    var hiddenHTML = el.querySelector('input[name="html_body"]');
    if (!textArea || !hiddenHTML) return;

    var toolbar = document.createElement('div');
    toolbar.className = 'editor-toolbar';
    toolbar.innerHTML = [
      '<div class="toolbar-group">',
      '  <button type="button" data-cmd="bold" title="Bold (Ctrl+B)"><strong>B</strong></button>',
      '  <button type="button" data-cmd="italic" title="Italic (Ctrl+I)"><em>I</em></button>',
      '  <button type="button" data-cmd="strike" title="Strikethrough"><s>S</s></button>',
      '  <button type="button" data-cmd="code" title="Inline code"><code>&lt;/&gt;</code></button>',
      '</div>',
      '<div class="toolbar-group">',
      '  <button type="button" data-cmd="heading" data-level="2" title="Heading">H</button>',
      '  <button type="button" data-cmd="bulletList" title="Bullet list">•</button>',
      '  <button type="button" data-cmd="orderedList" title="Numbered list">1.</button>',
      '  <button type="button" data-cmd="blockquote" title="Quote">❝</button>',
      '</div>',
      '<div class="toolbar-group">',
      '  <button type="button" data-cmd="link" title="Insert link">🔗</button>',
      '  <button type="button" data-cmd="horizontalRule" title="Divider">—</button>',
      '  <button type="button" data-cmd="codeBlock" title="Code block">{ }</button>',
      '</div>',
      '<div class="toolbar-group toolbar-end">',
      '  <button type="button" data-cmd="undo" title="Undo (Ctrl+Z)">↩</button>',
      '  <button type="button" data-cmd="redo" title="Redo (Ctrl+Shift+Z)">↪</button>',
      '</div>',
    ].join('\n');

    var editorDiv = document.createElement('div');
    editorDiv.className = 'tiptap-content';

    el.innerHTML = '';
    el.appendChild(toolbar);
    el.appendChild(editorDiv);

    var initialContent = textArea.value ? '<p>' + textArea.value.replace(/\n\n/g, '</p><p>').replace(/\n/g, '<br>') + '</p>' : '';

    var editor = new window.TiptapEditor({
      element: editorDiv,
      extensions: [
        window.TiptapExtensions.StarterKit,
        window.TiptapExtensions.Link.configure({ openOnClick: false }),
        window.TiptapExtensions.Placeholder.configure({ placeholder: 'Write your message…' }),
        window.TiptapExtensions.Image,
        window.TiptapExtensions.Table.configure({ resizable: true }),
        window.TiptapExtensions.TableRow,
        window.TiptapExtensions.TableCell,
        window.TiptapExtensions.TableHeader,
      ],
      content: initialContent,
      autofocus: false,
      onUpdate: function(props) {
        hiddenHTML.value = props.editor.getHTML();
        textArea.value = props.editor.getText();
      },
    });

    // Re-append hidden fields so they still get submitted
    el.appendChild(textArea);
    el.appendChild(hiddenHTML);
    textArea.style.display = 'none';

    toolbar.addEventListener('click', function(e) {
      var btn = e.target.closest('[data-cmd]');
      if (!btn) return;
      e.preventDefault();
      var cmd = btn.dataset.cmd;
      var chain = editor.chain().focus();

      switch (cmd) {
        case 'bold': chain.toggleBold().run(); break;
        case 'italic': chain.toggleItalic().run(); break;
        case 'strike': chain.toggleStrike().run(); break;
        case 'code': chain.toggleCode().run(); break;
        case 'heading':
          chain.toggleHeading({ level: parseInt(btn.dataset.level) || 2 }).run();
          break;
        case 'bulletList': chain.toggleBulletList().run(); break;
        case 'orderedList': chain.toggleOrderedList().run(); break;
        case 'blockquote': chain.toggleBlockquote().run(); break;
        case 'horizontalRule': chain.setHorizontalRule().run(); break;
        case 'codeBlock': chain.toggleCodeBlock().run(); break;
        case 'undo': chain.undo().run(); break;
        case 'redo': chain.redo().run(); break;
        case 'link':
          var url = prompt('URL:');
          if (url) {
            chain.setLink({ href: url }).run();
          } else {
            chain.unsetLink().run();
          }
          break;
      }
      updateToolbarState();
    });

    function updateToolbarState() {
      toolbar.querySelectorAll('[data-cmd]').forEach(function(btn) {
        var cmd = btn.dataset.cmd;
        var active = false;
        switch (cmd) {
          case 'bold': active = editor.isActive('bold'); break;
          case 'italic': active = editor.isActive('italic'); break;
          case 'strike': active = editor.isActive('strike'); break;
          case 'code': active = editor.isActive('code'); break;
          case 'heading': active = editor.isActive('heading', { level: parseInt(btn.dataset.level) || 2 }); break;
          case 'bulletList': active = editor.isActive('bulletList'); break;
          case 'orderedList': active = editor.isActive('orderedList'); break;
          case 'blockquote': active = editor.isActive('blockquote'); break;
          case 'codeBlock': active = editor.isActive('codeBlock'); break;
          case 'link': active = editor.isActive('link'); break;
        }
        btn.classList.toggle('is-active', active);
      });
    }

    editor.on('selectionUpdate', updateToolbarState);
    editor.on('update', updateToolbarState);

    el._tiptap = editor;
  }

  // Initialize on page load and htmx swaps
  function initAll() {
    document.querySelectorAll('.compose-editor:not([data-editor-init])').forEach(function(el) {
      el.setAttribute('data-editor-init', 'true');
      initEditor(el);
    });
  }

  document.addEventListener('DOMContentLoaded', initAll);
  document.addEventListener('htmx:afterSettle', initAll);
})();
