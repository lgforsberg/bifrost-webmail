package handlers

import (
	"errors"
	"net/http"

	maillib "github.com/lgforsberg/bifrost/mail"
)

func (h *Handlers) Approvals(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]

	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		http.Error(w, "connection failed", http.StatusServiceUnavailable)
		return
	}
	defer client.Close()

	draftsFolder, err := client.FindSpecialFolder(r.Context(), "\\Drafts")
	if err != nil {
		draftsFolder = "Drafts"
	}

	criteria := maillib.SearchCriteria{
		Keywords: []string{"$PendingApproval"},
		Limit:    50,
	}

	envelopes, err := client.Search(r.Context(), draftsFolder, criteria)
	if err != nil {
		h.logger.Error("search approvals", "err", err)
		envelopes = nil
	}

	data := h.page(r, "Pending Approvals", "approvals", map[string]any{
		"Messages": envelopes,
		"Folder":   draftsFolder,
	})
	h.render(w, r, "approvals.html", data)
}

func (h *Handlers) ApproveMessage(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]

	uid, ok := parseUID(r.FormValue("uid"))
	if !ok {
		http.Error(w, "invalid uid", http.StatusBadRequest)
		return
	}

	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		http.Error(w, "connection failed", http.StatusServiceUnavailable)
		return
	}
	defer client.Close()

	cfg := h.accountConfig(acct)
	if _, err := maillib.SendDraft(r.Context(), cfg, client, uid, h.logger); err != nil {
		h.logger.Error("approve send failed", "err", err)
		http.Error(w, "send failed: "+err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("HX-Redirect", "/approvals")
	w.WriteHeader(http.StatusOK)
}

func (h *Handlers) RejectMessage(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]

	uid, ok := parseUID(r.FormValue("uid"))
	if !ok {
		http.Error(w, "invalid uid", http.StatusBadRequest)
		return
	}

	folder := r.FormValue("folder")
	if folder == "" {
		folder = "Drafts"
	}

	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		http.Error(w, "connection failed", http.StatusServiceUnavailable)
		return
	}
	defer client.Close()

	// A rejected draft goes to Trash like any deleted message, so a
	// rejection by mistake can be undone. permanent is never set here: a
	// draft that somehow sits in Trash already is left where it is.
	if _, err := h.trashMessages(r.Context(), client, folder, []uint32{uid}, false); err != nil && !errors.Is(err, errAlreadyInTrash) {
		h.logger.Error("reject: moving draft to Trash", "err", err)
		http.Error(w, "The draft could not be moved to Trash", http.StatusInternalServerError)
		return
	}

	w.Header().Set("HX-Redirect", "/approvals")
	w.WriteHeader(http.StatusOK)
}
