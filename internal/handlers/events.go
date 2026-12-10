package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	maillib "github.com/lgforsberg/bifrost/mail"
)

type sseEvent struct {
	Type string `json:"type"`
	Data any    `json:"data,omitempty"`
}

type unreadCounts struct {
	Inbox     int `json:"inbox"`
	Approvals int `json:"approvals"`
}

func (h *Handlers) Events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	sess := sessionFromContext(r.Context())
	acct := &sess.Accounts[sess.ActiveIdx]

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	fmt.Fprintf(w, "event: connected\ndata: ok\n\n")
	flusher.Flush()

	pollInterval := 30 * time.Second
	keepaliveInterval := 15 * time.Second

	pollTicker := time.NewTicker(pollInterval)
	keepaliveTicker := time.NewTicker(keepaliveInterval)
	defer pollTicker.Stop()
	defer keepaliveTicker.Stop()

	var lastInboxCount int = -1
	var lastApprovalCount int = -1

	sendEvent := func(event string, data any) {
		jsonData, err := json.Marshal(data)
		if err != nil {
			return
		}
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, string(jsonData))
		flusher.Flush()
	}

	checkMail := func() {
		client, err := h.imapClient(r.Context(), acct)
		if err != nil {
			h.logger.Debug("sse poll connect failed", "err", err)
			return
		}
		defer client.Close()

		inboxFolder := "INBOX"
		inboxUnseen, _ := client.Search(r.Context(), inboxFolder, maillib.SearchCriteria{Unseen: true, Limit: 0})
		inboxCount := len(inboxUnseen)

		draftsFolder, err := client.FindSpecialFolder(r.Context(), "\\Drafts")
		if err != nil {
			draftsFolder = "Drafts"
		}
		approvalMsgs, _ := client.Search(r.Context(), draftsFolder, maillib.SearchCriteria{
			Keywords: []string{"$PendingApproval"},
			Limit:    0,
		})
		approvalCount := len(approvalMsgs)

		changed := false
		if inboxCount != lastInboxCount {
			if lastInboxCount >= 0 && inboxCount > lastInboxCount {
				sendEvent("newMail", map[string]int{"count": inboxCount - lastInboxCount})
			}
			lastInboxCount = inboxCount
			changed = true
		}

		if approvalCount != lastApprovalCount {
			if lastApprovalCount >= 0 && approvalCount > lastApprovalCount {
				sendEvent("approvalUpdate", map[string]int{"pending": approvalCount})
			}
			lastApprovalCount = approvalCount
			changed = true
		}

		if changed {
			sendEvent("unreadCount", unreadCounts{
				Inbox:     inboxCount,
				Approvals: approvalCount,
			})
		}
	}

	checkMail()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-pollTicker.C:
			checkMail()
		case <-keepaliveTicker.C:
			fmt.Fprintf(w, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}
