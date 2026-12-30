package sanitize

import (
	"bytes"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Options says what a message's HTML may bring with it into the reader's
// frame.
type Options struct {
	// ShowRemote lets pictures on the web through, each by way of Proxy.
	// Without it they are taken out and counted.
	ShowRemote bool
	// Proxy turns a picture's web address into the address to load it from
	// (the image proxy's, signed for this reader).
	Proxy func(address string) string
	// Inline returns the picture a cid: address refers to, as a data:
	// address, or "" when the message has no such part.
	Inline func(contentID string) string
}

// Result is a cleaned message.
type Result struct {
	HTML string
	// Remote is how many pictures on the web the message refers to,
	// whether they were let through or not.
	Remote int
}

// Message cleans the HTML of a received message for the sandboxed frame it
// is read in.
//
// The HTML is parsed the way a browser parses it and written out again from
// a list of what is allowed: elements that format text, a handful of
// attributes, links to the web and to mail addresses, and pictures that are
// carried in the message. Everything else is left out, whichever way it was
// spelled: there is no pattern to slip past, because nothing is looked for.
// Scripts, forms, frames, embedded documents, SVG and MathML go with their
// content; elements that are merely unknown go and their text stays.
//
// A picture on the web is counted and, unless ShowRemote, removed. With it,
// the address is replaced by the proxy's. Styles are kept in a reduced
// form: see stylesheet and declarations.
//
// The frame's content security policy (handlers.messageFrame) still stands
// behind this and does not depend on it.
func Message(src string, o Options) Result {
	c := &cleaner{opts: o, css: true}
	return Result{HTML: c.clean(src), Remote: c.remote}
}

// Draft cleans a stored draft's HTML for the Compose editor, which is part
// of the webmail's own page rather than a sandboxed frame. The same list
// applies, without styles, and nothing in it may load: a picture survives
// only when it is carried in the HTML itself (a data: address). An address
// on the web would tell someone the draft was opened, and one on this site
// would be a request made as the person signed in. It also reports whether
// a picture was taken out for that reason, so the person can be told.
//
// The editor does not rely on this: it keeps a picture only when its address
// starts with "data:image/" (static/js/editor.js), whatever arrives here.
func Draft(src string) (string, bool) {
	c := &cleaner{}
	return c.clean(src), c.dropped
}

type cleaner struct {
	opts Options
	// css keeps style attributes and style blocks, reduced.
	css bool
	// remote counts pictures on the web; dropped is set when a picture
	// that would have loaded from somewhere was taken out.
	remote  int
	dropped bool
	// nodes counts what has been written into the cleaned tree, and
	// carried the bytes of the message's own pictures written into it.
	nodes   int
	carried int
}

// maxDepth bounds how deep the cleaned tree goes. The parser has a limit of
// its own; this one keeps the walk and the browser's work modest. Deeper
// content is left out.
const maxDepth = 256

// maxNodes bounds the tree a message is parsed into and the one written
// out. A browser's parsing rules let a small piece of HTML ask for a very
// large tree (see parseCost), and a real message, however long, stays far
// below this.
const maxNodes = 400_000

// maxCarried bounds the pictures of the message that are written into its
// HTML, counted each time one is used: a picture referred to four hundred
// times would otherwise be written out four hundred times.
const maxCarried = 12 << 20

func (c *cleaner) clean(src string) string {
	if parseCost(src) > maxNodes {
		return c.textOnly(src)
	}
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		// The parser gives up only on input built to exhaust it.
		return c.textOnly(src)
	}
	root := &html.Node{Type: html.ElementNode, DataAtom: atom.Div, Data: "div"}
	c.children(root, doc, 0)
	if c.nodes > maxNodes {
		return c.textOnly(src)
	}

	var buf bytes.Buffer
	for n := root.FirstChild; n != nil; n = n.NextSibling {
		if err := html.Render(&buf, n); err != nil {
			return c.textOnly(src)
		}
	}
	return buf.String()
}

// Elements a browser re-opens by itself: when one is left open and a new
// paragraph or table cell starts, the parser makes a fresh copy of it
// there (HTML's "active formatting elements").
var formatting = map[string]bool{
	"a": true, "b": true, "big": true, "code": true, "em": true, "font": true, "i": true,
	"nobr": true, "s": true, "small": true, "strike": true, "strong": true, "tt": true, "u": true,
}

// parseCost estimates, from above, how many nodes parsing src makes,
// without making them. Most HTML costs a node per tag and per run of text.
// The exception is formatting left open: two hundred unclosed <b> followed
// by ten thousand <p> is two million elements, because each paragraph gets
// its own copy of every one of them. So every tag and every run of text is
// charged for the formatting elements open at that point, and a closing
// formatting tag for the copies its mismatched closing can make.
//
// The count stops as soon as it passes maxNodes.
func parseCost(src string) int {
	z := html.NewTokenizer(strings.NewReader(src))
	cost, open := 0, 0
	for cost <= maxNodes {
		switch z.Next() {
		case html.ErrorToken:
			return cost
		case html.TextToken:
			cost += 1 + open
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			cost += 1 + open
			if formatting[string(name)] {
				open++
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			cost++
			if formatting[string(name)] {
				cost += min(8*open, 32)
				if open > 0 {
					open--
				}
			}
		}
	}
	return cost
}

// Tags that start a new line when a message is shown as its text alone.
var lineBreaking = map[string]bool{
	"address": true, "blockquote": true, "br": true, "dd": true, "div": true, "dt": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "hr": true,
	"li": true, "p": true, "pre": true, "table": true, "tr": true,
}

// maxTextLines is how many lines of a message shown as text alone are
// written out.
const maxTextLines = 20_000

// textOnly is what is shown of HTML that cannot be shown as written: its
// text, a paragraph to a line, read off the tags without building anything.
func (c *cleaner) textOnly(src string) string {
	var out strings.Builder
	if c.css {
		// In a message, say so. In a draft the words would become part
		// of what is sent.
		out.WriteString("<p><em>This message's formatting could not be shown. Its text follows.</em></p>")
	}
	var line strings.Builder
	lines, skip := 0, ""
	flush := func() {
		text := strings.Join(strings.Fields(line.String()), " ")
		line.Reset()
		if text == "" {
			return
		}
		if lines++; lines <= maxTextLines {
			out.WriteString("<p>" + html.EscapeString(text) + "</p>")
		}
	}

	z := html.NewTokenizer(strings.NewReader(src))
	for lines <= maxTextLines {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		switch tt {
		case html.TextToken:
			if skip == "" {
				line.Write(z.Text())
			}
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			raw, _ := z.TagName()
			name := string(raw)
			switch {
			case skip != "":
				if tt == html.EndTagToken && name == skip {
					skip = ""
				}
			case tt == html.StartTagToken && elements[name] == discard || tt == html.StartTagToken && name == "style":
				// Not text of the message. Elements that never have
				// content have no closing tag to wait for.
				switch name {
				case "meta", "link", "base", "input", "source", "track", "param", "area", "embed", "frame":
				default:
					skip = name
				}
			case lineBreaking[name]:
				flush()
			}
		}
	}
	flush()
	if lines > maxTextLines {
		out.WriteString("<p><em>The rest of the message is not shown here.</em></p>")
	}
	return out.String()
}

// What happens to an element.
const (
	unwrap  = iota // the default: the element goes, what is inside it stays
	keep           // the element stays, with the attributes allowed
	discard        // the element goes with everything inside it
)

var elements = map[string]int{}

func init() {
	for _, name := range strings.Fields(`a abbr address article aside b bdi bdo big blockquote br caption
		center cite code col colgroup dd del details dfn div dl dt em figcaption figure font footer
		h1 h2 h3 h4 h5 h6 header hr i img ins kbd li main mark nav ol p pre q rp rt ruby s samp
		section small span strike strong sub summary sup table tbody td tfoot th thead tr tt u ul
		var wbr`) {
		elements[name] = keep
	}
	// Elements whose content is not text of the message: code, other
	// documents, other markup languages, form controls, and the ones a
	// browser reads as raw text.
	for _, name := range strings.Fields(`script noscript template iframe frame frameset noframes
		object embed applet svg math canvas audio video title select option optgroup datalist
		textarea plaintext xmp listing noembed map area meta link base input source track param
		dialog slot portal`) {
		elements[name] = discard
	}
}

// Attributes any kept element may have. They describe layout and text, and
// none of them names anything to fetch or run.
var plainAttributes = map[string]bool{}

func init() {
	for _, name := range strings.Fields(`abbr align alt bgcolor border cellpadding cellspacing class
		color colspan dir face headers height hspace id lang nowrap role rowspan scope size span
		start summary title valign value vspace width`) {
		plainAttributes[name] = true
	}
}

// maxAttribute is the longest attribute value kept, pictures carried in the
// message aside.
const maxAttribute = 8 << 10

func (c *cleaner) children(dst, src *html.Node, depth int) {
	if depth > maxDepth {
		return
	}
	for n := src.FirstChild; n != nil; n = n.NextSibling {
		if c.nodes++; c.nodes > maxNodes {
			return
		}
		switch n.Type {
		case html.TextNode:
			dst.AppendChild(&html.Node{Type: html.TextNode, Data: n.Data})
		case html.ElementNode:
			c.element(dst, n, depth)
		}
		// Comments, doctypes and anything else are left out.
	}
}

func (c *cleaner) element(dst, n *html.Node, depth int) {
	if n.Namespace != "" {
		// SVG or MathML that the parser placed anywhere at all.
		return
	}
	name := strings.ToLower(n.Data)

	switch {
	case name == "style":
		if sheet := c.styleBlock(n); sheet != "" {
			el := &html.Node{Type: html.ElementNode, DataAtom: atom.Style, Data: "style"}
			el.AppendChild(&html.Node{Type: html.TextNode, Data: sheet})
			dst.AppendChild(el)
		}
		return
	case name == "body":
		// The body's own colours and margins are part of how many
		// messages look. They carry over on a block that stands in for it.
		if attrs := c.attributes("div", n.Attr); len(attrs) > 0 {
			el := &html.Node{Type: html.ElementNode, DataAtom: atom.Div, Data: "div", Attr: attrs}
			dst.AppendChild(el)
			c.children(el, n, depth+1)
			return
		}
	}

	switch elements[name] {
	case discard:
		return
	case keep:
		el := &html.Node{Type: html.ElementNode, DataAtom: atom.Lookup([]byte(name)), Data: name, Attr: c.attributes(name, n.Attr)}
		dst.AppendChild(el)
		c.children(el, n, depth+1)
	default:
		c.children(dst, n, depth+1)
	}
}

func (c *cleaner) attributes(element string, in []html.Attribute) []html.Attribute {
	var out []html.Attribute
	seen := map[string]bool{}
	add := func(key, val string) {
		if !seen[key] {
			seen[key] = true
			out = append(out, html.Attribute{Key: key, Val: val})
		}
	}

	for _, a := range in {
		key := strings.ToLower(a.Key)
		if a.Namespace != "" || seen[key] {
			continue
		}
		switch {
		case key == "href" && element == "a":
			href, ok := linkAddress(a.Val)
			if !ok {
				continue
			}
			add("href", href)
			if !strings.HasPrefix(href, "#") {
				add("target", "_blank")
				add("rel", "noopener noreferrer")
			}

		case key == "name" && element == "a":
			// What a "#…" link in the same message points at.
			if len(a.Val) <= maxAttribute {
				add("name", a.Val)
			}

		case key == "src" && element == "img",
			key == "background" && (element == "table" || element == "td" || element == "th" || element == "tr" || element == "div"):
			if address := c.picture(a.Val); address != "" {
				add(key, address)
			}

		case key == "type" && (element == "ol" || element == "ul" || element == "li"):
			if len(a.Val) <= 16 {
				add(key, a.Val)
			}

		case key == "style":
			if !c.css {
				continue
			}
			if style := c.declarations(a.Val); style != "" {
				add("style", style)
			}

		case plainAttributes[key]:
			if len(a.Val) <= maxAttribute {
				add(key, a.Val)
			}
		}
	}
	return out
}

// --- addresses ---------------------------------------------------------------

// browserAddress is an address as a browser reads it: tabs and line breaks
// anywhere in it are ignored, and so are spaces and control characters
// around it. The parser has already decoded any character references.
func browserAddress(raw string) string {
	s := strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, raw)
	return strings.TrimFunc(s, func(r rune) bool { return r <= 0x20 })
}

// splitScheme returns an address's scheme, lowercased, and what follows the
// colon. An address without one has scheme "".
func splitScheme(s string) (scheme, rest string) {
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case i > 0 && (r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.'):
		case r == ':' && i > 0:
			return strings.ToLower(s[:i]), s[i+1:]
		default:
			return "", s
		}
	}
	return "", s
}

// webAddress writes a web address the one way everything agrees on. A
// browser takes "https:/host", "https:\\host" and "//host" for the same
// thing as "https://host"; so does this, and what comes out is the plain
// form or nothing. An address that names a user before the host
// ("https://bank.example@elsewhere.example") is refused: it has no honest
// use in mail.
func webAddress(scheme, rest string) (string, bool) {
	rest = strings.TrimLeft(rest, `/\`)
	if rest == "" || len(rest) > maxAttribute {
		return "", false
	}
	// Up to the query, a browser reads a backslash as a slash.
	end := len(rest)
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		end = i
	}
	rest = strings.ReplaceAll(rest[:end], `\`, "/") + rest[end:]

	host := rest
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	if host == "" || strings.Contains(host, "@") {
		return "", false
	}

	var b strings.Builder
	b.WriteString(scheme + "://")
	for i := 0; i < len(rest); i++ {
		switch ch := rest[i]; {
		case ch <= 0x20, ch == 0x7f, ch == '"', ch == '<', ch == '>', ch == '`', ch == '\\':
			b.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(ch)+0x100, 16)[1:]))
		default:
			b.WriteByte(ch)
		}
	}
	return b.String(), true
}

// isProtocolRelative reports whether an address starts the way "//host"
// does to a browser, which also takes backslashes there.
func isProtocolRelative(s string) bool {
	return len(s) >= 2 && (s[0] == '/' || s[0] == '\\') && (s[1] == '/' || s[1] == '\\')
}

// linkAddress is where a link may lead: the web, a mail address, a phone
// number, or a place in the same message. Anything else, an address on
// this site and every other scheme included, is no link.
func linkAddress(raw string) (string, bool) {
	s := browserAddress(raw)
	if s == "" || len(s) > maxAttribute {
		return "", false
	}
	if strings.HasPrefix(s, "#") {
		return s, true
	}
	scheme, rest := splitScheme(s)
	switch scheme {
	case "http", "https":
		return webAddress(scheme, rest)
	case "mailto", "tel":
		if rest == "" {
			return "", false
		}
		return scheme + ":" + rest, true
	case "":
		if isProtocolRelative(s) {
			return webAddress("https", s)
		}
	}
	return "", false
}

// carriedPictureRe matches a picture written out in the address itself.
// SVG is not among them: it is a document, not a bitmap.
var carriedPictureRe = regexp.MustCompile(`^(?i)data:image/(?:png|gif|jpe?g|webp|bmp|avif|x-icon|vnd\.microsoft\.icon)[;,]`)

// picture is the address a picture may be loaded from, or "" for none: the
// address itself when the picture is in it, the part of the message a cid:
// address names, or, for a picture on the web, the proxy's address once
// the reader has asked for pictures.
func (c *cleaner) picture(raw string) string {
	s := browserAddress(raw)
	if s == "" {
		return ""
	}
	if carriedPictureRe.MatchString(s) {
		return s
	}

	scheme, rest := splitScheme(s)
	var address string
	var ok bool
	switch scheme {
	case "cid":
		if c.opts.Inline == nil {
			// A picture that came with the message and cannot be
			// carried along here. Nothing would have been fetched,
			// but it is a picture that is no longer there.
			c.dropped = true
			return ""
		}
		id, err := url.PathUnescape(rest)
		if err != nil {
			id = rest
		}
		data := c.opts.Inline(id)
		if !carriedPictureRe.MatchString(data) || c.carried+len(data) > maxCarried {
			return ""
		}
		c.carried += len(data)
		return data
	case "http", "https":
		address, ok = webAddress(scheme, rest)
	case "":
		if isProtocolRelative(s) {
			address, ok = webAddress("https", s)
		}
	}
	// Whatever it was, it named something to fetch.
	c.dropped = true
	if !ok {
		return ""
	}
	c.remote++
	if c.opts.ShowRemote && c.opts.Proxy != nil {
		return c.opts.Proxy(address)
	}
	return ""
}

// --- styles ------------------------------------------------------------------

const (
	maxStyleAttribute = 16 << 10
	maxStyleBlock     = 256 << 10
)

// Styles are kept because most mail is laid out with them, and reduced to
// what can be read with certainty. CSS has more ways to name an address
// than a pattern can follow (escapes, @import, image-set and so on), so
// rather than follow them, anything that uses one is left out:
//
//   - a backslash that could be spelling a name indirectly (see
//     plainEscapes);
//   - any function that takes an address other than a plainly written url();
//   - rules that load something (@import, @font-face), when they are not
//     written in the ordinary way that lets them be taken out cleanly.
//
// What remains can only name an address as url(…), written out, and each of
// those is treated like a picture's address. The frame's content security
// policy is what enforces this; the reduction keeps honest mail looking
// right and lets its background pictures be counted and shown on request.
var (
	cssCommentRe = regexp.MustCompile(`(?s)/\*.*?(?:\*/|$)`)
	// Functions that fetch, or that old browsers ran.
	cssRefusedRe = regexp.MustCompile(`(?i)image-set\s*\(|\bimage\s*\(|cross-fade\s*\(|element\s*\(|\bsrc\s*\(|expression\s*\(|(?:^|[^a-z0-9_-])behavior\s*:|-moz-binding|@import|@namespace|@font-face`)
	// Rules that only ever load something, in the form they are normally
	// written. They are taken out so that the rest of the sheet can stay;
	// one written any other way is caught by cssRefusedRe.
	// The address of an @import may itself contain semicolons (a font
	// service's "wght@400;700"), so it is matched as the string or url()
	// it is, and the rule ends at the semicolon after that.
	cssImportRe   = regexp.MustCompile(`(?i)@import\s*(?:url\(\s*(?:"[^"\\]*"|'[^'\\]*'|[^"'()\\]*)\s*\)|"[^"\\]*"|'[^'\\]*')[^;{}"'\\]*(?:;|$)|@charset\s*(?:"[^"\\]*"|'[^'\\]*')\s*(?:;|$)`)
	cssFontFaceRe = regexp.MustCompile(`(?is)@font-face\s*\{[^{}]*\}`)
	cssURLStartRe = regexp.MustCompile(`(?i)url\s*\(`)
	// A url() written out in full: quoted or bare, no escapes, nothing
	// nested. Group 1, 2 or 3 is the address.
	cssURLRe = regexp.MustCompile(`^(?i)url\(\s*(?:"([^"\\()<>]*)"|'([^'\\()<>]*)'|([^"'()\s\\<>]*))\s*\)`)
)

// plainEscapes reports whether every backslash in a piece of CSS is one
// that cannot be part of spelling a name this code looks for.
//
// In CSS "\75rl(" is url( and "@\69mport" is @import, which is why a
// backslash is refused by default. Three uses are common in honest mail
// and cannot spell any of those names, since none of the names contains
// what they produce:
//
//   - a punctuation mark in a class name, as in ".sm\:block";
//   - a character outside ASCII by its number, as in Word's
//     "mso-level-text:\F0B7" or a quotation mark in "content";
//   - a digit by its number, as in ".\32 xl".
//
// A url() with any backslash in it is still refused (cssURLRe).
func plainEscapes(css string) bool {
	for {
		i := strings.IndexByte(css, '\\')
		if i < 0 {
			return true
		}
		css = css[i+1:]
		if css == "" {
			return false
		}
		// Up to six hexadecimal digits are a character's number.
		n, value := 0, 0
		for n < len(css) && n < 6 {
			d := hexDigit(css[n])
			if d < 0 {
				break
			}
			value = value<<4 | d
			n++
		}
		switch {
		case n > 0:
			if value < 0x80 && (value < '0' || value > '9') {
				return false
			}
			css = css[n:]
		case strings.IndexByte(`:/.[]%!()`, css[0]) >= 0:
			css = css[1:]
		default:
			return false
		}
	}
}

func hexDigit(b byte) int {
	switch {
	case b >= '0' && b <= '9':
		return int(b - '0')
	case b >= 'a' && b <= 'f':
		return int(b-'a') + 10
	case b >= 'A' && b <= 'F':
		return int(b-'A') + 10
	}
	return -1
}

// cssAddresses rewrites every url() in a piece of CSS, and reports false
// when one of them is not written out plainly.
func (c *cleaner) cssAddresses(css string) (string, bool) {
	var b strings.Builder
	for {
		loc := cssURLStartRe.FindStringIndex(css)
		if loc == nil {
			b.WriteString(css)
			return b.String(), true
		}
		m := cssURLRe.FindStringSubmatch(css[loc[0]:])
		if m == nil {
			return "", false
		}
		b.WriteString(css[:loc[0]])
		if address := c.picture(m[1] + m[2] + m[3]); address != "" {
			b.WriteString(`url("` + strings.NewReplacer(`"`, "%22", `\`, "%5C", "\n", "", "\r", "").Replace(address) + `")`)
		} else {
			b.WriteString("none")
		}
		css = css[loc[0]+len(m[0]):]
	}
}

// declarations reduces a style attribute. Each declaration stands or falls
// on its own, so one that cannot be read costs that one property.
func (c *cleaner) declarations(style string) string {
	if len(style) > maxStyleAttribute {
		return ""
	}
	style = cssCommentRe.ReplaceAllString(style, " ")

	var kept []string
	for _, d := range splitDeclarations(style) {
		d = strings.TrimSpace(d)
		if d == "" || strings.ContainsAny(d, `{}<>@`) || !plainEscapes(d) || cssRefusedRe.MatchString(d) {
			continue
		}
		d, ok := c.cssAddresses(d)
		if !ok {
			continue
		}
		kept = append(kept, d)
	}
	return strings.Join(kept, "; ")
}

// splitDeclarations splits a style attribute at the semicolons that are not
// inside quotes or brackets.
func splitDeclarations(style string) []string {
	var parts []string
	var quote rune
	depth, start := 0, 0
	for i, r := range style {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == '(':
			depth++
		case r == ')':
			if depth > 0 {
				depth--
			}
		case r == ';' && depth == 0:
			parts = append(parts, style[start:i])
			start = i + 1
		}
	}
	if quote != 0 || depth != 0 {
		// An unfinished string or bracket swallows what follows it in a
		// browser too. The declarations before it stand.
		return parts
	}
	return append(parts, style[start:])
}

// styleBlock reduces a style element's sheet, or returns "" to leave the
// element out. A sheet is kept whole or not at all: cutting a piece out of
// the middle of one is how the reading goes wrong.
func (c *cleaner) styleBlock(n *html.Node) string {
	if !c.css {
		return ""
	}
	var b strings.Builder
	for t := n.FirstChild; t != nil; t = t.NextSibling {
		if t.Type == html.TextNode {
			b.WriteString(t.Data)
		}
	}
	sheet := b.String()
	if len(sheet) > maxStyleBlock {
		return ""
	}

	sheet = cssCommentRe.ReplaceAllString(sheet, " ")
	// Old mail wraps its sheet in an HTML comment, which CSS ignores.
	sheet = strings.NewReplacer("<!--", " ", "-->", " ").Replace(sheet)
	// Other sheets and fonts are never fetched; their rules are dropped
	// so the rest can stay.
	sheet = cssImportRe.ReplaceAllString(sheet, " ")
	sheet = cssFontFaceRe.ReplaceAllString(sheet, " ")

	if strings.Contains(sheet, "<") || !plainEscapes(sheet) || cssRefusedRe.MatchString(sheet) {
		return ""
	}
	sheet, ok := c.cssAddresses(sheet)
	if !ok || strings.TrimSpace(sheet) == "" {
		return ""
	}
	return sheet
}
