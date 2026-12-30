package sanitize

import (
	"html"
	"regexp"
	"strings"
)

var (
	scriptRe    = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>`)
	styleRe     = regexp.MustCompile(`(?is)<style[^>]*>.*?</style>`)
	onEventRe   = regexp.MustCompile(`(?i)\s+on\w+\s*=\s*"[^"]*"`)
	onEventSQRe = regexp.MustCompile(`(?i)\s+on\w+\s*=\s*'[^']*'`)
	linkRe      = regexp.MustCompile(`(?is)<link[^>]*>`)
	metaRe      = regexp.MustCompile(`(?is)<meta[^>]*>`)
	baseRe      = regexp.MustCompile(`(?is)<base[^>]*>`)
	formRe      = regexp.MustCompile(`(?is)<form[^>]*>.*?</form>`)
	jsURLRe     = regexp.MustCompile(`(?i)javascript\s*:`)
)

// HTML sanitizes HTML email content for safe rendering in an iframe srcdoc.
// Strips scripts, event handlers, forms, and external resource references.
func HTML(input string) string {
	s := input

	s = scriptRe.ReplaceAllString(s, "")
	s = linkRe.ReplaceAllString(s, "")
	s = metaRe.ReplaceAllString(s, "")
	s = baseRe.ReplaceAllString(s, "")
	s = formRe.ReplaceAllString(s, "")
	s = onEventRe.ReplaceAllString(s, "")
	s = onEventSQRe.ReplaceAllString(s, "")
	s = jsURLRe.ReplaceAllString(s, "blocked:")

	return s
}

// A remote reference is an absolute web address or a protocol-relative one
// ("//host/x.png"). Attribute values are matched however they are quoted.
const remoteURL = `(?:https?:)?//`

var (
	// remoteAttrRe matches src, background and poster attributes that point
	// at the web. Group 1 is the attribute up to the value; the address is
	// in group 2, 3 or 4 depending on the quoting.
	remoteAttrRe = regexp.MustCompile(`(?i)(\s(?:src|background|poster)\s*=\s*)` +
		`(?:"\s*(` + remoteURL + `[^"]*?)\s*"|'\s*(` + remoteURL + `[^']*?)\s*'|(` + remoteURL + `[^\s>"']+))`)
	// remoteCSSRe matches a CSS url() that points at the web, in a style
	// block or a style attribute (where quotes may be written &quot;).
	remoteCSSRe = regexp.MustCompile(`(?i)url\(\s*(?:"\s*(` + remoteURL + `[^"]*?)\s*"|'\s*(` + remoteURL + `[^']*?)\s*'|&quot;\s*(` + remoteURL + `.*?)\s*&quot;|(` + remoteURL + `[^)\s"']*))\s*\)`)
	srcsetRe    = regexp.MustCompile(`(?i)\s(?:srcset|imagesrcset)\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)`)
)

// RemoteImages handles what a message would have the browser fetch from the
// web on opening it: src, background and poster attributes and CSS url()s.
// Fetching them tells the sender that, when and roughly where the message
// was read, so by default they are removed. With show set, each address is
// replaced by what rewrite returns for it (the image proxy's address for
// it). srcset is always dropped (the proxy takes one address per image, and
// src stays as the fallback). It returns the HTML and how many remote
// references it found, so the reader can offer to show them.
//
// This is the convenient half of hiding remote content: it finds the
// ordinary cases so they can be counted and shown on request. The half that
// holds is the content security policy on the message's frame (see
// handlers.messageFrame), which stops whatever this misses.
func RemoteImages(s string, show bool, rewrite func(address string) string) (string, int) {
	found := 0
	proxied := func(raw string) string {
		u := strings.TrimSpace(html.UnescapeString(raw))
		if strings.HasPrefix(u, "//") {
			u = "https:" + u
		}
		return rewrite(u)
	}
	first := func(groups []string) string {
		for _, g := range groups {
			if g != "" {
				return g
			}
		}
		return ""
	}

	s = srcsetRe.ReplaceAllString(s, "")
	s = remoteAttrRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := remoteAttrRe.FindStringSubmatch(m)
		found++
		if !show {
			return ""
		}
		return sub[1] + `"` + proxied(first(sub[2:])) + `"`
	})
	s = remoteCSSRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := remoteCSSRe.FindStringSubmatch(m)
		found++
		if !show {
			return "none"
		}
		return "url(" + proxied(first(sub[1:])) + ")"
	})
	return s, found
}

// resourceAttrRe matches any src, background or poster attribute, wherever
// an attribute can start: after whitespace, after "/" (<img/src=…>) or
// straight after the quote that ends the one before (alt="x"src=…). Group 1
// is what came before it, group 2 its value, quotes included.
var resourceAttrRe = regexp.MustCompile(`(?i)([\s/"'])(?:src|background|poster)\s*=\s*("[^"]*"|'[^']*'|[^\s>]+)`)

// DraftHTML prepares a stored draft's HTML for the Compose editor, which is
// part of the webmail's own page rather than a sandboxed frame. Besides the
// usual cleaning, nothing in it may load: images and the like survive only
// when the picture is carried in the HTML itself (a data: address). An
// address on the web would tell someone the draft was opened, and one on
// this site would be a request made as the person signed in. It also says
// whether anything was taken out for that reason, so the person can be told.
//
// The editor does not rely on this: it keeps a picture only when its address
// starts with "data:image/" (static/js/editor.js), whatever arrives here.
func DraftHTML(s string) (string, bool) {
	s = HTML(s)
	s = styleRe.ReplaceAllString(s, "")
	dropped := false
	if srcsetRe.MatchString(s) {
		s, dropped = srcsetRe.ReplaceAllString(s, ""), true
	}
	s = resourceAttrRe.ReplaceAllStringFunc(s, func(m string) string {
		g := resourceAttrRe.FindStringSubmatch(m)
		v := strings.Trim(g[2], `"'`)
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(v)), "data:image/") {
			return m
		}
		dropped = true
		// What came before stays: it may be the quote closing another
		// attribute.
		return g[1]
	})
	return s, dropped
}

// PlainText converts plain text to safe HTML with link detection and whitespace preservation.
func PlainText(text string) string {
	escaped := strings.ReplaceAll(text, "&", "&amp;")
	escaped = strings.ReplaceAll(escaped, "<", "&lt;")
	escaped = strings.ReplaceAll(escaped, ">", "&gt;")

	linkRe := regexp.MustCompile(`(https?://[^\s<>"]+)`)
	escaped = linkRe.ReplaceAllString(escaped, `<a href="$1" target="_blank" rel="noopener">$1</a>`)

	return `<pre style="white-space: pre-wrap; word-wrap: break-word; font-family: inherit;">` + escaped + `</pre>`
}

// textURLRe finds web addresses in plain text. What counts as the end of one
// is settled by trimURL, since the punctuation of the sentence around it
// matches too.
var textURLRe = regexp.MustCompile(`(?i)\bhttps?://[^\s<>"'` + "`" + `]+`)

// LinkifyText escapes plain text for HTML and turns the web addresses in it
// into links that open in a new tab. Line breaks are left to CSS
// (white-space: pre-wrap).
func LinkifyText(text string) string {
	var b strings.Builder
	last := 0
	for _, m := range textURLRe.FindAllStringIndex(text, -1) {
		start, end := m[0], trimURL(text[m[0]:m[1]])+m[0]
		if end <= start+len("https://") {
			continue
		}
		u := text[start:end]
		b.WriteString(html.EscapeString(text[last:start]))
		b.WriteString(`<a href="` + html.EscapeString(u) + `" target="_blank" rel="noopener noreferrer">`)
		b.WriteString(html.EscapeString(u))
		b.WriteString(`</a>`)
		last = end
	}
	b.WriteString(html.EscapeString(text[last:]))
	return b.String()
}

// trimURL returns how much of u is the address: trailing sentence
// punctuation is dropped, and so is a closing bracket that has no opening
// one inside the address, as in "(see https://example.com/a)".
//
// The brackets are counted once and the counts kept up to date while
// trimming, so a long run of them costs its length and no more.
func trimURL(u string) int {
	round := strings.Count(u, "(") - strings.Count(u, ")")
	square := strings.Count(u, "[") - strings.Count(u, "]")
	end := len(u)
	for end > 0 {
		c := u[end-1]
		switch {
		case strings.IndexByte(".,;:!?*'\"", c) >= 0:
		case c == ')' && round < 0:
			round++
		case c == ']' && square < 0:
			square++
		default:
			return end
		}
		end--
	}
	return end
}
