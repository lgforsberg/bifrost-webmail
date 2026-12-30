package handlers

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Streams of one account share one question to the mail server, whether it
// is answered or not, and a stream that ends stops waiting for it.
func TestLiveCountsAreAskedForOnce(t *testing.T) {
	l := newLiveCounts()
	ctx := context.Background()

	var asked atomic.Int32
	release := make(chan struct{})
	answer := func() (mailCounts, error) {
		asked.Add(1)
		<-release
		return mailCounts{Inbox: 3, UIDNext: 9}, nil
	}

	var wg sync.WaitGroup
	results := make([]mailCounts, 5)
	oks := make([]bool, 5)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], oks[i] = l.get(ctx, "a", answer)
		}()
	}
	// One that gives up while the question is out.
	gone, cancel := context.WithCancel(ctx)
	left := make(chan bool, 1)
	go func() {
		for asked.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		_, ok := l.get(gone, "a", answer)
		left <- ok
	}()
	for asked.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case ok := <-left:
		if ok {
			t.Error("a stream that ended was given counts")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a stream that ended is still waiting")
	}

	close(release)
	wg.Wait()
	if n := asked.Load(); n != 1 {
		t.Errorf("the mail server was asked %d times for five streams", n)
	}
	for i := range results {
		if !oks[i] || results[i].Inbox != 3 {
			t.Errorf("stream %d got %+v, %v", i, results[i], oks[i])
		}
	}

	// Another account is another question.
	if got, ok := l.get(ctx, "b", func() (mailCounts, error) { return mailCounts{Inbox: 7}, nil }); !ok || got.Inbox != 7 {
		t.Errorf("another account got %+v, %v", got, ok)
	}
}

func TestLiveCountsShareAFailure(t *testing.T) {
	l := newLiveCounts()
	ctx := context.Background()
	asked := 0
	fail := func() (mailCounts, error) { asked++; return mailCounts{}, errors.New("no answer") }

	for i := 0; i < 4; i++ {
		if _, ok := l.get(ctx, "a", fail); ok {
			t.Fatal("a failure was reported as counts")
		}
	}
	if asked != 1 {
		t.Errorf("a server that does not answer was asked %d times within one interval", asked)
	}

	// After the interval it is asked again, and an answer replaces the
	// failure.
	old := PollInterval
	PollInterval = 10 * time.Millisecond
	defer func() { PollInterval = old }()
	time.Sleep(15 * time.Millisecond)
	if got, ok := l.get(ctx, "a", func() (mailCounts, error) { return mailCounts{Inbox: 2}, nil }); !ok || got.Inbox != 2 {
		t.Errorf("after the interval: %+v, %v", got, ok)
	}
}
