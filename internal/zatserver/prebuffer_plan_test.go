package zatserver

import (
	"testing"
)

// The cloud prebuffer tiers are a decision table, and the ceiling raise is the half that
// makes deep prebuffering possible at all: a pump capped at paceMaxMS would stall below a
// 1200 ms target and the terminal would wait forever.

func TestRemotePrebufferTierFollowsTheRatio(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		bitrate, bytesPerSec      float64
		measured                  bool
		wantPrebuffer, wantCeiling int
	}{
		{"cold: never measured", 1_000_000, 0, false, 1400, 2600},
		{"cold: unindexed size", 0, 5_000_000, true, 1400, 2600},
		{"fast: 8x bitrate", 500_000, 4_000_000, true, 800, 1400},
		{"good: 4x bitrate", 500_000, 2_000_000, true, 1200, 2200},
		{"fair: 2x bitrate", 1_000_000, 2_000_000, true, 1600, 3000},
		{"poor: 1.1x bitrate", 1_000_000, 1_100_000, true, 2200, 4000},
		{"poor: slower than realtime", 1_000_000, 800_000, true, 2200, 4000},
		{"boundary: exactly 3x is good", 1_000_000, 3_000_000, true, 1200, 2200},
		{"boundary: just under 3x is fair", 1_000_000, 2_999_000, true, 1600, 3000},
	} {
		pb, ceil := remotePrebufferTier(tc.bitrate, tc.bytesPerSec, tc.measured)
		if pb != tc.wantPrebuffer || ceil != tc.wantCeiling {
			t.Errorf("%s: got (%d,%d), want (%d,%d)", tc.name, pb, ceil, tc.wantPrebuffer, tc.wantCeiling)
		}
		// Every tier's target must fit under the ceiling it ships with, or the pump would
		// cap below the amount the terminal is told to accumulate.
		if eff := ceil; eff < paceMaxMS {
			if pb > paceMaxMS {
				t.Errorf("%s: prebuffer %d exceeds the default cap %d without a ceiling raise", tc.name, pb, paceMaxMS)
			}
		} else if pb > eff {
			t.Errorf("%s: prebuffer %d exceeds its ceiling %d", tc.name, pb, eff)
		}
	}
}

func TestSetupPrebufferMSFallsBackToTheDefault(t *testing.T) {
	if got := (&playState{}).setupPrebufferMS(); got != defaultPrebufferMS {
		t.Errorf("local play prebuffer = %d, want %d", got, defaultPrebufferMS)
	}
	if got := (&playState{remotePrebufferMS: 1300}).setupPrebufferMS(); got != 1300 {
		t.Errorf("cloud play prebuffer = %d, want 1300", got)
	}
}

func TestSetupBufferCeilMSMatchesThePacingCap(t *testing.T) {
	// A local play advertises the default cap; the sink keeps its shallow queue.
	if got := (&playState{}).setupBufferCeilMS(); got != paceMaxMS {
		t.Errorf("local play ceiling = %d, want %d", got, paceMaxMS)
	}
	// A tier ceiling below the default cap is meaningless as an advertise: the
	// pump enforces the default anyway, so the queue must be sized to that.
	if got := (&playState{remotePaceCeilMS: 300}).setupBufferCeilMS(); got != paceMaxMS {
		t.Errorf("sub-default ceiling = %d, want %d", got, paceMaxMS)
	}
	if got := (&playState{remotePaceCeilMS: 4000}).setupBufferCeilMS(); got != 4000 {
		t.Errorf("deep cloud ceiling = %d, want 4000", got)
	}
}

func TestResetPacingAppliesTheCeiling(t *testing.T) {
	e := &endpoint{}
	const bppMS = 1000 // 1 byte per microsecond: 800_000 sent bytes = 800 ms estimated
	// Default cap: an 800 ms backlog is refused.
	e.resetPacing(bppMS, 0)
	e.mu.Lock()
	e.sentSince = 800 * bppMS
	e.mu.Unlock()
	if e.paceAllows() {
		t.Fatal("800 ms backlog allowed under the 600 ms default cap")
	}
	// Raised ceiling for a deep-prebuffer play: the same backlog now flows.
	e.resetPacing(bppMS, 1200)
	e.mu.Lock()
	e.sentSince = 800 * bppMS
	e.mu.Unlock()
	if !e.paceAllows() {
		t.Fatal("800 ms backlog blocked under a 1200 ms ceiling")
	}
	// Past the new ceiling it blocks again, and the hysteresis band uses the ceiling too
	// (a few ms of test-run slack sits well inside the 50 ms standoff below).
	e.mu.Lock()
	e.sentSince = 1300 * bppMS
	e.mu.Unlock()
	if e.paceAllows() {
		t.Fatal("1300 ms backlog allowed under a 1200 ms ceiling")
	}
	e.mu.Lock()
	e.sentSince = (1200 - paceResumeMarginMS + 50) * bppMS
	e.mu.Unlock()
	if e.paceAllows() {
		t.Fatal("resume should need the backlog under the hysteresis edge")
	}
	e.mu.Lock()
	e.sentSince = (1200 - paceResumeMarginMS - 1) * bppMS
	e.mu.Unlock()
	if !e.paceAllows() {
		t.Fatal("backlog under the ceiling-margin must resume the pump")
	}
	// A following local play passes no ceiling and must not inherit the cloud one.
	e.resetPacing(bppMS, 300) // below paceMaxMS: meaningless, must fall back
	e.mu.Lock()
	e.sentSince = 1100 * bppMS
	e.mu.Unlock()
	if e.paceAllows() {
		t.Fatal("a stale ceiling leaked into the next play")
	}
	if e.paceCeilMS != 0 {
		t.Fatalf("paceCeilMS = %d, want 0 after a default play", e.paceCeilMS)
	}
}
