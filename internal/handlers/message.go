package handlers

import (
	"fmt"
	"mime"
	"net/http"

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
	uid, ok := parseUID(r.PathValue("uid"))
	if !ok {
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
		if msg, err := client.FetchMessage(r.Context(), folder, uid, false); err != nil {
			reader.Error = fmt.Sprintf("Could not load message: %v", err)
		} else {
			msg.Folder = folder
			if msg.HTMLBody != "" {
				msg.HTMLBody = sanitize.HTML(msg.HTMLBody)
				reader.ImagesShown = r.URL.Query().Get("images") == "1"
				msg.HTMLBody, reader.RemoteImages = sanitize.RemoteImages(msg.HTMLBody, reader.ImagesShown, func(address string) string {
					return h.imageProxyURL(sess, address)
				})
				msg.HTMLBody = messageFrame(msg.HTMLBody, r, reader.ImagesShown)
			}
			reader.Message = msg
			title = msg.Subject
		}
		// Load the list after the message so the row already shows as read.
		if view.List != nil {
			h.loadList(r.Context(), client, view.List, uid)
		}
	}

	data := h.page(r, title, nav, view)
	if paneOnly {
		h.renderBlocks(w, "mail.html", data, "htmx-title", "reader")
		return
	}
	h.render(w, r, "mail.html", data)
}

// messageFrame puts a content security policy in front of a message's HTML,
// for the frame it is shown in. The policy is what keeps a message from
// reaching the network: nothing loads at all, except inline styles, images
// carried in the message itself and, once the reader asked for images, the
// image proxy. Finding and rewriting remote addresses (sanitize.RemoteImages)
// is done for the reader's convenience; whatever it misses, a font, a
// stylesheet, an address written in a way it does not know, stops here.
//
// The frame also inherits the page's own policy, and both apply.
func messageFrame(body string, r *http.Request, imagesShown bool) string {
	img := "data:"
	if imagesShown {
		img += proxySources(r.Host)
	}
	return `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src ` +
		img + `; form-action 'none'; base-uri 'none'">` + body
}

// proxySources names the image proxy, and only it, as a place images may
// come from. A policy cannot say "this site, that path" without the site's
// name, so it is taken from the request, for both schemes since the
// application cannot always tell which the browser used. A name that is not
// plainly a host name yields nothing, and images stay out.
func proxySources(host string) string {
	if host == "" || len(host) > 255 {
		return ""
	}
	for _, c := range host {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '.' || c == '-' || c == ':' || c == '[' || c == ']':
		default:
			return ""
		}
	}
	return " http://" + host + imageProxyPath + " https://" + host + imageProxyPath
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

func (h *Handlers) flagAction(w http.ResponseWriter, r *http.Request, action func(*maillib.IMAPClient, string, uint32) error) {
	folder := r.PathValue("folder")
	uid, ok := parseUID(r.PathValue("uid"))
	if !ok {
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

	if err := action(client, folder, uid); err != nil {
		h.logger.Error("message action", "folder", folder, "uid", uid, "err", err)
		http.Error(w, "action failed", http.StatusInternalServerError)
		return
	}

	w.Header().Set("HX-Redirect", folderPath(folder))
	w.WriteHeader(http.StatusOK)
}

func (h *Handlers) DownloadAttachment(w http.ResponseWriter, r *http.Request) {
	folder := r.PathValue("folder")
	filename := r.PathValue("filename")
	uid, ok := parseUID(r.PathValue("uid"))
	if !ok {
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

	msg, err := client.FetchMessage(r.Context(), folder, uid, true)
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
