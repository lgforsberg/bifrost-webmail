package sanitize

import (
	"strings"
	"testing"
	"time"
)

func TestLinkifyText(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"no links <here> & there", "no links &lt;here&gt; &amp; there"},
		{"See https://example.com/a?b=1&c=2.",
			`See <a href="https://example.com/a?b=1&amp;c=2" target="_blank" rel="noopener noreferrer">https://example.com/a?b=1&amp;c=2</a>.`},
		{"(see https://example.com/x)",
			`(see <a href="https://example.com/x" target="_blank" rel="noopener noreferrer">https://example.com/x</a>)`},
		{"https://en.wikipedia.org/wiki/Bifrost_(disambiguation)",
			`<a href="https://en.wikipedia.org/wiki/Bifrost_(disambiguation)" target="_blank" rel="noopener noreferrer">https://en.wikipedia.org/wiki/Bifrost_(disambiguation)</a>`},
		{`"https://example.com/q"`,
			`&#34;<a href="https://example.com/q" target="_blank" rel="noopener noreferrer">https://example.com/q</a>&#34;`},
		{"javascript:alert(1) and https://", "javascript:alert(1) and https://"},
	} {
		if got := LinkifyText(tc.in); got != tc.want {
			t.Errorf("LinkifyText(%q)\n got %s\nwant %s", tc.in, got, tc.want)
		}
	}
}

// A message that is one long run of closing brackets after an address must
// not take time that grows with the square of its length.
func TestLinkifyTextLongBracketRun(t *testing.T) {
	for _, tail := range []string{")", "]", ").", "]!)"} {
		text := "https://example.com/a" + strings.Repeat(tail, 400_000/len(tail))
		start := time.Now()
		out := LinkifyText(text)
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%q run: took %v", tail, d)
		}
		if !strings.HasPrefix(out, `<a href="https://example.com/a" `) {
			t.Errorf("%q run: link is %.60q", tail, out)
		}
	}

	// Brackets that belong to the address stay in it.
	for in, want := range map[string]int{
		"https://example.com/a_(b)":   len("https://example.com/a_(b)"),
		"https://example.com/a_(b))":  len("https://example.com/a_(b)"),
		"https://example.com/a_(b)).": len("https://example.com/a_(b)"),
		"https://example.com/[x]]":    len("https://example.com/[x]"),
		"https://example.com/(a[b)]":  len("https://example.com/(a[b)]"),
		"https://example.com/a.,;:!?": len("https://example.com/a"),
		"https://example.com/a)":      len("https://example.com/a"),
	} {
		if got := trimURL(in); got != want {
			t.Errorf("trimURL(%q) = %d, want %d", in, got, want)
		}
	}
}
