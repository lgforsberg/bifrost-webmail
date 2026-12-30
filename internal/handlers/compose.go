package handlers

import (
	"net/http"
	"strconv"

	maillib "github.com/lgforsberg/bifrost/mail"
)

type composeData struct {
	ReplyTo     *maillib.Message
	Forward     *maillib.Message
	Draft       *maillib.Message
	DraftUID    uint32
	DraftFolder string
	Error       string

	// To and Subject prefill a new message, as a mailto: link asks.
	To      string
	Subject string
}

func (h *Handlers) ComposeForm(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]

	cd := composeData{To: r.URL.Query().Get("to"), Subject: r.URL.Query().Get("subject")}

	// Handle reply / forward / edit-draft query params
	if folder := r.URL.Query().Get("reply_folder"); folder != "" {
		uidStr := r.URL.Query().Get("reply_uid")
		uid, _ := strconv.ParseUint(uidStr, 10, 32)
		replyAll := r.URL.Query().Get("reply_all") == "true"

		client, err := h.imapClient(r.Context(), acct)
		if err == nil {
			defer client.Close()
			msg, err := client.FetchMessage(r.Context(), folder, uint32(uid), true)
			if err == nil {
				_ = replyAll
				cd.ReplyTo = msg
			}
		}
	}

	if folder := r.URL.Query().Get("forward_folder"); folder != "" {
		uidStr := r.URL.Query().Get("forward_uid")
		uid, _ := strconv.ParseUint(uidStr, 10, 32)

		client, err := h.imapClient(r.Context(), acct)
		if err == nil {
			defer client.Close()
			msg, err := client.FetchMessage(r.Context(), folder, uint32(uid), true)
			if err == nil {
				cd.Forward = msg
			}
		}
	}

	data := h.page(r, "Compose", "compose", &cd)
	h.render(w, r, "compose.html", data)
}

func (h *Handlers) ComposeSend(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
	}

	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]

	opts := maillib.SendOptions{
		From:    maillib.Address{Name: acct.DisplayName, Address: acct.Email},
		Subject: r.FormValue("subject"),
	}

	// Parse recipients
	opts.To = parseAddresses(r.FormValue("to"))
	opts.Cc = parseAddresses(r.FormValue("cc"))
	opts.Bcc = parseAddresses(r.FormValue("bcc"))

	// Body
	if htmlBody := r.FormValue("html_body"); htmlBody != "" {
		opts.HTMLBody = htmlBody
	}
	opts.TextBody = r.FormValue("text_body")

	// Reply headers
	if inReplyTo := r.FormValue("in_reply_to"); inReplyTo != "" {
		opts.InReplyTo = inReplyTo
	}

	// Handle attachments from multipart form
	if r.MultipartForm != nil {
		for _, fh := range r.MultipartForm.File["attachments"] {
			f, err := fh.Open()
			if err != nil {
				continue
			}
			data := make([]byte, fh.Size)
			f.Read(data)
			f.Close()

			opts.Attachments = append(opts.Attachments, maillib.Attachment{
				Filename:    fh.Filename,
				ContentType: fh.Header.Get("Content-Type"),
				Size:        fh.Size,
				Data:        data,
			})
		}
	}

	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		http.Error(w, "connection failed", http.StatusServiceUnavailable)
		return
	}
	defer client.Close()

	cfg := h.accountConfig(acct)
	if _, err := maillib.Send(r.Context(), cfg, client, opts, true, h.logger); err != nil {
		h.logger.Error("send failed", "err", err)
		http.Error(w, "send failed: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// If this was a draft, delete it
	if draftUID := r.FormValue("draft_uid"); draftUID != "" {
		if uid, err := strconv.ParseUint(draftUID, 10, 32); err == nil {
			draftFolder := r.FormValue("draft_folder")
			if draftFolder == "" {
				draftFolder = "Drafts"
			}
			client.DeleteMessage(r.Context(), draftFolder, uint32(uid))
		}
	}

	w.Header().Set("HX-Redirect", "/inbox")
	w.WriteHeader(http.StatusOK)
}

func (h *Handlers) ComposeDraft(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
	}

	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]

	opts := maillib.SendOptions{
		From:    maillib.Address{Name: acct.DisplayName, Address: acct.Email},
		To:      parseAddresses(r.FormValue("to")),
		Cc:      parseAddresses(r.FormValue("cc")),
		Subject: r.FormValue("subject"),
	}

	if htmlBody := r.FormValue("html_body"); htmlBody != "" {
		opts.HTMLBody = htmlBody
	}
	opts.TextBody = r.FormValue("text_body")

	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		http.Error(w, "connection failed", http.StatusServiceUnavailable)
		return
	}
	defer client.Close()

	uid, err := maillib.SaveDraft(r.Context(), client, opts)
	if err != nil {
		h.logger.Error("save draft failed", "err", err)
		http.Error(w, "save draft failed", http.StatusInternalServerError)
		return
	}

	// Delete old draft version if updating
	if oldUID := r.FormValue("draft_uid"); oldUID != "" {
		if old, err := strconv.ParseUint(oldUID, 10, 32); err == nil {
			draftFolder := r.FormValue("draft_folder")
			if draftFolder == "" {
				draftFolder = "Drafts"
			}
			client.DeleteMessage(r.Context(), draftFolder, uint32(old))
		}
	}

	w.Header().Set("HX-Trigger", `{"draftSaved": {"uid": `+strconv.FormatUint(uint64(uid), 10)+`}}`)
	w.WriteHeader(http.StatusOK)
}
