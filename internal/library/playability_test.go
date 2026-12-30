package library

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"hifihub/server/internal/media"
)

// tracks.decodable is derived, not measured, so these tests hold the derivation in one place
// and check it from both ends: what the probe says about a format, and what this server can
// actually run.

// stubFFmpegUsable answers the dependency probe for one test. A fresh once-value is required
// rather than a plain func: ffmpegUsable caches, and the tests flip the answer mid-scenario.
func stubFFmpegUsable(t *testing.T, ok bool) {
	t.Helper()
	oldPresent, oldUsable := ffmpegPresent, ffmpegUsable
	ffmpegPresent = func() bool { return ok }
	ffmpegUsable = sync.OnceValue(func() bool { return ffmpegPresent() })
	t.Cleanup(func() { ffmpegPresent, ffmpegUsable = oldPresent, oldUsable })
}

// writeVorbis lays down the smallest header media.Probe accepts as Ogg Vorbis: an OggS page
// whose first packet is 0x01+"vorbis", two channels, 44.1 kHz. It is deliberately a file the
// real probe reads, because whether a format has a decoder is decode's fact, not the test's.
func writeVorbis(t *testing.T, path string) {
	t.Helper()
	head := make([]byte, 4096)
	copy(head, "OggS")
	const p = 28
	head[p] = 0x01
	copy(head[p+1:], "vorbis")
	head[p+11] = 2
	binary.LittleEndian.PutUint32(head[p+12:p+16], 44100)
	if err := os.WriteFile(path, head, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestConvertibleOf(t *testing.T) {
	for _, tc := range []struct {
		name string
		pr   media.ProbeResult
		want bool
	}{
		{"native flac has nothing to convert", media.ProbeResult{Codec: "flac", Rate: 44100, Channels: 2, Decodable: true}, false},
		{"vorbis is identified", media.ProbeResult{Codec: "vorbis", Container: "ogg", Rate: 44100, Channels: 2}, true},
		{"mp3 is identified", media.ProbeResult{Codec: "mp3", Container: "mp3", Rate: 44100, Channels: 2}, true},
		// ffmpeg is handed -ar and -ac, never "figure it out", so a row the probe could not
		// describe has no conversion to offer until the source is rescanned.
		{"an unidentified rate cannot be converted", media.ProbeResult{Codec: "unknown", Channels: 2}, false},
		{"an unidentified channel count cannot be converted", media.ProbeResult{Codec: "mp3", Rate: 44100}, false},
		// Multichannel DSD is refused by the DSD reader itself, not by decode.ErrUnsupported,
		// so the fallback reading this flag never gets a chance to run.
		{"dsd stays unplayable", media.ProbeResult{Codec: "dsd", Container: "dff", Rate: 88200, Channels: 6}, false},
	} {
		if got := convertibleOf(tc.pr); got != tc.want {
			t.Errorf("%s: convertibleOf = %t, want %t", tc.name, got, tc.want)
		}
	}
}

func TestPlayableAt(t *testing.T) {
	native := media.ProbeResult{Codec: "flac", Rate: 44100, Channels: 2, Decodable: true}
	convertible := media.ProbeResult{Codec: "vorbis", Rate: 44100, Channels: 2}
	thin := media.ProbeResult{Codec: "unknown"}

	stubFFmpegUsable(t, true)
	if !playableAt(native) || !playableAt(convertible) || playableAt(thin) {
		t.Fatal("with ffmpeg: native and convertible rows are playable, unidentified rows are not")
	}
	stubFFmpegUsable(t, false)
	if !playableAt(native) {
		t.Fatal("losing ffmpeg must never revoke a format a native decoder reads")
	}
	if playableAt(convertible) || playableAt(thin) {
		t.Fatal("without ffmpeg there is nothing that reads that format")
	}
}

// TestScanStoresFormatFacts: convertible is written from the probe alone, while decodable is
// the probe plus the dependency, which is why the two columns can disagree.
func TestScanStoresFormatFacts(t *testing.T) {
	root := t.TempDir()
	writeVorbis(t, filepath.Join(root, "song.ogg"))
	buildWAV(t, filepath.Join(root, "native.wav"))

	stubFFmpegUsable(t, false)
	s, _ := newService(t, &fakeRunner{}, root)
	m := addMountedLocalSource(t, s, root)
	if _, err := s.ScanChanges(context.Background(), m.ID, false); err != nil {
		t.Fatal(err)
	}
	tracks := sourceTracksByPath(t, s, m.ID)
	if !tracks["native.wav"].Decodable || tracks["native.wav"].Convertible {
		t.Errorf("wav row: %+v", tracks["native.wav"])
	}
	ogg := tracks["song.ogg"]
	if ogg.Codec != "vorbis" || ogg.Rate != 44100 || ogg.Channels != 2 {
		t.Fatalf("the probe did not describe the ogg row: %+v", ogg)
	}
	if !ogg.Convertible {
		t.Error("an identified format with no decoder must be recorded as convertible regardless of ffmpeg")
	}
	if ogg.Decodable {
		t.Error("a format with no decoder is not playable when ffmpeg is missing")
	}

	// The same index scanned while ffmpeg is present: the format fact is unchanged, the
	// playable answer flips, and the console gate follows the column it reads.
	stubFFmpegUsable(t, true)
	if _, err := s.ScanChanges(context.Background(), m.ID, true); err != nil {
		t.Fatal(err)
	}
	ogg = sourceTracksByPath(t, s, m.ID)["song.ogg"]
	if !ogg.Convertible || !ogg.Decodable {
		t.Errorf("with ffmpeg the vorbis row should be playable: %+v", ogg)
	}
}

// TestRestoreReconcilesWithThisHost: a backup carries the exporting server's decodable verdict,
// which is a claim about that machine's ffmpeg, not about the music. Restoring has to answer for
// the server the file landed on, in both directions and without waiting for its next start.
func TestRestoreReconcilesWithThisHost(t *testing.T) {
	src, srcDB := maintenanceTestService(t)
	maintenanceFixture(t, src)
	// The shape an index scanned on a host without ffmpeg exports as: identified, not playable.
	stubFFmpegUsable(t, false)
	maintenanceExec(t, srcDB.DB, `UPDATE tracks SET codec='mp3', rate=44100, channels=2, decodable=0, convertible=1 WHERE id='t1'`)
	data, parsed := maintenanceExport(t, src)
	if len(parsed.Tracks) != 1 || !parsed.Tracks[0].Convertible || parsed.Tracks[0].Decodable {
		t.Fatalf("backup did not carry the format fact: %+v", parsed.Tracks)
	}

	dest, destDB := maintenanceTestService(t)
	if err := dest.RestoreLibrary(t.Context(), data); err != nil {
		t.Fatal(err)
	}
	var decodable, convertible int
	if err := destDB.DB.QueryRow(`SELECT decodable,convertible FROM tracks WHERE id='t1'`).Scan(&decodable, &convertible); err != nil {
		t.Fatal(err)
	}
	if decodable != 0 || convertible != 1 {
		t.Errorf("restore on a host without ffmpeg = decodable %d convertible %d, want 0 1", decodable, convertible)
	}

	// The same file onto a host that has it: the row becomes selectable without a rescan or a
	// restart, because the restore reconciles with this machine's decoder set.
	stubFFmpegUsable(t, true)
	elsewhere, elsewhereDB := maintenanceTestService(t)
	if err := elsewhere.RestoreLibrary(t.Context(), data); err != nil {
		t.Fatal(err)
	}
	if err := elsewhereDB.DB.QueryRow(`SELECT decodable,convertible FROM tracks WHERE id='t1'`).Scan(&decodable, &convertible); err != nil {
		t.Fatal(err)
	}
	if decodable != 1 || convertible != 1 {
		t.Errorf("restore on a host with ffmpeg = decodable %d convertible %d, want 1 1", decodable, convertible)
	}
}

// TestSyncConvertibleDecodable is the boot reconcile: the dependency arrives or leaves without
// anyone rescanning, and the rows the console gates on tracks.decodable follow.
func TestSyncConvertibleDecodable(t *testing.T) {
	s, st := newService(t, &fakeRunner{}, t.TempDir())
	m := addMountedLocalSource(t, s, t.TempDir())
	add := func(id, codec string, rate, channels int, decodable, convertible int) {
		t.Helper()
		if _, err := st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,codec,rate,channels,decodable,convertible,scanned_at)
			VALUES(?,?,?,?,?,?,?,?,?,9999)`,
			id, m.ID, "/m/"+id+".mp3", id+".mp3", codec, rate, channels, decodable, convertible); err != nil {
			t.Fatal(err)
		}
	}
	add("vorbis", "vorbis", 44100, 2, 0, 1)
	add("flac", "flac", 96000, 2, 1, 0)
	add("dsd", "dsd", 88200, 6, 0, 0)
	add("unknown", "unknown", 0, 0, 0, 0)

	read := func(id string) (decodable, convertible int) {
		t.Helper()
		if err := st.DB.QueryRow(`SELECT decodable,convertible FROM tracks WHERE id=?`, id).Scan(&decodable, &convertible); err != nil {
			t.Fatal(err)
		}
		return decodable, convertible
	}

	// ffmpeg present: only the convertible row becomes playable.
	stubFFmpegUsable(t, true)
	gen := s.LibraryGeneration()
	if n, err := s.SyncConvertibleDecodable(); err != nil || n != 1 {
		t.Fatalf("reconcile with ffmpeg = %d, %v, want one row moved", n, err)
	}
	// Rows the console gates on changed without a scan, so the durable folder snapshots have
	// to be retired here — otherwise the freshly playable MP3 stays greyed out until the next
	// walk of the source.
	if s.LibraryGeneration() == gen {
		t.Error("a reconcile that moved rows left the library generation untouched")
	}
	if d, c := read("vorbis"); d != 1 || c != 1 {
		t.Errorf("vorbis row = decodable %d convertible %d, want 1 1", d, c)
	}
	for _, id := range []string{"flac", "dsd", "unknown"} {
		if d, _ := read(id); (id == "flac") != (d == 1) {
			t.Errorf("%s row decodable = %d, want %v", id, d, id == "flac")
		}
	}
	// A second start must be a no-op, otherwise the boot log claims a change every restart and
	// the folder snapshots get retired for nothing.
	gen = s.LibraryGeneration()
	if n, err := s.SyncConvertibleDecodable(); err != nil || n != 0 {
		t.Fatalf("repeat reconcile = %d, %v, want nothing to do", n, err)
	}
	if s.LibraryGeneration() != gen {
		t.Error("a reconcile that changed nothing bumped the library generation")
	}

	// The dependency is removed (a container image swap, or HIFIHUB_FFMPEG pointing nowhere):
	// the convertible row goes back to not playable, and a native row keeps its promise.
	stubFFmpegUsable(t, false)
	if n, err := s.SyncConvertibleDecodable(); err != nil || n != 1 {
		t.Fatalf("reconcile without ffmpeg = %d, %v, want one row moved", n, err)
	}
	if d, _ := read("vorbis"); d != 0 {
		t.Errorf("vorbis still marked playable with no decoder to read it: %d", d)
	}
	if d, _ := read("flac"); d != 1 {
		t.Error("reconciling revoked a natively decodable row")
	}

	// Rows indexed before the column existed arrive as convertible=0. The seed rebuilds the
	// flag from the columns the old scan already stored, so no rescan is needed.
	if _, err := st.DB.Exec(`UPDATE tracks SET convertible=0, decodable=0 WHERE id IN ('vorbis','dsd')`); err != nil {
		t.Fatal(err)
	}
	stubFFmpegUsable(t, true)
	if n, err := s.SyncConvertibleDecodable(); err != nil || n != 1 {
		t.Fatalf("seed reconcile = %d, %v, want only the vorbis row moved", n, err)
	}
	if d, c := read("vorbis"); d != 1 || c != 1 {
		t.Errorf("legacy row = decodable %d convertible %d, want 1 1", d, c)
	}
	if _, c := read("dsd"); c != 0 {
		t.Errorf("the seed swept a DSD row into the conversion path: convertible %d", c)
	}
}
