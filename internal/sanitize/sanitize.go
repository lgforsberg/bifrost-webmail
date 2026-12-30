package sanitize

import (
	"html"
	"net/url"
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

// ProxifyImages rewrites remote image src attributes to go through the proxy.
func ProxifyImages(html, proxyBase string) string {
	imgRe := regexp.MustCompile(`(?i)(src\s*=\s*["'])(https?://[^"']+)(["'])`)
	return imgRe.ReplaceAllStringFunc(html, func(match string) string {
		sub := imgRe.FindStringSubmatch(match)
		if len(sub) < 4 {
			return match
		}
		return sub[1] + proxyBase + "?url=" + url.QueryEscape(sub[2]) + sub[3]
	})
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
func trimURL(u string) int {
	end := len(u)
	for end > 0 {
		c := u[end-1]
		switch {
		case strings.IndexByte(".,;:!?*'\"", c) >= 0:
			end--
		case c == ')' && strings.Count(u[:end], "(") < strings.Count(u[:end], ")"):
			end--
		case c == ']' && strings.Count(u[:end], "[") < strings.Count(u[:end], "]"):
			end--
		default:
			return end
		}
	}
	return end
}
