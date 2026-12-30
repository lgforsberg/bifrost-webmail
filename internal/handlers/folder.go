package handlers

import "net/http"

func (h *Handlers) CreateFolder(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("name")
	if name == "" {
		http.Error(w, "name required", http.StatusBadRequest)
		return
	}

	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]

	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		http.Error(w, "connection failed", http.StatusServiceUnavailable)
		return
	}
	defer client.Close()

	if err := client.CreateFolder(r.Context(), name); err != nil {
		h.logger.Error("create folder", "name", name, "err", err)
		http.Error(w, "failed to create folder", http.StatusInternalServerError)
		return
	}

	w.Header().Set("HX-Redirect", folderPath(name))
	w.WriteHeader(http.StatusOK)
}

func (h *Handlers) RenameFolder(w http.ResponseWriter, r *http.Request) {
	folder := r.PathValue("folder")
	newName := r.FormValue("name")
	if newName == "" {
		http.Error(w, "name required", http.StatusBadRequest)
		return
	}

	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]

	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		http.Error(w, "connection failed", http.StatusServiceUnavailable)
		return
	}
	defer client.Close()

	if err := client.RenameFolder(r.Context(), folder, newName); err != nil {
		h.logger.Error("rename folder", "old", folder, "new", newName, "err", err)
		http.Error(w, "failed to rename folder", http.StatusInternalServerError)
		return
	}

	w.Header().Set("HX-Redirect", folderPath(newName))
	w.WriteHeader(http.StatusOK)
}

func (h *Handlers) DeleteFolder(w http.ResponseWriter, r *http.Request) {
	folder := r.PathValue("folder")

	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]

	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		http.Error(w, "connection failed", http.StatusServiceUnavailable)
		return
	}
	defer client.Close()

	if err := client.DeleteFolder(r.Context(), folder); err != nil {
		h.logger.Error("delete folder", "name", folder, "err", err)
		http.Error(w, "failed to delete folder", http.StatusInternalServerError)
		return
	}

	w.Header().Set("HX-Redirect", "/inbox")
	w.WriteHeader(http.StatusOK)
}
