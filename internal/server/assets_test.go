package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	webmail "github.com/lgforsberg/bifrost-webmail"
)

func TestAssetCaching(t *testing.T) {
	a, err := newAssets(webmail.StaticFS)
	if err != nil {
		t.Fatal(err)
	}

	url := a.assetURL("css/base.css")
	path, version, ok := strings.Cut(url, "?v=")
	if !ok || path != "/static/css/base.css" || len(version) != 12 {
		t.Fatalf("assetURL = %q, want /static/css/base.css?v=<12 hex>", url)
	}
	if got := a.assetURL("css/missing.css"); got != "/static/css/missing.css" {
		t.Errorf("unknown asset URL = %q, want it unversioned", got)
	}

	serve := func(target string, header ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", target, nil)
		for i := 0; i+1 < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		http.StripPrefix("/static/", a).ServeHTTP(w, r)
		return w
	}

	tests := []struct {
		name      string
		target    string
		header    []string
		status    int
		cacheCtrl string
	}{
		{"current version is immutable", url, nil, 200, "public, max-age=31536000, immutable"},
		{"no version revalidates", "/static/css/base.css", nil, 200, "no-cache"},
		{"stale version revalidates", "/static/css/base.css?v=000000000000", nil, 200, "no-cache"},
		{"unchanged file is not resent", "/static/css/base.css", []string{"If-None-Match", `"` + version + `"`}, 304, "no-cache"},
		{"missing file", "/static/css/missing.css", nil, 404, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := serve(tt.target, tt.header...)
			if w.Code != tt.status {
				t.Errorf("status = %d, want %d", w.Code, tt.status)
			}
			if got := w.Header().Get("Cache-Control"); got != tt.cacheCtrl {
				t.Errorf("Cache-Control = %q, want %q", got, tt.cacheCtrl)
			}
		})
	}
}
