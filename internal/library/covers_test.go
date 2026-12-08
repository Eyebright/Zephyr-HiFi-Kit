package library

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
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
			wav := filepath.Join(root, "a.wav")
			buildWAV(t, wav)
			addWAVTags(t, wav, [2]string{"IART", "Sibling Artist"}, [2]string{"IPRD", "Sibling Album"})
			art := maintenancePNG(t, 75)
			buildTaggedCoverFLAC(t, filepath.Join(root, "b.flac"), art, "ARTIST=Sibling Artist", "ALBUM=Sibling Album")
			m := addMountedLocalSource(t, s, root)
			if _, err := s.ScanChanges(context.Background(), m.ID, true); err != nil {
				t.Fatal(err)
			}
			if _, err := st.DB.Exec(`UPDATE tracks SET cover_hash='' WHERE source_id=?`, m.ID); err != nil {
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

func buildTaggedCoverFLAC(t *testing.T, path string, art []byte, entries ...string) {
	t.Helper()
	if len(art) == 0 {
		buildFLAC(t, path)
	} else {
		buildFLACCover(t, path, art)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(art) > 0 {
		b[26] &^= 0x80 // the picture is followed by Vorbis comments
	}
	comment := binary.LittleEndian.AppendUint32(nil, 0)
	comment = binary.LittleEndian.AppendUint32(comment, uint32(len(entries)))
	for _, entry := range entries {
		comment = binary.LittleEndian.AppendUint32(comment, uint32(len(entry)))
		comment = append(comment, entry...)
	}
	b = append(b, 0x84, byte(len(comment)>>16), byte(len(comment)>>8), byte(len(comment)))
	b = append(b, comment...)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertCoverScanCycles(t *testing.T, s *Service, m Mount, want map[string][]byte, ownCovers int) {
	t.Helper()
	covered := 0
	for _, art := range want {
		if len(art) > 0 {
			covered++
		}
	}
	before := map[string]Track{}
	for stage, name := range []string{"first-scan", "cleared-cover-update", "repeat-update"} {
		t.Run(name, func(t *testing.T) {
			if stage == 1 {
				if _, err := s.db.Exec(`UPDATE tracks SET cover_hash='' WHERE source_id=?`, m.ID); err != nil {
					t.Fatal(err)
				}
			}
			added, unchanged, filled := 0, len(want), 0
			if stage == 0 {
				added, unchanged, filled = len(want), 0, covered-ownCovers
			} else if stage == 1 {
				filled = covered
			}
			res, err := s.ScanChanges(t.Context(), m.ID, stage == 0)
			if err != nil || res.Count != len(want) || res.Added != added || res.Unchanged != unchanged ||
				res.Updated != 0 || res.Removed != 0 || res.CoversFilled != filled {
				t.Fatalf("scan = %+v, %v; want added=%d unchanged=%d filled=%d", res, err, added, unchanged, filled)
			}
			tracks, err := s.ListTracks(m.ID)
			if err != nil || len(tracks) != len(want) {
				t.Fatalf("tracks count = %d, %v", len(tracks), err)
			}
			for _, tr := range tracks {
				art, ok := want[tr.RelPath]
				if !ok {
					t.Fatalf("unexpected track: %+v", tr)
				}
				if len(art) == 0 {
					if tr.CoverHash != "" {
						t.Fatalf("unrelated album inherited cover: %+v", tr)
					}
				} else {
					_, got, err := s.GetCover(tr.CoverHash)
					if err != nil || !bytes.Equal(got, art) {
						t.Fatalf("wrong cover for %s (album=%q artist=%q albumArtist=%q): %v", tr.RelPath, tr.Album, tr.Artist, tr.AlbumArtist, err)
					}
				}
				if stage == 0 {
					before[tr.RelPath] = tr
				} else if !reflect.DeepEqual(tr, before[tr.RelPath]) {
					t.Fatalf("backfill changed track fields: before=%+v after=%+v", before[tr.RelPath], tr)
				}
			}
		})
	}
}

func TestScanCoverSharingUsesAlbumIdentity(t *testing.T) {
	type identity struct{ album, artist, albumArtist string }
	for _, tc := range []struct {
		name   string
		first  identity
		second identity
	}{
		{"different-albums", identity{"First Album", "Same Artist", ""}, identity{"Second Album", "Same Artist", ""}},
		{"different-artists", identity{"Same Album", "First Artist", ""}, identity{"Same Album", "Second Artist", ""}},
		{"different-album-artists", identity{"Same Album", "Guest", "First Band"}, identity{"Same Album", "Guest", "Second Band"}},
	} {
		for _, count := range []int{9, 405} {
			t.Run(fmt.Sprintf("%s/%d", tc.name, count), func(t *testing.T) {
				s, _ := newService(t, &fakeRunner{}, t.TempDir())
				root := t.TempDir()
				ids := []identity{tc.first, tc.second, {"No Picture", "Other Artist", ""}}
				art := [][]byte{maintenancePNG(t, 75), maintenancePNG(t, 90), nil}
				want := map[string][]byte{}
				ownCovers := 0
				for i := 0; i < count; i++ {
					group := i % len(ids)
					id := ids[group]
					name := fmt.Sprintf("%03d.flac", i)
					var embedded []byte
					// Put donors on both sides of the 400-track batch boundary.
					if i < 3 || i >= count-3 {
						embedded = art[group]
					}
					if len(embedded) > 0 {
						ownCovers++
					}
					buildTaggedCoverFLAC(t, filepath.Join(root, name), embedded,
						"TITLE="+name, "ALBUM="+id.album, "ARTIST="+id.artist, "ALBUMARTIST="+id.albumArtist)
					want[name] = art[group]
				}
				m := addMountedLocalSource(t, s, root)
				assertCoverScanCycles(t, s, m, want, ownCovers)
			})
		}
	}
}

func TestScanCoverSharingPreservesEachEmbeddedPicture(t *testing.T) {
	for _, count := range []int{3, 401} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			s, _ := newService(t, &fakeRunner{}, t.TempDir())
			root := t.TempDir()
			first, last := maintenancePNG(t, 75), maintenancePNG(t, 90)
			want := map[string][]byte{}
			for i := 0; i < count; i++ {
				name := fmt.Sprintf("%03d.flac", i)
				var art []byte
				want[name] = first
				if i == 1 {
					art = first
				} else if i == count-1 {
					art = last
					want[name] = last
				}
				buildTaggedCoverFLAC(t, filepath.Join(root, name), art,
					"TITLE="+name, "ALBUM=Shared Album", "ARTIST=Shared Artist")
			}
			m := addMountedLocalSource(t, s, root)
			assertCoverScanCycles(t, s, m, want, 2)
		})
	}
}

func TestScanCoverSharingAcrossChangedAndBackfill(t *testing.T) {
	for _, newDonor := range []bool{false, true} {
		t.Run(fmt.Sprintf("new-donor=%t", newDonor), func(t *testing.T) {
			s, _ := newService(t, &fakeRunner{}, t.TempDir())
			root := t.TempDir()
			art := maintenancePNG(t, 75)
			var oldArt, newArt []byte
			if newDonor {
				newArt = art
			} else {
				oldArt = art
			}
			buildTaggedCoverFLAC(t, filepath.Join(root, "old.flac"), oldArt, "ALBUM=Album", "ARTIST=Artist")
			m := addMountedLocalSource(t, s, root)
			if _, err := s.ScanChanges(t.Context(), m.ID, true); err != nil {
				t.Fatal(err)
			}
			before, err := s.ListTracks(m.ID)
			if err != nil || len(before) != 1 {
				t.Fatalf("initial tracks = %+v, %v", before, err)
			}
			if _, err := s.db.Exec(`UPDATE tracks SET cover_hash='' WHERE source_id=?`, m.ID); err != nil {
				t.Fatal(err)
			}
			buildTaggedCoverFLAC(t, filepath.Join(root, "new.flac"), newArt, "ALBUM=Album", "ARTIST=Artist")
			filled := 2
			if newDonor {
				filled = 1 // new tracks' own pictures are not fallback updates
			}
			res, err := s.ScanChanges(t.Context(), m.ID, false)
			if err != nil || res.Added != 1 || res.Unchanged != 1 || res.CoversFilled != filled {
				t.Fatalf("mixed backfill = %+v, %v", res, err)
			}
			tracks, err := s.ListTracks(m.ID)
			if err != nil || len(tracks) != 2 {
				t.Fatalf("tracks = %+v, %v", tracks, err)
			}
			for _, tr := range tracks {
				_, got, err := s.GetCover(tr.CoverHash)
				if err != nil || !bytes.Equal(got, art) {
					t.Fatalf("mixed backfill lost cover: %+v, %v", tr, err)
				}
				if tr.RelPath == "old.flac" {
					tr.CoverHash = before[0].CoverHash
					if !reflect.DeepEqual(tr, before[0]) {
						t.Fatalf("unchanged track fields changed: before=%+v after=%+v", before[0], tr)
					}
				}
			}
			res, err = s.ScanChanges(t.Context(), m.ID, false)
			if err != nil || res.Unchanged != 2 || res.CoversFilled != 0 {
				t.Fatalf("repeat mixed backfill = %+v, %v", res, err)
			}
		})
	}
}

func TestReadCoverValidatesFileCache(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			s, _ := newService(t, &fakeRunner{}, t.TempDir())
			root := t.TempDir()
			art, cached := maintenancePNG(t, 75), maintenancePNG(t, 90)
			path := filepath.Join(root, "image.flac")
			buildFLACCover(t, path, art)
			hash := seedStoredCover(t, s, cached, 1)
			tr := Track{Path: path, Container: "flac"}
			cache := &scanCoverCache{
				files:       map[string]string{path: hash},
				albums:      map[coverAlbumKey]string{},
				sidecarMiss: map[string]bool{},
			}
			if got, c, err := s.readCover(t.Context(), tr, root, cache); err != nil || got != hash || len(c.Data) != 0 {
				t.Fatalf("file cache not reused: %q, %v", got, err)
			}
			s.art.Remove([]string{hash})
			if legacy {
				if _, err := s.db.Exec(`ALTER TABLE covers ADD COLUMN data BLOB`); err != nil {
					t.Fatal(err)
				}
				s.keepCoverBlob = true
				if _, err := s.db.Exec(`UPDATE covers SET data=? WHERE hash=?`, cached, hash); err != nil {
					t.Fatal(err)
				}
				if got, c, err := s.readCover(t.Context(), tr, root, cache); err != nil || got != hash || len(c.Data) != 0 {
					t.Fatalf("legacy bytes not reused: %q, %v", got, err)
				}
				if _, err := s.db.Exec(`UPDATE covers SET data=NULL WHERE hash=?`, hash); err != nil {
					t.Fatal(err)
				}
			}
			got, c, err := s.readCover(t.Context(), tr, root, cache)
			if err != nil || got != "" || !bytes.Equal(c.Data, art) || cache.files[path] != "" {
				t.Fatalf("missing original not re-extracted: hash=%q cover-bytes=%d err=%v", got, len(c.Data), err)
			}
		})
	}
}

func TestCoverSharingRejectsUnknownIdentity(t *testing.T) {
	for _, tr := range []Track{
		{Album: "", Artist: "Known Artist"},
		{Album: unidentifiedAlbumPrefix + "Loose", Artist: "Known Artist"},
		{Album: "Known Album"},
	} {
		tr.Path = filepath.Join(t.TempDir(), "first.flac")
		cache := &scanCoverCache{albums: map[coverAlbumKey]string{}}
		cache.share(tr, strings.Repeat("a", 64))
		tr.Path = filepath.Join(filepath.Dir(tr.Path), "sibling.flac")
		if got := cache.sharedHash(tr); got != "" || len(cache.albums) != 0 {
			t.Fatalf("unknown identity shared a cover: %+v, %q", tr, got)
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
