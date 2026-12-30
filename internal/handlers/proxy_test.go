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
)

func TestRefuseInternalAddress(t *testing.T) {
	for _, addr := range []string{
		"127.0.0.1:80", "10.0.0.5:443", "172.16.1.1:80", "192.168.1.1:80", "169.254.169.254:80",
		"0.0.0.0:80", "100.64.0.1:80", "[::1]:80", "[fd00::1]:80", "[fe80::1]:80", "[::ffff:127.0.0.1]:80",
		"[64:ff9b::7f00:1]:80", "224.0.0.1:80",
	} {
		if refuseInternalAddress("tcp", addr, nil) == nil {
			t.Errorf("%s: allowed, want refused", addr)
		}
	}
	for _, addr := range []string{"93.184.216.34:443", "[2606:2800:220:1:248:1893:25c8:1946]:443"} {
		if err := refuseInternalAddress("tcp", addr, nil); err != nil {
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

	h := &Handlers{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	fetch := func(target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ImageProxy(rec, httptest.NewRequest("GET", "/proxy/image?url="+url.QueryEscape(target), nil))
		return rec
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
		return refuseInternalAddress(network, address, c)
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

	for _, bad := range []string{"javascript:alert(1)", "file:///etc/passwd", "ftp://example.com/x.png", "/relative.png"} {
		if rec := fetch(bad); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", bad, rec.Code)
		}
	}
}
