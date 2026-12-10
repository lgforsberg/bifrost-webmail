package auth

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	maillib "github.com/lgforsberg/bifrost/mail"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
)

const cookieName = "webmail_sessions"

type Auth struct {
	store  *session.Store
	logger *slog.Logger

	rateMu    sync.Mutex
	rateLimit int
	attempts  map[string][]time.Time
}

func New(store *session.Store, rateLimit int, logger *slog.Logger) *Auth {
	return &Auth{
		store:     store,
		logger:    logger,
		rateLimit: rateLimit,
		attempts:  make(map[string][]time.Time),
	}
}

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

// Login verifies credentials, creates a per-account session, and returns it.
// The caller is responsible for managing the session cookie.
func (a *Auth) Login(ctx context.Context, r *http.Request, acct session.AccountSession) (*session.SingleSession, error) {
	ip := clientIP(r)
	if !a.checkRate(ip) {
		return nil, fmt.Errorf("too many login attempts, try again later")
	}

	if err := a.VerifyCredentials(ctx, acct); err != nil {
		a.recordAttempt(ip)
		return nil, err
	}

	sess, err := a.store.Create(acct)
	if err != nil {
		return nil, fmt.Errorf("creating session: %w", err)
	}

	return sess, nil
}

// SessionFromRequest reads the session cookie (JSON array of IDs),
// looks up all valid sessions, and assembles a composite Session.
func (a *Auth) SessionFromRequest(r *http.Request) *session.Session {
	cookie, err := r.Cookie(cookieName)
	if err != nil || cookie.Value == "" {
		return nil
	}

	ids := strings.Split(cookie.Value, ",")

	singles, err := a.store.GetMultiple(ids)
	if err != nil || len(singles) == 0 {
		return nil
	}

	validIDs := make([]string, len(singles))
	accounts := make([]session.AccountSession, len(singles))
	for i, s := range singles {
		validIDs[i] = s.ID
		accounts[i] = s.Account
	}

	a.store.TouchMultiple(validIDs)

	return &session.Session{
		ID:         singles[0].ID,
		Accounts:   accounts,
		ActiveIdx:  0,
		SessionIDs: validIDs,
		CreatedAt:  singles[0].CreatedAt,
		LastSeen:   singles[0].LastSeen,
		CSRFToken:  singles[0].CSRFToken,
	}
}

// ValidateCSRF checks the CSRF token on state-changing requests.
func (a *Auth) ValidateCSRF(r *http.Request, sess *session.Session) bool {
	token := r.Header.Get("X-CSRF-Token")
	if token == "" {
		token = r.FormValue("_csrf")
	}
	return token != "" && token == sess.CSRFToken
}

func (a *Auth) checkRate(ip string) bool {
	a.rateMu.Lock()
	defer a.rateMu.Unlock()

	cutoff := time.Now().Add(-1 * time.Minute)
	attempts := a.attempts[ip]

	valid := attempts[:0]
	for _, t := range attempts {
		if t.After(cutoff) {
			valid = append(valid, t)
		}
	}
	a.attempts[ip] = valid

	return len(valid) < a.rateLimit
}

func (a *Auth) recordAttempt(ip string) {
	a.rateMu.Lock()
	defer a.rateMu.Unlock()
	a.attempts[ip] = append(a.attempts[ip], time.Now())
}

func clientIP(r *http.Request) string {
	if fwd := r.Header.Get("X-Real-IP"); fwd != "" {
		return fwd
	}
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		parts := strings.SplitN(fwd, ",", 2)
		return strings.TrimSpace(parts[0])
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return ip
}
