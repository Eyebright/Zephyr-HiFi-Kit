package zatserver

import (
	"errors"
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
	if _, err := (&Server{}).openTrackSource(remote, track, true, zat.Caps{}); err == nil || !errors.Is(err, ErrRemoteNoFFmpeg) {
		t.Fatalf("remote play without ffmpeg = %v, want ErrRemoteNoFFmpeg", err)
	} else if !strings.Contains(err.Error(), "ffmpeg") {
		t.Errorf("the refusal does not name the tool: %v", err)
	}
	// The rate guard runs first: a row the scan never probed needs a rescan, and telling someone
	// to install a tool they already have is the wrong advice.
	if _, err := (&Server{}).openTrackSource(remote, library.Track{ID: "trk-2", Codec: "flac"}, true, zat.Caps{}); err == nil ||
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
	if _, err := (&Server{}).openTrackSource(remote, track, true, zat.Caps{}); err != nil {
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
	if _, err := (&Server{}).openTrackSource(filepath.Join(t.TempDir(), "missing.flac"), library.Track{ID: "trk-3"}, false, zat.Caps{}); len(*calls) != 1 {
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
