package update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func scrubPut(t *testing.T, dir, name, content string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func scrubPutDir(t *testing.T, dir, name, leaf string) string {
	t.Helper()
	full := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Join(full, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(full, "x", leaf), []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

func scrubAge(t *testing.T, path string, d time.Duration) {
	t.Helper()
	stamp := time.Now().Add(-d)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
}

func scrubItem(t *testing.T, p ScrubPreview, id string) ScrubItem {
	t.Helper()
	for _, it := range p.Items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("preview missing item %s: %+v", id, p.Items)
	return ScrubItem{}
}

// The whitelist scan must count exactly the residue the update writers leave and
// nothing else: current-version artifacts, unrecognised names and fresh markers
// all stay out of the report.
func TestScrubPreviewCountsWhitelistOnly(t *testing.T) {
	stage := t.TempDir()
	scrubPut(t, stage, "Zephyr-HiFi-Kit-server-0.3.0.tar.gz", "old bundle")
	scrubPut(t, stage, "Zephyr-HiFi-Kit-server-0.4.0.tar.gz", "current retry bundle")
	scrubPutDir(t, stage, "extracted-0.3.0", "hifihub-server")
	scrubPutDir(t, stage, "extracted-0.4.0", "hifihub-server")
	scrubPut(t, stage, "SHA256SUMS-0.3.0", "sum line\n")
	scrubPutDir(t, stage, "pin-Zephyr-HiFi-Kit-terminal-0.3.0-linux-amd64", "leaf")
	scrubPutDir(t, stage, "terminal-0.2.0-audio-arm64", "leaf")
	scrubPut(t, stage, "hifihub-agent_0.1.0_arm64.deb", "old agent staged")
	scrubPut(t, stage, "Zephyr-HiFi-Kit-terminal-0.4.0-linux-amd64.deb", "current release asset")
	applied := scrubPut(t, stage, appliedMarker, "ok 0.3.0\n")
	scrubAge(t, applied, 2*time.Hour)
	scrubPut(t, stage, "notes.txt", "whatever a human dropped here")

	feed := t.TempDir()
	scrubPut(t, feed, "channel-manifest.json", "{}")
	staleTmp := scrubPut(t, feed, "channel-manifest.json.tmp", "half write")
	scrubAge(t, staleTmp, 2*time.Hour)

	dist := t.TempDir()
	scrubPut(t, dist, "hifihub-agent_0.4.0_amd64.deb", "current")
	scrubPut(t, dist, "hifihub-agent_0.2.0_amd64.deb", "obsolete")
	scrubPut(t, dist, "Zephyr-Connect-Endpoint-1.0.0.apk", "older apk")
	scrubPut(t, dist, "Zephyr-Connect-Endpoint-1.2.0.apk", "published apk")
	vcPublishAndroid(t, dist, "1.2.0")
	scrubPut(t, dist, "SHA256SUMS", "two lines\n")

	h := newHarness(t, stubFeed{}, Options{
		Current: "0.4.0", FleetEnabled: true, MaxParallel: 2, MaxAttempts: 3, RingPercent: 100,
		DistDir: dist, StageDir: stage, FeedCacheDir: feed,
	})

	p := h.sv.ScrubPreview()
	if got := scrubItem(t, p, ScrubItemStage); got.Count != 7 || !got.Deletable || got.Reason != "" || got.Bytes <= 0 {
		t.Fatalf("stage item = %+v", got)
	}
	if got := scrubItem(t, p, ScrubItemFeed); got.Count != 1 || !got.Deletable {
		t.Fatalf("feed item = %+v", got)
	}
	if got := scrubItem(t, p, ScrubItemDist); got.Count != 2 || !got.Deletable {
		t.Fatalf("dist item = %+v", got)
	}
	if p.PreviewToken == "" {
		t.Fatal("preview without token")
	}
}

// Executing a pass must delete precisely the reported residue, keep everything the
// preview counted as protected, drop the ledger lines of removed dist packages,
// and refuse a token that no longer describes the tree.
func TestScrubExecutesAndBindsPreview(t *testing.T) {
	stage := t.TempDir()
	scrubPutDir(t, stage, "extracted-0.3.0", "hifihub-server")
	scrubPut(t, stage, "Zephyr-HiFi-Kit-server-0.4.0.tar.gz", "kept")

	feed := t.TempDir()
	scrubPut(t, feed, "channel-manifest.json", "{}")
	staleTmp := scrubPut(t, feed, "channel-manifest.json.tmp", "half write")
	scrubAge(t, staleTmp, 2*time.Hour)

	dist := t.TempDir()
	sum := "aaaa  hifihub-agent_0.4.0_amd64.deb\nbbbb  hifihub-agent_0.2.0_amd64.deb\n"
	if err := os.WriteFile(filepath.Join(dist, "SHA256SUMS"), []byte(sum), 0o644); err != nil {
		t.Fatal(err)
	}
	scrubPut(t, dist, "hifihub-agent_0.4.0_amd64.deb", "current")
	scrubPut(t, dist, "hifihub-agent_0.2.0_amd64.deb", "obsolete")

	h := newHarness(t, stubFeed{}, Options{
		Current: "0.4.0", FleetEnabled: true, MaxParallel: 2, MaxAttempts: 3, RingPercent: 100,
		DistDir: dist, StageDir: stage, FeedCacheDir: feed,
	})

	if _, err := h.sv.Scrub([]string{ScrubItemDist}, "0000000000000000000000000000000000000000000000000000000000000000"); err != ErrScrubPreviewMismatch {
		t.Fatalf("forged token accepted: %v", err)
	}

	p := h.sv.ScrubPreview()
	// The tree moves after the preview: the same token must now be rejected even
	// though only the unrequested stage row changed.
	scrubPut(t, stage, "hifihub-agent_0.1.0_arm64.deb", "late arrival")
	if _, err := h.sv.Scrub([]string{ScrubItemDist}, p.PreviewToken); err != ErrScrubPreviewMismatch {
		t.Fatalf("stale tree accepted: %v", err)
	}

	p = h.sv.ScrubPreview()
	rep, err := h.sv.Scrub([]string{ScrubItemDist, ScrubItemFeed, ScrubItemStage}, p.PreviewToken)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]ScrubOutcome{}
	for _, o := range rep.Items {
		byID[o.ID] = o
	}
	if byID[ScrubItemDist].Deleted != 1 || byID[ScrubItemFeed].Deleted != 1 || byID[ScrubItemStage].Deleted != 2 {
		t.Fatalf("report = %+v", rep)
	}
	if rep.FreedBytes <= 0 {
		t.Fatalf("freed = %+v", rep)
	}
	if _, err := os.Stat(filepath.Join(dist, "hifihub-agent_0.2.0_amd64.deb")); !os.IsNotExist(err) {
		t.Fatal("obsolete dist package survived")
	}
	if _, err := os.Stat(filepath.Join(stage, "extracted-0.3.0")); !os.IsNotExist(err) {
		t.Fatal("stale extracted dir survived")
	}
	if _, err := os.Stat(filepath.Join(feed, "channel-manifest.json.tmp")); !os.IsNotExist(err) {
		t.Fatal("stale tmp survived")
	}
	// Protected survivors and the ledger drop.
	if _, err := os.Stat(filepath.Join(dist, "hifihub-agent_0.4.0_amd64.deb")); err != nil {
		t.Fatalf("current dist package deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stage, "Zephyr-HiFi-Kit-server-0.4.0.tar.gz")); err != nil {
		t.Fatalf("current bundle deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(feed, "channel-manifest.json")); err != nil {
		t.Fatalf("fresh channel cache deleted: %v", err)
	}
	left, err := os.ReadFile(filepath.Join(dist, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(left), "0.2.0") || !strings.Contains(string(left), "0.4.0") {
		t.Fatalf("SHA256SUMS after scrub = %q", left)
	}
}

// While a self-upgrade owns the stage directory the row degrades to an honest
// report, and a scrub that insists on it is refused outright.
func TestScrubRefusedWhileUpgradeInFlight(t *testing.T) {
	stage := t.TempDir()
	scrubPutDir(t, stage, "extracted-0.3.0", "hifihub-server")
	scrubPut(t, stage, pendingMarker, "handoff request")

	h := newHarness(t, stubFeed{}, Options{
		Current: "0.4.0", FleetEnabled: true, MaxParallel: 2, MaxAttempts: 3, RingPercent: 100,
		DistDir: t.TempDir(), StageDir: stage, FeedCacheDir: t.TempDir(),
	})

	p := h.sv.ScrubPreview()
	got := scrubItem(t, p, ScrubItemStage)
	if got.Deletable || got.Reason != "upgrade_in_progress" || got.Count != 0 {
		t.Fatalf("stage row during handoff = %+v", got)
	}
	if _, err := h.sv.Scrub([]string{ScrubItemStage}, p.PreviewToken); err != ErrScrubActive {
		t.Fatalf("busy scrub error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(stage, "extracted-0.3.0")); err != nil {
		t.Fatalf("busy pass must have deleted nothing: %v", err)
	}
}

// ids outside the whitelist never reach the disk at all.
func TestScrubRejectsUnknownItems(t *testing.T) {
	h := newHarness(t, stubFeed{}, Options{Current: "0.4.0", StageDir: t.TempDir()})
	if _, err := h.sv.Scrub(nil, "x"); err != ErrScrubItems {
		t.Fatalf("empty ids = %v", err)
	}
	if _, err := h.sv.Scrub([]string{"secrets"}, "x"); err != ErrScrubItems {
		t.Fatalf("unknown id = %v", err)
	}
}
