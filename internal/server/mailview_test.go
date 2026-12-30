package server

import (
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	webmail "github.com/lgforsberg/bifrost-webmail"
	"github.com/lgforsberg/bifrost-webmail/internal/config"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
)

// One more message than a list page holds, so the inbox has a second page.
const seededMessages = 51

// TestMailView checks the three shapes of the mail view: the full page, the
// reading pane on its own, and the next page of list rows.
func TestMailView(t *testing.T) {
	c := newTestWebmail(t)

	t.Run("folder page has both panes and an empty reader", func(t *testing.T) {
		body := c.get(t, "/inbox", "")
		mustContain(t, body, `class="list-pane"`, `id="reader-pane"`, `class="reader-empty"`, `id="list-more"`)
		// One account: no account bar; adding one moves to the sidebar.
		mustContain(t, body, `class="pane-resizer"`, "Add account")
		mustNotContain(t, body, `class="account-bar"`)
		if n := strings.Count(body, `class="message-row`); n != 50 {
			t.Errorf("rows = %d, want 50", n)
		}
	})

	t.Run("row click returns only the reading pane", func(t *testing.T) {
		body := c.get(t, "/message/INBOX/7", "reader-pane")
		if !strings.HasPrefix(strings.TrimSpace(body), "<title>Message 7 — Bifrost</title>") {
			t.Errorf("pane should lead with its <title>, got %.80q", body)
		}
		mustContain(t, body, `class="message-view"`, "Body of message 7")
		mustNotContain(t, body, "message-row", "list-pane", "<html")
	})

	t.Run("direct link renders the list with the message selected", func(t *testing.T) {
		body := c.get(t, "/message/INBOX/7", "")
		mustContain(t, body, "<html", `class="list-pane"`, `class="message-view"`, `aria-current="true"`)
		if n := strings.Count(body, "is-selected"); n != 1 {
			t.Errorf("selected rows = %d, want 1", n)
		}
	})

	t.Run("load more returns only the next rows", func(t *testing.T) {
		body := c.get(t, "/inbox?page=2", "list-more")
		if n := strings.Count(body, `class="message-row`); n != 1 {
			t.Errorf("rows = %d, want 1", n)
		}
		mustNotContain(t, body, "inbox-header", `id="list-more"`, `class="list-pane"`, "<title>Inbox")
	})
}

type testWebmail struct {
	base   string
	client *http.Client
	store  *session.Store
	cfg    *config.Config
	// mailbox is the signed-in account on the test IMAP server; outbox is
	// what the test SMTP server was handed.
	mailbox *imapmemserver.User
	outbox  *outbox
	// handler is the webmail itself, for the requests that are better
	// made without a connection in between (see composeDirect).
	handler http.Handler
}

func newTestWebmail(t *testing.T) *testWebmail {
	t.Helper()
	return newTestWebmailWith(t, nil)
}

// newTestWebmailWith starts a webmail whose configured mail server is an
// in-memory IMAP server, and signs in to it. configure may change the
// config before the server is built.
func newTestWebmailWith(t *testing.T, configure func(*config.Config)) *testWebmail {
	t.Helper()
	host, port, user := startIMAPUser(t, "lg@example.com", "secret")
	outbox, smtpPort := startSMTP(t)

	store, err := session.NewStore(t.TempDir()+"/sessions.db", [32]byte{1}, 7, 30)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	cfg := &config.Config{LoginRateLimit: 100}
	cfg.Mail = config.MailConfig{
		IMAPHost: host, IMAPPort: port, IMAPEncryption: "none",
		SMTPHost: host, SMTPPort: smtpPort, SMTPEncryption: "none",
	}
	if configure != nil {
		configure(cfg)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := New(cfg, store, logger, webmail.TemplateFS, webmail.StaticFS)
	handler := srv.Handler()
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	c := &testWebmail{base: ts.URL, client: &http.Client{Jar: jar}, store: store, cfg: cfg, mailbox: user, outbox: outbox, handler: handler}

	if !c.signIn(t, url.Values{"email": {"lg@example.com"}, "password": {"secret"}}) {
		t.Fatal("login against the test IMAP server failed")
	}
	return c
}

// signIn posts the login form and reports whether it got past the login
// page.
func (c *testWebmail) signIn(t *testing.T, form url.Values) bool {
	t.Helper()
	resp, err := c.client.PostForm(c.base+"/login", form)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.Request.URL.Path != "/login"
}

// get fetches path. A non-empty target makes it an htmx request aimed at
// the element with that id.
func (c *testWebmail) get(t *testing.T, path, target string) string {
	t.Helper()
	req, _ := http.NewRequest("GET", c.base+path, nil)
	if target != "" {
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Target", target)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d\n%s", path, resp.StatusCode, body)
	}
	return string(body)
}

// stalwartFolders are the folders a new Stalwart account starts with, apart
// from INBOX and Archive (which Stalwart only creates on first use), plus a
// small tree of the user's own.
var stalwartFolders = []string{"Drafts", "Sent Items", "Deleted Items", "Junk Mail", "Family", "Family/Photos", "INBOX/Receipts"}

// startIMAP runs an in-memory IMAP server whose INBOX holds seededMessages
// messages; message N has UID N. Its other folders are stalwartFolders, and
// Family holds the two messages in familyMessages.
func startIMAP(t *testing.T, username, password string) (string, int) {
	t.Helper()
	host, port, _ := startIMAPUser(t, username, password)
	return host, port
}

// startIMAPUser is startIMAP that also hands back the mailbox owner, for a
// test that wants to put more mail in.
func startIMAPUser(t *testing.T, username, password string) (string, int, *imapmemserver.User) {
	t.Helper()
	user := imapmemserver.NewUser(username, password)
	for _, name := range append([]string{"INBOX"}, stalwartFolders...) {
		if err := user.Create(name, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range familyMessages {
		if _, err := user.Append("Family", literal(raw), &imap.AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	for i := 1; i <= seededMessages; i++ {
		raw := fmt.Sprintf("From: Ada <ada@example.com>\r\nTo: %s\r\nSubject: Message %d\r\nDate: %s\r\n\r\nBody of message %d\r\n",
			username, i, start.Add(time.Duration(i)*time.Hour).Format(time.RFC1123Z), i)
		if _, err := user.Append("INBOX", literal(raw), &imap.AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}

	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return imapmemserver.NewUserSession(user), nil, nil
		},
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIMAP4rev2: {}},
		InsecureAuth: true,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port, user
}

// familyMessages: UID 1 is plain text with a link in a sentence, UID 2 is
// HTML with links that must not run anything.
var familyMessages = []string{
	"From: Eva <eva@example.com>\r\nTo: lg@example.com\r\nSubject: Photos\r\nDate: Mon, 28 Dec 2026 10:00:00 +0100\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\nThe album is here (https://example.com/album?id=1&x=2). Bring <cake>!\r\n",
	"From: Rolf <rolf@example.com>\r\nTo: lg@example.com\r\nSubject: Newsletter\r\nDate: Tue, 29 Dec 2026 10:00:00 +0100\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n\r\n<p><a href=\"https://example.com/news\" target=\"_blank\">Read</a> " +
		"<a href=\"javascript:alert(1)\">bad</a> <img src=\"https://example.com/p.png\"></p>\r\n",
}

type literalReader struct {
	*strings.Reader
	size int64
}

func (l literalReader) Size() int64 { return l.size }

func literal(s string) imap.LiteralReader {
	return literalReader{strings.NewReader(s), int64(len(s))}
}

func mustContain(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("response lacks %q", w)
		}
	}
}

func mustNotContain(t *testing.T, body string, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if strings.Contains(body, u) {
			t.Errorf("response unexpectedly contains %q", u)
		}
	}
}
