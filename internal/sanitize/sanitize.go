package sanitize

import (
	"html"
	"regexp"
	"strings"
)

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
