package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/lgforsberg/bifrost-webmail/internal/session"
	maillib "github.com/lgforsberg/bifrost/mail"
)

// Live updates: GET /events is a stream (server-sent events) that the page
// opens once (static/js/live.js) and that says how much is unread in the
// Inbox and how many drafts wait for approval, whenever that changes.
//
//	event: counts
//	data: {"inbox":3,"approvals":1,"uidnext":812}
//
// uidnext grows when mail arrives, read or not, which is how the page tells
// new mail from mail that was marked unread.

// PollInterval is how often the mail server is asked. A variable so that
// tests need not wait half a minute.
var PollInterval = 30 * time.Second

const (
	// keepaliveInterval is how often a comment line goes out, so that
	// proxies do not take a quiet stream for a dead one.
	keepaliveInterval = 15 * time.Second
	// maxStreams is how many streams one session may hold open: a few tabs.
	// Each is a goroutine and a connection held for as long as it lasts.
	maxStreams = 6
	// maxPendingCounted bounds the search behind the approvals count.
	maxPendingCounted = 100
)

// mailCounts is what a stream reports.
type mailCounts struct {
	Inbox     uint32 `json:"inbox"`
	Approvals int    `json:"approvals"`
	UIDNext   uint32 `json:"uidnext"`
}

// liveCounts asks the mail server on behalf of every stream of an account,
// so that five tabs cost one sign-in per interval and not five, and keeps
// count of the streams each session has open.
type liveCounts struct {
	mu      sync.Mutex
	counts  map[string]*countEntry
	streams map[string]int
}

type countEntry struct {
	mu     sync.Mutex
	at     time.Time
	counts mailCounts
	ok     bool
}

func newLiveCounts() *liveCounts {
	return &liveCounts{counts: map[string]*countEntry{}, streams: map[string]int{}}
}

// open registers a stream for a session, or reports that it has enough.
func (l *liveCounts) open(sessionID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.streams[sessionID] >= maxStreams {
		return false
	}
	l.streams[sessionID]++
	return true
}

func (l *liveCounts) close(sessionID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.streams[sessionID]--; l.streams[sessionID] <= 0 {
		delete(l.streams, sessionID)
	}
}

// get returns an account's counts, asking the mail server only when what
// is known is older than the interval. Streams of one account wait for one
// another here, so the second gets what the first just fetched. It reports
// false when the server could not be asked, and the caller keeps what it
// had: a failure is not "nothing unread".
func (l *liveCounts) get(key string, fetch func() (mailCounts, error)) (mailCounts, bool) {
	l.mu.Lock()
	// Entries nobody has asked about for a while belong to people who have
	// left.
	for k, e := range l.counts {
		if k != key && e.mu.TryLock() {
			stale := time.Since(e.at) > 10*PollInterval
			e.mu.Unlock()
			if stale {
				delete(l.counts, k)
			}
		}
	}
	entry := l.counts[key]
	if entry == nil {
		entry = &countEntry{at: time.Now()}
		l.counts[key] = entry
	}
	l.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.ok && time.Since(entry.at) < PollInterval*9/10 {
		return entry.counts, true
	}
	counts, err := fetch()
	entry.at = time.Now()
	if err != nil {
		entry.ok = false
		return mailCounts{}, false
	}
	entry.counts, entry.ok = counts, true
	return counts, true
}

// fetchCounts asks the mail server. The Inbox is counted with STATUS, which
// returns numbers and no messages.
func (h *Handlers) fetchCounts(ctx context.Context, acct *session.AccountSession) (mailCounts, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	client, err := h.imapClient(ctx, acct)
	if err != nil {
		return mailCounts{}, err
	}
	defer client.Close()

	status, err := client.FolderStatus(ctx, "INBOX")
	if err != nil {
		return mailCounts{}, err
	}
	if status.Unseen == nil {
		return mailCounts{}, errors.New("the mail server did not say how much is unread")
	}
	counts := mailCounts{Inbox: *status.Unseen, UIDNext: status.UIDNext}

	drafts, err := client.DraftsFolder(ctx)
	if err != nil {
		return mailCounts{}, err
	}
	pending, err := client.Search(ctx, drafts, maillib.SearchCriteria{
		Keywords: []string{maillib.KeywordPendingApproval},
		Limit:    maxPendingCounted,
	})
	if err != nil && !errors.Is(err, maillib.ErrNotFound) {
		return mailCounts{}, err
	}
	counts.Approvals = len(pending)
	return counts, nil
}

// Events is the stream.
func (h *Handlers) Events(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFromContext(ctx)
	acct := &sess.Accounts[sess.ActiveIdx]
	sessionID := sess.SessionIDs[sess.ActiveIdx]

	if !h.live.open(sessionID) {
		http.Error(w, "too many live connections", http.StatusTooManyRequests)
		return
	}
	defer h.live.close(sessionID)

	// The server's write limit is sized for pages. This response is meant
	// to last; without lifting the limit it is cut after a minute and a
	// half, every time.
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil {
		h.logger.Debug("events: lifting the write deadline", "err", err)
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	send := func(format string, args ...any) bool {
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	// The browser waits this long before reconnecting after a drop.
	if !send("retry: 15000\n\n") {
		return
	}

	key := strings.ToLower(acct.Email) + "\n" + acct.IMAPHost
	var last mailCounts
	sent := false
	poll := func() bool {
		// A session that has ended (signed out in another tab, expired)
		// ends its streams too, instead of being polled for with the
		// password it left behind.
		if single, err := h.store.Get(sessionID); err == nil && single == nil {
			return false
		}
		counts, ok := h.live.get(key, func() (mailCounts, error) { return h.fetchCounts(ctx, acct) })
		if !ok || (sent && counts == last) {
			return true
		}
		data, err := json.Marshal(counts)
		if err != nil {
			return true
		}
		last, sent = counts, true
		return send("event: counts\ndata: %s\n\n", data)
	}

	if !poll() {
		return
	}
	pollTicker := time.NewTicker(PollInterval)
	keepaliveTicker := time.NewTicker(keepaliveInterval)
	defer pollTicker.Stop()
	defer keepaliveTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-pollTicker.C:
			if !poll() {
				return
			}
		case <-keepaliveTicker.C:
			if !send(": keepalive\n\n") {
				return
			}
		}
	}
}
