package handlers

import (
	"net/http"
	"strings"
	"unicode"

	"github.com/lgforsberg/bifrost-webmail/internal/session"
)

const settingDisplayName = "display_name"

type settingsData struct {
	DisplayName string
	Saved       bool
	Error       string
}

func (h *Handlers) Settings(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]
	data := &settingsData{DisplayName: h.displayName(acct), Saved: r.URL.Query().Get("saved") == "1"}
	h.render(w, r, "settings.html", h.page(r, "Settings", "settings", data))
}

// SaveSettings stores the settings of the account in use.
func (h *Handlers) SaveSettings(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]

	name := cleanDisplayName(r.FormValue("display_name"))
	if err := h.store.SetAccountSetting(acct.Email, settingDisplayName, name); err != nil {
		h.logger.Error("saving settings", "err", err)
		data := &settingsData{DisplayName: name, Error: "The settings could not be saved. Please try again."}
		w.WriteHeader(http.StatusInternalServerError)
		h.render(w, r, "settings.html", h.page(r, "Settings", "settings", data))
		return
	}
	http.Redirect(w, r, "/settings?saved=1", http.StatusSeeOther)
}

// displayName is the name the account's mail is sent under: "Eva Forsberg"
// in "Eva Forsberg <eva@example.com>". Empty means the bare address.
func (h *Handlers) displayName(acct *session.AccountSession) string {
	name, err := h.store.AccountSetting(acct.Email, settingDisplayName)
	if err != nil {
		h.logger.Warn("reading the display name", "err", err)
		return acct.DisplayName
	}
	if name == "" {
		return acct.DisplayName
	}
	return name
}

// cleanDisplayName keeps a typed name to one line of ordinary characters.
func cleanDisplayName(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)), " ")
	if r := []rune(s); len(r) > 100 {
		s = string(r[:100])
	}
	return s
}
