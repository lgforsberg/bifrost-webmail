package server

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgforsberg/bifrost-webmail/internal/config"
)

// A visitor cannot choose the mail server. Server settings posted with the
// form are ignored, so the password is checked against the configured
// server and a server that would accept it is never asked.
func TestLoginIgnoresPostedServer(t *testing.T) {
	c := newTestWebmail(t)

	// A second server, where the same address has another password.
	otherHost, otherPort := startIMAP(t, "lg@example.com", "attacker-chosen")

	jar, _ := cookiejar.New(nil)
	visitor := &testWebmail{base: c.base, client: &http.Client{Jar: jar}}
	form := url.Values{
		"email": {"lg@example.com"}, "password": {"attacker-chosen"},
		"imap_host": {otherHost}, "imap_port": {strconv.Itoa(otherPort)}, "imap_encrypt": {"none"},
		"smtp_host": {otherHost}, "smtp_port": {"2525"}, "smtp_encrypt": {"none"},
	}
	if visitor.signIn(t, form) {
		t.Fatal("signed in as lg@example.com with a password only another server accepts")
	}
	if n := countSessions(t, c); n != 1 {
		t.Errorf("%d sessions stored, want only the harness's own", n)
	}

	body := visitor.get(t, "/login", "")
	mustNotContain(t, body, `name="imap_host"`, `name="smtp_host"`, "Server settings")
}

// With allow_other_servers the fields come back, and are still checked: a
// host on this machine or an inside network is refused before anything
// connects to it.
func TestOtherServersAreChecked(t *testing.T) {
	c := newTestWebmailWith(t, func(cfg *config.Config) {
		cfg.Mail.AllowOtherServers = true
		cfg.Mail.Domains = []string{"example.com"}
	})
	otherHost, otherPort := startIMAP(t, "someone@elsewhere.example", "pw")

	jar, _ := cookiejar.New(nil)
	visitor := &testWebmail{base: c.base, client: &http.Client{Jar: jar}}
	mustContain(t, visitor.get(t, "/login", ""), `name="imap_host"`)

	for _, form := range []url.Values{
		// An internal address.
		{"email": {"someone@elsewhere.example"}, "password": {"pw"}, "imap_host": {otherHost}, "imap_port": {"993"}},
		// Not a mail port.
		{"email": {"someone@elsewhere.example"}, "password": {"pw"}, "imap_host": {"93.184.216.34"}, "imap_port": {strconv.Itoa(otherPort)}},
		// The installation's own domain, pointed elsewhere, with the
		// password that elsewhere accepts.
		{"email": {"lg@example.com"}, "password": {"pw"}, "imap_host": {otherHost}, "imap_port": {"993"}},
	} {
		if visitor.signIn(t, form) {
			t.Errorf("signed in with %v", form)
		}
	}
}

// Signing in and out are refused when another site's page asks.
func TestCrossSiteSignInAndOutAreRefused(t *testing.T) {
	c := newTestWebmail(t)

	post := func(path string, headers map[string]string, form url.Values) int {
		req, _ := http.NewRequest("POST", c.base+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := c.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	creds := url.Values{"email": {"lg@example.com"}, "password": {"secret"}}

	for _, h := range []map[string]string{
		{"Sec-Fetch-Site": "cross-site"},
		{"Origin": "https://evil.example.org"},
	} {
		if got := post("/login", h, creds); got != http.StatusForbidden {
			t.Errorf("cross-site POST /login %v: %d, want 403", h, got)
		}
		if got := post("/logout", h, nil); got != http.StatusForbidden {
			t.Errorf("cross-site POST /logout %v: %d, want 403", h, got)
		}
	}
	// Still signed in: the refused sign-out did nothing.
	mustContain(t, c.get(t, "/inbox", ""), `class="list-pane"`)
	if n := countSessions(t, c); n != 1 {
		t.Errorf("%d sessions after refused sign-ins, want 1", n)
	}

	if got := post("/logout", map[string]string{"Sec-Fetch-Site": "same-origin"}, nil); got != http.StatusOK {
		t.Errorf("same-origin POST /logout: %d, want 200 after the redirect", got)
	}
	if n := countSessions(t, c); n != 0 {
		t.Errorf("%d sessions after signing out, want 0", n)
	}
}

func TestSecurityHeaders(t *testing.T) {
	c := newTestWebmail(t)

	for _, path := range []string{"/login", "/inbox", "/static/css/layout.css", "/nonexistent"} {
		resp, err := c.client.Get(c.base + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		csp := resp.Header.Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'self'", "object-src 'none'", "frame-ancestors 'none'", "form-action 'self'", "base-uri 'self'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("%s: CSP %q lacks %q", path, csp, want)
			}
		}
		if strings.Contains(csp, "https:") {
			t.Errorf("%s: CSP lets pages load from any https site: %q", path, csp)
		}
		if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options %q", path, got)
		}
		if got := resp.Header.Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("%s: X-Frame-Options %q", path, got)
		}
	}

	// Mail is not kept by the browser or a cache in between.
	for _, path := range []string{"/inbox", "/message/INBOX/7", "/settings"} {
		resp, err := c.client.Get(c.base + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control %q, want no-store", path, got)
		}
	}
}

// A session store that cannot be read answers "try again", and does not
// send a signed-in person to the login page.
func TestStoreFailureIsNotSignedOut(t *testing.T) {
	c := newTestWebmail(t)
	c.store.Close()

	c.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.client.Get(c.base + "/inbox")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status %d, want 503", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
}

// The login-link and admin routes of the removed Mail Host module are gone.
func TestRemovedModuleRoutes(t *testing.T) {
	c := newTestWebmail(t)
	for _, path := range []string{"/auth/token/abc", "/admin", "/admin/users", "/api/mailhost/token"} {
		resp, err := c.client.Get(c.base + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", path, resp.StatusCode)
		}
	}
}

func countSessions(t *testing.T, c *testWebmail) int {
	t.Helper()
	n, err := c.store.Count()
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// The log names requests by route, not by path: folder names and message
// numbers stay out of it, at debug level too.
func TestLogNamesRoutesNotPaths(t *testing.T) {
	var buf lockedBuffer
	// Without the time: a timestamp has digits of its own, and now and then
	// they are the message number looked for below.
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{
		Level: slog.LevelDebug,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	}))
	s := &Server{logger: logger}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /message/{folder}/{uid}", func(w http.ResponseWriter, r *http.Request) {})
	h := s.recoverMiddleware(s.requestLog(mux))

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/message/Secret%20Project/42?images=1", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/nowhere/Secret-Project", nil))

	out := buf.String()
	if !strings.Contains(out, "GET /message/{folder}/{uid}") {
		t.Errorf("the route is not in the log: %s", out)
	}
	if strings.Contains(out, "Secret") || strings.Contains(out, "42") {
		t.Errorf("the path is in the log: %s", out)
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// Only so many requests hold a whole message in memory at one time; the
// rest wait, and one that waits too long is told the server is busy.
func TestWholeMessageRequestsTakeTurns(t *testing.T) {
	old := wholeWait
	wholeWait = 150 * time.Millisecond
	defer func() { wholeWait = old }()

	s := &Server{whole: make(chan struct{}, maxWholeMessages)}
	release := make(chan struct{})
	var running, peak atomic.Int32
	h := s.wholeMessage(func(w http.ResponseWriter, r *http.Request) {
		n := running.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		<-release
		running.Add(-1)
	})

	const requests = maxWholeMessages + 3
	codes := make(chan int, requests)
	for i := 0; i < requests; i++ {
		go func() {
			rec := httptest.NewRecorder()
			h(rec, httptest.NewRequest("GET", "/message/INBOX/1", nil))
			codes <- rec.Code
		}()
	}
	// The three that found no room give up after the wait.
	for i := 0; i < 3; i++ {
		if code := <-codes; code != http.StatusServiceUnavailable {
			t.Errorf("a request beyond the limit got %d, want 503", code)
		}
	}
	close(release)
	for i := 0; i < maxWholeMessages; i++ {
		if code := <-codes; code != http.StatusOK {
			t.Errorf("a request within the limit got %d", code)
		}
	}
	if p := peak.Load(); p != maxWholeMessages {
		t.Errorf("%d ran at once, want %d", p, maxWholeMessages)
	}
}
