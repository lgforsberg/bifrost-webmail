package sanitize

import "testing"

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
