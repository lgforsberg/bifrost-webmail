// Tiptap editor initialization for compose view
// Depends on tiptap-bundle.js (TiptapEditor, TiptapExtensions globals)

(function() {
  'use strict';

  function initEditor(el) {
    var textArea = el.querySelector('textarea[name="text_body"]');
    var hiddenHTML = el.querySelector('input[name="html_body"]');
    if (!textArea || !hiddenHTML) return;
    // Read now: building the editor below empties the element.
    var initialHTML = el.querySelector('textarea[name="initial_html"]');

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

    // A draft that had formatting starts from its HTML, which the editor
    // parses into its own nodes and marks (nothing else survives). Anything
    // else starts from text, built as text nodes: a quoted "<b>" in the
    // message being answered stays the five characters it is.
    var fromHTML = !!(initialHTML && initialHTML.value.trim());
    var initialContent = fromHTML ? initialHTML.value : textToDoc(textArea.value);

    var editor = new window.TiptapEditor({
      element: editorDiv,
      extensions: [
        window.TiptapExtensions.StarterKit,
        window.TiptapExtensions.Link.configure({ openOnClick: false }),
        window.TiptapExtensions.Placeholder.configure({ placeholder: 'Write your message…' }),
        // Only a picture carried in the HTML itself. One with an address
        // would be fetched by this page the moment the draft is opened: from
        // the web that tells someone it was opened, and from this site it
        // is a request made as the person signed in. This rule, not the
        // server's cleaning, is what keeps such a picture out of the page.
        window.TiptapExtensions.Image.extend({
          parseHTML: function() { return [{ tag: 'img[src^="data:image/"]' }]; },
        }),
        window.TiptapExtensions.Table.configure({ resizable: true }),
        window.TiptapExtensions.TableRow,
        window.TiptapExtensions.TableCell,
        window.TiptapExtensions.TableHeader,
      ],
      content: initialContent,
      autofocus: false,
      onUpdate: function(props) { sync(props.editor); },
    });

    // The form carries the message twice: as HTML, and as text for readers
    // that show text. Until something is typed the text is the server's own
    // and goes out alone; a draft's formatting is kept from the start.
    function sync(ed) {
      hiddenHTML.value = ed.getHTML();
      textArea.value = docToText(ed.getJSON());
    }
    if (fromHTML) sync(editor);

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

  // --- text to document and back -------------------------------------------

  // paragraph makes one paragraph of lines, with line breaks between them.
  function paragraph(lines) {
    var content = [];
    lines.forEach(function(line, i) {
      if (i) content.push({ type: 'hardBreak' });
      if (line) content.push({ type: 'text', text: line });
    });
    return content.length ? { type: 'paragraph', content: content } : { type: 'paragraph' };
  }

  // textBlocks turns lines of plain text into editor nodes. A blank line
  // ends a paragraph, and lines that start with ">" become a quote, nested
  // as deep as the ">"s go.
  function textBlocks(lines) {
    var blocks = [], para = [], i = 0;
    function flush() { if (para.length) { blocks.push(paragraph(para)); para = []; } }
    while (i < lines.length) {
      var line = lines[i];
      if (/^>/.test(line)) {
        flush();
        var quoted = [];
        while (i < lines.length && /^>/.test(lines[i])) { quoted.push(lines[i].replace(/^> ?/, '')); i++; }
        while (quoted.length && quoted[quoted.length - 1].trim() === '') quoted.pop();
        var inner = textBlocks(quoted);
        blocks.push({ type: 'blockquote', content: inner.length ? inner : [{ type: 'paragraph' }] });
        continue;
      }
      if (line.trim() === '') {
        // One blank line only separates; each further one is an empty line.
        if (para.length) flush(); else blocks.push({ type: 'paragraph' });
      } else {
        para.push(line);
      }
      i++;
    }
    flush();
    return blocks;
  }

  function textToDoc(text) {
    var blocks = textBlocks(String(text || '').replace(/\r\n?/g, '\n').replace(/\s+$/, '').split('\n'));
    return { type: 'doc', content: blocks.length ? blocks : [{ type: 'paragraph' }] };
  }

  // linkOf is where a piece of text links to, or "".
  function linkOf(n) {
    var link = (n && n.type === 'text' ? n.marks || [] : []).filter(function(m) {
      return m.type === 'link' && m.attrs && m.attrs.href;
    })[0];
    return link ? link.attrs.href : '';
  }

  // inlineText is the text of a paragraph or heading, line breaks included.
  function inlineText(node) {
    var nodes = node.content || [];
    var out = '';
    var linked = '';
    nodes.forEach(function(n, i) {
      if (n.type === 'text') {
        out += n.text;
        // A link whose words are not its address keeps the address beside
        // them, so the text version still says where it goes.
        var href = linkOf(n);
        if (!href) return;
        linked += n.text;
        if (linkOf(nodes[i + 1]) === href) return;
        var bare = href.replace(/^mailto:/, '').replace(/^https?:\/\//, '').replace(/\/$/, '');
        if (href !== linked && bare !== linked.replace(/^https?:\/\//, '').replace(/\/$/, '')) out += ' <' + href + '>';
        linked = '';
      } else if (n.type === 'hardBreak') {
        out += '\n';
      } else if (n.type === 'image') {
        out += n.attrs && n.attrs.alt ? '[' + n.attrs.alt + ']' : '';
      } else {
        out += inlineText(n);
      }
    });
    return out;
  }

  // blockLines writes a node as lines of plain text: quotes with ">", lists
  // with "-" or numbers, so the text version reads like the formatted one.
  function blockLines(node) {
    var out = [];
    function children(n) {
      var lines = [];
      (n.content || []).forEach(function(child, i) {
        if (i) lines.push('');
        lines = lines.concat(blockLines(child));
      });
      return lines;
    }
    switch (node.type) {
      case 'paragraph':
      case 'heading':
        return inlineText(node).split('\n');
      case 'blockquote':
        return children(node).map(function(l) { return l ? '> ' + l : '>'; });
      case 'bulletList':
      case 'orderedList':
        (node.content || []).forEach(function(item, n) {
          var mark = node.type === 'orderedList' ? (n + ((node.attrs && node.attrs.start) || 1)) + '. ' : '- ';
          var pad = mark.replace(/./g, ' ');
          children(item).filter(function(l, i) { return l !== '' || i === 0; }).forEach(function(l, i) {
            out.push((i ? pad : mark) + l);
          });
        });
        return out;
      case 'codeBlock':
        return inlineText(node).split('\n');
      case 'horizontalRule':
        return ['---'];
      case 'table':
        (node.content || []).forEach(function(row) {
          out.push((row.content || []).map(function(cell) { return children(cell).join(' '); }).join(' | '));
        });
        return out;
      default:
        return children(node);
    }
  }

  function docToText(doc) {
    var lines = [];
    (doc.content || []).forEach(function(node, i) {
      var block = blockLines(node);
      // An empty paragraph is itself the blank line.
      var empty = node.type === 'paragraph' && block.join('') === '';
      if (i && !empty && lines.length && lines[lines.length - 1] !== '') lines.push('');
      lines = lines.concat(empty ? [''] : block);
    });
    return lines.join('\n').replace(/\n{3,}/g, '\n\n').replace(/^\n+|\s+$/g, '') + '\n';
  }

  // For tests and for compose.js.
  window.webmailEditor = { textToDoc: textToDoc, docToText: docToText };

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
