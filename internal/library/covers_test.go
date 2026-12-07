package library

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testCoverImage(t *testing.T, w, h int, format string) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 255 / w), G: uint8(y * 255 / h), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	var err error
	if format == "png" {
		err = png.Encode(&buf, img)
	} else {
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
	}
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRenderCoverVariantKeepsAspectAndSkipsUpscale(t *testing.T) {
	v, err := renderCoverVariant(testCoverImage(t, 800, 600, "png"), 256)
	if err != nil {
		t.Fatal(err)
	}
	if v.width != 256 || v.height != 192 || v.mime != "image/png" {
		t.Fatalf("png variant: %+v", v)
	}
	if _, format, err := image.Decode(bytes.NewReader(v.data)); err != nil || format != "png" {
		t.Fatalf("decode png variant: %q %v", format, err)
	}
	v, err = renderCoverVariant(testCoverImage(t, 1000, 500, "jpg"), 640)
	if err != nil || v.width != 640 || v.height != 320 || v.mime != "image/jpeg" {
		t.Fatalf("jpeg variant: %+v %v", v, err)
	}
	small := testCoverImage(t, 50, 40, "jpg")
	v, err = renderCoverVariant(small, 640)
	if err != nil || v.width != 50 || v.height != 40 {
		t.Fatalf("variant must not upscale: %+v %v", v, err)
	}
}

func TestGetCoverVariantCachesToDisk(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, "/mnt/zephyr")
	hash := seedStoredCover(t, s, testCoverImage(t, 640, 640, "png"), 1)
	mime, data, err := s.GetCoverVariant(hash, 96)
	if err != nil || mime == "" || len(data) == 0 {
		t.Fatalf("first variant: %q %d %v", mime, len(data), err)
	}
	// A rendered thumbnail is cached as a file; the database holds no variant rows.
	if _, ok := s.art.readVariant(hash, 96); !ok {
		t.Fatal("variant not cached on disk")
	}
	again, data2, err := s.GetCoverVariant(hash, 96)
	if err != nil || again != mime || string(data2) != string(data) {
		t.Fatalf("cached variant mismatch: %v", err)
	}
	if _, _, err := s.GetCoverVariant(hash, 123); err == nil {
		t.Fatal("unsupported size accepted")
	}
	if _, _, err := s.GetCoverVariant(strings.Repeat("0", 64), 96); err == nil {
		t.Fatal("missing cover accepted")
	}
	// Pruning covers must drop their rendered variants too.
	s.pruneCovers()
	if s.art.Exists(hash) {
		t.Fatal("pruned cover original left on disk")
	}
	if _, ok := s.art.readVariant(hash, 96); ok {
		t.Fatal("pruned cover variant left on disk")
	}
}

// seedStoredCover stores artwork the way the service does: bytes in the content-
// addressed directory, metadata in the covers table. It returns the hash.
func seedStoredCover(t *testing.T, s *Service, data []byte, createdAt int64) string {
	t.Helper()
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	if err := s.art.PutOriginal(hash, data); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO covers(hash,mime,created_at) VALUES(?,'image/png',?)`, hash, createdAt); err != nil {
		t.Fatal(err)
	}
	return hash
}

func TestScanBackfillsEmbeddedCoverAfterSiblingMiss(t *testing.T) {
	for _, withSidecar := range []bool{false, true} {
		name := "embedded-only"
		if withSidecar {
			name = "embedded-before-sidecar"
		}
		t.Run(name, func(t *testing.T) {
			s, st := newService(t, &fakeRunner{}, t.TempDir())
			root := t.TempDir()
			buildWAV(t, filepath.Join(root, "a.wav"))
			art := maintenancePNG(t, 75)
			buildFLACCover(t, filepath.Join(root, "b.flac"), art)
			m := addMountedLocalSource(t, s, root)
			if _, err := s.ScanChanges(context.Background(), m.ID, true); err != nil {
				t.Fatal(err)
			}
			if _, err := st.DB.Exec(`UPDATE tracks SET cover_hash='' WHERE mount_id=?`, m.ID); err != nil {
				t.Fatal(err)
			}
			if withSidecar {
				if err := os.WriteFile(filepath.Join(root, "folder.png"), maintenancePNG(t, 90), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			res, err := s.ScanChanges(context.Background(), m.ID, false)
			if err != nil || res.Unchanged != 2 || res.CoversFilled != 2 {
				t.Fatalf("backfill = %+v, %v", res, err)
			}
			tracks, err := s.ListTracks(m.ID)
			if err != nil || len(tracks) != 2 {
				t.Fatalf("tracks = %+v, %v", tracks, err)
			}
			for _, tr := range tracks {
				if tr.CoverHash == "" {
					t.Fatalf("missing cover: %+v", tr)
				}
				if tr.RelPath == "b.flac" || !withSidecar {
					_, got, err := s.GetCover(tr.CoverHash)
					if err != nil || !bytes.Equal(got, art) {
						t.Fatalf("embedded art lost for %s: %v", tr.RelPath, err)
					}
				}
			}
		})
	}
}

func TestScanBackfillsCueCoversWithoutChangingTrackIdentity(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	root := t.TempDir()
	writeCueWAV(t, filepath.Join(root, "image.wav"), 2*44100)
	cue := "TITLE \"Cue Album\"\nPERFORMER \"Album Artist\"\nFILE \"image.wav\" WAVE\n  TRACK 01 AUDIO\n    TITLE \"One\"\n    INDEX 01 00:00:00\n  TRACK 02 AUDIO\n    TITLE \"Two\"\n    INDEX 01 00:01:00\n"
	if err := os.WriteFile(filepath.Join(root, "album.cue"), []byte(cue), 0o644); err != nil {
		t.Fatal(err)
	}
	m := addMountedLocalSource(t, s, root)
	if _, err := s.ScanChanges(context.Background(), m.ID, true); err != nil {
		t.Fatal(err)
	}
	before, err := s.ListTracks(m.ID)
	if err != nil || len(before) != 2 {
		t.Fatalf("initial tracks = %+v, %v", before, err)
	}
	identities := map[string]Track{}
	for _, tr := range before {
		if tr.CoverHash != "" {
			t.Fatalf("unexpected initial cover: %+v", tr)
		}
		identities[tr.ID] = tr
	}
	art := maintenancePNG(t, 75)
	coverPath := filepath.Join(root, "folder.png")
	if err := os.WriteFile(coverPath, art, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := s.ScanChanges(context.Background(), m.ID, false)
	if err != nil || res.CoversFilled != 2 || res.Added != 0 || res.Updated != 0 || res.Removed != 0 {
		t.Fatalf("cue backfill = %+v, %v", res, err)
	}
	tracks, err := s.ListTracks(m.ID)
	if err != nil || len(tracks) != 2 {
		t.Fatalf("tracks = %+v, %v", tracks, err)
	}
	for _, tr := range tracks {
		old, ok := identities[tr.ID]
		if !ok || tr.AddedAt != old.AddedAt || tr.CueStart != old.CueStart || tr.CueEnd != old.CueEnd {
			t.Fatalf("identity changed: %+v", tr)
		}
		_, got, err := s.GetCover(tr.CoverHash)
		if err != nil || !bytes.Equal(got, art) {
			t.Fatalf("cue cover mismatch: %v", err)
		}
	}
	res, err = s.ScanChanges(context.Background(), m.ID, false)
	if err != nil || res.CoversFilled != 0 {
		t.Fatalf("repeat backfill = %+v, %v", res, err)
	}
	art = maintenancePNG(t, 90)
	if err := os.WriteFile(coverPath, art, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ScanChanges(context.Background(), m.ID, true); err != nil {
		t.Fatal(err)
	}
	tracks, err = s.ListTracks(m.ID)
	if err != nil || len(tracks) != 2 {
		t.Fatalf("rescanned tracks = %+v, %v", tracks, err)
	}
	for _, tr := range tracks {
		_, got, err := s.GetCover(tr.CoverHash)
		if err != nil || !bytes.Equal(got, art) {
			t.Fatalf("full scan kept old cue cover: %v", err)
		}
	}
}

func TestScanCoverBackfillCountsBatchesOnce(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	root := t.TempDir()
	const count = 401
	for i := 0; i < count; i++ {
		buildWAV(t, filepath.Join(root, fmt.Sprintf("%03d.wav", i)))
	}
	m := addMountedLocalSource(t, s, root)
	if _, err := s.ScanChanges(context.Background(), m.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "folder.png"), maintenancePNG(t, 75), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := s.ScanChanges(context.Background(), m.ID, false)
	if err != nil || res.CoversFilled != count || res.Unchanged != count {
		t.Fatalf("batch backfill = %+v, %v", res, err)
	}
	tracks, err := s.ListTracks(m.ID)
	if err != nil || len(tracks) != count {
		t.Fatalf("tracks count = %d, %v", len(tracks), err)
	}
	for _, tr := range tracks {
		if tr.CoverHash == "" {
			t.Fatalf("missing cover: %s", tr.RelPath)
		}
	}
}

func TestSidecarParent(t *testing.T) {
	root := filepath.FromSlash("//nas/music")
	cases := []struct{ dir, want string }{
		{filepath.Join(root, "Album"), ""},
		{filepath.Join(root, "Album", "Disc 1"), filepath.Join(root, "Album")},
		{filepath.Join(root, "Album", "Disc 1", "CD2"), filepath.Join(root, "Album", "Disc 1")},
		{root + string(filepath.Separator), ""},
		{filepath.FromSlash("//nas/other/Album"), ""},
		{filepath.FromSlash("D:/music/Album"), ""},
	}
	for _, c := range cases {
		if got := sidecarParent(c.dir, root); got != c.want {
			t.Errorf("sidecarParent(%q) = %q, want %q", c.dir, got, c.want)
		}
	}
}
