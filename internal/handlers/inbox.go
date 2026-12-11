package handlers

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	maillib "github.com/lgforsberg/bifrost/mail"
)

// Fragment targets the mail view swaps into; see templates/pages/mail.html.
const (
	targetReader   = "reader-pane"
	targetListMore = "list-more"
)

const listPageSize = 50

// mailViewData drives mail.html: a message list and a reading pane.
// Reader is nil when no message is open.
type mailViewData struct {
	List   *inboxData
	Reader *messageViewData
}

type inboxData struct {
	Folder        string
	FolderDisplay string
	FolderPath    string
	Messages      []messageRow
	Page          int
	HasMore       bool
	Error         string
}

type messageRow struct {
	UID           uint32
	From          string
	Subject       string
	Date          string
	Unread        bool
	Flagged       bool
	HasAttachment bool
	Selected      bool
	Folder        string
}

func (h *Handlers) Inbox(w http.ResponseWriter, r *http.Request) {
	h.folderView(w, r, "INBOX")
}

func (h *Handlers) FolderView(w http.ResponseWriter, r *http.Request) {
	folder := r.PathValue("folder")
	if folder == "" {
		folder = "INBOX"
	}
	h.folderView(w, r, folder)
}

func (h *Handlers) folderView(w http.ResponseWriter, r *http.Request, folder string) {
	sess := sessionFromContext(r.Context())
	if sess == nil || len(sess.Accounts) == 0 {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	acct := &sess.Accounts[sess.ActiveIdx]

	page := 1
	if p := r.URL.Query().Get("page"); p != "" {
		if parsed, err := strconv.Atoi(p); err == nil && parsed > 0 {
			page = parsed
		}
	}

	list := &inboxData{Folder: folder, FolderDisplay: folderDisplay(folder), FolderPath: folderPath(folder), Page: page}
	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		list.Error = "Could not connect to mail server"
	} else {
		defer client.Close()
		h.loadList(r.Context(), client, list, 0)
	}

	data := h.page(r, list.FolderDisplay, folderNav(folder), &mailViewData{List: list})
	if htmxTarget(r) == targetListMore {
		h.renderBlocks(w, "mail.html", data, "message-rows")
		return
	}
	h.render(w, r, "mail.html", data)
}

// loadList fills list with one page of envelopes from list.Folder. The row
// whose UID matches selected is marked, so a full page load of a message
// highlights it in the list.
func (h *Handlers) loadList(ctx context.Context, client *maillib.IMAPClient, list *inboxData, selected uint32) {
	offset := (list.Page - 1) * listPageSize
	envelopes, err := client.ListEnvelopes(ctx, list.Folder, listPageSize+1, offset)
	if err != nil {
		h.logger.Error("list envelopes", "folder", list.Folder, "err", err)
		list.Error = "Could not load messages"
		return
	}

	list.HasMore = len(envelopes) > listPageSize
	if list.HasMore {
		envelopes = envelopes[:listPageSize]
	}

	for _, env := range envelopes {
		unread := true
		flagged := false
		for _, f := range env.Flags {
			switch f {
			case "\\Seen":
				unread = false
			case "\\Flagged":
				flagged = true
			}
		}

		from := env.From.Address
		if env.From.Name != "" {
			from = env.From.Name
		}

		list.Messages = append(list.Messages, messageRow{
			UID:      env.UID,
			From:     from,
			Subject:  env.Subject,
			Date:     formatDate(env.Date),
			Unread:   unread,
			Flagged:  flagged,
			Selected: selected != 0 && env.UID == selected,
			Folder:   list.Folder,
		})
	}
}

func folderDisplay(folder string) string {
	if folder == "INBOX" {
		return "Inbox"
	}
	return folder
}

func folderPath(folder string) string {
	if folder == "INBOX" {
		return "/inbox"
	}
	return "/folder/" + url.PathEscape(folder)
}

func folderNav(folder string) string {
	if folder == "INBOX" {
		return "inbox"
	}
	return ""
}

// htmxTarget is the id of the element an htmx request will swap into, or ""
// for a plain browser request.
func htmxTarget(r *http.Request) string {
	if r.Header.Get("HX-Request") != "true" {
		return ""
	}
	return r.Header.Get("HX-Target")
}
