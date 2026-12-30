package handlers

import (
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// maxProxiedImage bounds what one image may cost to fetch and pass on.
const maxProxiedImage = 10 << 20

// proxyDialControl vets every address the image proxy connects to, after DNS
// and on each redirect, so a name that resolves to an internal address is
// refused as surely as the address itself. Tests replace it to reach a local
// server.
var proxyDialControl = refuseInternalAddress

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

var errInternalAddress = errors.New("refusing to fetch from an internal address")

// blockedPrefixes are ranges that net/netip's predicates leave out but that
// no public image lives in.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),      // "this network"
	netip.MustParsePrefix("100.64.0.0/10"),  // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),   // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"),  // benchmarking
	netip.MustParsePrefix("240.0.0.0/4"),    // reserved
	netip.MustParsePrefix("64:ff9b::/96"),   // NAT64, which can reach IPv4 internals
	netip.MustParsePrefix("64:ff9b:1::/48"), // local-use NAT64
	netip.MustParsePrefix("2001:db8::/32"),  // documentation
}

func refuseInternalAddress(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return errInternalAddress
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return errInternalAddress
		}
	}
	return nil
}

// ImageProxy fetches a remote image for an HTML message, so the sender sees
// the server rather than the reader's address. It answers with images only:
// anything else, SVG included because it can carry script, is refused, and
// what is passed on is marked so a browser will not run it even when opened
// directly.
func (h *Handlers) ImageProxy(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("url")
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
