package remotestream

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// The idle deadline exists to collect a session whose decoder was killed without releasing.
// It must not collect a session whose play is merely paused: a paused terminal stops pulling
// ranges, and a deadline that fires during a pause turns the resume into a 404 and a silent
// DAC. Hold is the distinction — the caller says how long the play owns the session, and the
// timer goes back to being a leak collector.

func TestHoldKeepsASessionPastItsIdleDeadline(t *testing.T) {
	srv := httptest.NewServer(&fakeDAV{body: testBody(2000)})
	defer srv.Close()
	b := newBroker(t, davDealer(srv, testPass), WithIdleTimeout(80*time.Millisecond))

	u, release := mustOpen(t, b, "trk-hold")
	if s := requestStatus(t, u, http.MethodGet); s != 200 {
		t.Fatalf("fresh session: status %d, want 200", s)
	}
	time.Sleep(400 * time.Millisecond)
	if s := requestStatus(t, u, http.MethodGet); s != http.StatusNotFound {
		t.Fatalf("unheld session past the deadline: status %d, want 404 (the deadline must still collect a leak)", s)
	}

	// Same shape, with the play holding its session: the deadline never fires while it is out.
	u, release = mustOpen(t, b, "trk-hold")
	hold := b.Hold("trk-hold")
	defer hold()
	for round := 0; round < 4; round++ {
		time.Sleep(200 * time.Millisecond)
		if s := requestStatus(t, u, http.MethodGet); s != 200 {
			t.Fatalf("held session after %d idle windows: status %d, want 200", round+1, s)
		}
	}
	if n := b.Sessions(); n != 1 {
		t.Errorf("Sessions() = %d while held, want 1 (a held stream still occupies its slot)", n)
	}
	// Letting go returns the session to ordinary rules — and ordinary rules start from the last
	// request, because a held session still has its deadline pushed forward by traffic. The
	// point is that it stops being immortal: one idle window after the play let go, the
	// collector owns it again.
	hold()
	time.Sleep(300 * time.Millisecond)
	if s := requestStatus(t, u, http.MethodGet); s != http.StatusNotFound {
		t.Errorf("session after the hold ended: status %d, want 404", s)
	}
	if n := b.Sessions(); n != 0 {
		t.Errorf("Sessions() = %d after the hold ended, want 0", n)
	}
	release()
}

// TestHoldCountsPerTrack pins the rule that makes a hold safe to hand to two owners: one
// track held by two plays survives until both let go, because a boolean would let the first
// release expire the second.
func TestHoldCountsPerTrack(t *testing.T) {
	srv := httptest.NewServer(&fakeDAV{body: testBody(1500)})
	defer srv.Close()
	b := newBroker(t, davDealer(srv, testPass), WithIdleTimeout(80*time.Millisecond), WithMaxSessions(4))

	first, releaseFirst, err := b.Open("trk-shared")
	if err != nil {
		t.Fatalf("open first: %v", err)
	}
	defer releaseFirst()
	second, releaseSecond, err := b.Open("trk-shared")
	if err != nil {
		t.Fatalf("open second: %v", err)
	}
	defer releaseSecond()
	if first == second {
		t.Fatal("two plays of one track minted the same URL; a leaked URL would authorise both")
	}
	dropFirst := b.Hold("trk-shared")
	dropSecond := b.Hold("trk-shared")
	time.Sleep(400 * time.Millisecond)
	dropFirst()
	for _, u := range []string{first, second} {
		if s := requestStatus(t, u, http.MethodGet); s != 200 {
			t.Errorf("session with one holder left: status %d, want 200", s)
		}
	}
	dropSecond()
	time.Sleep(300 * time.Millisecond)
	for _, u := range []string{first, second} {
		if s := requestStatus(t, u, http.MethodGet); s != http.StatusNotFound {
			t.Errorf("session with no holder left: status %d, want 404", s)
		}
	}
}

// TestHoldIsNotAReplacementForRelease keeps the two mechanisms distinct. A revoked session is
// gone whether or not something still holds its track: the hold defers expiry, it does not
// re-authorise. Getting this backwards would make a release a no-op and leak the cap.
func TestHoldIsNotAReplacementForRelease(t *testing.T) {
	srv := httptest.NewServer(&fakeDAV{body: testBody(1000)})
	defer srv.Close()
	b := newBroker(t, davDealer(srv, testPass), WithIdleTimeout(time.Hour))

	u, release := mustOpen(t, b, "trk-revoked")
	hold := b.Hold("trk-revoked")
	defer hold()
	release()
	if s := requestStatus(t, u, http.MethodGet); s != http.StatusNotFound {
		t.Errorf("released session under hold: status %d, want 404", s)
	}
	if n := b.Sessions(); n != 0 {
		t.Errorf("Sessions() = %d after release, want 0", n)
	}
}

// TestHoldReleaseSurvivesShutdown covers the ordering a server shutdown produces: the play
// teardown runs after Broker.Shutdown has already dropped the session table, so releasing a
// hold must not write into a map that is no longer there.
func TestHoldReleaseSurvivesShutdown(t *testing.T) {
	srv := httptest.NewServer(&fakeDAV{body: testBody(1000)})
	defer srv.Close()
	b := newBroker(t, davDealer(srv, testPass))

	if _, release, err := b.Open("trk-outlive"); err != nil {
		t.Fatalf("open: %v", err)
	} else {
		_ = release
	}
	hold := b.Hold("trk-outlive")
	if err := b.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	hold()
	hold()
	// A hold taken after shutdown is equally harmless: the broker is stopped, so the count is
	// bookkeeping nobody will read, and it must still not panic.
	b.Hold("trk-outlive")()
	b.Hold("")()
}
