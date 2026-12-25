package api

import (
	"net/http"
	"testing"
	"time"
)

// The device search is a two-stage handshake: the POST accepts a round and answers 202 at once,
// rather than holding the request open for the whole multicast window. The round runs in the
// background and its completion reaches the console through the devices event.
func TestDLNASearchIsAcceptedNotWaited(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if _, err := a.zat.EnableDLNA(time.Hour, t.TempDir()+"/dlna-ignored.json"); err != nil {
		t.Fatal(err)
	}
	s, b := doJSON(t, "POST", base+"/dlna/search", map[string]any{})
	if s != http.StatusAccepted {
		t.Fatalf("search = %d %s, want 202", s, b)
	}
	got := mustJSON(t, b)
	if _, ok := got["searching"]; !ok {
		t.Fatalf("accept carries no searching state: %s", b)
	}
	// The accepted round completes in the background; the timestamp is the proof it landed.
	if !waitPass(t, func() bool { return a.dlnaService().LastPass() != 0 }) {
		t.Fatal("the accepted search never completed its round")
	}
}

// Refreshing the merged list is also a probe: a read whose discovery answer is stale (here, never
// run) kicks a background round, so the rows converge to the room as it is now without the read
// waiting on the multicast window. No POST and no scheduled loop ran — the GET alone is the probe.
func TestNetworkDevicesRefreshProbesStaleDiscovery(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if _, err := a.zat.EnableDLNA(time.Hour, t.TempDir()+"/dlna-ignored.json"); err != nil {
		t.Fatal(err)
	}
	if a.dlnaService().LastPass() != 0 {
		t.Fatal("a freshly enabled loop already ran a pass")
	}
	s, b := doJSON(t, "GET", base+"/devices/network", nil)
	if s != http.StatusOK {
		t.Fatalf("network devices = %d %s", s, b)
	}
	got := mustJSON(t, b)
	if got["dlna"] != true {
		t.Fatalf("discovery flag = %v", got["dlna"])
	}
	if _, ok := got["searching"]; !ok {
		t.Fatalf("merged list carries no searching state: %s", b)
	}
	if _, ok := got["dlna_last_pass"]; !ok {
		t.Fatalf("merged list carries no last-pass timestamp: %s", b)
	}
	// The read kicked a round: with neither a POST search nor a scheduled loop running, the only
	// thing that could advance the timestamp is the refresh probe.
	if !waitPass(t, func() bool { return a.dlnaService().LastPass() != 0 }) {
		t.Fatal("refreshing the list did not probe the stale discovery loop")
	}
}

// waitPass gives a background discovery round a bounded moment to land. The SSDP window is a few
// seconds, so this is wider than the device-gate waitTrue used for in-process flag writes.
func waitPass(t *testing.T, fn func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fn()
}