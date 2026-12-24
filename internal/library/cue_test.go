package library

import (
	"context"
	"encoding/binary"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"

	"hifihub/server/internal/media"
)

func writeCueWAV(t *testing.T, path string, frames int) {
	t.Helper()
	pcm := make([]byte, frames*4)
	var hdr [44]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(36+len(pcm)))
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1)
	binary.LittleEndian.PutUint16(hdr[22:24], 2)
	binary.LittleEndian.PutUint32(hdr[24:28], 44100)
	binary.LittleEndian.PutUint32(hdr[28:32], 44100*4)
	binary.LittleEndian.PutUint16(hdr[32:34], 4)
	binary.LittleEndian.PutUint16(hdr[34:36], 16)
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], uint32(len(pcm)))
	if err := os.WriteFile(path, append(hdr[:], pcm...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanExpandsCueSheetIntoVirtualTracks(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "Album")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeCueWAV(t, filepath.Join(dir, "image.wav"), 3*44100)
	cue := `PERFORMER "Album Artist"
TITLE "Cue Album"
REM GENRE "Jazz"
REM DATE 1999
FILE "image.wav" WAVE
  TRACK 01 AUDIO
    TITLE "First"
    INDEX 01 00:00:00
  TRACK 02 AUDIO
    TITLE "Second"
    PERFORMER "Guest"
    INDEX 01 00:01:00
  TRACK 03 AUDIO
    TITLE "Third"
    INDEX 01 00:02:00
`
	if err := os.WriteFile(filepath.Join(dir, "album.cue"), []byte(cue), 0o644); err != nil {
		t.Fatal(err)
	}
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := addMountedLocalSource(t, s, root)
	res, err := s.ScanChanges(context.Background(), m.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 3 || res.Removed != 0 {
		t.Fatalf("first scan = %+v", res)
	}
	tracks, err := s.ListTracks(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 3 {
		t.Fatalf("tracks = %d: %+v", len(tracks), tracks)
	}
	byNum := map[int]Track{}
	for _, tr := range tracks {
		byNum[tr.TrackNumber] = tr
	}
	first, second, third := byNum[1], byNum[2], byNum[3]
	if first.Title != "First" || first.Album != "Cue Album" || first.AlbumArtist != "Album Artist" || first.Genre != "Jazz" || first.Year != 1999 {
		t.Fatalf("first = %+v", first)
	}
	if first.CueStart != 0 || first.CueEnd != 44100 || first.TotalSamples != 44100 || first.DurationMS != 1000 {
		t.Fatalf("first window = %+v", first)
	}
	if second.CueStart != 44100 || second.CueEnd != 88200 || second.Artist != "Guest" {
		t.Fatalf("second = %+v", second)
	}
	if third.CueStart != 88200 || third.CueEnd != 132300 || third.TotalSamples != 44100 {
		t.Fatalf("third = %+v", third)
	}
	if first.ID == "" || !strings.HasPrefix(first.ID, "trk-cue-") {
		t.Fatalf("id = %q", first.ID)
	}

	res, err = s.ScanChanges(context.Background(), m.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 0 || res.Updated != 0 || res.Removed != 0 {
		t.Fatalf("incremental scan = %+v", res)
	}
	if tracks, _ := s.ListTracks(m.ID); len(tracks) != 3 {
		t.Fatalf("incremental tracks = %d", len(tracks))
	}
}

// Two sheets can declare the same image when a converter drops a copy beside the
// original. The copy is named so that it sorts first, so ranking, not walk order,
// decides which one the album text comes from.
func TestScanReadsTheRealSheetNotAConverterCopy(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "Album")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeCueWAV(t, filepath.Join(dir, "image.wav"), 2*44100)
	primary := "TITLE \"Real Album\"\nFILE \"image.wav\" WAVE\n  TRACK 01 AUDIO\n    TITLE \"One\"\n    INDEX 01 00:00:00\n  TRACK 02 AUDIO\n    TITLE \"Two\"\n    INDEX 01 00:01:00\n"
	sidecar := "TITLE \"Converted Album\"\nFILE \"image.wav\" WAVE\n  TRACK 01 AUDIO\n    TITLE \"One\"\n    INDEX 01 00:00:00\n  TRACK 02 AUDIO\n    TITLE \"Two\"\n    INDEX 01 00:01:00\n"
	if err := os.WriteFile(filepath.Join(dir, "album.cue"), []byte(primary), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".album.cue.GB18030.cue"), []byte(sidecar), 0o644); err != nil {
		t.Fatal(err)
	}
	if !cueDerived("Album/.album.cue.GB18030.cue") || !cueDerived("Album/album.cue.gbk.cue") || cueDerived("Album/album.cue") {
		t.Fatal("sheet ranking misclassified")
	}
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := addMountedLocalSource(t, s, root)
	if _, err := s.ScanChanges(context.Background(), m.ID, true); err != nil {
		t.Fatal(err)
	}
	tracks, _ := s.ListTracks(m.ID)
	if len(tracks) != 2 {
		t.Fatalf("tracks = %+v", tracks)
	}
	for _, tr := range tracks {
		if tr.Album != "Real Album" {
			t.Fatalf("track %d album = %q, want the sheet the user has", tr.TrackNumber, tr.Album)
		}
	}
	// With the real sheet gone the copy still describes the image: ranking
	// demotes it, it does not discard it.
	if err := os.Remove(filepath.Join(dir, "album.cue")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ScanChanges(context.Background(), m.ID, false); err != nil {
		t.Fatal(err)
	}
	if tracks, _ = s.ListTracks(m.ID); len(tracks) != 2 || tracks[0].Album != "Converted Album" {
		t.Fatalf("fallback tracks = %+v", tracks)
	}
}

// The point of comparing the sheet text is the case where nothing on disk moved:
// the same file, the same mtime, but read differently than before.
func TestCueTextRefreshesRowWithoutAMtimeMove(t *testing.T) {
	root := t.TempDir()
	writeCueWAV(t, filepath.Join(root, "image.wav"), 2*44100)
	abs := filepath.Join(root, "album.cue")
	cue := "TITLE \"New Album\"\nFILE \"image.wav\" WAVE\n  TRACK 01 AUDIO\n    TITLE \"One\"\n    INDEX 01 00:00:00\n"
	if err := os.WriteFile(abs, []byte(cue), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		t.Fatal(err)
	}
	job, ok := newCueJob(root, abs, info, "")
	if !ok {
		t.Fatal("cue not parsed")
	}
	image, err := os.Stat(filepath.Join(root, "image.wav"))
	if err != nil {
		t.Fatal(err)
	}
	mtime := image.ModTime().UnixNano()
	if cueMT := info.ModTime().UnixNano(); cueMT > mtime {
		mtime = cueMT
	}
	source := Track{RelPath: "image.wav", Path: filepath.Join(root, "image.wav"), Album: "New Album", Rate: 44100, Channels: 2, Bits: 16,
		Codec: "pcm_16le", Container: "wav", TotalSamples: 2 * 44100, Size: image.Size(), MtimeNS: mtime}
	stale := source
	stale.RelPath, stale.Album, stale.Title, stale.CueStart, stale.CueEnd = "image.wav#01", "Old Album", "One", 0, 2*44100
	changed := []Track{source}
	prev := map[string]Track{"image.wav": source, "image.wav#01": stale}
	remaining := map[string]Track{"image.wav": source, "image.wav#01": stale}
	seen := map[string]fs.FileInfo{source.Path: image}
	out, stats, err := expandCueJobs(context.Background(), root, "mnt-1", []cueJob{job}, changed, remaining, prev, seen, 1_700_000_000, false)
	if err != nil {
		t.Fatal(err)
	}
	if stats.updated != 1 || stats.unchanged != 0 {
		t.Fatalf("stats = %+v", stats)
	}
	if len(out) != 1 || out[0].RelPath != "image.wav#01" || out[0].Album != "New Album" {
		t.Fatalf("out = %+v", out)
	}
}

func TestScanBackfillsCueCoverFromVirtualStoredPath(t *testing.T) {
	root := t.TempDir()
	audioPath := filepath.Join(root, "image#mix.wav")
	writeCueWAV(t, audioPath, 2*44100)
	cue := "TITLE \"Cue Album\"\nPERFORMER \"Album Artist\"\nFILE \"image#mix.wav\" WAVE\n  TRACK 01 AUDIO\n    TITLE \"One\"\n    INDEX 01 00:00:00\n"
	if err := os.WriteFile(filepath.Join(root, "album.cue"), []byte(cue), 0o644); err != nil {
		t.Fatal(err)
	}
	s, st := newService(t, &fakeRunner{}, t.TempDir())
	m := addMountedLocalSource(t, s, root)
	if _, err := s.ScanChanges(context.Background(), m.ID, true); err != nil {
		t.Fatal(err)
	}
	before, err := s.ListTracks(m.ID)
	if err != nil || len(before) != 1 {
		t.Fatalf("tracks = %+v, %v", before, err)
	}
	old := before[0]
	if _, err := st.DB.Exec(`UPDATE tracks SET path=? WHERE id=?`, filepath.Join(root, old.RelPath), old.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ScanChanges(context.Background(), m.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "folder.png"), maintenancePNG(t, 75), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := s.ScanChanges(context.Background(), m.ID, false)
	if err != nil || res.CoversFilled != 1 || res.Unchanged != 1 || res.Added != 0 || res.Removed != 0 {
		t.Fatalf("backfill = %+v, %v", res, err)
	}
	got, err := s.GetTrack(old.ID)
	if err != nil || got.CoverHash == "" || got.AddedAt != old.AddedAt || got.CueStart != old.CueStart || got.CueEnd != old.CueEnd {
		t.Fatalf("track = %+v, %v", got, err)
	}
}

func TestScanGBKCueKeepsTextAndIdentityWhileBackfilling(t *testing.T) {
	root := t.TempDir()
	writeCueWAV(t, filepath.Join(root, "image.wav"), 2*44100)
	text := "PERFORMER \"古漩\"\nTITLE \"漩曲重逢 (HDCD)\"\nFILE \"image.wav\" WAVE\n  TRACK 01 AUDIO\n    TITLE \"重逢\"\n    INDEX 01 00:00:00\n  TRACK 02 AUDIO\n    TITLE \"我有一段情\"\n    INDEX 01 00:01:00\n"
	data, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string][]byte{"album.cue": data, ".album.cue.GB18030.cue": []byte(text)} {
		if err := os.WriteFile(filepath.Join(root, name), contents, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := addMountedLocalSource(t, s, root)
	if _, err := s.ScanChanges(context.Background(), m.ID, true); err != nil {
		t.Fatal(err)
	}
	before, err := s.ListTracks(m.ID)
	if err != nil || len(before) != 2 {
		t.Fatalf("tracks = %+v, %v", before, err)
	}
	titles := map[int]string{1: "重逢", 2: "我有一段情"}
	for _, tr := range before {
		if tr.Title != titles[tr.TrackNumber] || tr.Album != "漩曲重逢 (HDCD)" || tr.Artist != "古漩" || tr.AlbumArtist != "古漩" {
			t.Fatalf("decoded text = %+v", tr)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "folder.png"), maintenancePNG(t, 75), 0o644); err != nil {
		t.Fatal(err)
	}
	for pass := 0; pass < 2; pass++ {
		res, err := s.ScanChanges(context.Background(), m.ID, false)
		wantFilled := 0
		if pass == 0 {
			wantFilled = 2
		}
		if err != nil || res.CoversFilled != wantFilled || res.Added != 0 || res.Updated != 0 || res.Removed != 0 {
			t.Fatalf("scan %d = %+v, %v", pass, res, err)
		}
		for _, old := range before {
			got, err := s.GetTrack(old.ID)
			if err != nil || got.CoverHash == "" {
				t.Fatalf("track = %+v, %v", got, err)
			}
			got.CoverHash = old.CoverHash
			if !reflect.DeepEqual(got, old) {
				t.Fatalf("scan %d changed track identity or text: before=%+v after=%+v", pass, old, got)
			}
		}
	}
}

func TestScanKeepsImageWhenCueAudioMissing(t *testing.T) {
	root := t.TempDir()
	writeCueWAV(t, filepath.Join(root, "image.wav"), 44100)
	cue := "FILE \"missing.wav\" WAVE\n  TRACK 01 AUDIO\n    INDEX 01 00:00:00\n"
	if err := os.WriteFile(filepath.Join(root, "album.cue"), []byte(cue), 0o644); err != nil {
		t.Fatal(err)
	}
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := addMountedLocalSource(t, s, root)
	if _, err := s.ScanChanges(context.Background(), m.ID, true); err != nil {
		t.Fatal(err)
	}
	tracks, _ := s.ListTracks(m.ID)
	if len(tracks) != 1 || tracks[0].RelPath != "image.wav" {
		t.Fatalf("tracks = %+v", tracks)
	}
}

// TestScanSplitsCueSheetOverDTSImage pins the half of the DTS feature that lives in the
// library: a surround disc is still an image with a sheet over it, so the split must run for
// codec "dts" too. When it was limited to flac and pcm, relabelling the image took its track
// list with it — the album collapsed to one 61-minute row and the cue timings, the progress bar
// and end-of-track all went with them.
func TestScanSplitsCueSheetOverDTSImage(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "DTSAlbum")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeCueWAV(t, filepath.Join(dir, "CDImage.wav"), 3*44100)
	cue := "TITLE \"Surround Disc\"\nFILE \"CDImage.wav\" WAVE\n" +
		"  TRACK 01 AUDIO\n    TITLE \"One\"\n    INDEX 01 00:00:00\n" +
		"  TRACK 02 AUDIO\n    TITLE \"Two\"\n    INDEX 01 00:01:00\n" +
		"  TRACK 03 AUDIO\n    TITLE \"Three\"\n    INDEX 01 00:02:00\n"
	if err := os.WriteFile(filepath.Join(dir, "CDImage.cue"), []byte(cue), 0o644); err != nil {
		t.Fatal(err)
	}
	orig := scanProbe
	t.Cleanup(func() { scanProbe = orig })
	scanProbe = func(p string) (media.ProbeResult, error) {
		if !strings.HasSuffix(p, "CDImage.wav") {
			return orig(p)
		}
		// What the byte reading plus the decoder check now reports for a DTS CD: the frame
		// geometry of the lie in fmt, with the codec taken off the payload.
		return media.ProbeResult{Codec: "dts", Container: "wav", Rate: 44100, Channels: 2,
			Bits: 16, BitRate: 1411000, TotalSamples: 3 * 44100, DurationMS: 3000,
			Decodable: true, PCMCodec: "pcm_s16le"}, nil
	}
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := addMountedLocalSource(t, s, root)
	res, err := s.ScanChanges(context.Background(), m.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 3 {
		t.Fatalf("scan = %+v, want three virtual tracks off the surround image", res)
	}
	tracks, err := s.ListTracks(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 3 {
		t.Fatalf("tracks = %+v, the whole-image row must not stay beside its cue tracks", tracks)
	}
	byNum := map[int]Track{}
	for _, tr := range tracks {
		byNum[tr.TrackNumber] = tr
	}
	for n, want := range map[int][2]uint64{1: {0, 44100}, 2: {44100, 88200}, 3: {88200, 132300}} {
		tr := byNum[n]
		if tr.Codec != "dts" {
			t.Fatalf("track %d codec = %q, want the surround label so playback takes the decoder", n, tr.Codec)
		}
		if tr.CueStart != want[0] || tr.CueEnd != want[1] || tr.TotalSamples != want[1]-want[0] || tr.DurationMS != 1000 {
			t.Fatalf("track %d window = %d-%d (%d samples, %dms)", n, tr.CueStart, tr.CueEnd, tr.TotalSamples, tr.DurationMS)
		}
	}
	// The second scan must not churn: the split is stable, so a surround album does not
	// rewrite its rows on every incremental pass.
	res, err = s.ScanChanges(context.Background(), m.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 0 || res.Updated != 0 || res.Removed != 0 {
		t.Fatalf("incremental scan = %+v", res)
	}
}
