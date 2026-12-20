package library

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The maintenance entry points are the only place where a person, rather than a scan, decides what
// the queue does. Their promise is narrow: a retry may not need AutoFill, the numbers on the page
// must describe what a rollback will actually touch, and a rollback must never take back a picture
// the listener owns.

// otherReleaseMBID is a second tagged album, so a test can hold one borrowed cover while it
// rolls another one back. otherGroupMBID keeps its release group distinct, so a fallback cannot
// answer for the wrong album.
const (
	otherReleaseMBID = "b1b2c3d4-1111-2222-3333-444455556666"
	otherGroupMBID   = "b1b2c3d4-aaaa-bbbb-cccc-444455556666"
)

// onlineAlbum serves the chain one tagged album needs: its release entry, which must agree with
// the album's own metadata, and its cover.
func onlineAlbum(mbid string, release map[string]any, art []byte) map[string]http.HandlerFunc {
	return mergeRoutes(
		map[string]http.HandlerFunc{"/ws/2/release/" + mbid: jsonHandler(releaseWith(release))},
		caaRoutes("/release/"+mbid, 11, true, map[string][]byte{"500": art}),
	)
}

// yesterdayRelease is the entry the album "Yesterday" is tagged with. A tagged identifier still
// has to agree with the library's own metadata before its picture is filed, so the payload cannot
// be a second copy of Abbey Road.
func yesterdayRelease() map[string]any {
	return map[string]any{
		"id": otherReleaseMBID, "title": "Yesterday", "date": "1965-08-06", "track-count": 3,
		"release-group": map[string]any{"id": otherGroupMBID, "primary-type": "Album"},
	}
}

func TestCoverRetryQueuesWithoutAutoFill(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(map[string]http.HandlerFunc{})
	// The automatic path is off: a scan hands the queue nothing at all.
	fx.svc.SetCoverOptions(CoverOptions{Batch: 50})
	fx.album()
	if n := fx.enqueue(); n != 0 {
		t.Fatalf("enqueue with AutoFill off = %d, want 0", n)
	}
	// An operator asking once is a decision, not a settings change.
	report, err := fx.svc.TriggerCoverFill(context.Background())
	t2(fx.t, err)
	if report.Enqueued != 1 {
		t.Fatalf("retry enqueued %d, want the one bare album", report.Enqueued)
	}
	if report.Status.AutoFill {
		t.Fatal("a retry must not turn automatic filling on")
	}
	if report.Status.Queued != 1 {
		t.Fatalf("queued = %d, want 1", report.Status.Queued)
	}
	// The woken worker still fills from the listener's own files first, and asks nobody.
	if err := os.WriteFile(filepath.Join(fx.albumDir, "folder.jpg"), coverImage(t, 500, 500, false), 0o644); err != nil {
		t.Fatal(err)
	}
	if stats := fx.svc.runCoverPass(context.Background()); stats.Resolved != 1 || stats.Local != 1 {
		t.Fatalf("stats %+v, want the manually queued album filled from its own folder", stats)
	}
	if got := fx.requests(); len(got) != 0 {
		t.Fatalf("an offline retry sent %v", got)
	}
}

func TestCoverCountsDescribeWhatARollbackWillTouch(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(mergeRoutes(
		onlineAlbum(testReleaseMBID, nil, coverImage(t, 600, 600, false)),
		map[string]http.HandlerFunc{"/ws/2/release": mbSearchHandler()},
	))
	fx.configure(CoverOptions{})
	fx.album()
	fx.addAlbum("Let It Be", "The Beatles", 4, 1970)
	fx.enqueue()
	fx.setJobMBID("Abbey Road", "The Beatles", testReleaseMBID)
	if stats := fx.svc.runCoverPass(context.Background()); stats.Resolved != 1 {
		t.Fatalf("stats %+v, requests %v", stats, fx.requests())
	}
	counts, err := fx.svc.CoverFillCounts(context.Background())
	t2(fx.t, err)
	if counts.Missing != 1 || counts.OnlineCovers != 1 {
		t.Fatalf("missing %d / borrowed %d, want one bare album and one borrowed cover",
			counts.Missing, counts.OnlineCovers)
	}
	if counts.Resolved != 1 || counts.Manual != 1 {
		t.Fatalf("resolved %d / manual %d, want the second album answered and held", counts.Resolved, counts.Manual)
	}
	if !counts.Online || counts.Deezer || counts.MinScore != coverDefaultMinScore || counts.Batch != 50 {
		t.Fatalf("the switches the page shows must be the worker's: %+v", counts)
	}
	pass := counts.Pass
	if pass.Running || pass.Total != 2 || pass.Processed != 2 || pass.Resolved != 1 || pass.Manual != 1 || pass.Pending != 0 {
		t.Fatalf("pass = %+v, want the finished two-job pass", pass)
	}
	if pass.StartedAt <= 0 || pass.FinishedAt < pass.StartedAt {
		t.Fatalf("pass timestamps = %d..%d, want a finished pass", pass.StartedAt, pass.FinishedAt)
	}
}

func TestCoverRollbackReturnsOnlyTheBorrowedPictures(t *testing.T) {
	fx := newCoverFixture(t)
	borrowed := coverImage(t, 600, 600, false)
	approved := coverImage(t, 640, 640, false)
	fx.serve(mergeRoutes(
		onlineAlbum(testReleaseMBID, nil, borrowed),
		onlineAlbum(otherReleaseMBID, yesterdayRelease(), approved),
	))
	fx.configure(CoverOptions{})
	fx.album()
	fx.addAlbum("Let It Be", "The Beatles", 4, 1970)
	fx.addAlbum("Yesterday", "The Beatles", 3, 1965)
	// An album whose own folder carries the art, filed by the local level.
	if err := os.WriteFile(filepath.Join(fx.root, "The Beatles", "Let It Be", "folder.jpg"),
		coverImage(t, 520, 520, false), 0o644); err != nil {
		t.Fatal(err)
	}
	fx.enqueue()
	fx.setJobMBID("Abbey Road", "The Beatles", testReleaseMBID)
	fx.setJobMBID("Yesterday", "The Beatles", otherReleaseMBID)
	if stats := fx.svc.runCoverPass(context.Background()); stats.Resolved != 3 {
		t.Fatalf("stats %+v, requests %v", stats, fx.requests())
	}
	onlineHash := fx.trackCoverHash("Abbey Road")
	ownHash := fx.trackCoverHash("Let It Be")
	keptHash := fx.trackCoverHash("Yesterday")
	if _, err := fx.svc.db.Exec(`UPDATE album_cover_jobs SET reviewed=1 WHERE album=?`, "Yesterday"); err != nil {
		t.Fatal(err)
	}

	preview, err := fx.svc.PreviewCoverFillReset(context.Background())
	t2(fx.t, err)
	if preview.Albums != 1 || preview.Images != 1 || preview.Kept != 1 || preview.Applied {
		t.Fatalf("preview %+v, want one borrowed album, one image, one reviewed album kept", preview)
	}
	if fx.trackCoverHash("Abbey Road") != onlineHash {
		t.Fatal("a preview wrote to the library")
	}

	report, err := fx.svc.ResetCoverFill(context.Background())
	t2(fx.t, err)
	if report.Albums != 1 || report.Images != 1 || report.Kept != 1 || !report.Applied {
		t.Fatalf("reset %+v, want the previewed numbers applied", report)
	}
	if got := fx.trackCoverHash("Abbey Road"); got != "" {
		t.Fatalf("the borrowed cover is still filed as %s", shortHash(got))
	}
	if got := fx.trackCoverHash("Let It Be"); got != ownHash {
		t.Fatalf("an album's own picture was taken back: %s != %s", shortHash(got), shortHash(ownHash))
	}
	if got := fx.trackCoverHash("Yesterday"); got != keptHash {
		t.Fatal("a reviewed album must keep its cover whatever the rollback decides")
	}
	state, _, _, lastErr, _, _ := fx.job("Abbey Road", "The Beatles")
	if state != coverStateManual || lastErr == "" {
		t.Fatalf("state %q last_error %q, want manual with a reason", state, lastErr)
	}
	if got := fx.jobColumn("Abbey Road", "The Beatles", "source"); got != "" {
		t.Fatalf("the rolled-back row still claims %q", got)
	}
	// The unreferenced picture is swept with the rows that described it, so the disk keeps no copy
	// of something the library no longer shows. The kept and owned pictures must survive.
	var coverRows, provenanceRows int
	t2(fx.t, fx.svc.db.QueryRow(`SELECT COUNT(*) FROM covers WHERE hash=?`, onlineHash).Scan(&coverRows))
	t2(fx.t, fx.svc.db.QueryRow(`SELECT COUNT(*) FROM cover_provenance WHERE hash=?`, onlineHash).Scan(&provenanceRows))
	if coverRows != 0 || provenanceRows != 0 {
		t.Fatalf("the borrowed image survived in covers/provenance: %d/%d", coverRows, provenanceRows)
	}
	if _, err := os.Stat(filepath.Join(fx.svc.art.root, onlineHash[:2], onlineHash)); err == nil {
		t.Fatal("the rolled-back artwork file was not removed")
	}
	for _, hash := range []string{ownHash, keptHash} {
		if _, err := os.Stat(filepath.Join(fx.svc.art.root, hash[:2], hash)); err != nil {
			t.Fatalf("a picture the library still shows is gone from disk: %s (%v)", shortHash(hash), err)
		}
	}
}

func TestCoverRollbackHoldsTheAlbumOff(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(onlineAlbum(testReleaseMBID, nil, coverImage(t, 600, 600, false)))
	fx.configure(CoverOptions{})
	fx.album()
	fx.enqueue()
	fx.setJobMBID("Abbey Road", "The Beatles", testReleaseMBID)
	if stats := fx.svc.runCoverPass(context.Background()); stats.Resolved != 1 {
		t.Fatalf("stats %+v", stats)
	}
	before := len(fx.requests())
	if _, err := fx.svc.ResetCoverFill(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Neither a scan's hand-off nor the next pass may quietly fetch the picture back.
	if n := fx.enqueue(); n != 0 {
		t.Fatalf("re-enqueue after a rollback added %d rows, want the operator's answer to stand", n)
	}
	if stats := fx.svc.runCoverPass(context.Background()); stats.Processed != 0 {
		t.Fatalf("stats %+v, want the rolled-back album held off", stats)
	}
	if extra := len(fx.requests()) - before; extra != 0 {
		t.Fatalf("the pass after a rollback sent %d requests, want none", extra)
	}
	var next int64
	t2(fx.t, fx.svc.db.QueryRow(`SELECT next_at FROM album_cover_jobs WHERE album_key=?`,
		coverQueueKey("The Beatles", "Abbey Road")).Scan(&next))
	if wait := time.Until(time.Unix(next, 0)); wait < 24*time.Hour {
		t.Fatalf("a rolled-back album is due again in %v, want a miss's worth of patience", wait)
	}
}
