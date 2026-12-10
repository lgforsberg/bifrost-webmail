package handlers

import (
	"fmt"
	"net/http"
	"strconv"

	maillib "github.com/lgforsberg/bifrost/mail"
	"github.com/lgforsberg/bifrost-webmail/internal/sanitize"
)

type messageViewData struct {
	Message *maillib.Message
	Folder  string
	Error   string
}

func (h *Handlers) MessageView(w http.ResponseWriter, r *http.Request) {
	folder := r.PathValue("folder")
	uidStr := r.PathValue("uid")
	uid, err := strconv.ParseUint(uidStr, 10, 32)
	if err != nil {
		http.Error(w, "invalid uid", http.StatusBadRequest)
		return
	}

	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]

	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		data := h.page(r, "Message", "", &messageViewData{Error: "Could not connect to mail server"})
		h.render(w, r, "message.html", data)
		return
	}
	defer client.Close()

	msg, err := client.FetchMessage(r.Context(), folder, uint32(uid), false)
	if err != nil {
		data := h.page(r, "Message", "", &messageViewData{Error: fmt.Sprintf("Could not load message: %v", err)})
		h.render(w, r, "message.html", data)
		return
	}

	msg.Folder = folder

	if msg.HTMLBody != "" {
		msg.HTMLBody = sanitize.HTML(msg.HTMLBody)
		msg.HTMLBody = sanitize.ProxifyImages(msg.HTMLBody, "/proxy/image")
	}

	data := h.page(r, msg.Subject, "", &messageViewData{
		Message: msg,
		Folder:  folder,
	})
	h.render(w, r, "message.html", data)
}

func (h *Handlers) MarkRead(w http.ResponseWriter, r *http.Request) {
	h.flagAction(w, r, func(client *maillib.IMAPClient, folder string, uid uint32) error {
		return client.MarkRead(r.Context(), folder, uid)
	})
}

func (h *Handlers) MarkUnread(w http.ResponseWriter, r *http.Request) {
	h.flagAction(w, r, func(client *maillib.IMAPClient, folder string, uid uint32) error {
		return client.MarkUnread(r.Context(), folder, uid)
	})
}

func (h *Handlers) DeleteMessage(w http.ResponseWriter, r *http.Request) {
	h.flagAction(w, r, func(client *maillib.IMAPClient, folder string, uid uint32) error {
		return client.DeleteMessage(r.Context(), folder, uid)
	})
}

func (h *Handlers) MoveMessage(w http.ResponseWriter, r *http.Request) {
	target := r.FormValue("target")
	if target == "" {
		http.Error(w, "target folder required", http.StatusBadRequest)
		return
	}
	h.flagAction(w, r, func(client *maillib.IMAPClient, folder string, uid uint32) error {
		return client.MoveMessage(r.Context(), uid, folder, target)
	})
}

func (h *Handlers) ArchiveMessage(w http.ResponseWriter, r *http.Request) {
	h.flagAction(w, r, func(client *maillib.IMAPClient, folder string, uid uint32) error {
		return maillib.Archive(r.Context(), client, folder, []uint32{uid})
	})
}

func (h *Handlers) flagAction(w http.ResponseWriter, r *http.Request, action func(*maillib.IMAPClient, string, uint32) error) {
	folder := r.PathValue("folder")
	uidStr := r.PathValue("uid")
	uid, err := strconv.ParseUint(uidStr, 10, 32)
	if err != nil {
		http.Error(w, "invalid uid", http.StatusBadRequest)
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

	if err := action(client, folder, uint32(uid)); err != nil {
		h.logger.Error("message action", "folder", folder, "uid", uid, "err", err)
		http.Error(w, "action failed", http.StatusInternalServerError)
		return
	}

	redirect := "/inbox"
	if folder != "INBOX" {
		redirect = "/folder/" + folder
	}
	w.Header().Set("HX-Redirect", redirect)
	w.WriteHeader(http.StatusOK)
}

func (h *Handlers) DownloadAttachment(w http.ResponseWriter, r *http.Request) {
	folder := r.PathValue("folder")
	uidStr := r.PathValue("uid")
	filename := r.PathValue("filename")

	uid, err := strconv.ParseUint(uidStr, 10, 32)
	if err != nil {
		http.Error(w, "invalid uid", http.StatusBadRequest)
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

	msg, err := client.FetchMessage(r.Context(), folder, uint32(uid), true)
	if err != nil {
		http.Error(w, "message not found", http.StatusNotFound)
		return
	}

	for _, att := range msg.Attachments {
		if att.Filename == filename {
			w.Header().Set("Content-Type", att.ContentType)
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, att.Filename))
			w.Write(att.Data)
			return
		}
	}

	http.Error(w, "attachment not found", http.StatusNotFound)
}
