package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/lgforsberg/bifrost-webmail/internal/auth"
)

func (h *Handlers) AddAccountPage(w http.ResponseWriter, r *http.Request) {
	data := h.page(r, "Add Account", "", h.loginData("", ""))
	h.render(w, r, "add_account.html", data)
}

func (h *Handlers) AddAccountSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	email := strings.TrimSpace(r.FormValue("email"))

	fail := func(err error) {
		data := h.page(r, "Add Account", "", h.loginData(signInError(err), email))
		w.WriteHeader(http.StatusUnauthorized)
		h.render(w, r, "add_account.html", data)
	}

	acct, err := h.accountFromForm(r)
	if err != nil {
		fail(err)
		return
	}

	sess, err := h.auth.Login(r.Context(), r, acct)
	if err != nil {
		h.logger.Info("add account failed", "ip", auth.ClientIP(r), "err", err)
		fail(err)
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
	if err := h.store.Delete(targetID); err != nil {
		h.logger.Error("removing an account could not delete its session", "err", err)
		http.Error(w, "could not remove the account, try again", http.StatusServiceUnavailable)
		return
	}

	if len(sess.SessionIDs) == 1 {
		clearSessionsCookie(w, r)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}

	removeSessionID(w, r, targetID)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
