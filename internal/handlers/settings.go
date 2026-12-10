package handlers

import "net/http"

func (h *Handlers) Settings(w http.ResponseWriter, r *http.Request) {
	data := h.page(r, "Settings", "settings", nil)
	h.render(w, r, "settings.html", data)
}

func (h *Handlers) SaveSettings(w http.ResponseWriter, r *http.Request) {
	// Will be expanded as settings are added
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}
