package server

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"strings"
)

// assets fingerprints the embedded static files so a deploy reaches browsers
// straight away. Templates link assets through assetURL, which appends
// ?v=<content hash>; a URL with the current hash is safe to cache forever.
// A request without it, or with a stale one, must revalidate, and gets a
// 304 while the file is unchanged.
type assets struct {
	files http.Handler
	hash  map[string]string // path under static/ → short content hash
}

func newAssets(staticFS fs.FS) (*assets, error) {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}

	a := &assets{files: http.FileServer(http.FS(sub)), hash: map[string]string{}}
	err = fs.WalkDir(sub, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(sub, path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		a.hash[path] = hex.EncodeToString(sum[:])[:12]
		return nil
	})
	return a, err
}

// assetURL is the "asset" template func: "css/base.css" becomes
// "/static/css/base.css?v=<hash>".
func (a *assets) assetURL(path string) string {
	if h, ok := a.hash[path]; ok {
		return "/static/" + path + "?v=" + h
	}
	return "/static/" + path
}

// ServeHTTP serves a request already stripped of its /static/ prefix.
func (a *assets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h, ok := a.hash[strings.TrimPrefix(r.URL.Path, "/")]
	switch {
	case ok && r.URL.Query().Get("v") == h:
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case ok:
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", `"`+h+`"`)
	}
	a.files.ServeHTTP(w, r)
}
