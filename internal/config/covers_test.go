package config

import (
	"testing"
	"time"
)

// The cover filler sends album and artist names to two public databases, so the values it
// starts with are a published promise rather than an implementation detail: an instance with no
// HIFIHUB_COVERS_* set must already fill covers, must not reach Deezer, and must not write a
// picture the library cannot be shown to be right about.

// isolate keeps Load() inside the test: it persists a discovery id next to the data directory,
// which would otherwise land in the repository.
func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("HIFIHUB_DATA_DIR", t.TempDir())
	t.Setenv("HIFIHUB_DISCOVERY_ID", "cover-defaults")
}

func TestCoverDefaultsNeedNoEnvironment(t *testing.T) {
	isolate(t)
	for _, key := range []string{
		"HIFIHUB_COVERS_ONLINE", "HIFIHUB_COVERS_AUTO_FILL", "HIFIHUB_COVERS_DEEZER",
		"HIFIHUB_COVERS_MB_BASE", "HIFIHUB_COVERS_CAA_BASE", "HIFIHUB_COVERS_GAP",
		"HIFIHUB_COVERS_BATCH", "HIFIHUB_COVERS_PASS_INTERVAL", "HIFIHUB_COVERS_MIN_SCORE",
	} {
		t.Setenv(key, "")
	}
	c := Load()
	if !c.CoversOnline {
		t.Fatal("CoversOnline must default on: an instance that fills nothing is the operator's choice, not the shipped one")
	}
	if !c.CoversAutoFill {
		t.Fatal("CoversAutoFill must default on so a finished scan queues the albums it left bare")
	}
	if c.CoversDeezer {
		t.Fatal("Deezer must default off: its terms and field shapes are unverified for third-party clients")
	}
	if c.CoversMBBase != "" || c.CoversCAABase != "" {
		t.Fatalf("bases must default to the public services, got %q / %q", c.CoversMBBase, c.CoversCAABase)
	}
	if c.CoversGap != 0 {
		t.Fatalf("CoversGap must default to 0 so each client keeps its own floor, got %v", c.CoversGap)
	}
	if c.CoversBatch != 200 {
		t.Fatalf("CoversBatch = %d, want 200", c.CoversBatch)
	}
	if c.CoversPassInterv != 15*time.Minute {
		t.Fatalf("CoversPassInterv = %v, want 15m", c.CoversPassInterv)
	}
	if c.CoversMinScore != 70 {
		t.Fatalf("CoversMinScore = %d, want 70", c.CoversMinScore)
	}
}

func TestCoverEnvironmentOverrides(t *testing.T) {
	isolate(t)
	t.Setenv("HIFIHUB_COVERS_ONLINE", "false")
	t.Setenv("HIFIHUB_COVERS_AUTO_FILL", "false")
	t.Setenv("HIFIHUB_COVERS_DEEZER", "true")
	t.Setenv("HIFIHUB_COVERS_MB_BASE", "https://mb.internal")
	t.Setenv("HIFIHUB_COVERS_CAA_BASE", "https://caa.internal")
	t.Setenv("HIFIHUB_COVERS_GAP", "2s")
	t.Setenv("HIFIHUB_COVERS_BATCH", "25")
	t.Setenv("HIFIHUB_COVERS_PASS_INTERVAL", "45m")
	t.Setenv("HIFIHUB_COVERS_MIN_SCORE", "90")
	c := Load()
	if c.CoversOnline || c.CoversAutoFill {
		t.Fatal("the two switches must both be readable from the environment")
	}
	if !c.CoversDeezer {
		t.Fatal("HIFIHUB_COVERS_DEEZER=true must be honoured, even though the level is unimplemented")
	}
	if c.CoversMBBase != "https://mb.internal" || c.CoversCAABase != "https://caa.internal" {
		t.Fatalf("mirror bases = %q / %q", c.CoversMBBase, c.CoversCAABase)
	}
	if c.CoversGap != 2*time.Second || c.CoversBatch != 25 ||
		c.CoversPassInterv != 45*time.Minute || c.CoversMinScore != 90 {
		t.Fatalf("gap %v batch %d interval %v min_score %d", c.CoversGap, c.CoversBatch, c.CoversPassInterv, c.CoversMinScore)
	}
}
