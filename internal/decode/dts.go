package decode

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"sync"

	"hifihub/server/internal/media"
	"hifihub/zat"
)

// ErrNoFFmpeg names the dependency a DTS disc needs. It is wrapped rather than
// phrased at each call site because the API layer maps it to a semantic code and
// the operator needs to be told to install something, not that decoding failed.
var ErrNoFFmpeg = errors.New("decode: ffmpeg is required for this conversion")

// dtsScanArgs bounds ffmpeg's stream analysis. Measured on the DTS CD that started
// this work: at ffmpeg's 5 MB default probesize the open costs 2.4 s, with these
// values 43 ms. A DTS frame is 4096 bytes, so a quarter megabyte still spans sixty
// frames — plenty for the parser to lock and report the real layout.
var dtsScanArgs = []string{"-probesize", "262144", "-analyzeduration", "200000"}

// dtsFilter is the whole conversion chain in one filter graph: downmix in the integer
// domain, then limit.
//
// Both the order and the sample format are the point. The guard has to sit behind the layout
// conversion because ahead of it sees seven channels that are each below full scale and does
// nothing about their sum. And the conversion has to name s32: "channel_layouts=stereo" alone
// leaves libavfilter to choose the format, and a float filter anywhere in the graph pulls the
// downmix into float, where ffmpeg's 6.1 matrix has a coherent gain of +3 dB. Measured on
// 古璇《试音古璇》 track 9: the float window peaks at +2.99 dBFS with 485 samples hard-pegged
// in 237 runs, the s32 window peaks at -6.31 dBFS with none. Pinning float is not merely hot
// either — the integer matrix is normalised about 9 dB lower, so a float chain with a limiter
// on it plays roughly 9 dB louder than the PCM tracks around it and spends the difference on
// limiting instead of dynamics.
//
// limit=0.95 leaves 0.45 dB of headroom and level=false keeps alimiter's auto-level off. Ahead
// of s32 the guard is then genuinely transparent where the disc behaves: -24.86 dBFS rms with
// the limiter against -24.85 without, peak unchanged. It still earns its keep when the sum runs
// hot: the same window pushed +6 dB pegs 10,709 samples in 4,831 runs without it and none with
// it, at 0.28 dB of level cost.
const dtsFilter = "aformat=sample_fmts=s32:channel_layouts=stereo,alimiter=limit=0.95:level=false"

// dtsSeekMargin is how far before the requested sample the conversion starts. One
// DTS frame (NBLKS=1024 at 44.1 kHz, 23 ms). ffmpeg's input seek was measured to
// land on the exact sample asked for, on two positions of a real disc; the margin,
// cut back off with atrim inside the graph, is what keeps that true if a build ever
// rounds the drop to a frame boundary. Without it the failure mode is a track that
// starts by bleeding the tail of the previous one.
const dtsSeekMargin uint64 = 1024

// dtsDecoder plays a DTS (or any other packed bitstream) WAV by shelling out to
// ffmpeg, which is what actually understands the format, and streams 24-bit stereo
// PCM. The server keeps ownership of decoding, so terminals stay PCM-only and a
// DTS-CD needs no new capability on the far end.
//
// The struct is a restartable pipe: seeking kills the child and starts a new one at
// the target position, because a pipe cannot be rewound and decoding from zero to
// reach it costs one second of CPU per two minutes of music.
type dtsDecoder struct {
	path   string
	format PCMFormat // the disc's rate plus the sample format the terminal was given
	total  uint64

	cmd    *exec.Cmd
	stdout io.ReadCloser
	stderr *bytes.Buffer
	deliv  uint64 // PCM bytes accounted for since the file's start
	mu     sync.Mutex
	closed bool
}

// dtsOutput is what a bitstream track is turned into: 24-bit stereo at the disc's own
// sampling frequency. Stereo is not a limitation of the terminal but the point of the
// path — a DTS-CD carries 5.1/6.1 in a file the library indexed as two channels, and an
// undecodable surround stream is worth nothing at seven times the bitrate.
func dtsOutput(rate int) PCMFormat {
	if rate <= 0 {
		// A DTS core always carries its sampling frequency and the prober reads it, so this is
		// the heuristic-only path (remote sources, ffmpeg unavailable). 44.1 kHz is what a DTS
		// CD is; guessing wrong resamples, which is audible, and silence is not better.
		rate = 44100
	}
	return PCMFormat{Format: zat.S24LE, Rate: rate, Channels: 2}
}

// openDTS starts the conversion of a probed bitstream track.
//
// The output format is fixed at S24LE/stereo rather than negotiated here: terminals
// advertise pcm_s24le unconditionally, and zatserver's own capability check still
// runs on the returned format, so a device that cannot take it re-aims the same chain
// with OpenBitstreamAt instead of falling through to the generic conversion.
func openDTS(path string, pr media.ProbeResult) (Decoder, error) {
	if !FFmpegAvailable() {
		return nil, fmt.Errorf("%w（安装 ffmpeg 或用 HIFIHUB_FFMPEG 指向可执行文件）", ErrNoFFmpeg)
	}
	format := dtsOutput(pr.Rate)
	total := uint64(max(pr.DurationMS, 0)) * uint64(format.Rate) / 1000
	return newDTSDecoder(path, format, total)
}

// newDTSDecoder spawns the conversion for a target contract whose length is already known.
func newDTSDecoder(path string, format PCMFormat, total uint64) (Decoder, error) {
	d := &dtsDecoder{path: path, format: format, total: total}
	if err := d.restart(0); err != nil {
		return nil, err
	}
	return d, nil
}

// Bitstream marks the decoder that shells out to a real decoder rather than reading the
// samples the file header claims. zatserver needs to tell the two apart: the generic
// conversion of the same path trusts that header, and on a DTS disc the header is a lie.
func (d *dtsDecoder) Bitstream() bool { return true }

// IsBitstream reports whether a decoder came from the bitstream path.
func IsBitstream(d Decoder) bool {
	b, ok := d.(interface{ Bitstream() bool })
	return ok && b.Bitstream()
}

// Reaim returns the same source, decoded into the terminal's PCM contract instead of the
// default 24-bit one. The downmix and the limiter chain are unchanged and the window is
// inherited, because for a bitstream track the sample format is a property of the ffmpeg
// command rather than of the file.
//
// The rate is not negotiable, and a target that changes it is refused rather than quietly
// honoured: the console's positions and the cue window are counted in the disc's own samples,
// so a chain emitting a different clock would place every seek and every track boundary in the
// wrong spot. A device that cannot take 44.1 kHz is not what a DTS CD is played on, and an
// error is better than audio that starts in the wrong track.
func (d *dtsDecoder) Reaim(target PCMFormat) (Decoder, error) {
	if target.Rate != d.format.Rate {
		return nil, fmt.Errorf("decode: this disc is %d Hz, cannot be served at %d Hz", d.format.Rate, target.Rate)
	}
	if target.Channels != 2 {
		return nil, fmt.Errorf("decode: a DTS disc downmixes to 2 channels, not %d", target.Channels)
	}
	switch target.Format {
	case zat.S16LE, zat.S24LE, zat.S32LE:
	default:
		return nil, fmt.Errorf("decode: bitstream target format %q is not packed PCM", target.Format)
	}
	return newDTSDecoder(d.path, target, d.total)
}

func (d *dtsDecoder) Format() PCMFormat    { return d.format }
func (d *dtsDecoder) TotalSamples() uint64 { return d.total }

// restart replaces the running ffmpeg with one whose next sample is `from`.
func (d *dtsDecoder) restart(from uint64) error {
	bpf := d.format.BytesPerFrame()
	args, err := dtsArgs(d.path, d.format, from)
	if err != nil {
		return err
	}
	cmd := exec.Command(ffmpegPath(), args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	d.stop()
	d.cmd, d.stdout, d.stderr = cmd, stdout, stderr
	// Positions are kept in file coordinates because that is what SeekSample is asked
	// for; the head the child skips is accounted here rather than by the reader.
	d.deliv = from * uint64(bpf)
	return nil
}

// dtsArgs builds the conversion command for a DTS disc, starting at sample `from`.
func dtsArgs(path string, out PCMFormat, from uint64) ([]string, error) {
	codec, muxer, err := ffmpegPCMOutput(out.Format)
	if err != nil {
		return nil, err
	}
	// The child is aimed at a point before the target and the remainder is cut with
	// atrim, so the worst case of a build that rounds the seek to a frame boundary is
	// starting a little late — never bleeding the previous track in, which is what a
	// seek that rounds *early* would do.
	seekFrom := uint64(0)
	if from > dtsSeekMargin {
		seekFrom = from - dtsSeekMargin
	}
	skip := from - seekFrom
	args := append([]string{"-nostdin", "-hide_banner", "-v", "error"}, dtsScanArgs...)
	if seekFrom > 0 {
		// Nine decimals is finer than one sample at any rate this serves, and the number is
		// what the child is asked for, not what it is expected to round to.
		args = append(args, "-ss", strconv.FormatFloat(float64(seekFrom)/float64(out.Rate), 'f', 9, 64))
	}
	af := dtsFilter
	if skip > 0 {
		// atrim first: its sample indices are in the source's domain, ahead of any layout
		// conversion or resampling that would change what a sample counts as.
		af = "atrim=start_sample=" + strconv.FormatUint(skip, 10) + "," + dtsFilter
	}
	return append(args, "-i", path, "-map", "0:a:0",
		"-af", af,
		"-f", muxer, "-acodec", codec,
		"-ac", strconv.Itoa(out.Channels), "-ar", strconv.Itoa(out.Rate), "pipe:1"), nil
}

// delivered is the sample position of the next byte the pipe will return.
func (d *dtsDecoder) delivered() uint64 {
	bpf := uint64(d.format.BytesPerFrame())
	if bpf == 0 {
		return 0
	}
	return d.deliv / uint64(bpf)
}

func (d *dtsDecoder) Read(p []byte) (int, error) {
	d.mu.Lock()
	seekable := d.stdout != nil && !d.closed
	d.mu.Unlock()
	if !seekable {
		return 0, io.EOF
	}
	n, err := d.stdout.Read(p)
	if n > 0 {
		d.mu.Lock()
		d.deliv += uint64(n)
		d.mu.Unlock()
	}
	if err == io.EOF && n == 0 {
		d.mu.Lock()
		cmd, stderr := d.cmd, d.stderr
		d.mu.Unlock()
		if cmd != nil {
			if werr := cmd.Wait(); werr != nil {
				msg := bytes.TrimSpace(stderr.Bytes())
				if len(msg) > 0 {
					return 0, fmt.Errorf("decode: ffmpeg dts: %s", msg)
				}
				return 0, fmt.Errorf("decode: ffmpeg dts: %w", werr)
			}
		}
	}
	return n, err
}

// SeekSample moves the stream to an absolute sample position in the file.
//
// Implementing this is what lets a CUE window on a DTS disc start exactly where the
// cue sheet says, instead of decoding the preceding tracks to reach it: a 61-minute
// image seeked to track 9 costs one ffmpeg spawn either way, but decoding to 40
// minutes costs seconds of CPU and leaves the terminal waiting for audio.
func (d *dtsDecoder) SeekSample(n uint64) error {
	d.mu.Lock()
	closed := d.closed
	at := d.delivered()
	d.mu.Unlock()
	if closed {
		return fmt.Errorf("decode: dts decoder closed")
	}
	if n == at {
		return nil
	}
	return d.restart(n)
}

// stop retires the running child. Called with d.mu held nowhere: it runs under the
// lock in restart (which is only reached from open and SeekSample) and from Close.
func (d *dtsDecoder) stop() {
	if d.stdout != nil {
		_ = d.stdout.Close()
	}
	if d.cmd != nil && d.cmd.Process != nil {
		_ = d.cmd.Process.Kill()
		_ = d.cmd.Wait()
	}
	d.cmd, d.stdout, d.stderr = nil, nil, nil
}

func (d *dtsDecoder) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	d.stop()
	return nil
}
