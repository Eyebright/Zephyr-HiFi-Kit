package zatserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hifihub/server/internal/decode"
	"hifihub/server/internal/library"
	"hifihub/zat"
)

// The remote decoder choices live in one file, and they are the ones a local play never has to
// make: there is no file to probe, so the format comes from the index and the terminal's
// capabilities, and every reopen has to go back through the same stream session.

type fallbackCall struct {
	path                     string
	format                   zat.Format
	rate, channels, duration int
}

// captureFallback replaces the ffmpeg seam for one test and records what each open was asked
// for. Both converters are stubbed because openConvertedPCM picks between them by depth.
func captureFallback(t *testing.T, out decode.PCMFormat) *[]fallbackCall {
	t.Helper()
	calls := &[]fallbackCall{}
	oldPCM, oldFormat := openFallbackPCM, openFallbackPCMFormat
	openFallbackPCM = func(path string, rate, channels, durationMS int) (decode.Decoder, error) {
		*calls = append(*calls, fallbackCall{path, zat.S24LE, rate, channels, durationMS})
		return &fakePCMDecoder{format: out, total: uint64(out.Rate) * 10}, nil
	}
	openFallbackPCMFormat = func(path string, format zat.Format, rate, channels, durationMS int) (decode.Decoder, error) {
		*calls = append(*calls, fallbackCall{path, format, rate, channels, durationMS})
		return &fakePCMDecoder{format: out, total: uint64(out.Rate) * 10}, nil
	}
	t.Cleanup(func() { openFallbackPCM, openFallbackPCMFormat = oldPCM, oldFormat })
	return calls
}

// missingFFmpeg makes decode.FFmpegAvailable answer "no" whatever is on this machine's PATH,
// which is the only way the refusal branch is testable on a box that has ffmpeg installed.
func missingFFmpeg(t *testing.T) {
	t.Helper()
	t.Setenv("HIFIHUB_FFMPEG", filepath.Join(t.TempDir(), "there-is-no-ffmpeg-here"))
}

// TestOpenTrackSourceRefusesWhatItCannotDeliver covers the two reasons a remote play dies
// before a decoder exists, in the order the user needs to be told about them.
func TestOpenTrackSourceRefusesWhatItCannotDeliver(t *testing.T) {
	remote := "http://127.0.0.1:9/t0ken/trk-1"
	missingFFmpeg(t)
	calls := captureFallback(t, decode.PCMFormat{Format: zat.S24LE, Rate: 44100, Channels: 2})
	track := library.Track{ID: "trk-1", Codec: "flac", Rate: 88200, Channels: 2, Bits: 24}
	if _, _, err := (&Server{}).openTrackSource(remote, track, true, zat.Caps{}); err == nil || !errors.Is(err, ErrRemoteNoFFmpeg) {
		t.Fatalf("remote play without ffmpeg = %v, want ErrRemoteNoFFmpeg", err)
	} else if !strings.Contains(err.Error(), "ffmpeg") {
		t.Errorf("the refusal does not name the tool: %v", err)
	}
	// The rate guard runs first: a row the scan never probed needs a rescan, and telling someone
	// to install a tool they already have is the wrong advice.
	if _, _, err := (&Server{}).openTrackSource(remote, library.Track{ID: "trk-2", Codec: "flac"}, true, zat.Caps{}); err == nil ||
		!strings.Contains(err.Error(), "重新扫描") {
		t.Fatalf("remote track without an indexed rate = %v, want a rescan message", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("a play that cannot decode still opened a converter: %+v", *calls)
	}
}

// TestOpenTrackSourceUsesTheStreamURLAsItsPath is the heart of the design: the converter is
// handed the loopback URL, and the format comes from the index plus the terminal's caps.
func TestOpenTrackSourceUsesTheStreamURLAsItsPath(t *testing.T) {
	if !decode.FFmpegAvailable() {
		t.Skip("this host has no ffmpeg; the availability-positive branch cannot run")
	}
	t.Setenv("HIFIHUB_FFMPEG", "")
	remote := "http://127.0.0.1:9/t0ken/trk-1"
	track := library.Track{ID: "trk-1", Codec: "flac", Rate: 44100, Channels: 2, Bits: 16, DurationMS: 10000}
	calls := captureFallback(t, decode.PCMFormat{Format: zat.S24LE, Rate: 44100, Channels: 2})
	if _, _, err := (&Server{}).openTrackSource(remote, track, true, zat.Caps{}); err != nil {
		t.Fatalf("open: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("opens = %+v, want exactly one", *calls)
	}
	got := (*calls)[0]
	if got.path != remote {
		t.Errorf("decoder path = %q, want the stream url", got.path)
	}
	if got.rate != 44100 || got.channels != 2 || got.duration != 10000 {
		t.Errorf("converter asked for %d Hz / %d ch / %d ms", got.rate, got.channels, got.duration)
	}
	// A local track never reaches the converter through this door: the branch is about the
	// source kind, not about the track.
	if _, _, err := (&Server{}).openTrackSource(filepath.Join(t.TempDir(), "missing.flac"), library.Track{ID: "trk-3"}, false, zat.Caps{}); len(*calls) != 1 {
		t.Errorf("a local track opened the ffmpeg converter: %v", err)
	}
}

// TestOpenTrackDecoderKeepsTheSessionAcrossSeeks is the property a paused-and-seeked play
// depends on: the terminal is told one format, and every reopen must produce that same format
// from the same authorisation instead of asking the library for a file path it cannot use.
func TestOpenTrackDecoderKeepsTheSessionAcrossSeeks(t *testing.T) {
	remote := "http://127.0.0.1:9/t0ken/trk-1"
	calls := captureFallback(t, decode.PCMFormat{Format: zat.S32LE, Rate: 96000, Channels: 2})
	ps := &playState{remoteStream: true, streamURL: remote, format: zat.S32LE, rate: 96000, channels: 2, converted: true}
	track := library.Track{ID: "trk-1", Codec: "flac", Rate: 192000, Channels: 2, Bits: 24}
	dec, err := (&Server{}).openTrackDecoder(track, ps)
	if err != nil {
		t.Fatalf("seek reopen: %v", err)
	}
	defer dec.Close()
	if len(*calls) != 1 {
		t.Fatalf("opens = %+v, want exactly one", *calls)
	}
	got := (*calls)[0]
	if got.path != remote {
		t.Errorf("seek reopened %q, want the session url", got.path)
	}
	// The track's indexed 192 kHz must not leak back in: the SETUP on the wire says 96 kHz, and
	// a decoder that disagrees with it plays at the wrong speed.
	if got.rate != 96000 || got.format != zat.S32LE || got.channels != 2 {
		t.Errorf("seek changed the output format: %+v", got)
	}
	// A session that is gone is refused, and never answered with a file path.
	if _, err := (&Server{}).openTrackDecoder(track, &playState{remoteStream: true}); !errors.Is(err, library.ErrRemoteUnavailable) {
		t.Fatalf("seek without a session = %v, want ErrRemoteUnavailable", err)
	}
}

func TestRemotePCMFormatFollowsTheIndexedDepth(t *testing.T) {
	for _, tc := range []struct {
		bits int
		want zat.Format
	}{
		{bits: 0, want: zat.S24LE},
		{bits: 16, want: zat.S24LE},
		{bits: 24, want: zat.S24LE},
		{bits: 32, want: zat.S32LE},
	} {
		if got := remotePCMFormat(library.Track{Bits: tc.bits}); got != tc.want {
			t.Errorf("bits %d -> %s, want %s", tc.bits, got, tc.want)
		}
	}
}

// windowCall records one conversion request, including the CUE sample window it was given.
type windowCall struct {
	path                     string
	format                   zat.Format
	rate, channels, duration int
	start, end               uint64
}

// captureWindow stubs the conversion seam itself, which is the door both the DSD fallback and
// the format fallback walk through.
func captureWindow(t *testing.T, out decode.PCMFormat) *[]windowCall {
	t.Helper()
	calls := &[]windowCall{}
	old := openConvertedWindow
	openConvertedWindow = func(path string, format zat.Format, rate, channels int, start, end uint64, durationMS int) (decode.Decoder, error) {
		*calls = append(*calls, windowCall{path, format, rate, channels, durationMS, start, end})
		return &fakePCMDecoder{format: out, total: uint64(out.Rate) * 10}, nil
	}
	t.Cleanup(func() { openConvertedWindow = old })
	return calls
}

// sayFFmpeg answers the dependency probe for one test, so the fallback's branches are covered
// on a host that may or may not have ffmpeg installed.
func sayFFmpeg(t *testing.T, ok bool) {
	t.Helper()
	old := ffmpegAvailable
	ffmpegAvailable = func() bool { return ok }
	t.Cleanup(func() { ffmpegAvailable = old })
}

// vorbisFile is a real Ogg Vorbis head: media.Probe names the format and reads 44.1 kHz
// stereo out of it, and decode.Open has no decoder for it, which is exactly the state the
// format fallback exists for.
func vorbisFile(t *testing.T) string {
	t.Helper()
	head := make([]byte, 4096)
	copy(head, "OggS")
	const p = 28
	head[p] = 0x01
	copy(head[p+1:], "vorbis")
	head[p+11] = 2
	head[p+12], head[p+13] = 0x44, 0xac
	path := filepath.Join(t.TempDir(), "song.ogg")
	if err := os.WriteFile(path, head, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestOpenTrackSourceFallsBackForFormatsWithoutADecoder is the asymmetry this path exists to
// remove: the file is catalogued and identified, only the decoder is missing.
func TestOpenTrackSourceFallsBackForFormatsWithoutADecoder(t *testing.T) {
	sayFFmpeg(t, true)
	calls := captureWindow(t, decode.PCMFormat{Format: zat.S24LE, Rate: 44100, Channels: 2})
	track := library.Track{ID: "trk-9", Codec: "vorbis", Rate: 44100, Channels: 2, DurationMS: 5000}
	dec, forced, err := (&Server{}).openTrackSource(vorbisFile(t), track, false, zat.Caps{})
	if err != nil {
		t.Fatalf("local vorbis play: %v", err)
	}
	defer dec.Close()
	if !forced {
		t.Error("a converted opening must report forcedConvert so the session is not called bit-perfect")
	}
	if len(*calls) != 1 {
		t.Fatalf("opens = %+v, want exactly one", *calls)
	}
	got := (*calls)[0]
	if got.rate != 44100 || got.channels != 2 || got.duration != 5000 {
		t.Errorf("conversion asked for %d Hz / %d ch / %d ms", got.rate, got.channels, got.duration)
	}
}

// TestOpenTrackSourceFallbackKeepsTheCUEWindow guards the choice of openConvertedWindow over
// openConvertedPCM: a virtual track is a sample window inside one image, and converting the
// whole file streams the disc while the terminal is told the length of a song.
func TestOpenTrackSourceFallbackKeepsTheCUEWindow(t *testing.T) {
	sayFFmpeg(t, true)
	calls := captureWindow(t, decode.PCMFormat{Format: zat.S24LE, Rate: 44100, Channels: 2})
	track := library.Track{ID: "trk-10", Codec: "vorbis", Rate: 44100, Channels: 2, DurationMS: 3000, CueStart: 1234, CueEnd: 98765}
	dec, forced, err := (&Server{}).openTrackSource(vorbisFile(t), track, false, zat.Caps{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer dec.Close()
	if !forced || len(*calls) != 1 {
		t.Fatalf("forced=%t calls=%+v", forced, *calls)
	}
	if got := (*calls)[0]; got.start != 1234 || got.end != 98765 {
		t.Errorf("window = %d..%d, want the track's own sample range", got.start, got.end)
	}
}

// TestOpenTrackSourceFallbackRefusals covers the two reasons the fallback says no, in the
// order the operator has to be told about them.
func TestOpenTrackSourceFallbackRefusals(t *testing.T) {
	path, track := vorbisFile(t), library.Track{ID: "trk-11", Codec: "vorbis", Rate: 44100, Channels: 2}
	sayFFmpeg(t, false)
	calls := captureWindow(t, decode.PCMFormat{Format: zat.S24LE, Rate: 44100, Channels: 2})
	if _, _, err := (&Server{}).openTrackSource(path, track, false, zat.Caps{}); !errors.Is(err, ErrConvertNoFFmpeg) {
		t.Fatalf("fallback without ffmpeg = %v, want ErrConvertNoFFmpeg", err)
	}
	// A thin index row needs a rescan, not a package install; the rate guard runs first.
	sayFFmpeg(t, true)
	thin := library.Track{ID: "trk-12", Codec: "vorbis"}
	if _, _, err := (&Server{}).openTrackSource(path, thin, false, zat.Caps{}); !errors.Is(err, ErrNeedsRescan) {
		t.Fatalf("fallback without an indexed rate = %v, want ErrNeedsRescan", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("a refused play opened the converter: %+v", *calls)
	}
}

// TestOpenTrackSourceDoesNotSwallowARealFailure: only "no decoder for that format" opens the
// conversion door. A file that vanished mid-play must still read as a missing file, because
// the fallback would report a decoder problem for a disc that is simply gone.
func TestOpenTrackSourceDoesNotSwallowARealFailure(t *testing.T) {
	sayFFmpeg(t, true)
	calls := captureWindow(t, decode.PCMFormat{Format: zat.S24LE, Rate: 44100, Channels: 2})
	gone := filepath.Join(t.TempDir(), "gone.ogg")
	track := library.Track{ID: "trk-13", Codec: "vorbis", Rate: 44100, Channels: 2}
	dec, forced, err := (&Server{}).openTrackSource(gone, track, false, zat.Caps{})
	if err == nil {
		t.Fatal("a missing file opened nothing and returned no error")
	}
	if forced || dec != nil {
		t.Errorf("a missing file reported a converted opening: %+v", dec)
	}
	if errors.Is(err, ErrConvertNoFFmpeg) || errors.Is(err, ErrNeedsRescan) {
		t.Errorf("a missing file was rewritten as a fallback refusal: %v", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("opens = %+v, want none", *calls)
	}
}

// addVorbisTrack indexes a format this build has no decoder for, then marks the row the way the
// boot reconcile marks it once ffmpeg is present. The library package probes for the dependency
// through its own cached check, which no play-path test can answer for.
func (h *harness) addVorbisTrack(t *testing.T) string {
	t.Helper()
	m, err := h.lib.AddMount(library.AddMountRequest{Host: "nas", Share: "lossy"})
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := h.st.DB.Exec(`UPDATE mounts SET target=?,status='mounted' WHERE id=?`, target, m.ID); err != nil {
		t.Fatal(err)
	}
	album := filepath.Join(target, "Artist", "Album")
	if err := os.MkdirAll(album, 0o755); err != nil {
		t.Fatal(err)
	}
	head, err := os.ReadFile(vorbisFile(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(album, "song.ogg"), head, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.lib.Scan(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	tracks, err := h.lib.ListTracks(m.ID)
	if err != nil || len(tracks) != 1 {
		t.Fatalf("scan: %v len=%d", err, len(tracks))
	}
	if tracks[0].Codec != "vorbis" {
		t.Fatalf("the probe did not identify the row as vorbis: %+v", tracks[0])
	}
	if _, err := h.st.DB.Exec(`UPDATE tracks SET decodable=1, convertible=1 WHERE id=?`, tracks[0].ID); err != nil {
		t.Fatal(err)
	}
	return tracks[0].ID
}

// TestConvertedPlayDoesNotClaimBitPerfect is the whole honesty fix in one frame: a terminal
// writing ffmpeg's PCM straight to its DAC answers SETUP_ACK with bit_perfect=true, and that
// verdict covers only the last hop. Every consumer of this field — the console badge, the
// endpoint's own console, the Windows remote's audio line — reads the server's answer instead.
func TestConvertedPlayDoesNotClaimBitPerfect(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-converted-claim", true)
	sayFFmpeg(t, true)
	captureWindow(t, decode.PCMFormat{Format: zat.S24LE, Rate: 44100, Channels: 2})
	trackID := h.addVorbisTrack(t)

	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 64)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps:       zat.Caps{Formats: []zat.Format{zat.S24LE}, Rates: []int{44100}, MaxChannels: 2},
		bitPerfect: true,
	}, ready, events)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatal(err)
	}
	st := waitStatus(t, h.srv, nodeID, func(s PlayStatus) bool { return s.Converted && s.Playing }, "converted play installed")
	// The suppression rule at st.BitPerfect only ever grants the claim at unity volume, so a
	// frame holding anything else would prove nothing about the ack.
	if st.Volume != 100 && !st.VolumeFixed && st.VolumeMode != "strict" && !st.HwVolume {
		t.Fatalf("the session was not on a gain-free path (volume=%d), so the claim was never at stake", st.Volume)
	}
	if st.BitPerfect {
		t.Errorf("a converted play still claims bit-perfect from the terminal's SETUP_ACK: %+v", st)
	}
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
}
