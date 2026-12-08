package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/media"
)

// shiftedInfo reports a different modification time than the real file so a test
// can make the walk observe one state and the final check another.
type shiftedInfo struct {
	os.FileInfo
}

func (s shiftedInfo) ModTime() time.Time { return s.FileInfo.ModTime().Add(time.Hour) }

func TestScanDefersUnreadableFile(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	target := t.TempDir()
	m := addMountedLocalSource(t, s, target)
	buildWAV(t, filepath.Join(target, "gone.wav"))
	buildWAV(t, filepath.Join(target, "keep.wav"))
	assertScanChanges(t, s, m.ID, false, ScanResult{Count: 2, Added: 2})
	// A copy is in flight: fresh.wav exists but cannot be opened yet, keep.wav was
	// rewritten, and gone.wav was deleted while the walk was planned.
	buildWAV(t, filepath.Join(target, "fresh.wav"))
	addWAVTags(t, filepath.Join(target, "keep.wav"), [2]string{"INAM", "Retitled"})
	if err := os.Remove(filepath.Join(target, "gone.wav")); err != nil {
		t.Fatal(err)
	}
	orig := scanProbe
	t.Cleanup(func() { scanProbe = orig })
	scanProbe = func(p string) (media.ProbeResult, error) {
		if strings.HasSuffix(p, "fresh.wav") {
			return media.ProbeResult{}, &os.PathError{Op: "open", Path: p, Err: os.ErrPermission}
		}
		return orig(p)
	}
	res, err := s.ScanChanges(context.Background(), m.ID, false)
	if err != nil {
		t.Fatalf("one unreadable file must not fail the scan: %v", err)
	}
	if res.Deferred != 1 || res.Updated != 1 || res.Removed != 1 || res.Added != 0 {
		t.Fatalf("deferred scan result: %+v", res)
	}
	tracks := sourceTracksByPath(t, s, m.ID)
	if len(tracks) != 1 {
		t.Fatalf("tracks after deferring: %+v", tracks)
	}
	kept, ok := tracks["keep.wav"]
	if !ok || kept.Title != "Retitled" || kept.ScannedAt <= 0 {
		t.Fatalf("changed file was not updated: %+v", tracks)
	}
	if p, err := s.PlaybackPath(kept.ID); err != nil || !strings.HasSuffix(p, "keep.wav") {
		t.Fatalf("playback path after deferring: %s %v", p, err)
	}
	// The next scan, with the copy finished, picks the deferred file up.
	scanProbe = orig
	res, err = s.ScanChanges(context.Background(), m.ID, false)
	if err != nil || res.Added != 1 || res.Deferred != 0 {
		t.Fatalf("retry after copy finished: %+v %v", res, err)
	}
	if _, err := s.GetTrack(sourceTracksByPath(t, s, m.ID)["fresh.wav"].ID); err != nil {
		t.Fatalf("deferred file never indexed: %v", err)
	}
}

func TestScanDefersFilesThatMovedDuringWalk(t *testing.T) {
	for _, mode := range []string{"rewritten during walk", "vanished during walk"} {
		t.Run(mode, func(t *testing.T) {
			s, _ := newService(t, &fakeRunner{}, t.TempDir())
			target := t.TempDir()
			m := addMountedLocalSource(t, s, target)
			buildWAV(t, filepath.Join(target, "a.wav"))
			buildWAV(t, filepath.Join(target, "b.wav"))
			before := assertScanSnapshot(t, s, m.ID)
			orig := scanLstat
			t.Cleanup(func() { scanLstat = orig })
			scanLstat = func(p string) (os.FileInfo, error) {
				info, err := orig(p)
				if err != nil || !strings.HasSuffix(p, "b.wav") {
					return info, err
				}
				if mode == "vanished during walk" {
					return nil, &os.PathError{Op: "lstat", Path: p, Err: os.ErrNotExist}
				}
				return shiftedInfo{info}, nil
			}
			res, err := s.ScanChanges(context.Background(), m.ID, false)
			if err != nil {
				t.Fatalf("drift must not fail the scan: %v", err)
			}
			if res.Deferred != 1 || res.Count != 2 || res.Unchanged != 2 {
				t.Fatalf("drift not reported: %+v", res)
			}
			if p := s.ScanProgress(); p.Phase != "done" || p.Deferred != 1 {
				t.Fatalf("progress lost the deferred count: %+v", p)
			}
			// The row survives: a transient stat failure must never delete an index
			// entry, and the identity stays so playlists keep pointing at it.
			if kept, err := s.GetTrack(before["b.wav"].ID); err != nil || kept.RelPath != "b.wav" {
				t.Fatalf("drifted track row lost: %+v %v", kept, err)
			}
			mount, err := s.GetMount(m.ID)
			if err != nil || mount.LastScan <= 0 {
				t.Fatalf("deferring scan must still record its pass: %+v %v", mount, err)
			}
		})
	}
}

func TestScanFailsWhenNothingIsReadable(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	target := t.TempDir()
	m := addMountedLocalSource(t, s, target)
	buildWAV(t, filepath.Join(target, "a.wav"))
	buildWAV(t, filepath.Join(target, "b.wav"))
	orig := scanProbe
	t.Cleanup(func() { scanProbe = orig })
	scanProbe = func(p string) (media.ProbeResult, error) {
		return media.ProbeResult{}, &os.PathError{Op: "open", Path: p, Err: os.ErrPermission}
	}
	res, err := s.ScanChanges(context.Background(), m.ID, false)
	if err == nil || res != (ScanResult{}) {
		t.Fatalf("an entirely unreadable source must fail: %+v %v", res, err)
	}
	mount, merr := s.GetMount(m.ID)
	if merr != nil || mount.LastScan != 0 {
		t.Fatalf("failed scan claimed success: %+v %v", mount, merr)
	}
	if tracks, terr := s.ListTracks(m.ID); terr != nil || len(tracks) != 0 {
		t.Fatalf("failed scan wrote rows: %+v %v", tracks, terr)
	}
}

// assertScanSnapshot runs one update scan and returns the resulting rows keyed by
// relative path, so a later assertion can reference the identities it created.
func assertScanSnapshot(t *testing.T, s *Service, id string) map[string]Track {
	t.Helper()
	if _, err := s.ScanChanges(context.Background(), id, false); err != nil {
		t.Fatal(err)
	}
	return sourceTracksByPath(t, s, id)
}

func TestScanRefusesToWipeAnEmptySource(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	target := t.TempDir()
	m := addMountedLocalSource(t, s, target)
	buildWAV(t, filepath.Join(target, "a.wav"))
	buildWAV(t, filepath.Join(target, "b.wav"))
	before := assertScanSnapshot(t, s, m.ID)
	// The host mount vanished: the source directory is now empty. A 2026-12-08
	// scan read exactly this state and deleted 32310 rows.
	for _, name := range []string{"a.wav", "b.wav"} {
		if err := os.Remove(filepath.Join(target, name)); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	res, err := s.ScanChanges(ctx, m.ID, false)
	if !errors.Is(err, ErrEmptySource) {
		t.Fatalf("an empty source must fail the scan: %+v %v", res, err)
	}
	if res != (ScanResult{}) {
		t.Fatalf("a refused scan must not report counters: %+v", res)
	}
	if kept := sourceTracksByPath(t, s, m.ID); len(kept) != len(before) {
		t.Fatalf("refused scan deleted rows: %+v", kept)
	}
	mount, merr := s.GetMount(m.ID)
	if merr != nil || mount.Status != StatusError || mount.Detail == "" {
		t.Fatalf("refused scan must mark the source broken: %+v %v", mount, merr)
	}
	// The source is in the error state now, so further scans are refused at the
	// gate until the operator reconnects it; the rows must survive that too.
	if _, err := s.ScanChanges(ctx, m.ID, true); err == nil {
		t.Fatal("a broken source must refuse further scans")
	}
	if kept := sourceTracksByPath(t, s, m.ID); len(kept) != len(before) {
		t.Fatalf("refused rescan deleted rows: %+v", kept)
	}
	// The share is back: reconnecting and scanning restores every row with its
	// identity, so playlists and favorites keep pointing at the same tracks.
	buildWAV(t, filepath.Join(target, "a.wav"))
	buildWAV(t, filepath.Join(target, "b.wav"))
	if _, err := s.Mount(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	res, err = s.ScanChanges(ctx, m.ID, false)
	if err != nil || res.Updated != len(before) {
		t.Fatalf("scan after reconnecting: %+v %v", res, err)
	}
	after := sourceTracksByPath(t, s, m.ID)
	for rel, old := range before {
		if got, ok := after[rel]; !ok || got.ID != old.ID || got.AddedAt != old.AddedAt {
			t.Fatalf("identity lost after recovery for %s: %+v", rel, got)
		}
	}
}
