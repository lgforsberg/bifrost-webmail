package server

import (
	stdhtml "html"
	"net/http"
	"strings"
	"testing"

	"github.com/lgforsberg/bifrost-webmail/internal/handlers"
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

// Times go to the page as instants, for the browser to write in the
// reader's own time zone; the text beside them is the UTC fallback.
func TestTimesAreSentAsInstants(t *testing.T) {
	c := newTestWebmail(t)
	c.newFolder(t, "Work")
	// 23:30 on the 29th in Oslo is 22:30 UTC, the same day; in Tokyo it is
	// already the 30th. Only the reader's browser knows which.
	c.seed(t, "Work", "From: Eva <eva@example.com>\r\nTo: lg@example.com\r\nSubject: Late\r\n"+
		"Message-ID: <late-1@example.com>\r\nDate: Tue, 29 Dec 2020 23:30:00 +0100\r\n"+
		"Content-Type: text/plain\r\n\r\nx\r\n")

	list := c.get(t, "/folder/Work", "")
	mustContain(t, list, `<time class="msg-date" datetime="2020-12-29T22:30:00Z" data-when="short">29 Dec 2020</time>`)

	reader := c.get(t, "/message/Work/1", "reader-pane")
	mustContain(t, reader, `datetime="2020-12-29T22:30:00Z" data-when="full">29 Dec 2020 22:30 UTC</time>`)
	mustNotContain(t, reader, "+0100")
}

// A message is asked for by size before it is opened, and one over the
// limit is not loaded for reading, for its attachments or for a reply.
func TestLargeMessagesAreNotOpened(t *testing.T) {
	c := newTestWebmail(t)
	c.newFolder(t, "Work")
	c.seed(t, "Work", "From: Eva <eva@example.com>\r\nTo: lg@example.com\r\nSubject: Big\r\n"+
		"Message-ID: <big-1@example.com>\r\nDate: Tue, 29 Dec 2026 11:00:00 +0100\r\n"+
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=MM\r\n\r\n"+
		"--MM\r\nContent-Type: text/plain\r\n\r\nThe words in the big message.\r\n"+
		"--MM\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=big.bin\r\n\r\n"+
		strings.Repeat("0123456789abcdef", 256)+"\r\n--MM--\r\n")

	// As it is, it opens.
	mustContain(t, c.get(t, "/message/Work/1", "reader-pane"), "The words in the big message.", "big.bin")

	old := handlers.MaxWholeMessage
	handlers.MaxWholeMessage = 2048
	t.Cleanup(func() { handlers.MaxWholeMessage = old })

	reader := c.get(t, "/message/Work/1", "reader-pane")
	mustContain(t, reader, "which is more than can be opened here")
	mustNotContain(t, reader, "The words in the big message.")

	resp, err := c.client.Get(c.base + "/attachment/Work/1/0")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("attachment of a message over the limit: status %d, want 413", resp.StatusCode)
	}

	compose := c.get(t, "/compose?forward_folder=Work&forward_uid=1", "")
	mustContain(t, compose, "which is more than can be opened here", "This starts empty.")
	mustNotContain(t, compose, "The words in the big message.")

	// A small one is still opened.
	c.seed(t, "Work", "From: Eva <eva@example.com>\r\nTo: lg@example.com\r\nSubject: Small\r\n"+
		"Message-ID: <small-1@example.com>\r\nDate: Tue, 29 Dec 2026 12:00:00 +0100\r\n"+
		"Content-Type: text/plain\r\n\r\nShort.\r\n")
	mustContain(t, c.get(t, "/message/Work/2", "reader-pane"), "Short.")
}
