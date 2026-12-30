package handlers

import (
	"net/http"

	maillib "github.com/lgforsberg/bifrost/mail"
)

type searchData struct {
	Query    string
	Folder   string
	Messages []messageRow
	Error    string
}

func (h *Handlers) Search(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	folder := r.URL.Query().Get("folder")
	if folder == "" {
		folder = "INBOX"
	}

	if query == "" {
		data := h.page(r, "Search", "search", &searchData{Folder: folder})
		h.render(w, r, "search.html", data)
		return
	}

	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]

	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		data := h.page(r, "Search", "search", &searchData{Query: query, Error: "Connection failed"})
		h.render(w, r, "search.html", data)
		return
	}
	defer client.Close()

	criteria := maillib.SearchCriteria{
		Body:  query,
		Limit: 100,
	}

	envelopes, err := client.Search(r.Context(), folder, criteria)
	if err != nil {
		data := h.page(r, "Search", "search", &searchData{Query: query, Error: "Search failed"})
		h.render(w, r, "search.html", data)
		return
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
			DateISO: isoTime(env.Date),
			Unread:  unread,
			Flagged: flagged,
			Folder:  folder,
		})
	}

	data := h.page(r, "Search", "search", &searchData{
		Query:    query,
		Folder:   folder,
		Messages: messages,
	})
	h.render(w, r, "search.html", data)
}
