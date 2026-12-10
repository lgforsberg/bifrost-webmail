package handlers

import (
	"net/http"
	"strconv"

	"github.com/lgforsberg/bifrost-webmail/internal/discover"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
)

func (h *Handlers) AddAccountPage(w http.ResponseWriter, r *http.Request) {
	data := h.page(r, "Add Account", "", nil)
	h.render(w, r, "add_account.html", data)
}

func (h *Handlers) AddAccountSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	email := r.FormValue("email")
	password := r.FormValue("password")
	imapHost := r.FormValue("imap_host")
	smtpHost := r.FormValue("smtp_host")

	if email == "" || password == "" {
		http.Error(w, "email and password required", http.StatusBadRequest)
		return
	}

	imapPort := 0
	if p := r.FormValue("imap_port"); p != "" {
		if parsed, err := strconv.Atoi(p); err == nil {
			imapPort = parsed
		}
	}

	smtpPort := 0
	if p := r.FormValue("smtp_port"); p != "" {
		if parsed, err := strconv.Atoi(p); err == nil {
			smtpPort = parsed
		}
	}

	imapEncrypt := ""
	smtpEncrypt := ""

	if imapHost == "" {
		if disc, err := discover.Discover(email); err == nil {
			imapHost = disc.IMAPHost
			imapPort = disc.IMAPPort
			imapEncrypt = disc.IMAPEncrypt
			smtpHost = disc.SMTPHost
			smtpPort = disc.SMTPPort
			smtpEncrypt = disc.SMTPEncrypt
		}
	}

	if imapHost == "" {
		imapHost = discover.DefaultIMAPHost()
	}
	if imapPort == 0 {
		imapPort = 993
	}
	if smtpHost == "" {
		smtpHost = imapHost
	}
	if smtpPort == 0 {
		smtpPort = 587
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
		h.logger.Debug("add account failed", "email", email, "err", err)
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}

	addSessionID(w, r, sess.ID, h.store, sess.Account.Email)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *Handlers) SwitchAccount(w http.ResponseWriter, r *http.Request) {
	idxStr := r.PathValue("idx")
	idx, err := strconv.Atoi(idxStr)
	if err != nil {
		http.Error(w, "invalid index", http.StatusBadRequest)
		return
	}

	sess := sessionFromContext(r.Context())
	if idx < 0 || idx >= len(sess.SessionIDs) {
		http.Error(w, "invalid account", http.StatusBadRequest)
		return
	}

	reorderSessionIDs(w, r, sess.SessionIDs[idx])

	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", "/")
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *Handlers) RemoveAccount(w http.ResponseWriter, r *http.Request) {
	idxStr := r.PathValue("idx")
	idx, err := strconv.Atoi(idxStr)
	if err != nil {
		http.Error(w, "invalid index", http.StatusBadRequest)
		return
	}

	sess := sessionFromContext(r.Context())
	if idx < 0 || idx >= len(sess.SessionIDs) {
		http.Error(w, "invalid account", http.StatusBadRequest)
		return
	}

	targetID := sess.SessionIDs[idx]
	h.store.Delete(targetID)

	if len(sess.SessionIDs) == 1 {
		clearSessionsCookie(w, r)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}

	removeSessionID(w, r, targetID)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
