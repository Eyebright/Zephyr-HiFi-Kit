package decode

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"

	"hifihub/zat"
)

// ffmpegDecoder streams PCM produced by the ffmpeg CLI. It is the fallback for
// DSD files when the terminal cannot take DoP; the server still owns decoding,
// so terminals stay PCM-only.
type ffmpegDecoder struct {
	cmd    *exec.Cmd
	stdout io.ReadCloser
	stderr *bytes.Buffer
	format PCMFormat
	total  uint64
	once   sync.Once
}

// FFmpegAvailable reports whether an ffmpeg executable is usable.
func FFmpegAvailable() bool {
	_, ok := FFmpegExecutable()
	return ok
}

// FFmpegExecutable resolves the ffmpeg the decoder would actually run — the
// HIFIHUB_FFMPEG override first, then PATH — and reports whether it is usable.
// The installer, the startup log and playback all describe this one binary, so
// a missing dependency is named where the operator is looking instead of
// surfacing only when a conversion is attempted.
func FFmpegExecutable() (string, bool) {
	path, err := exec.LookPath(ffmpegPath())
	if err != nil {
		return "", false
	}
	return path, true
}

func ffmpegPath() string {
	if p := os.Getenv("HIFIHUB_FFMPEG"); p != "" {
		return p
	}
	if p := envFFmpeg; p != "" {
		return p
	}
	return "ffmpeg"
}

// envFFmpeg is overridable in tests.
var envFFmpeg = ""

// OpenFFmpegPCM converts path to interleaved S24 PCM at rate/channels.
func OpenFFmpegPCM(path string, rate, channels, durationMS int) (Decoder, error) {
	return OpenFFmpegPCMFormat(path, zat.S24LE, rate, channels, durationMS)
}

func ffmpegPCMOutput(format zat.Format) (codec, muxer string, err error) {
	switch format {
	case zat.S16LE:
		return "pcm_s16le", "s16le", nil
	case zat.S24LE:
		return "pcm_s24le", "s24le", nil
	case zat.S32LE:
		return "pcm_s32le", "s32le", nil
	default:
		return "", "", fmt.Errorf("decode: unsupported ffmpeg output format %q", format)
	}
}

// OpenFFmpegPCMFormat converts path with a high-quality swresample filter and
// emits the requested packed little-endian PCM format.
func OpenFFmpegPCMFormat(path string, format zat.Format, rate, channels, durationMS int) (Decoder, error) {
	if rate <= 0 || channels <= 0 {
		return nil, fmt.Errorf("decode: invalid ffmpeg target %d Hz/%d ch", rate, channels)
	}
	codec, muxer, err := ffmpegPCMOutput(format)
	if err != nil {
		return nil, err
	}
	if !FFmpegAvailable() {
		// ffmpeg is an install-time dependency (install.sh / the container image /
		// the Windows start script check for it), so name the fix, not just the
		// symptom: install it, or point HIFIHUB_FFMPEG at an existing binary.
		return nil, fmt.Errorf("decode: ffmpeg not found for PCM conversion（安装 ffmpeg 或用 HIFIHUB_FFMPEG 指向可执行文件）")
	}
	cmd := exec.Command(ffmpegPath(),
		"-nostdin", "-hide_banner", "-v", "error",
		"-i", path, "-map", "0:a:0",
		"-af", "aresample=resampler=swr:filter_size=64:phase_shift=10:cutoff=0.95",
		"-f", muxer, "-acodec", codec,
		"-ar", fmt.Sprint(rate), "-ac", fmt.Sprint(channels), "pipe:1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	total := uint64(0)
	if durationMS > 0 {
		total = uint64(durationMS) * uint64(rate) / 1000
	}
	return &ffmpegDecoder{cmd: cmd, stdout: stdout, stderr: stderr, total: total,
		format: PCMFormat{Format: format, Rate: rate, Channels: channels}}, nil
}

func (d *ffmpegDecoder) Format() PCMFormat    { return d.format }
func (d *ffmpegDecoder) TotalSamples() uint64 { return d.total }

func (d *ffmpegDecoder) Read(p []byte) (int, error) {
	n, err := d.stdout.Read(p)
	if err == io.EOF && n == 0 {
		if werr := d.cmd.Wait(); werr != nil {
			msg := bytes.TrimSpace(d.stderr.Bytes())
			if len(msg) > 0 {
				return 0, fmt.Errorf("decode: ffmpeg: %s", msg)
			}
			return 0, fmt.Errorf("decode: ffmpeg: %w", werr)
		}
	}
	return n, err
}

func (d *ffmpegDecoder) Close() error {
	d.once.Do(func() {
		if d.stdout != nil {
			_ = d.stdout.Close()
		}
		if d.cmd != nil && d.cmd.Process != nil {
			_ = d.cmd.Process.Kill()
			_ = d.cmd.Wait()
		}
	})
	return nil
}
