package handlers

import (
	"fmt"
	"mime"
	"net/http"
	"strconv"

	"github.com/lgforsberg/bifrost-webmail/internal/sanitize"
	maillib "github.com/lgforsberg/bifrost/mail"
)

type messageViewData struct {
	Message       *maillib.Message
	Folder        string
	FolderDisplay string
	FolderPath    string
	Error         string
	// RemoteImages is how many web images the message refers to.
	// ImagesShown says whether they were loaded (?images=1) or left out.
	RemoteImages int
	ImagesShown  bool
}

// MessageView opens one message. An htmx request aimed at the reading pane
// gets just that pane. Anything else gets the whole mail view with the
// folder's list beside it, so a deep link or a reload looks the same as
// clicking through.
func (h *Handlers) MessageView(w http.ResponseWriter, r *http.Request) {
	folder := r.PathValue("folder")
	uid, err := strconv.ParseUint(r.PathValue("uid"), 10, 32)
	if err != nil {
		http.Error(w, "invalid uid", http.StatusBadRequest)
		return
	}

	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]
	paneOnly := htmxTarget(r) == targetReader

	reader := &messageViewData{Folder: folder, FolderDisplay: folderLabel(folder, "", ""), FolderPath: folderPath(folder)}
	view := &mailViewData{Reader: reader}
	if !paneOnly {
		view.List = &inboxData{Folder: folder, FolderDisplay: reader.FolderDisplay, FolderPath: reader.FolderPath, Page: 1}
	}
	title := "Message"
	nav := ""

	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		reader.Error = "Could not connect to mail server"
		if view.List != nil {
			view.List.Error = reader.Error
		}
	} else {
		defer client.Close()
		if view.List != nil {
			// Only the full page needs to know what the folder is for: the
			// list header, the highlighted nav item and the Delete wording.
			fs := h.listFolders(r.Context(), client)
			role := fs.roleOf(folder)
			f, _ := fs.get(folder)
			nav = role
			view.List.Role = role
			view.List.FolderDisplay = folderLabel(folder, role, f.Delimiter)
			if role != "" {
				view.List.FolderPath = rolePath(role)
			}
			reader.FolderDisplay, reader.FolderPath = view.List.FolderDisplay, view.List.FolderPath
		}
		if msg, err := client.FetchMessage(r.Context(), folder, uint32(uid), false); err != nil {
			reader.Error = fmt.Sprintf("Could not load message: %v", err)
		} else {
			msg.Folder = folder
			if msg.HTMLBody != "" {
				msg.HTMLBody = sanitize.HTML(msg.HTMLBody)
				reader.ImagesShown = r.URL.Query().Get("images") == "1"
				msg.HTMLBody, reader.RemoteImages = sanitize.RemoteImages(msg.HTMLBody, "/proxy/image", reader.ImagesShown)
			}
			reader.Message = msg
			title = msg.Subject
		}
		// Load the list after the message so the row already shows as read.
		if view.List != nil {
			h.loadList(r.Context(), client, view.List, uint32(uid))
		}
	}

	data := h.page(r, title, nav, view)
	if paneOnly {
		h.renderBlocks(w, "mail.html", data, "htmx-title", "reader")
		return
	}
	h.render(w, r, "mail.html", data)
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

// DeleteMessage moves the message to Trash. Only a message already in Trash
// is erased for good, as in every other mail client.
func (h *Handlers) DeleteMessage(w http.ResponseWriter, r *http.Request) {
	h.flagAction(w, r, func(client *maillib.IMAPClient, folder string, uid uint32) error {
		_, err := maillib.TrashMessages(r.Context(), client, folder, []uint32{uid})
		return err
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

	w.Header().Set("HX-Redirect", folderPath(folder))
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
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": att.Filename}))
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Write(att.Data)
			return
		}
	}

	http.Error(w, "attachment not found", http.StatusNotFound)
}
