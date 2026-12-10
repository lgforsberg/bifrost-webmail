package handlers

import (
	"net/http"
	"strconv"
)

type inboxData struct {
	Folder        string
	FolderDisplay string
	Folders       []folderInfo
	Messages      []messageRow
	Page          int
	HasMore       bool
	Error         string
}

type folderInfo struct {
	Name       string
	Icon       string
	Unread     int
	IsSpecial  bool
	Attributes []string
}

type messageRow struct {
	UID     uint32
	From    string
	Subject string
	Date    string
	Unread  bool
	Flagged bool
	HasAttachment bool
	Folder  string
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

	limit := 50
	offset := (page - 1) * limit

	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		data := h.page(r, "Inbox", "inbox", &inboxData{FolderDisplay: "Inbox", Error: "Could not connect to mail server"})
		h.render(w, r, "inbox.html", data)
		return
	}
	defer client.Close()

	folders, err := client.ListFolders(r.Context())
	if err != nil {
		h.logger.Error("list folders", "err", err)
	}

	var folderInfos []folderInfo
	for _, f := range folders {
		icon := "folder"
		isSpecial := false
		for _, attr := range f.Attributes {
			switch attr {
			case "\\Inbox":
				icon = "inbox"
				isSpecial = true
			case "\\Sent":
				icon = "send"
				isSpecial = true
			case "\\Drafts":
				icon = "edit"
				isSpecial = true
			case "\\Trash":
				icon = "trash"
				isSpecial = true
			case "\\Junk":
				icon = "alert-triangle"
				isSpecial = true
			case "\\Archive":
				icon = "archive"
				isSpecial = true
			case "\\Noselect":
				continue
			}
		}
		folderInfos = append(folderInfos, folderInfo{
			Name:       f.Name,
			Icon:       icon,
			IsSpecial:  isSpecial,
			Attributes: f.Attributes,
		})
	}

	envelopes, err := client.ListEnvelopes(r.Context(), folder, limit+1, offset)
	if err != nil {
		displayName := folder
		if folder == "INBOX" {
			displayName = "Inbox"
		}
		data := h.page(r, folder, "inbox", &inboxData{
			Folder:        folder,
			FolderDisplay: displayName,
			Folders:       folderInfos,
			Error:         "Could not load messages",
		})
		h.render(w, r, "inbox.html", data)
		return
	}

	hasMore := len(envelopes) > limit
	if hasMore {
		envelopes = envelopes[:limit]
	}

	var messages []messageRow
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

		messages = append(messages, messageRow{
			UID:     env.UID,
			From:    from,
			Subject: env.Subject,
			Date:    formatDate(env.Date),
			Unread:  unread,
			Flagged: flagged,
			Folder:  folder,
		})
	}

	navKey := "inbox"
	title := "Inbox"
	displayName := "Inbox"
	if folder != "INBOX" {
		navKey = ""
		title = folder
		displayName = folder
	}

	data := h.page(r, title, navKey, &inboxData{
		Folder:        folder,
		FolderDisplay: displayName,
		Folders:       folderInfos,
		Messages:      messages,
		Page:          page,
		HasMore:       hasMore,
	})
	h.render(w, r, "inbox.html", data)
}
