package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lgforsberg/bifrost-webmail/internal/discover"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
)

const cookieName = "webmail_sessions"

func (h *Handlers) LoginPage(w http.ResponseWriter, r *http.Request) {
	if sess := h.auth.SessionFromRequest(r); sess != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	data := h.page(r, "Sign in", "", nil)
	h.render(w, r, "login.html", data)
}

func (h *Handlers) LoginSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	email := r.FormValue("email")
	password := r.FormValue("password")
	imapHost := r.FormValue("imap_host")
	imapPortStr := r.FormValue("imap_port")
	smtpHost := r.FormValue("smtp_host")
	smtpPortStr := r.FormValue("smtp_port")

	if email == "" || password == "" {
		h.loginError(w, r, "Email and password are required")
		return
	}

	imapPort := 0
	if imapPortStr != "" {
		if p, err := strconv.Atoi(imapPortStr); err == nil {
			imapPort = p
		}
	}

	smtpPort := 0
	if smtpPortStr != "" {
		if p, err := strconv.Atoi(smtpPortStr); err == nil {
			smtpPort = p
		}
	}

	imapEncrypt := r.FormValue("imap_encrypt")
	smtpEncrypt := r.FormValue("smtp_encrypt")

	if imapHost == "" {
		disc, err := discover.Discover(email)
		if err == nil {
			imapHost = disc.IMAPHost
			imapPort = disc.IMAPPort
			imapEncrypt = disc.IMAPEncrypt
			smtpHost = disc.SMTPHost
			smtpPort = disc.SMTPPort
			smtpEncrypt = disc.SMTPEncrypt
		} else {
			h.loginError(w, r, "Could not detect mail server. Please enter server settings manually.")
			return
		}
	}

	if imapPort == 0 {
		imapPort = 993
	}
	if smtpPort == 0 {
		smtpPort = 587
	}
	if smtpHost == "" {
		smtpHost = imapHost
	}
	if imapEncrypt == "" {
		imapEncrypt = "tls"
	}
	if smtpEncrypt == "" {
		smtpEncrypt = "starttls"
	}

	acct := session.AccountSession{
		Email:       email,
		IMAPHost:    imapHost,
		IMAPPort:    imapPort,
		IMAPEncrypt: imapEncrypt,
		SMTPHost:    smtpHost,
		SMTPPort:    smtpPort,
		SMTPEncrypt: smtpEncrypt,
		Username:    email,
		Password:    password,
		IsMailHost:  discover.IsMailHostDomain(email),
	}

	sess, err := h.auth.Login(r.Context(), r, acct)
	if err != nil {
		h.logger.Debug("login failed", "email", email, "err", err)
		h.loginError(w, r, "Invalid email or password")
		return
	}

	addSessionID(w, r, sess.ID, h.store, sess.Account.Email)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *Handlers) TokenLogin(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if token == "" {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}

	if !h.cfg.MailHost.Enabled || h.cfg.MailHost.APIAddr == "" {
		h.loginError(w, r, "Login links are not available on this server")
		return
	}

	acct, err := h.validateMailHostToken(token)
	if err != nil {
		h.logger.Debug("token login failed", "err", err)
		h.loginError(w, r, "Invalid or expired login link")
		return
	}

	sess, err := h.store.Create(*acct)
	if err != nil {
		h.logger.Error("create session from token", "err", err)
		h.loginError(w, r, "Could not create session")
		return
	}

	addSessionID(w, r, sess.ID, h.store, sess.Account.Email)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *Handlers) validateMailHostToken(token string) (*session.AccountSession, error) {
	url := h.cfg.MailHost.APIAddr + "/auth/validate-token/" + token

	resp, err := http.Get(url)
	if err != nil {
		return nil, fmt.Errorf("validate token: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("token validation failed (status %d)", resp.StatusCode)
	}

	var result struct {
		Email       string `json:"email"`
		DisplayName string `json:"displayName"`
		Password    string `json:"password"`
		IMAPHost    string `json:"imapHost"`
		IMAPPort    int    `json:"imapPort"`
		IMAPEncrypt string `json:"imapEncrypt"`
		SMTPHost    string `json:"smtpHost"`
		SMTPPort    int    `json:"smtpPort"`
		SMTPEncrypt string `json:"smtpEncrypt"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode token response: %w", err)
	}

	return &session.AccountSession{
		Email:       result.Email,
		DisplayName: result.DisplayName,
		IMAPHost:    result.IMAPHost,
		IMAPPort:    result.IMAPPort,
		IMAPEncrypt: result.IMAPEncrypt,
		SMTPHost:    result.SMTPHost,
		SMTPPort:    result.SMTPPort,
		SMTPEncrypt: result.SMTPEncrypt,
		Username:    result.Email,
		Password:    result.Password,
		IsMailHost:  true,
	}, nil
}

func (h *Handlers) Logout(w http.ResponseWriter, r *http.Request) {
	for _, id := range getSessionIDs(r) {
		h.store.Delete(id)
	}
	clearSessionsCookie(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (h *Handlers) loginError(w http.ResponseWriter, r *http.Request, msg string) {
	data := h.page(r, "Sign in", "", map[string]string{"Error": msg})
	w.WriteHeader(http.StatusUnauthorized)
	h.render(w, r, "login.html", data)
}

// --- Cookie helpers for comma-separated session IDs ---
// Session IDs are hex tokens, so commas are safe delimiters.
// (JSON arrays with double quotes are rejected by Go's net/http cookie parser.)

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func getSessionIDs(r *http.Request) []string {
	cookie, err := r.Cookie(cookieName)
	if err != nil || cookie.Value == "" {
		return nil
	}
	return strings.Split(cookie.Value, ",")
}

func setSessionsCookie(w http.ResponseWriter, r *http.Request, ids []string) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    strings.Join(ids, ","),
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   30 * 24 * 3600,
	})
}

// addSessionID prepends a new session ID to the cookie, replacing any existing
// session for the same email address (duplicate prevention).
func addSessionID(w http.ResponseWriter, r *http.Request, newID string, store *session.Store, email string) {
	ids := getSessionIDs(r)

	var kept []string
	if len(ids) > 0 {
		existing, _ := store.GetMultiple(ids)
		for _, s := range existing {
			if s.Account.Email != email {
				kept = append(kept, s.ID)
			} else {
				store.Delete(s.ID)
			}
		}
	}

	setSessionsCookie(w, r, append([]string{newID}, kept...))
}

func removeSessionID(w http.ResponseWriter, r *http.Request, removeID string) {
	ids := getSessionIDs(r)
	var kept []string
	for _, id := range ids {
		if id != removeID {
			kept = append(kept, id)
		}
	}
	setSessionsCookie(w, r, kept)
}

func reorderSessionIDs(w http.ResponseWriter, r *http.Request, activeID string) {
	ids := getSessionIDs(r)
	reordered := []string{activeID}
	for _, id := range ids {
		if id != activeID {
			reordered = append(reordered, id)
		}
	}
	setSessionsCookie(w, r, reordered)
}

func clearSessionsCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
	})
}
