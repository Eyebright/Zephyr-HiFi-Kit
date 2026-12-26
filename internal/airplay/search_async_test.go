package airplay

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"hifihub/zat/mdns"
)

// The search button and the refresh probe accept a browse and return at once; the round runs in the
// background and its completion is announced. A second request while one is in flight attaches to it
// rather than asking the same DNS question twice on the shared port, and still hears the finish.
func TestSearchAsyncIsTwoStage(t *testing.T) {
	s, _ := discoveryHarness(t, newRecStore(), map[string][]mdns.Entry{})
	release := make(chan struct{})
	var browses atomic.Int32
	s.browseType = func(context.Context, time.Duration, string) ([]mdns.Entry, error) {
		browses.Add(1)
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
	// One round browses both service types; the attached request must not add a third browse.
	if got := browses.Load(); got != 2 {
		t.Fatalf("browses = %d, want 2 (one round, two service types)", got)
	}
	if got := fired.Load(); got != 2 {
		t.Fatalf("notifications = %d, want 2 (start + finish)", got)
	}
}

// A scheduled browse nobody asked for records its completion but stays silent, so a quiet interval
// costs the console no inventory reload.
func TestScheduledSearchStaysSilent(t *testing.T) {
	s, _ := discoveryHarness(t, newRecStore(), map[string][]mdns.Entry{})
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

// An async search that attaches to a scheduled round in flight still gets its finish announced.
func TestAsyncSearchAttachesToScheduledRound(t *testing.T) {
	s, _ := discoveryHarness(t, newRecStore(), map[string][]mdns.Entry{})
	release := make(chan struct{})
	s.browseType = func(context.Context, time.Duration, string) ([]mdns.Entry, error) {
		<-release
		return nil, nil
	}
	var fired atomic.Int32
	s.SetOnChange(func() { fired.Add(1) })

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
	if got := fired.Load(); got != 1 {
		t.Fatalf("notifications = %d, want 1 (the attached finish)", got)
	}
}