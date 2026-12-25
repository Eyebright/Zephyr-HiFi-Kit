package dlna

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// The search button and the refresh probe accept a round and return at once; the round runs in the
// background and its completion is announced. A second request while one is in flight attaches to it
// rather than opening a duplicate set of sockets, and still hears the finish.
func TestSearchAsyncIsTwoStage(t *testing.T) {
	s := newTestService(t, nil)
	release := make(chan struct{})
	var rounds atomic.Int32
	s.search = func(context.Context) ([]advertisement, error) {
		rounds.Add(1)
		<-release
		return nil, nil
	}
	var fired atomic.Int32
	s.SetOnChange(func() { fired.Add(1) })

	if !s.SearchAsync() {
		t.Fatal("the first async search did not start a round")
	}
	if !s.Searching() {
		t.Fatal("searching is not set while the round runs")
	}
	if s.SearchAsync() {
		t.Fatal("a second search started a duplicate round instead of attaching")
	}
	// The accept announced the start; the finish has not landed yet.
	if got := fired.Load(); got != 1 {
		t.Fatalf("start notifications = %d, want 1", got)
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for s.Searching() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if s.Searching() {
		t.Fatal("the background round never finished")
	}
	if s.LastPass() == 0 {
		t.Fatal("completion was not recorded")
	}
	if got := rounds.Load(); got != 1 {
		t.Fatalf("rounds run = %d, want 1 (the second request attached)", got)
	}
	// Start plus finish: the attached request keeps the finish announcement.
	if got := fired.Load(); got != 2 {
		t.Fatalf("notifications = %d, want 2 (start + finish)", got)
	}
}

// A scheduled round nobody asked for records its completion but stays silent, so a quiet minute
// costs the console no inventory reload. This is the event-driven invariant the async path must not
// break: only operator-facing searches announce their start and finish.
func TestScheduledSearchStaysSilent(t *testing.T) {
	s := newTestService(t, nil)
	var fired atomic.Int32
	s.SetOnChange(func() { fired.Add(1) })
	s.Search(context.Background())
	if got := fired.Load(); got != 0 {
		t.Fatalf("a quiet scheduled round fired %d notifications", got)
	}
	if s.LastPass() == 0 {
		t.Fatal("a scheduled round did not record its completion time")
	}
	if s.Searching() {
		t.Fatal("searching stayed set after a synchronous round")
	}
}

// An async search that attaches to a scheduled round in flight still gets its finish announced: the
// operator pressed the button, so the answer landing is news even though the round was already running.
func TestAsyncSearchAttachesToScheduledRound(t *testing.T) {
	s := newTestService(t, nil)
	release := make(chan struct{})
	s.search = func(context.Context) ([]advertisement, error) {
		<-release
		return nil, nil
	}
	var fired atomic.Int32
	s.SetOnChange(func() { fired.Add(1) })

	// A scheduled round takes the slot first (no announce).
	go s.Search(context.Background())
	deadline := time.Now().Add(2 * time.Second)
	for !s.Searching() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !s.Searching() {
		t.Fatal("the scheduled round never took the slot")
	}
	if s.SearchAsync() {
		t.Fatal("the async search started a duplicate round")
	}
	close(release)
	for s.Searching() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if s.Searching() {
		t.Fatal("the round never finished")
	}
	// Only the finish is announced (the scheduled start was silent), and it fires because the
	// async request attached itself to the running round.
	if got := fired.Load(); got != 1 {
		t.Fatalf("notifications = %d, want 1 (the attached finish)", got)
	}
}