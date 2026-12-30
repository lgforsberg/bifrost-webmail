package handlers

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/lgforsberg/bifrost-webmail/internal/netguard"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
)

// maxProxiedImage bounds what one image may cost to fetch and pass on.
const maxProxiedImage = 10 << 20

// proxyDialControl vets every address the image proxy connects to, after DNS
// and on each redirect, so a name that resolves to an internal address is
// refused as surely as the address itself. Tests replace it to reach a local
// server.
var proxyDialControl = netguard.DialControl

var proxyClient = &http.Client{
	Timeout: 10 * time.Second,
	Transport: &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout: 5 * time.Second,
			Control: func(network, address string, c syscall.RawConn) error {
				return proxyDialControl(network, address, c)
			},
		}).DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		MaxIdleConns:          20,
		IdleConnTimeout:       60 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return errors.New("redirect to a non-web address")
		}
		return nil
	},
}

// ImageProxy fetches a remote image for an HTML message, so the sender sees
// the server rather than the reader's address. It answers with images only:
// anything else, SVG included because it can carry script, is refused, and
// what is passed on is marked so a browser will not run it even when opened
// directly.
//
// It fetches only addresses the webmail itself wrote into a message it
// showed to this session: each carries a signature in its path. An address
// that a message, or another site, wrote on its own has none and is
// refused.
func (h *Handlers) ImageProxy(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("url")
	sess := sessionFromContext(r.Context())
	if sess == nil || !hmac.Equal([]byte(r.PathValue("sig")), []byte(h.imageSignature(sess, raw))) {
		http.Error(w, "not an image from a message you opened", http.StatusForbidden)
		return
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		http.Error(w, "not a web address", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		http.Error(w, "bad address", http.StatusBadRequest)
		return
	}
	req.Header.Set("User-Agent", "Bifrost-Webmail-ImageProxy")
	req.Header.Set("Accept", "image/avif,image/webp,image/png,image/jpeg,image/gif,image/*;q=0.8")

	resp, err := proxyClient.Do(req)
	if err != nil {
		h.logger.Debug("image proxy fetch", "host", u.Host, "err", err)
		http.Error(w, "fetch failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		http.Error(w, "fetch failed", http.StatusBadGateway)
		return
	}

	// Read what decides the type before answering, so a refusal is still a
	// clean error.
	head := make([]byte, 512)
	n, _ := io.ReadFull(resp.Body, head)
	head = head[:n]
	ct, ok := imageContentType(resp.Header.Get("Content-Type"), head)
	if !ok {
		http.Error(w, "not an image", http.StatusUnsupportedMediaType)
		return
	}

	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Write(head)
	io.Copy(w, io.LimitReader(resp.Body, maxProxiedImage-int64(len(head))))
}

// imageProxyPath is where the image proxy answers; a signature follows it.
const imageProxyPath = "/proxy/image/"

// imageProxyURL is the address under which sess may fetch a remote image
// through the proxy. It has no "&" in it, so it can be written into an
// attribute and a style block alike.
func (h *Handlers) imageProxyURL(sess *session.Session, address string) string {
	return imageProxyPath + h.imageSignature(sess, address) + "?url=" + url.QueryEscape(address)
}

// imageSignature ties an address to the session it was shown to.
func (h *Handlers) imageSignature(sess *session.Session, address string) string {
	mac := hmac.New(sha256.New, h.cfg.SessionKey[:])
	mac.Write([]byte("image-proxy\n" + sess.ID + "\n" + address))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:16])
}

// imageContentType decides what an upstream response is. A declared image
// type is believed, except SVG; a generic or missing one is sniffed, and
// sniffing never yields SVG.
func imageContentType(declared string, head []byte) (string, bool) {
	mediaType, _, _ := mime.ParseMediaType(declared)
	mediaType = strings.ToLower(mediaType)
	switch {
	case strings.Contains(mediaType, "svg"):
		return "", false
	case strings.HasPrefix(mediaType, "image/"):
		return mediaType, true
	case mediaType == "" || mediaType == "application/octet-stream" || mediaType == "binary/octet-stream":
		sniffed := http.DetectContentType(head)
		if strings.HasPrefix(sniffed, "image/") && !strings.Contains(sniffed, "svg") {
			return sniffed, true
		}
	}
	return "", false
}
