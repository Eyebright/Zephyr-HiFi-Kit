package decode

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"hifihub/zat"
)

func TestFFmpegPathEnvOverride(t *testing.T) {
	t.Setenv("HIFIHUB_FFMPEG", `C:\tools\ffmpeg.exe`)
	if got := ffmpegPath(); got != `C:\tools\ffmpeg.exe` {
		t.Fatalf("ffmpegPath = %q", got)
	}
	os.Unsetenv("HIFIHUB_FFMPEG")
}

func TestFFmpegExecutable(t *testing.T) {
	// The override is honored by the resolver the installer-facing code uses:
	// an existing executable is reported with its resolved path, a missing one
	// is reported unavailable instead of silently falling back to PATH.
	self, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HIFIHUB_FFMPEG", self)
	path, ok := FFmpegExecutable()
	if !ok || path != self {
		t.Fatalf("FFmpegExecutable = %q, %t want %q", path, ok, self)
	}
	if !FFmpegAvailable() {
		t.Fatal("FFmpegAvailable = false with an existing override")
	}
	t.Setenv("HIFIHUB_FFMPEG", filepath.Join(t.TempDir(), "no-such-ffmpeg"))
	if _, ok := FFmpegExecutable(); ok {
		t.Fatal("FFmpegExecutable resolved a missing override")
	}
	if FFmpegAvailable() {
		t.Fatal("FFmpegAvailable = true with a missing override")
	}
}

func TestFFmpegPCMOutput(t *testing.T) {
	cases := []struct {
		format zat.Format
		codec  string
		muxer  string
	}{
		{format: zat.S16LE, codec: "pcm_s16le", muxer: "s16le"},
		{format: zat.S24LE, codec: "pcm_s24le", muxer: "s24le"},
		{format: zat.S32LE, codec: "pcm_s32le", muxer: "s32le"},
	}
	for _, tc := range cases {
		t.Run(string(tc.format), func(t *testing.T) {
			codec, muxer, err := ffmpegPCMOutput(tc.format)
			if err != nil {
				t.Fatal(err)
			}
			if codec != tc.codec || muxer != tc.muxer {
				t.Fatalf("ffmpegPCMOutput = %q, %q want %q, %q", codec, muxer, tc.codec, tc.muxer)
			}
		})
	}
	if _, _, err := ffmpegPCMOutput(zat.Format("invalid")); err == nil {
		t.Fatal("unsupported format must fail")
	}
}

func TestFFmpegPCMConversion(t *testing.T) {
	if !FFmpegAvailable() {
		t.Skip("ffmpeg not available")
	}
	path := buildWAV(t, zat.S16LE, 48000, 2, rampPCM(1024, 2, 2))
	for _, format := range []zat.Format{zat.S16LE, zat.S24LE, zat.S32LE} {
		t.Run(string(format), func(t *testing.T) {
			d, err := OpenFFmpegPCMFormat(path, format, 48000, 2, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			pcm, err := io.ReadAll(d)
			if err != nil {
				t.Fatal(err)
			}
			want := 1024 * 2 * format.BytesPerSample()
			if len(pcm) != want {
				t.Fatalf("PCM bytes = %d want %d", len(pcm), want)
			}
		})
	}
}
