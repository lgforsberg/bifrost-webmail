package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/lgforsberg/bifrost-webmail/internal/discover"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
	maillib "github.com/lgforsberg/bifrost/mail"
)

const cookieName = "webmail_sessions"

// ErrRateLimited is returned by Login when an address has failed too often.
var ErrRateLimited = errors.New("too many login attempts, try again later")

// Auth signs people in and tells who a request is from.
//
// Who someone is, is the address they proved to the mail server the policy
// sent them to. Nothing a visitor types chooses that server unless the
// installation allows other servers.
type Auth struct {
	store  *session.Store
	policy *discover.Policy
	logger *slog.Logger

	// verify proves an address and password against its mail server.
	// Tests replace it.
	verify func(ctx context.Context, acct session.AccountSession) error

	rateMu    sync.Mutex
	rateLimit int
	attempts  map[string][]time.Time
	rateCalls int
}

func New(store *session.Store, policy *discover.Policy, rateLimit int, logger *slog.Logger) *Auth {
	a := &Auth{
		store:     store,
		policy:    policy,
		logger:    logger,
		rateLimit: rateLimit,
		attempts:  make(map[string][]time.Time),
	}
	a.verify = a.VerifyCredentials
	return a
}

// Policy is where this installation lets people sign in.
func (a *Auth) Policy() *discover.Policy { return a.policy }

// VerifyCredentials attempts an IMAP login to validate credentials.
func (a *Auth) VerifyCredentials(ctx context.Context, acct session.AccountSession) error {
	cfg := maillib.AccountConfig{
		Address:        acct.Email,
		IMAPHost:       acct.IMAPHost,
		IMAPPort:       acct.IMAPPort,
		IMAPEncryption: acct.IMAPEncrypt,
		Username:       acct.Username,
		Password:       acct.Password,
	}

	client := maillib.NewIMAPClient(cfg, a.logger)
	if err := client.Connect(ctx); err != nil {
		return fmt.Errorf("IMAP auth failed: %w", err)
	}
	client.Close()
	return nil
}

// Account builds the account an address signs in to, from the policy. custom
// is what was typed under "Server settings", or nil.
func (a *Auth) Account(ctx context.Context, email, password string, custom *discover.ServerConfig) (session.AccountSession, error) {
	email = strings.TrimSpace(email)
	srv, err := a.policy.Resolve(ctx, email, custom)
	if err != nil {
		return session.AccountSession{}, err
	}
	return session.AccountSession{
		Email:       email,
		IMAPHost:    srv.IMAPHost,
		IMAPPort:    srv.IMAPPort,
		IMAPEncrypt: srv.IMAPEncrypt,
		SMTPHost:    srv.SMTPHost,
		SMTPPort:    srv.SMTPPort,
		SMTPEncrypt: srv.SMTPEncrypt,
		Username:    email,
		Password:    password,
	}, nil
}

// Login verifies credentials, creates a per-account session, and returns it.
// The caller is responsible for managing the session cookie.
func (a *Auth) Login(ctx context.Context, r *http.Request, acct session.AccountSession) (*session.SingleSession, error) {
	// The attempt is counted before the mail server is asked and uncounted
	// if it succeeds, so requests sent at the same moment cannot all see
	// the same unused allowance.
	ip := ClientIP(r)
	if !a.reserve(ip) {
		return nil, ErrRateLimited
	}

	if err := a.verify(ctx, acct); err != nil {
		return nil, err
	}
	a.release(ip)

	sess, err := a.store.Create(acct)
	if err != nil {
		return nil, fmt.Errorf("creating session: %w", err)
	}

	return sess, nil
}

// SessionFromRequest reads the session cookie (a comma-separated list of
// IDs), looks up the valid sessions, and assembles a composite Session.
//
// A nil session with a nil error means the request is not signed in. An
// error means the session store could not be read: the caller should say
// the service is unavailable, not send a signed-in person to the login
// page.
func (a *Auth) SessionFromRequest(r *http.Request) (*session.Session, error) {
	cookie, err := r.Cookie(cookieName)
	if err != nil || cookie.Value == "" {
		return nil, nil
	}

	ids := strings.Split(cookie.Value, ",")

	singles, err := a.store.GetMultiple(ids)
	if err != nil {
		return nil, err
	}

	var (
		validIDs []string
		accounts []session.AccountSession
		kept     []*session.SingleSession
	)
	for _, s := range singles {
		// A session for a server this installation no longer signs people
		// in to is over.
		if !a.policy.Permits(s.Account.IMAPHost, s.Account.IMAPPort, s.Account.SMTPHost) {
			if err := a.store.Delete(s.ID); err != nil {
				a.logger.Error("deleting session for a server no longer allowed", "err", err)
			}
			continue
		}
		kept = append(kept, s)
		validIDs = append(validIDs, s.ID)
		accounts = append(accounts, s.Account)
	}
	if len(kept) == 0 {
		return nil, nil
	}

	// Only the account in use is kept alive, and not on every request: an
	// account nobody looks at runs into its idle limit, and the store sees
	// one write a minute instead of one per click.
	active := kept[0]
	if time.Since(active.LastSeen) > time.Minute {
		if err := a.store.Touch(active.ID); err != nil {
			a.logger.Warn("refreshing session", "err", err)
		}
	}

	return &session.Session{
		ID:         active.ID,
		Accounts:   accounts,
		ActiveIdx:  0,
		SessionIDs: validIDs,
		CreatedAt:  active.CreatedAt,
		LastSeen:   active.LastSeen,
		CSRFToken:  active.CSRFToken,
	}, nil
}

// ValidateCSRF checks the CSRF token on state-changing requests.
func (a *Auth) ValidateCSRF(r *http.Request, sess *session.Session) bool {
	token := r.Header.Get("X-CSRF-Token")
	if token == "" {
		token = r.FormValue("_csrf")
	}
	return token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(sess.CSRFToken)) == 1
}

// SameOrigin reports whether a request comes from this site's own pages.
// The routes that have no session to carry a CSRF token, signing in and
// out, use it instead: a form on another site cannot sign a browser in to
// someone else's mailbox, or out of its own.
//
// Browsers say where a request comes from in Sec-Fetch-Site, and in Origin
// on every cross-site POST. A request with neither is not from a browser
// form and carries no ambient authority worth protecting.
func SameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		// "none" is a request the person started themselves, from the
		// address bar or a bookmark.
		return site == "same-origin" || site == "none"
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

// --- Rate limiting -------------------------------------------------------

// reserve counts an attempt for ip if it has allowance left.
func (a *Auth) reserve(ip string) bool {
	a.rateMu.Lock()
	defer a.rateMu.Unlock()

	now := time.Now()
	if a.rateCalls++; a.rateCalls%256 == 0 {
		a.prune(now)
	}

	valid := recent(a.attempts[ip], now)
	if len(valid) >= a.rateLimit {
		a.attempts[ip] = valid
		return false
	}
	a.attempts[ip] = append(valid, now)
	return true
}

// release uncounts the attempt of a login that succeeded.
func (a *Auth) release(ip string) {
	a.rateMu.Lock()
	defer a.rateMu.Unlock()
	if n := len(a.attempts[ip]); n > 1 {
		a.attempts[ip] = a.attempts[ip][:n-1]
	} else {
		delete(a.attempts, ip)
	}
}

// prune forgets addresses with no attempt in the last minute.
func (a *Auth) prune(now time.Time) {
	for ip, at := range a.attempts {
		if len(recent(at, now)) == 0 {
			delete(a.attempts, ip)
		}
	}
}

func recent(attempts []time.Time, now time.Time) []time.Time {
	cutoff := now.Add(-time.Minute)
	valid := attempts[:0]
	for _, t := range attempts {
		if t.After(cutoff) {
			valid = append(valid, t)
		}
	}
	return valid
}

// --- Reverse proxy headers -------------------------------------------------

// trustedProxies are the peers whose X-Real-IP, X-Forwarded-For and
// X-Forwarded-Proto are believed. By default that is this machine only,
// which is where the sample Nginx config runs. From anyone else the headers
// are something the client wrote.
var trustedProxies = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
}

// TrustProxies adds networks (CIDR, or a single address) whose forwarding
// headers are believed. Call it before serving.
func TrustProxies(cidrs []string) error {
	for _, c := range cidrs {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		p, err := netip.ParsePrefix(c)
		if err != nil {
			addr, aerr := netip.ParseAddr(c)
			if aerr != nil {
				return fmt.Errorf("trusted proxy %q: %w", c, err)
			}
			p = netip.PrefixFrom(addr, addr.BitLen())
		}
		trustedProxies = append(trustedProxies, p)
	}
	return nil
}

func peer(r *http.Request) (netip.Addr, string) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, _ := netip.ParseAddr(host)
	return ip.Unmap(), host
}

func fromTrustedProxy(r *http.Request) bool {
	ip, _ := peer(r)
	if !ip.IsValid() {
		return false
	}
	for _, p := range trustedProxies {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// ClientIP is the address a request came from: what a trusted proxy says,
// otherwise the peer itself.
func ClientIP(r *http.Request) string {
	_, direct := peer(r)
	if !fromTrustedProxy(r) {
		return direct
	}
	if fwd := strings.TrimSpace(r.Header.Get("X-Real-IP")); fwd != "" {
		return fwd
	}
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		// The last entry is the one the trusted proxy added; earlier ones
		// are whatever the client sent.
		parts := strings.Split(fwd, ",")
		return strings.TrimSpace(parts[len(parts)-1])
	}
	return direct
}

// IsHTTPS reports whether the person's browser reached the site over TLS,
// directly or through a trusted proxy that says so.
func IsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return fromTrustedProxy(r) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
