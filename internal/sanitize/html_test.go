package sanitize

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

const proxyPrefix = "/proxy/image/sig?url="

func proxy(address string) string { return proxyPrefix + url.QueryEscape(address) }

func hidden(src string) Result { return Message(src, Options{Proxy: proxy}) }
func shown(src string) Result  { return Message(src, Options{ShowRemote: true, Proxy: proxy}) }

// Ordinary mail comes through as it was written.
func TestMessageKeepsFormatting(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`<p>Hello <b>there</b>, <i>you</i></p>`, `<p>Hello <b>there</b>, <i>you</i></p>`},
		{`<html><head><title>x</title><meta charset="utf-8"></head><body><h1>Hi</h1></body></html>`, `<h1>Hi</h1>`},
		{`<body bgcolor="#eee" style="margin:0"><p>x</p></body>`, `<div bgcolor="#eee" style="margin:0"><p>x</p></div>`},
		{`<table width="600" cellpadding="0" border="0"><tr><td align="center" colspan="2">a &amp; b</td></tr></table>`,
			`<table width="600" cellpadding="0" border="0"><tbody><tr><td align="center" colspan="2">a &amp; b</td></tr></tbody></table>`},
		{`<a href="https://example.com/a?b=1&amp;c=2">link</a>`,
			`<a href="https://example.com/a?b=1&amp;c=2" target="_blank" rel="noopener noreferrer">link</a>`},
		{`<a href="mailto:a@example.com?subject=Hi">write</a> <a href="#top">up</a> <a name="top"></a>`,
			`<a href="mailto:a@example.com?subject=Hi" target="_blank" rel="noopener noreferrer">write</a> <a href="#top">up</a> <a name="top"></a>`},
		{`<font color="red" face="Arial" size="2">x</font><br><hr>`, `<font color="red" face="Arial" size="2">x</font><br/><hr/>`},
		{`<p style="color: red; font-size: 14px">x</p>`, `<p style="color: red; font-size: 14px">x</p>`},
		{`<style>a > b { color: red } @media (max-width: 600px) { .c { display: none } }</style><p class="c" id="d">x</p>`,
			`<style>a > b { color: red } @media (max-width: 600px) { .c { display: none } }</style><p class="c" id="d">x</p>`},
		{`<img src="data:image/png;base64,AAAA" alt="dot" width="1" height="1">`, `<img src="data:image/png;base64,AAAA" alt="dot" width="1" height="1"/>`},
		{`<custom-thing>kept <o:p>text</o:p></custom-thing><!-- comment -->`, `kept text`},
		{`<form action="https://evil.example/"><label>Name <input name="n"></label><button>Go</button></form>`, `Name Go`},
		{`plain &lt;b&gt; text`, `plain &lt;b&gt; text`},
	} {
		got := hidden(tc.in)
		if got.HTML != tc.want || got.Remote != 0 {
			t.Errorf("Message(%q)\n got %s (%d remote)\nwant %s", tc.in, got.HTML, got.Remote, tc.want)
		}
	}
}

// Pictures on the web are counted, hidden by default, and shown through the
// proxy on request, however their address is written.
func TestMessageRemotePictures(t *testing.T) {
	via := func(address string) string { return proxyPrefix + url.QueryEscape(address) }
	for _, tc := range []struct {
		in, hidden, shown string
		n                 int
	}{
		{`<img src="https://t.example/p.gif?u=1&amp;m=2" alt="Logo">`,
			`<img alt="Logo"/>`, `<img src="` + via("https://t.example/p.gif?u=1&m=2") + `" alt="Logo"/>`, 1},
		{`<img alt=x src='//cdn.example/a.png'>`,
			`<img alt="x"/>`, `<img alt="x" src="` + via("https://cdn.example/a.png") + `"/>`, 1},
		{`<img src=http://a.example/b.png width=1>`,
			`<img width="1"/>`, `<img src="` + via("http://a.example/b.png") + `" width="1"/>`, 1},
		{`<table><tr><td background="https://a.example/bg.jpg">x</td></tr></table>`,
			`<table><tbody><tr><td>x</td></tr></tbody></table>`,
			`<table><tbody><tr><td background="` + via("https://a.example/bg.jpg") + `">x</td></tr></tbody></table>`, 1},
		{`<div style="background:#fff url(&quot;https://a.example/x.png&quot;) no-repeat">x</div>`,
			`<div style="background:#fff none no-repeat">x</div>`,
			`<div style="background:#fff url(&#34;` + via("https://a.example/x.png") + `&#34;) no-repeat">x</div>`, 1},
		{`<style>.h{background-image:url('https://a.example/h.png')}</style>`,
			`<style>.h{background-image:none}</style>`,
			`<style>.h{background-image:url("` + via("https://a.example/h.png") + `")}</style>`, 1},
		{`<img srcset="https://a.example/2x.png 2x" src="data:image/png;base64,AAAA">`,
			`<img src="data:image/png;base64,AAAA"/>`, `<img src="data:image/png;base64,AAAA"/>`, 0},
		{`<img src="cid:logo@x" data-src="https://a.example/lazy.png">`, `<img/>`, `<img/>`, 0},
		// The ways a browser reads an address that a pattern does not.
		{`<img src="&#104;ttps://evil.example/a.png">`, `<img/>`, `<img src="` + via("https://evil.example/a.png") + `"/>`, 1},
		{`<img src="https:/evil.example/b.png">`, `<img/>`, `<img src="` + via("https://evil.example/b.png") + `"/>`, 1},
		{`<img src="https:\\evil.example\c.png">`, `<img/>`, `<img src="` + via("https://evil.example/c.png") + `"/>`, 1},
		{"<img src=\"ht\ntps://evil.example/d.png\">", `<img/>`, `<img src="` + via("https://evil.example/d.png") + `"/>`, 1},
		{`<img/src="https://evil.example/e.png">`, `<img/>`, `<img src="` + via("https://evil.example/e.png") + `"/>`, 1},
		{`<img alt="x"src="https://evil.example/f.png">`, `<img alt="x"/>`, `<img alt="x" src="` + via("https://evil.example/f.png") + `"/>`, 1},
		{`<img src="  HTTPS://evil.example/g.png  ">`, `<img/>`, `<img src="` + via("https://evil.example/g.png") + `"/>`, 1},
		{`<img src="\\evil.example/h.png">`, `<img/>`, `<img src="` + via("https://evil.example/h.png") + `"/>`, 1},
	} {
		got := hidden(tc.in)
		if got.HTML != tc.hidden || got.Remote != tc.n {
			t.Errorf("hidden %q\n got %s (%d)\nwant %s (%d)", tc.in, got.HTML, got.Remote, tc.hidden, tc.n)
		}
		got = shown(tc.in)
		if got.HTML != tc.shown || got.Remote != tc.n {
			t.Errorf("shown %q\n got %s (%d)\nwant %s (%d)", tc.in, got.HTML, got.Remote, tc.shown, tc.n)
		}
	}
}

// Whatever is not on the list is not in the result, with images shown or
// hidden: the rows of both reviewers' tables, and their relatives.
func TestMessageLeavesOutEverythingElse(t *testing.T) {
	for _, in := range []string{
		`<object data="https://evil.example/o"></object>`,
		`<embed src="https://evil.example/e">`,
		`<svg><image href="https://evil.example/s.png"/></svg>`,
		`<svg><script>alert(1)</script></svg><math><mtext><script>alert(1)</script></mtext></math>`,
		`<style>@import "https://evil.example/a.css";</style>`,
		`<style>@import url(https://evil.example/a.css); p { color: red }</style>`,
		`<style>@font-face { font-family: x; src: url(https:\2f\2f evil.example/i.woff) }</style>`,
		`<style>@\69mport "https://evil.example/a.css";</style>`,
		`<style>p { background: image-set('https://evil.example/i.png' 1x) }</style>`,
		`<p style="background:image-set('https://evil.example/i.png' 1x)">x</p>`,
		`<p style="background:url(https:\2f\2f evil.example/i.png)">x</p>`,
		`<p style="background:u\rl(https://evil.example/i.png)">x</p>`,
		`<p style="background:url(https://evil.example/a.png">x</p>`,
		`<p style="width:expression(alert(1))">x</p>`,
		`<meta http-equiv="refresh" content="0;url=https://evil.example/"`,
		`<meta http-equiv="refresh" content="0;url=https://evil.example/">`,
		`<img src=x onerror=alert(1)>`,
		`<img src="/proxy/image?url=https%3A%2F%2Fevil.example%2Ft.gif">`,
		`<img src="/logout">`,
		`<img src="data:image/svg+xml,<svg onload=alert(1)>">`,
		`<img src="data:text/html,<script>alert(1)</script>">`,
		`<a href="java&#115;cript:alert(1)">x</a>`,
		"<a href=\"java\tscript:alert(1)\">x</a>",
		`<a href=" javascript:alert(1)">x</a>`,
		`<a href="data:text/html,<script>alert(1)</script>">x</a>`,
		`<a href="vbscript:msgbox(1)">x</a>`,
		`<a href="/accounts/remove/0">x</a>`,
		`<a href="https://bank.example@evil.example/">x</a>`,
		`<form action="https://evil.example/"><input name="password"><button formaction="https://evil.example/">Go</button>`,
		`<iframe src="https://evil.example/"></iframe><frame src="https://evil.example/">`,
		`<link rel="stylesheet" href="https://evil.example/a.css"><base href="https://evil.example/">`,
		`<video poster="https://evil.example/p.png" src="https://evil.example/v.mp4"></video><audio src="https://evil.example/a.mp3"></audio>`,
		`<picture><source srcset="https://evil.example/s.png"><img srcset="https://evil.example/2x.png 2x"></picture>`,
		`<input type="image" src="https://evil.example/i.png">`,
		`<body onload="alert(1)" background="javascript:alert(1)">`,
		`<div onclick="alert(1)" onmouseover=alert(1) ONFOCUS='alert(1)'>x</div>`,
		`<noscript><p title="</noscript><img src=x onerror=alert(1)>"></noscript>`,
		`<template><script>alert(1)</script></template>`,
		`<textarea></textarea><script>alert(1)</script>`,
		`<title><img src=x onerror=alert(1)></title>`,
		`<xmp><script>alert(1)</script></xmp><plaintext><script>alert(1)</script>`,
		`<style></style><script>alert(1)</script>`,
		`<style><!-- </style><script>alert(1)</script> --></style>`,
		`<math><style><img src=x onerror=alert(1)></style></math>`,
		`<table><style><img src=x onerror=alert(1)></style></table>`,
	} {
		for _, res := range []Result{hidden(in), shown(in)} {
			out := strings.ToLower(res.HTML)
			for _, bad := range []string{
				"evil.example", "alert", "msgbox", "script", "onerror", "onload", "onclick", "onmouseover", "onfocus",
				"<object", "<embed", "<svg", "<math", "<iframe", "<frame", "<form", "<input", "<button", "<meta", "<link", "<base",
				"<video", "<audio", "<source", "srcset", "/logout", "/proxy/image?", "/accounts/", "expression", "@import", "image-set", "data:text",
				"svg+xml", `\`,
			} {
				if strings.Contains(out, bad) && !(bad == "evil.example" && strings.Contains(out, proxyPrefix)) {
					t.Errorf("Message(%q) kept %q: %s", in, bad, res.HTML)
				}
			}
		}
	}
}

// Markup split so that removing one piece would assemble another comes out
// as the text it is: nothing is removed from the middle of anything.
func TestMessageDoesNotAssembleMarkup(t *testing.T) {
	got := hidden(`<scr<script></script>ipt>alert(1)</script>`).HTML
	if strings.Contains(got, "<") || !strings.Contains(got, "ipt&gt;alert(1)") {
		t.Errorf("got %s", got)
	}
}

// A picture on the web that survives does so only as the proxy's address.
func TestMessageShownPicturesGoThroughTheProxyOnly(t *testing.T) {
	in := `<img src="https://a.example/1.png"><p style="background:url(//a.example/2.png)">x</p>` +
		`<style>.x{background:url( "https://a.example/3.png" )}</style><table background="http://a.example/4.png"></table>`
	res := shown(in)
	if res.Remote != 4 {
		t.Errorf("%d remote pictures, want 4: %s", res.Remote, res.HTML)
	}
	if strings.Count(res.HTML, proxyPrefix) != 4 {
		t.Errorf("not every picture goes through the proxy: %s", res.HTML)
	}
	if strings.Contains(res.HTML, "//a.example") || strings.Contains(res.HTML, "http:") || strings.Contains(res.HTML, "https:") {
		t.Errorf("an address survives outside the proxy: %s", res.HTML)
	}
	if hid := hidden(in); hid.Remote != 4 || strings.Contains(hid.HTML, "a.example") {
		t.Errorf("hidden: %d remote, %s", hid.Remote, hid.HTML)
	}
}

// A picture that is a part of the message is shown from that part.
func TestMessageInlinePictures(t *testing.T) {
	inline := func(id string) string {
		switch id {
		case "logo@x":
			return "data:image/png;base64,AAAA"
		case "page@x":
			return "data:text/html;base64,AAAA"
		}
		return ""
	}
	res := Message(`<img src="cid:logo@x"><img src="cid:logo%40x"><img src="CID:missing"><img src="cid:page@x">`, Options{Inline: inline})
	want := `<img src="data:image/png;base64,AAAA"/><img src="data:image/png;base64,AAAA"/><img/><img/>`
	if res.HTML != want || res.Remote != 0 {
		t.Errorf("got %s (%d remote)\nwant %s", res.HTML, res.Remote, want)
	}
}

// A stored draft is shown inside the webmail's own page, so nothing in it
// may load or run: only pictures carried in the HTML itself survive.
func TestDraft(t *testing.T) {
	in := `<p onclick="x()" style="color:red">Hello <b>there</b></p>` +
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

	got, dropped := Draft(in)
	if !dropped {
		t.Error("Draft did not say it took pictures out")
	}
	for _, gone := range []string{"tracker.example", "/logout", "/message/INBOX", "<script", "<style", "style=", "onclick", "data:text/html", "srcset"} {
		if strings.Contains(got, gone) {
			t.Errorf("%q survived in %s", gone, got)
		}
	}
	for _, kept := range []string{"Hello <b>there</b>", `src="data:image/png;base64,AAAA"`, `href="https://example.com/"`, "cell", `alt="tight"`} {
		if !strings.Contains(got, kept) {
			t.Errorf("%q is missing from %s", kept, got)
		}
	}

	// Nothing to report for a draft whose pictures are written into it.
	if _, dropped := Draft(`<p>Hi <img src="data:image/png;base64,AAAA"></p>`); dropped {
		t.Error("Draft says it took out a picture that it kept")
	}
	// A picture that is a part of the message leaves the text (the part
	// stays attached), and that is said.
	got, dropped = Draft(`<p>Hi</p><img src="cid:logo@x" alt="logo">`)
	if !dropped || strings.Contains(got, "cid:") {
		t.Errorf("Draft with a cid: picture: dropped=%v, %s", dropped, got)
	}
}

// A small message cannot ask for a large page.
func TestMessageSizeIsBounded(t *testing.T) {
	// Formatting left open is copied into every paragraph after it by a
	// browser's parsing rules: 240 elements times 40000 paragraphs.
	var open strings.Builder
	for i := 0; i < 240; i++ {
		open.WriteString(`<b id="` + strconv.Itoa(i) + `">`)
	}
	in := "<p>" + open.String() + strings.Repeat("<p>x", 40000)
	start := time.Now()
	got := hidden(in).HTML
	if len(got) > 4*len(in) {
		t.Errorf("%d bytes in, %d bytes out", len(in), len(got))
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("took %v", d)
	}
	if !strings.Contains(got, "<p>x</p>") || !strings.Contains(got, "formatting could not be shown") {
		t.Errorf("the text is not shown instead: %.200s", got)
	}
	if draft, _ := Draft(in); len(draft) > 4*len(in) || strings.Contains(draft, "could not be shown") {
		t.Errorf("Draft: %d bytes out, or a notice in what would be sent", len(draft))
	}

	// Mismatched closing of formatting makes copies as well.
	in = strings.Repeat("<b><i><u><p>x</b>", 30000)
	if got := hidden(in).HTML; len(got) > 4*len(in) {
		t.Errorf("mismatched closing: %d bytes in, %d bytes out", len(in), len(got))
	}

	// A picture of the message is written out where it is used, but not
	// without end.
	picture := "data:image/png;base64," + strings.Repeat("A", 2<<20)
	inline := Options{Inline: func(string) string { return picture }}
	in = strings.Repeat(`<img src="cid:a">`, 400) + `<style>` + strings.Repeat(`a{b:url(cid:a)}`, 200) + `</style>`
	if got := Message(in, inline).HTML; len(got) > maxCarried+1<<20 {
		t.Errorf("one picture used %d times made %d bytes", 600, len(got))
	} else if strings.Count(got, picture) < 2 {
		t.Error("a picture used twice is not shown twice")
	}
}

// What a message is shown as when its HTML cannot be: its text.
func TestTextOnly(t *testing.T) {
	c := &cleaner{css: true}
	got := c.textOnly(`<html><head><title>T</title><style>p{color:red}</style></head><body>` +
		`<p>One &amp; <b>two</b></p><script>alert(1)</script><div>three<br>four <img src="https://tracker.example/a.gif"></div>` +
		`<textarea>typed</textarea><a href="javascript:alert(1)">five</a></body></html>`)
	for _, want := range []string{"<p>One &amp; two</p>", "<p>three</p>", "<p>four</p>", "<p>five</p>"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing from %s", want, got)
		}
	}
	for _, gone := range []string{"alert", "color:red", "tracker.example", "typed", "<b>", "<a", "<img", ">T<"} {
		if strings.Contains(got, gone) {
			t.Errorf("%q is in %s", gone, got)
		}
	}
}

// Styles that honest mail is written with survive.
func TestMessageKeepsOrdinaryStyleSheets(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"Word's list definitions": {
			`<style><!-- @font-face {font-family:Wingdings; panose-1:5 0 0 0 0 0 0 0 0 0;} p.MsoNormal{margin:0cm;font-size:11.0pt} @list l0:level1 {mso-level-text:\F0B7; mso-level-text:"%1\.";} --></style>`,
			`p.MsoNormal{margin:0cm;font-size:11.0pt}`},
		"a class name with a colon": {
			`<style>@media (max-width:600px){.sm\:block{display:block!important} .\32 xl\:w-1\/2{width:50%}}</style>`,
			`.sm\:block{display:block!important}`},
		"a quotation mark by number": {
			`<style>q:before{content:"\201C"} .a{color:red}</style>`, `.a{color:red}`},
		"a web font with weights": {
			`<style>@import url('https://fonts.googleapis.com/css2?family=Open+Sans:wght@400;700&display=swap');body{margin:0}.btn{color:red}@media (max-width:600px){.c{width:100%!important}}</style>`,
			`<style> body{margin:0}.btn{color:red}@media (max-width:600px){.c{width:100%!important}}</style>`},
		"a quoted import with a semicolon": {
			`<style>@import 'https://fonts.example/a;b' screen ;.btn{color:red}</style>`, `<style> .btn{color:red}</style>`},
		"smooth scrolling": {
			`<style>html{scroll-behavior:smooth}.a{color:red}</style>`, `html{scroll-behavior:smooth}.a{color:red}`},
	} {
		got := hidden(tc.in).HTML
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q is missing from %q", name, tc.want, got)
		}
		for _, gone := range []string{"fonts.", "@import", "@font-face", "Wingdings"} {
			if strings.Contains(got, gone) {
				t.Errorf("%s: %q survived in %q", name, gone, got)
			}
		}
	}
	if got := hidden(`<p style="overscroll-behavior: none; color: red">x</p>`).HTML; got != `<p style="overscroll-behavior: none; color: red">x</p>` {
		t.Errorf("overscroll-behavior: %s", got)
	}
}

// A backslash that could be spelling a name is still refused, in every
// place a name can be.
func TestMessageRefusesSpelledOutNames(t *testing.T) {
	for _, in := range []string{
		`<style>a{background:\75rl(https://tracker.example/a.gif)}</style>`,
		`<style>a{background:\000075rl(https://tracker.example/a.gif)}</style>`,
		`<style>a{background:u\rl(https://tracker.example/a.gif)}</style>`,
		`<style>a{background:\url(https://tracker.example/a.gif)}</style>`,
		`<style>a{background:url(https://tracker.example/a\.gif)}</style>`,
		`<style>a{background:url("https://tracker.example/\61.gif")}</style>`,
		`<style>@\69mport "https://tracker.example/a.css";</style>`,
		`<style>@im\port "https://tracker.example/a.css";</style>`,
		`<style>a{background:image\-set("https://tracker.example/a.gif" 1x)}</style>`,
		`<style>@font\-face{font-family:x;src:url(https://tracker.example/a.woff)}</style>`,
		`<style>@import url(https://tracker.example/a;b.css) x"y;</style>`,
		`<style>a{color:red}\</style>`,
		`<p style="background:\75rl(https://tracker.example/a.gif)">x</p>`,
		`<p style="background:u\52l(https://tracker.example/a.gif)">x</p>`,
	} {
		for _, r := range []Result{hidden(in), shown(in)} {
			if strings.Contains(r.HTML, "tracker.example") && !strings.Contains(r.HTML, proxyPrefix) {
				t.Errorf("%s\n  came out as %s", in, r.HTML)
			}
			if strings.Contains(r.HTML, `\`) && strings.Contains(r.HTML, "tracker") {
				t.Errorf("%s\n  kept a spelled-out name: %s", in, r.HTML)
			}
		}
	}
	// What is left of these names nothing: an escaped bracket is part of
	// a word and opens no function, and taking a rule out leaves a space
	// where it was, so its neighbours cannot join up.
	for in, want := range map[string]string{
		`<style>a{background:image-set\("https://tracker.example/a.gif" 1x)}</style>`: `<style>a{background:image-set\("https://tracker.example/a.gif" 1x)}</style>`,
		`<style>@im@import "x";port "https://tracker.example/a.css";</style>`:         `<style>@im port "https://tracker.example/a.css";</style>`,
	} {
		if got := shown(in).HTML; got != want {
			t.Errorf("%s\n  came out as %s\n  want %s", in, got, want)
		}
	}

	for in, want := range map[string]bool{
		`.sm\:block`: true, `\F0B7`: true, `\201C`: true, `\32 xl`: true, `"%1\."`: true, `"\(%1\)"`: true,
		`\75rl`: false, `\000075rl`: false, `\-`: false, `\u`: false, `\`: false, "\\\n": false, `\"`: false, `\9`: false, `\20`: false, `\41`: false,
		`no escapes`: true, `\10FFFF\:`: true, `\:\75`: false,
	} {
		if got := plainEscapes(in); got != want {
			t.Errorf("plainEscapes(%q) = %v, want %v", in, got, want)
		}
	}
}

// Hostile nesting and size cost time in proportion, not more.
func TestMessageIsNotSlowOnHostileInput(t *testing.T) {
	for name, in := range map[string]string{
		"deep nesting":    strings.Repeat("<div>", 50000) + "x",
		"many attributes": "<p " + strings.Repeat(`a="b" `, 50000) + ">x</p>",
		"unclosed style":  "<p style=\"" + strings.Repeat("a:url(", 20000) + "\">x</p>",
		"long sheet":      "<style>" + strings.Repeat(".a{color:red}/*", 20000) + "</style>",
		"formatting":      strings.Repeat("<b><i><u>", 20000) + "x",
	} {
		start := time.Now()
		Message(in, Options{})
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s took %v", name, d)
		}
	}
}
