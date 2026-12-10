package decode

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"hifihub/server/internal/media"
	"hifihub/zat"
)

// The DTS path is a contract with an external binary, and the binary is not part of CI.
// These tests pin the contract at the argument level instead: that a surround disc is
// asked for as stereo, that the guard against a hot downmix sits after the conversion
// rather than before it, that the CUE offset is expressed in samples, and that the
// decoder never insists on a codec the file did not earn.

func TestDTSArgsDownmixThenLimit(t *testing.T) {
	joined := dtsJoined(t, "/music/CDImage.wav", s24At(44100), 0)
	for _, want := range []string{
		"-probesize 262144",
		"-af aformat=sample_fmts=s32:channel_layouts=stereo,alimiter=limit=0.95:level=false",
		"-ac 2",
		"-acodec pcm_s24le",
		"-ar 44100",
		"-i /music/CDImage.wav",
		"pipe:1",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("args missing %q\nfull: %s", want, joined)
		}
	}
	// The order inside -af is half the anti-clipping story: a limiter ahead of the
	// layout conversion would guard seven channels that are each already below full
	// scale and do nothing about the sum of them.
	af := joined[strings.Index(joined, "-af ")+4:]
	if strings.Index(af, "aformat") > strings.Index(af, "alimiter") {
		t.Errorf("alimiter must run after the stereo conversion: %s", af)
	}
	// The other half is the sample format. A layout-only aformat lets negotiation pick
	// float, and the 6.1->stereo matrix sums about 3 dB over full scale there: measured,
	// that window arrives with hundreds of pegged samples and about 9 dB more level than
	// the integer path. Naming s32 keeps the downmix the muxer would have done anyway.
	if !strings.Contains(af, "aformat=sample_fmts=s32:channel_layouts=stereo") {
		t.Errorf("the stereo conversion must stay in the integer domain: %s", af)
	}
	if strings.Contains(joined, "-c:a") {
		t.Error("forcing a decoder is what turns a mislabelled file into a silent one; ffmpeg's own detection is the safety net")
	}
	if strings.Contains(joined, " -ss ") || strings.Contains(joined, "atrim") {
		t.Error("a stream that starts at sample zero must not seek or trim")
	}
}

// s24At is the contract openDTS serves by default, spelled out so the argument tests read
// like the capability they are pinning rather than like a struct literal.
func s24At(rate int) PCMFormat { return PCMFormat{Format: zat.S24LE, Rate: rate, Channels: 2} }

// dtsJoined runs the argument builder and fails the test if it refuses the contract.
func dtsJoined(t *testing.T, path string, out PCMFormat, from uint64) string {
	t.Helper()
	args, err := dtsArgs(path, out, from)
	if err != nil {
		t.Fatalf("dtsArgs(%s, %+v) = %v", path, out, err)
	}
	return strings.Join(args, " ")
}

// TestDTSArgsHonourTheTerminalFormat is the server-machine case: the built-in sound card is
// served through a command-line player that accepts 16-bit PCM only, so the surround chain has
// to arrive as pcm_s16le without losing the downmix or the guard. Emitting the file's own
// pretend-PCM bytes instead is what plays as hiss.
func TestDTSArgsHonourTheTerminalFormat(t *testing.T) {
	joined := dtsJoined(t, "/music/CDImage.wav", PCMFormat{Format: zat.S16LE, Rate: 44100, Channels: 2}, 0)
	for _, want := range []string{"-f s16le", "-acodec pcm_s16le", "-ar 44100", "-ac 2"} {
		if !strings.Contains(joined, want) {
			t.Errorf("16-bit target missing %q\nfull: %s", want, joined)
		}
	}
	if !strings.Contains(joined, "aformat=sample_fmts=s32:channel_layouts=stereo,alimiter=limit=0.95:level=false") {
		t.Errorf("the downmix and the guard are the point of this chain: %s", joined)
	}
	if strings.Contains(joined, "pcm_s24le") {
		t.Errorf("the target format must not leak the default: %s", joined)
	}
}

func TestDTSArgsSeekLandsBehindTheTarget(t *testing.T) {
	// 11700024 is the cue_start of track 2 of the disc this path was written for. The
	// measured behaviour of ffmpeg's input seek on that file is exact, but the argument
	// builder keeps one frame of slack and trims it back off, so a build that rounds the
	// drop to a DTS frame boundary starts late by at most a frame instead of carrying the
	// previous track's tail into this one.
	joined := dtsJoined(t, "a.wav", s24At(44100), 11700024)
	if !strings.Contains(joined, "-ss 265.283446712") {
		t.Errorf("expected a seek to one frame before the target, got %s", joined)
	}
	if !strings.Contains(joined, "-af atrim=start_sample=1024,aformat=sample_fmts=s32:channel_layouts=stereo,alimiter=limit=0.95:level=false") {
		t.Errorf("expected the margin to be trimmed in the source clock, got %s", joined)
	}
}

func TestDTSArgsSmallOffsetDoesNotSeekBelowZero(t *testing.T) {
	joined := dtsJoined(t, "a.wav", s24At(44100), 500)
	if strings.Contains(joined, " -ss ") {
		t.Errorf("no seek is needed inside the first frame: %s", joined)
	}
	if !strings.Contains(joined, "atrim=start_sample=500,") {
		t.Errorf("the offset still has to be cut: %s", joined)
	}
}

func TestDTSOutputIsStereoS24(t *testing.T) {
	f := dtsOutput(48000)
	if f.Format != zat.S24LE || f.Channels != 2 || f.Rate != 48000 {
		t.Fatalf("dtsOutput(48000) = %+v, want s24le/2ch/48000", f)
	}
	// The library row of a DTS CD says two channels because the fmt chunk says so; the
	// probe's confirmed layout is what reaches here, and an unset rate falls back to the
	// sampling frequency every DTS CD uses.
	if got := dtsOutput(0); got.Rate != 44100 {
		t.Fatalf("dtsOutput(0).Rate = %d", got.Rate)
	}
}

func TestOpenDTSWithoutFFmpegNamesTheDependency(t *testing.T) {
	t.Setenv("HIFIHUB_FFMPEG", filepath.Join(t.TempDir(), "definitely-not-ffmpeg"))
	_, err := openDTS("a.wav", media.ProbeResult{Codec: "dts", Rate: 44100, Channels: 6, DurationMS: 1000})
	if !errors.Is(err, ErrNoFFmpeg) {
		t.Fatalf("err = %v, want ErrNoFFmpeg so the console can say what to install", err)
	}
}

func TestFFmpegPCMArgsWindow(t *testing.T) {
	// No window: the command is what it always was, so a whole-file conversion cannot
	// regress through this change.
	plain := strings.Join(ffmpegPCMArgs("a.flac", "pcm_s24le", "s24le", 44100, 2, 0, 0), " ")
	if strings.Contains(plain, "atrim") || strings.Contains(plain, " -ss ") {
		t.Errorf("unwindowed conversion gained seek arguments: %s", plain)
	}
	// A CUE window: the head moves with -ss, the tail is cut by sample count rather than
	// by -t, because a track boundary that rounds is a track that bleeds into the next.
	win := strings.Join(ffmpegPCMArgs("CDImage.wav", "pcm_s24le", "s24le", 44100, 2, 11700024, 22127616), " ")
	for _, want := range []string{"-ss 265.306666667", "atrim=end_sample=10427592"} {
		if !strings.Contains(win, want) {
			t.Errorf("windowed conversion missing %q\nfull: %s", want, win)
		}
	}
	if strings.Contains(win, "-t ") {
		t.Errorf("duration rounding at a cue boundary is audible: %s", win)
	}
	if strings.Index(win, "atrim") > strings.Index(win, "aresample") {
		t.Errorf("atrim must precede the resampler so its samples are source samples: %s", win)
	}
}
