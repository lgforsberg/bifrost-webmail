package server

import (
	stdhtml "html"
	"strings"
	"testing"
)

// A picture that is a part of the message is shown from that part, with
// remote images hidden as they are by default, and nothing is fetched for
// it. The part is still listed, so it can be saved.
func TestInlinePicturesAreShownFromTheMessage(t *testing.T) {
	c := newTestWebmail(t)
	c.newFolder(t, "Work")
	c.seed(t, "Work", "From: Eva <eva@example.com>\r\nTo: lg@example.com\r\nSubject: Logo\r\n"+
		"Message-ID: <logo-1@example.com>\r\nDate: Tue, 29 Dec 2026 11:00:00 +0100\r\n"+
		"MIME-Version: 1.0\r\nContent-Type: multipart/related; boundary=RR\r\n\r\n"+
		"--RR\r\nContent-Type: text/html\r\n\r\n<p>See <img src=\"cid:logo@example.com\" alt=\"logo\"> and <img src=\"https://t.example/p.gif\"></p>\r\n"+
		"--RR\r\nContent-Type: image/png\r\nContent-ID: <logo@example.com>\r\nContent-Transfer-Encoding: base64\r\n\r\niVBORw0KGgo=\r\n"+
		"--RR--\r\n")

	page := stdhtml.UnescapeString(c.get(t, "/message/Work/1", "reader-pane"))
	mustContain(t, page, `<img src="data:image/png;base64,iVBORw0KGgo=" alt="logo"/>`, `class="images-hidden"`)
	mustNotContain(t, page, "cid:", "t.example")
	if n := strings.Count(page, "/attachment/Work/1/0"); n == 0 {
		t.Error("the picture is not listed as an attachment")
	}
}
