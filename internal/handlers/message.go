package handlers

import (
	"encoding/base64"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"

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
	// IsDraft offers "Edit draft" in place of the reply actions.
	IsDraft bool
	// Attachments, in the order the message has them. That position is how
	// a download asks for one.
	Attachments []carriedAttachment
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
		if msg, err := fetchMessage(r.Context(), client, folder, uid, false); err != nil {
			if reader.Error = tooLarge(err); reader.Error == "" {
				reader.Error = fmt.Sprintf("Could not load message: %v", err)
			}
		} else {
			msg.Folder = folder
			if msg.HTMLBody != "" {
				reader.ImagesShown = r.URL.Query().Get("images") == "1"
				clean := sanitize.Message(msg.HTMLBody, sanitize.Options{
					ShowRemote: reader.ImagesShown,
					Proxy:      func(address string) string { return h.imageProxyURL(sess, address) },
					Inline:     inlinePictures(msg.Attachments),
				})
				reader.RemoteImages = clean.Remote
				msg.HTMLBody = messageFrame(clean.HTML, r, reader.ImagesShown)
			}
			reader.Message = msg
			// Edit draft is offered for a draft in the Drafts folder, which
			// is the only place Compose opens one from.
			if maillib.HasKeyword(msg.Flags, `\Draft`) {
				if drafts, err := client.DraftsFolder(r.Context()); err == nil && sameFolder(drafts, folder) {
					reader.IsDraft = true
				}
			}
			reader.Attachments = carried(msg.Attachments)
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
// image proxy. Finding and rewriting remote addresses (sanitize.Message)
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

// inlinePictures is how a message's HTML gets the pictures that came with
// it: a cid: address names a part of the message by its Content-ID, and the
// part is written into the page as a data: address. Nothing is fetched for
// it, so it shows whether or not remote images do.
//
// Only bitmap pictures, and only up to a size: the page carries each one in
// full.
func inlinePictures(attachments []maillib.Attachment) func(contentID string) string {
	const maxOne, maxAll = 2 << 20, 8 << 20
	used := 0
	done := map[string]string{}
	return func(contentID string) string {
		if data, ok := done[contentID]; ok {
			return data
		}
		data := ""
		for _, a := range attachments {
			if contentID == "" || a.ContentID != contentID {
				continue
			}
			ctype, _, _ := strings.Cut(strings.ToLower(a.ContentType), ";")
			switch ctype = strings.TrimSpace(ctype); ctype {
			case "image/png", "image/jpeg", "image/jpg", "image/gif", "image/webp", "image/bmp":
				if len(a.Data) <= maxOne && used+len(a.Data) <= maxAll {
					used += len(a.Data)
					data = "data:" + ctype + ";base64," + base64.StdEncoding.EncodeToString(a.Data)
				}
			}
			break
		}
		done[contentID] = data
		return data
	}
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

// DownloadAttachment sends one attachment of a message, found by its
// position. The name in the address is for the browser and the person; two
// attachments may share a name, and a sender may give none.
func (h *Handlers) DownloadAttachment(w http.ResponseWriter, r *http.Request) {
	folder := r.PathValue("folder")
	uid, ok := parseUID(r.PathValue("uid"))
	index, err := strconv.Atoi(r.PathValue("index"))
	if !ok || err != nil || index < 0 {
		http.Error(w, "no such attachment", http.StatusBadRequest)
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

	// Peek: saving an attachment is not reading the message.
	msg, err := fetchMessage(r.Context(), client, folder, uid, true)
	if err != nil {
		if text := tooLarge(err); text != "" {
			http.Error(w, text, http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "message not found", http.StatusNotFound)
		return
	}
	if index >= len(msg.Attachments) {
		http.Error(w, "attachment not found", http.StatusNotFound)
		return
	}
	att := msg.Attachments[index]

	// Always a download, never something the browser opens in place: an
	// attachment is the sender's file, and must not run as a page of this
	// site.
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": attachmentName(att, index)}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Content-Length", strconv.Itoa(len(att.Data)))
	w.Write(att.Data)
}
