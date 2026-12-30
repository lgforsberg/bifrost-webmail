package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"github.com/lgforsberg/bifrost-webmail/internal/handlers"
	maillib "github.com/lgforsberg/bifrost/mail"
)

type liveCounts struct {
	Inbox     int    `json:"inbox"`
	Approvals int    `json:"approvals"`
	UIDNext   uint32 `json:"uidnext"`
}

// stream opens GET /events and returns a channel of the counts it reports,
// closed when the stream ends, and the way to hang up.
func (c *testWebmail) stream(t *testing.T) (<-chan liveCounts, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", c.base+"/events", nil)
	resp, err := c.client.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		resp.Body.Close()
		cancel()
		t.Fatalf("GET /events: status %d, type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	out := make(chan liveCounts, 16)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		event := ""
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: ") && event == "counts":
				var lc liveCounts
				if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &lc) == nil {
					out <- lc
				}
			case line == "":
				event = ""
			}
		}
	}()
	return out, cancel
}

func next(t *testing.T, ch <-chan liveCounts, what string) liveCounts {
	t.Helper()
	select {
	case lc, ok := <-ch:
		if !ok {
			t.Fatalf("%s: the stream ended", what)
		}
		return lc
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: nothing arrived", what)
	}
	return liveCounts{}
}

func shortPolls(t *testing.T) {
	t.Helper()
	old := handlers.PollInterval
	handlers.PollInterval = 100 * time.Millisecond
	t.Cleanup(func() { handlers.PollInterval = old })
}

// The stream says what is unread and what waits for approval, at once and
// again when it changes, and nothing in between.
func TestLiveCounts(t *testing.T) {
	shortPolls(t)
	c := newTestWebmail(t)
	c.seed(t, "INBOX", threadMessage)
	c.seed(t, "INBOX", strings.Replace(threadMessage, "plans-2", "plans-3", 1), imap.FlagSeen)
	c.seed(t, "Drafts", pendingDraftMessage, imap.FlagDraft, imap.Flag(maillib.KeywordPendingApproval))

	ch, hangUp := c.stream(t)
	defer hangUp()

	first := next(t, ch, "first counts")
	// The test mailbox starts with unread mail of its own; the read
	// message seeded above is not among what is counted.
	if first.Inbox == 0 || first.Approvals != 1 || first.UIDNext == 0 {
		t.Fatalf("first counts %+v, want unread mail and 1 pending", first)
	}
	if page := c.get(t, "/inbox?page=1", ""); !strings.Contains(page, "unread") {
		t.Fatal("the inbox shows nothing unread")
	}

	// Nothing changes, nothing is said.
	select {
	case lc, ok := <-ch:
		t.Fatalf("an event with nothing changed: %+v (open %v)", lc, ok)
	case <-time.After(400 * time.Millisecond):
	}

	c.seed(t, "INBOX", strings.Replace(threadMessage, "plans-2", "plans-4", 1))
	second := next(t, ch, "counts after new mail")
	if second.Inbox != first.Inbox+1 || second.UIDNext <= first.UIDNext {
		t.Errorf("after new mail %+v, want one more unread and a higher uidnext than %+v", second, first)
	}

	// Reading a message lowers the count and leaves uidnext alone, which is
	// how the page tells it from new mail.
	c.get(t, "/message/INBOX/"+strconv.Itoa(int(second.UIDNext-1)), "reader-pane")
	third := next(t, ch, "counts after reading")
	if third.Inbox != first.Inbox || third.UIDNext != second.UIDNext {
		t.Errorf("after reading %+v, want %d unread and uidnext %d", third, first.Inbox, second.UIDNext)
	}
}

// Signing out ends the session's streams: the mail server is not asked
// again with the password of a session that is over.
func TestLiveStreamEndsWithTheSession(t *testing.T) {
	shortPolls(t)
	c := newTestWebmail(t)
	ch, hangUp := c.stream(t)
	defer hangUp()
	next(t, ch, "first counts")

	c.post(t, "/logout", nil, http.StatusOK)
	select {
	case _, ok := <-ch:
		for ok {
			_, ok = <-ch
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream is still open after signing out")
	}
}

// One session can hold a few streams open, not any number.
func TestLiveStreamsAreLimited(t *testing.T) {
	c := newTestWebmail(t)
	for i := 0; i < 6; i++ {
		ch, hangUp := c.stream(t)
		defer hangUp()
		next(t, ch, "first counts")
	}
	resp, err := c.client.Get(c.base + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("seventh stream: status %d, want 429", resp.StatusCode)
	}
}
