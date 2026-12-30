package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lgforsberg/bifrost-webmail/internal/auth"
	"github.com/lgforsberg/bifrost-webmail/internal/discover"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
)

const cookieName = "webmail_sessions"

// loginData is what login.html and add_account.html are given.
type loginData struct {
	Error string
	// ServerSettings shows the fields for naming a mail server, which
	// exist only when the installation allows servers other than its own.
	ServerSettings bool
	// NoServer says the installation cannot sign anyone in as configured.
	NoServer bool
	Email    string
}

func (h *Handlers) loginData(msg, email string) *loginData {
	p := h.auth.Policy()
	return &loginData{
		Error:          msg,
		ServerSettings: p.AllowOther,
		NoServer:       !p.AllowOther && !p.HasServer(),
		Email:          email,
	}
}

func (h *Handlers) LoginPage(w http.ResponseWriter, r *http.Request) {
	if sess, _ := h.auth.SessionFromRequest(r); sess != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	data := h.page(r, "Sign in", "", h.loginData("", ""))
	h.render(w, r, "login.html", data)
}

// accountFromForm reads a sign-in form. Where the account's mail lives is
// the policy's decision (internal/discover): the server fields of the form
// count only when the installation allows other servers, and then only
// after being checked.
func (h *Handlers) accountFromForm(r *http.Request) (session.AccountSession, error) {
	email := strings.TrimSpace(r.FormValue("email"))
	password := r.FormValue("password")
	if email == "" || password == "" {
		return session.AccountSession{}, errMissingCredentials
	}

	var custom *discover.ServerConfig
	if host := strings.TrimSpace(r.FormValue("imap_host")); host != "" {
		custom = &discover.ServerConfig{IMAPHost: host, SMTPHost: r.FormValue("smtp_host")}
		custom.IMAPPort, _ = strconv.Atoi(r.FormValue("imap_port"))
		custom.SMTPPort, _ = strconv.Atoi(r.FormValue("smtp_port"))
	}
	return h.auth.Account(r.Context(), email, password, custom)
}

var errMissingCredentials = errors.New("email and password are required")

// signInError turns a failed sign-in into what the person is told. A wrong
// password and a mail server that is down read the same on purpose.
func signInError(err error) string {
	switch {
	case errors.Is(err, errMissingCredentials):
		return "Email and password are required"
	case errors.Is(err, discover.ErrBadAddress):
		return "That is not an email address"
	case errors.Is(err, discover.ErrNoServer):
		return "This webmail has no mail server configured"
	case errors.Is(err, discover.ErrUnknown):
		return "Could not find the mail server for this address. Enter the server settings."
	case errors.Is(err, discover.ErrBadServer):
		return "Those server settings are not allowed: " + strings.TrimPrefix(err.Error(), discover.ErrBadServer.Error()+": ")
	case errors.Is(err, auth.ErrRateLimited):
		return "Too many attempts. Wait a minute and try again."
	default:
		return "Invalid email or password"
	}
}

func (h *Handlers) LoginSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	email := strings.TrimSpace(r.FormValue("email"))

	acct, err := h.accountFromForm(r)
	if err != nil {
		h.loginError(w, r, signInError(err), email)
		return
	}

	sess, err := h.auth.Login(r.Context(), r, acct)
	if err != nil {
		// Without the address: a mistyped one is often a password.
		h.logger.Info("login failed", "ip", auth.ClientIP(r), "err", err)
		h.loginError(w, r, signInError(err), email)
		return
	}

	addSessionID(w, r, sess.ID, h.store, sess.Account.Email)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *Handlers) Logout(w http.ResponseWriter, r *http.Request) {
	failed := false
	for _, id := range getSessionIDs(r) {
		err := h.store.Delete(id)
		if err != nil {
			// Once more: a busy database is the usual reason.
			err = h.store.Delete(id)
		}
		if err != nil {
			h.logger.Error("sign-out could not delete a session", "err", err)
			failed = true
		}
	}
	if failed {
		// The cookie stays: a session that could not be removed is still
		// good for whoever holds its ID, and saying "signed out" over it
		// would be untrue. The person can see that and try again.
		http.Error(w, "Signing out did not complete. Please go back and try again.", http.StatusServiceUnavailable)
		return
	}
	clearSessionsCookie(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (h *Handlers) loginError(w http.ResponseWriter, r *http.Request, msg, email string) {
	data := h.page(r, "Sign in", "", h.loginData(msg, email))
	w.WriteHeader(http.StatusUnauthorized)
	h.render(w, r, "login.html", data)
}

// --- Cookie helpers for comma-separated session IDs ---
// Session IDs are hex tokens, so commas are safe delimiters.
// (JSON arrays with double quotes are rejected by Go's net/http cookie parser.)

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
		Secure:   auth.IsHTTPS(r),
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
		Secure:   auth.IsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
	})
}
