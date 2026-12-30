package handlers

import (
	"context"
	"net/http"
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
	Role          string // what the folder is for (roleSent, …), "" for an ordinary one
	FolderDisplay string
	FolderPath    string
	Messages      []messageRow
	Page          int
	Offset        int // rows before this page; "Load more" asks for the next offset
	HasMore       bool
	Error         string
}

type messageRow struct {
	UID     uint32
	From    string
	Subject string
	Date    string
	// DateISO is the same instant for the browser to write in its own zone.
	DateISO       string
	Unread        bool
	Flagged       bool
	HasAttachment bool
	Selected      bool
	Folder        string
}

func (h *Handlers) Inbox(w http.ResponseWriter, r *http.Request) {
	h.folderView(w, r, "INBOX", roleInbox)
}

func (h *Handlers) FolderView(w http.ResponseWriter, r *http.Request) {
	folder := r.PathValue("folder")
	if folder == "" {
		folder = "INBOX"
	}
	h.folderView(w, r, folder, "")
}

// RoleView lists the folder that plays role, whatever the server calls it:
// /sent opens "Sent Items" on Stalwart and "Sent" elsewhere.
func (h *Handlers) RoleView(role string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.folderView(w, r, "", role)
	}
}

// folderView lists a folder named either directly or by its role.
func (h *Handlers) folderView(w http.ResponseWriter, r *http.Request, folder, role string) {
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
	offset := (page - 1) * listPageSize
	// An offset says exactly where the rows on screen end, which a page
	// number stops doing once messages have been moved out of the list.
	if o := r.URL.Query().Get("offset"); o != "" {
		if parsed, err := strconv.Atoi(o); err == nil && parsed >= 0 {
			offset = parsed
		}
	}

	list := &inboxData{Folder: folder, Role: role, Page: page, Offset: offset}
	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		list.Error = "Could not connect to mail server"
	} else {
		defer client.Close()
		fs := h.listFolders(r.Context(), client)
		if role != "" {
			list.Folder = fs.byRole[role]
		} else {
			list.Role = fs.roleOf(folder)
		}
		if list.Folder != "" {
			f, _ := fs.get(list.Folder)
			list.FolderDisplay = folderLabel(list.Folder, list.Role, f.Delimiter)
			h.loadList(r.Context(), client, list, 0)
		}
		// A role with no folder behind it (Stalwart creates no Archive until
		// something is archived) is simply empty.
	}
	if list.FolderDisplay == "" {
		list.FolderDisplay = folderLabel(list.Folder, list.Role, "")
	}
	list.FolderPath = folderPath(list.Folder)
	if list.Role != "" {
		list.FolderPath = rolePath(list.Role)
	}

	data := h.page(r, list.FolderDisplay, list.Role, &mailViewData{List: list})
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
	envelopes, err := client.ListEnvelopes(ctx, list.Folder, listPageSize+1, list.Offset)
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
			DateISO:  isoTime(env.Date),
			Unread:   unread,
			Flagged:  flagged,
			Selected: selected != 0 && env.UID == selected,
			Folder:   list.Folder,
		})
	}
}

// htmxTarget is the id of the element an htmx request will swap into, or ""
// for a plain browser request.
func htmxTarget(r *http.Request) string {
	if r.Header.Get("HX-Request") != "true" {
		return ""
	}
	return r.Header.Get("HX-Target")
}
