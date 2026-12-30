package sanitize

import (
	"net/url"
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

func TestRemoteImages(t *testing.T) {
	const p = "/proxy/image?url="
	proxy := func(address string) string { return p + url.QueryEscape(address) }
	for _, tc := range []struct {
		in, hidden, shown string
		n                 int
	}{
		{`<img src="https://t.example/p.gif?u=1&amp;m=2" alt="Logo">`,
			`<img alt="Logo">`,
			`<img src="` + p + `https%3A%2F%2Ft.example%2Fp.gif%3Fu%3D1%26m%3D2" alt="Logo">`, 1},
		{`<img alt=x src='//cdn.example/a.png'>`,
			`<img alt=x>`,
			`<img alt=x src="` + p + `https%3A%2F%2Fcdn.example%2Fa.png">`, 1},
		{`<img src=http://a.example/b.png width=1>`,
			`<img width=1>`,
			`<img src="` + p + `http%3A%2F%2Fa.example%2Fb.png" width=1>`, 1},
		{`<td background="https://a.example/bg.jpg">`,
			`<td>`,
			`<td background="` + p + `https%3A%2F%2Fa.example%2Fbg.jpg">`, 1},
		{`<div style="background:#fff url(&quot;https://a.example/x.png&quot;) no-repeat">`,
			`<div style="background:#fff none no-repeat">`,
			`<div style="background:#fff url(` + p + `https%3A%2F%2Fa.example%2Fx.png) no-repeat">`, 1},
		{`<style>.h{background-image:url('https://a.example/h.png')}</style>`,
			`<style>.h{background-image:none}</style>`,
			`<style>.h{background-image:url(` + p + `https%3A%2F%2Fa.example%2Fh.png)}</style>`, 1},
		{`<img srcset="https://a.example/2x.png 2x" src="data:image/png;base64,AAAA">`,
			`<img src="data:image/png;base64,AAAA">`,
			`<img src="data:image/png;base64,AAAA">`, 0},
		{`<img src="cid:logo@x" data-src="https://a.example/lazy.png">`,
			`<img src="cid:logo@x" data-src="https://a.example/lazy.png">`,
			`<img src="cid:logo@x" data-src="https://a.example/lazy.png">`, 0},
	} {
		got, n := RemoteImages(tc.in, false, proxy)
		if got != tc.hidden || n != tc.n {
			t.Errorf("hidden %q\n got %s (%d)\nwant %s (%d)", tc.in, got, n, tc.hidden, tc.n)
		}
		got, n = RemoteImages(tc.in, true, proxy)
		if got != tc.shown || n != tc.n {
			t.Errorf("shown %q\n got %s (%d)\nwant %s (%d)", tc.in, got, n, tc.shown, tc.n)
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

// A stored draft is shown inside the webmail's own page, so nothing in it
// may load or run: only pictures carried in the HTML itself survive.
func TestDraftHTML(t *testing.T) {
	in := `<p onclick="x()">Hello <b>there</b></p>` +
		`<style>p { background: url(https://tracker.example/s.png) }</style>` +
		`<script>alert(1)</script>` +
		`<img src="https://tracker.example/open.gif" alt="remote">` +
		`<img src='/logout' alt="same site">` +
		`<img src=//tracker.example/bare.gif alt="bare">` +
		`<img srcset="https://tracker.example/2x.png 2x" alt="set">` +
		`<table background="https://tracker.example/bg.png"><tr><td>cell</td></tr></table>` +
		`<video poster="https://tracker.example/poster.png"></video>` +
		`<img/src="/message/INBOX/5">` +
		`<img alt="tight"src="https://tracker.example/tight.gif">` +
		`<img alt='tight'src='/message/INBOX/6'>` +
		`<img src="data:image/png;base64,AAAA" alt="carried">` +
		`<img src="data:text/html;base64,AAAA" alt="not a picture">` +
		`<a href="https://example.com/">link</a>`

	got, dropped := DraftHTML(in)
	if !dropped {
		t.Error("DraftHTML did not say it took pictures out")
	}
	if _, dropped := DraftHTML(`<p>Hi <img src="data:image/png;base64,AAAA"></p>`); dropped {
		t.Error("DraftHTML says it took something out of a draft that loads nothing")
	}

	for _, gone := range []string{"tracker.example", "/logout", "/message/INBOX", "<script", "<style", "onclick", "data:text/html", "srcset"} {
		if strings.Contains(got, gone) {
			t.Errorf("%q survived in %s", gone, got)
		}
	}
	for _, kept := range []string{"Hello <b>there</b>", `src="data:image/png;base64,AAAA"`, `href="https://example.com/"`, "cell", `alt="tight"`} {
		if !strings.Contains(got, kept) {
			t.Errorf("%q is missing from %s", kept, got)
		}
	}
}
