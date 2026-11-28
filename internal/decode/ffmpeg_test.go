package decode

import (
	"io"
	"os"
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
