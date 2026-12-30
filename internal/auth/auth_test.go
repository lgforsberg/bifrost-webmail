package auth

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/lgforsberg/bifrost-webmail/internal/discover"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
)

var own = discover.ServerConfig{
	IMAPHost: "mail.example.net", IMAPPort: 993, IMAPEncrypt: "tls",
	SMTPHost: "mail.example.net", SMTPPort: 587, SMTPEncrypt: "starttls",
}

func newTestAuth(t *testing.T, policy *discover.Policy, rateLimit int) (*Auth, *session.Store) {
	t.Helper()
	store, err := session.NewStore(t.TempDir()+"/sessions.db", [32]byte{3}, 7, 30)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	a := New(store, policy, rateLimit, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return a, store
}

func request(remote string, headers map[string]string) *http.Request {
	r := httptest.NewRequest("POST", "http://webmail.example.net/login", nil)
	r.RemoteAddr = remote
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

// An address on the installation's domain, sent with another server's name,
// is verified against the configured server and nowhere else.
func TestAccountIgnoresTypedServerByDefault(t *testing.T) {
	a, _ := newTestAuth(t, discover.New(own, []string{"example.net"}, false), 10)

	acct, err := a.Account(context.Background(), " lg@example.net ", "pw",
		&discover.ServerConfig{IMAPHost: "evil.example.org", IMAPPort: 993, IMAPEncrypt: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if acct.IMAPHost != "mail.example.net" || acct.SMTPHost != "mail.example.net" || acct.IMAPEncrypt != "tls" {
		t.Errorf("account points at %s (%s) / %s", acct.IMAPHost, acct.IMAPEncrypt, acct.SMTPHost)
	}
	if acct.Email != "lg@example.net" || acct.Username != "lg@example.net" {
		t.Errorf("address not trimmed: %q", acct.Email)
	}
}

func TestLoginRateLimitHoldsUnderConcurrency(t *testing.T) {
	const limit = 5
	a, _ := newTestAuth(t, discover.New(own, nil, false), limit)

	var asked atomic.Int32
	gate := make(chan struct{})
	a.verify = func(context.Context, session.AccountSession) error {
		asked.Add(1)
		<-gate
		return errors.New("wrong password")
	}

	var wg sync.WaitGroup
	var limited atomic.Int32
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := a.Login(context.Background(), request("203.0.113.9:4000", nil), session.AccountSession{})
			if errors.Is(err, ErrRateLimited) {
				limited.Add(1)
			}
		}()
	}
	// The 45 that are over the limit return without asking the server.
	for limited.Load() < 50-limit {
		runtime.Gosched()
	}
	close(gate)
	wg.Wait()

	if got := asked.Load(); got != limit {
		t.Errorf("the mail server was asked %d times at once, want at most %d", got, limit)
	}

	// Another address is not affected.
	a.verify = func(context.Context, session.AccountSession) error { return nil }
	if _, err := a.Login(context.Background(), request("203.0.113.10:4000", nil), session.AccountSession{Email: "a@example.net"}); err != nil {
		t.Errorf("a different client was limited too: %v", err)
	}
}

// Signing in successfully does not use up the allowance.
func TestSuccessfulLoginsAreNotCounted(t *testing.T) {
	a, _ := newTestAuth(t, discover.New(own, nil, false), 3)
	a.verify = func(context.Context, session.AccountSession) error { return nil }
	for i := 0; i < 20; i++ {
		if _, err := a.Login(context.Background(), request("203.0.113.9:4000", nil), session.AccountSession{Email: "a@example.net"}); err != nil {
			t.Fatalf("login %d: %v", i, err)
		}
	}
}

func cookieRequest(ids string) *http.Request {
	r := httptest.NewRequest("GET", "http://webmail.example.net/", nil)
	r.AddCookie(&http.Cookie{Name: cookieName, Value: ids})
	return r
}

// A session for a server the installation does not sign people in to is
// over, and removed.
func TestSessionForAnotherServerIsDropped(t *testing.T) {
	a, store := newTestAuth(t, discover.New(own, nil, false), 10)

	ours, _ := store.Create(session.AccountSession{Email: "lg@example.net", IMAPHost: "mail.example.net", IMAPPort: 993, SMTPHost: "mail.example.net"})
	theirs, _ := store.Create(session.AccountSession{Email: "victim@example.net", IMAPHost: "evil.example.org", IMAPPort: 993, SMTPHost: "evil.example.org"})

	sess, err := a.SessionFromRequest(cookieRequest(theirs.ID + "," + ours.ID))
	if err != nil || sess == nil {
		t.Fatalf("session: %v, %v", sess, err)
	}
	if len(sess.Accounts) != 1 || sess.Accounts[0].Email != "lg@example.net" {
		t.Errorf("accounts: %+v", sess.Accounts)
	}
	if sess.CSRFToken != ours.CSRFToken {
		t.Error("the CSRF token is not the surviving session's")
	}
	if gone, _ := store.Get(theirs.ID); gone != nil {
		t.Error("the other server's session is still stored")
	}

	sess, err = a.SessionFromRequest(cookieRequest(theirs.ID))
	if err != nil || sess != nil {
		t.Errorf("a cookie with only a dropped session: %v, %v", sess, err)
	}
}

// A store that cannot be read is an error, not "signed out".
func TestSessionStoreErrorIsReported(t *testing.T) {
	a, store := newTestAuth(t, discover.New(own, nil, false), 10)
	sess, _ := store.Create(session.AccountSession{Email: "lg@example.net", IMAPHost: "mail.example.net", IMAPPort: 993, SMTPHost: "mail.example.net"})
	store.Close()

	got, err := a.SessionFromRequest(cookieRequest(sess.ID))
	if err == nil {
		t.Errorf("got session %v and no error from a closed store", got)
	}

	// No cookie is simply not signed in, whatever state the store is in.
	if got, err := a.SessionFromRequest(httptest.NewRequest("GET", "/", nil)); got != nil || err != nil {
		t.Errorf("no cookie: %v, %v", got, err)
	}
}

func TestSameOrigin(t *testing.T) {
	cases := []struct {
		headers map[string]string
		want    bool
	}{
		{map[string]string{"Sec-Fetch-Site": "same-origin"}, true},
		{map[string]string{"Sec-Fetch-Site": "none"}, true},
		{map[string]string{"Sec-Fetch-Site": "cross-site"}, false},
		{map[string]string{"Sec-Fetch-Site": "same-site"}, false},
		// Sec-Fetch-Site wins over a matching Origin.
		{map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "http://webmail.example.net"}, false},
		{map[string]string{"Origin": "http://webmail.example.net"}, true},
		{map[string]string{"Origin": "https://WEBMAIL.example.net"}, true},
		{map[string]string{"Origin": "https://evil.example.org"}, false},
		{map[string]string{"Origin": "https://webmail.example.net.evil.example.org"}, false},
		{map[string]string{"Origin": "null"}, false},
		// Not a browser form: nothing to protect.
		{nil, true},
	}
	for _, c := range cases {
		if got := SameOrigin(request("203.0.113.9:4000", c.headers)); got != c.want {
			t.Errorf("%v: got %v, want %v", c.headers, got, c.want)
		}
	}
}

// Forwarding headers are believed from this machine and from configured
// proxies, and from nobody else.
func TestForwardingHeadersNeedATrustedPeer(t *testing.T) {
	saved := trustedProxies
	t.Cleanup(func() { trustedProxies = saved })
	if err := TrustProxies([]string{"10.9.0.0/16", "192.0.2.7", ""}); err != nil {
		t.Fatal(err)
	}
	if err := TrustProxies([]string{"not-an-address"}); err == nil {
		t.Error("a bad proxy address was accepted")
	}

	spoof := map[string]string{"X-Real-IP": "198.51.100.1", "X-Forwarded-For": "198.51.100.2, 198.51.100.3", "X-Forwarded-Proto": "https"}
	cases := []struct {
		remote    string
		headers   map[string]string
		wantIP    string
		wantHTTPS bool
	}{
		{"203.0.113.9:4000", spoof, "203.0.113.9", false},
		{"127.0.0.1:4000", spoof, "198.51.100.1", true},
		{"[::1]:4000", spoof, "198.51.100.1", true},
		{"10.9.3.4:4000", spoof, "198.51.100.1", true},
		{"192.0.2.7:4000", spoof, "198.51.100.1", true},
		{"192.0.2.8:4000", spoof, "192.0.2.8", false},
		// Without X-Real-IP, the entry the proxy itself appended counts.
		{"127.0.0.1:4000", map[string]string{"X-Forwarded-For": "6.6.6.6, 198.51.100.3"}, "198.51.100.3", false},
		{"127.0.0.1:4000", nil, "127.0.0.1", false},
	}
	for _, c := range cases {
		r := request(c.remote, c.headers)
		if got := ClientIP(r); got != c.wantIP {
			t.Errorf("%s: client %q, want %q", c.remote, got, c.wantIP)
		}
		if got := IsHTTPS(r); got != c.wantHTTPS {
			t.Errorf("%s: https %v, want %v", c.remote, got, c.wantHTTPS)
		}
	}

	direct := request("203.0.113.9:4000", nil)
	direct.TLS = &tls.ConnectionState{}
	if !IsHTTPS(direct) {
		t.Error("a TLS connection is not HTTPS")
	}
}

func TestValidateCSRF(t *testing.T) {
	a, _ := newTestAuth(t, discover.New(own, nil, false), 10)
	sess := &session.Session{CSRFToken: "tok"}
	if !a.ValidateCSRF(request("127.0.0.1:1", map[string]string{"X-CSRF-Token": "tok"}), sess) {
		t.Error("the right token was refused")
	}
	if a.ValidateCSRF(request("127.0.0.1:1", map[string]string{"X-CSRF-Token": "other"}), sess) {
		t.Error("a wrong token was accepted")
	}
	if a.ValidateCSRF(request("127.0.0.1:1", nil), &session.Session{}) {
		t.Error("an empty token matched an empty session token")
	}
}
