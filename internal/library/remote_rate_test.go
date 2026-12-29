package library

import (
	"testing"
	"time"
)

// The throughput estimate is the input to the cloud play's start-up buffering, so the two
// properties that matter are: the number tracks reality, and a stale number reads as "no
// measurement" rather than as a confident lie.

func TestRemoteThroughputFoldsSamplesIntoAnEMA(t *testing.T) {
	svc, _, _, tracks := rsMountedService(t, 1)
	trackID := tracks[0].ID
	if _, ok := svc.RemoteThroughput(trackID); ok {
		t.Fatal("an unmeasured mount must report no throughput")
	}
	// Noise guards: a zero-byte or zero-duration window says nothing, and a deleted track
	// has no mount to fold into.
	svc.recordRemoteThroughput(trackID, 0, time.Second)
	svc.recordRemoteThroughput(trackID, 1<<20, 0)
	svc.recordRemoteThroughput("trk-gone", 1<<20, time.Second)
	if _, ok := svc.RemoteThroughput(trackID); ok {
		t.Fatal("guarded samples must not create an estimate")
	}

	first := float64(3 << 20) // 3 MiB/s
	svc.recordRemoteThroughput(trackID, 3<<20, time.Second)
	got, ok := svc.RemoteThroughput(trackID)
	if !ok || got != first {
		t.Fatalf("first sample = %v/%v, want %v", got, ok, first)
	}
	// A second, slower sample pulls the estimate 35% of the way (remoteRateAlpha), which is
	// what keeps one fast burst from declaring the link healthy for half an hour.
	svc.recordRemoteThroughput(trackID, 3<<19, time.Second)
	want := first + (float64(3<<19) - first) * remoteRateAlpha
	got, ok = svc.RemoteThroughput(trackID)
	if !ok || got < want*0.999 || got > want*1.001 {
		t.Fatalf("folded estimate = %v, want %v", got, want)
	}

	// Past the TTL the mount is unmeasured again: a link that was fast before lunch says
	// nothing about the queue after it.
	remoteRatesMu.Lock()
	remoteRates[svc][tracks[0].SourceID].seenAt = time.Now().Add(-remoteRateTTL - time.Minute)
	remoteRatesMu.Unlock()
	if _, ok := svc.RemoteThroughput(trackID); ok {
		t.Fatal("a stale reading must not pass as measured")
	}
}

func TestIsCloudSourceDistinguishesBaiduFromWebDAV(t *testing.T) {
	svc, _, sourceID, _ := rsMountedService(t, 1)
	if svc.IsCloudSource(sourceID) {
		t.Fatal("a WebDAV mount is a LAN source, not a cloud drive")
	}
	m, err := svc.AddMount(AddMountRequest{Kind: kindBaidu, Host: "acct",
		RemotePath: "apps/HibyMusic/MUSIC", Share: "MUSIC",
		Password: `{"access_token":"a","refresh_token":"r"}`})
	if err != nil {
		t.Fatal(err)
	}
	if !svc.IsCloudSource(m.ID) {
		t.Fatal("a Baidu mount must read as cloud")
	}
	if svc.IsCloudSource("") || svc.IsCloudSource("src-missing") {
		t.Fatal("an unknown source is not a cloud drive")
	}
}

func TestCloseRemoteSourcesForgetsRates(t *testing.T) {
	svc, _, _, tracks := rsMountedService(t, 1)
	svc.recordRemoteThroughput(tracks[0].ID, 2<<20, time.Second)
	if _, ok := svc.RemoteThroughput(tracks[0].ID); !ok {
		t.Fatal("precondition: mount measured")
	}
	if err := svc.CloseRemoteSources(); err != nil {
		t.Fatal(err)
	}
	if _, ok := svc.RemoteThroughput(tracks[0].ID); ok {
		t.Fatal("closing the remote sources must drop the estimates too")
	}
}
