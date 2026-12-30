package handlers

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"syscall"
	"testing"

	"github.com/lgforsberg/bifrost-webmail/internal/config"
	"github.com/lgforsberg/bifrost-webmail/internal/netguard"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
)

func TestProxyDialRefusesInternalAddresses(t *testing.T) {
	for _, addr := range []string{
		"127.0.0.1:80", "10.0.0.5:443", "172.16.1.1:80", "192.168.1.1:80", "169.254.169.254:80",
		"0.0.0.0:80", "100.64.0.1:80", "[::1]:80", "[fd00::1]:80", "[fe80::1]:80", "[::ffff:127.0.0.1]:80",
		"[64:ff9b::7f00:1]:80", "224.0.0.1:80",
	} {
		if netguard.DialControl("tcp", addr, nil) == nil {
			t.Errorf("%s: allowed, want refused", addr)
		}
	}
	for _, addr := range []string{"93.184.216.34:443", "[2606:2800:220:1:248:1893:25c8:1946]:443"} {
		if err := netguard.DialControl("tcp", addr, nil); err != nil {
			t.Errorf("%s: %v, want allowed", addr, err)
		}
	}
}

func TestImageProxy(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pic.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write(png)
		case "/unlabelled":
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(png)
		case "/page.html":
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<script>alert(1)</script>")
		case "/logo.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			io.WriteString(w, `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`)
		case "/to-internal":
			http.Redirect(w, r, "http://127.0.0.1:1/secret", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	h := &Handlers{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), cfg: &config.Config{SessionKey: [32]byte{9}}}
	sess := &session.Session{ID: "session-one"}
	// request asks the proxy for target as sess, with the signature sig.
	request := func(sess *session.Session, sig, target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("GET", imageProxyPath+sig+"?url="+url.QueryEscape(target), nil)
		r.SetPathValue("sig", sig)
		h.ImageProxy(rec, r.WithContext(session.WithSession(r.Context(), sess)))
		return rec
	}
	fetch := func(target string) *httptest.ResponseRecorder {
		return request(sess, h.imageSignature(sess, target), target)
	}

	t.Run("an internal address is refused", func(t *testing.T) {
		if rec := fetch(upstream.URL + "/pic.png"); rec.Code != http.StatusBadGateway {
			t.Errorf("status %d, want 502: the test server is on 127.0.0.1", rec.Code)
		}
	})

	// From here on, let the proxy reach the local test server, but nothing
	// else on this machine: 127.0.0.1:1 is still refused.
	allowed := strings.TrimPrefix(upstream.URL, "http://")
	saved := proxyDialControl
	proxyDialControl = func(network, address string, c syscall.RawConn) error {
		if address == allowed {
			return nil
		}
		return netguard.DialControl(network, address, c)
	}
	defer func() { proxyDialControl = saved }()

	for _, tc := range []struct {
		path   string
		status int
		ctype  string
	}{
		{"/pic.png", http.StatusOK, "image/png"},
		{"/unlabelled", http.StatusOK, "image/png"},
		{"/page.html", http.StatusUnsupportedMediaType, ""},
		{"/logo.svg", http.StatusUnsupportedMediaType, ""},
		{"/to-internal", http.StatusBadGateway, ""},
		{"/missing", http.StatusBadGateway, ""},
	} {
		rec := fetch(upstream.URL + tc.path)
		if rec.Code != tc.status {
			t.Errorf("%s: status %d, want %d", tc.path, rec.Code, tc.status)
			continue
		}
		if tc.status != http.StatusOK {
			if strings.Contains(rec.Body.String(), "alert") {
				t.Errorf("%s: upstream content passed through", tc.path)
			}
			continue
		}
		if ct := rec.Header().Get("Content-Type"); ct != tc.ctype {
			t.Errorf("%s: Content-Type %q, want %q", tc.path, ct, tc.ctype)
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
			t.Errorf("%s: CSP %q lacks sandbox", tc.path, csp)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: no nosniff", tc.path)
		}
	}

	// Only an address the webmail signed for this session is fetched.
	pic := upstream.URL + "/pic.png"
	good := h.imageSignature(sess, pic)
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"no signature":             request(sess, "", pic),
		"a made-up signature":      request(sess, "AAAAAAAAAAAAAAAAAAAAAA", pic),
		"another address's":        request(sess, h.imageSignature(sess, upstream.URL+"/unlabelled"), pic),
		"another session's":        request(&session.Session{ID: "session-two"}, good, pic),
		"the address then changed": request(sess, good, pic+"?track=1"),
	} {
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", name, rec.Code)
		}
	}
	if u := h.imageProxyURL(sess, "https://a.example/x.png?a=1&b=2"); strings.ContainsAny(u, "&\"'<> ") {
		t.Errorf("proxy address %q needs escaping where it is written", u)
	}

	for _, bad := range []string{"javascript:alert(1)", "file:///etc/passwd", "ftp://example.com/x.png", "/relative.png"} {
		if rec := fetch(bad); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", bad, rec.Code)
		}
	}
}
