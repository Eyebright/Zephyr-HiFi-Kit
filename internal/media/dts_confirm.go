package media

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Reading the bits can nominate a DTS-in-WAV but it cannot settle one: the pattern search that
// finds the real discs also finds a few percent of ordinary PCM rips, because a loud, heavily
// quantised waveform can repeat a 32-bit pattern at a constant distance and carry plausible
// frame parameters while doing it. What does settle it is the decoder that has to play the file:
// ffmpeg looks inside a 16-bit WAV, sees the DTS sync and header structure, and reports
// "Audio: dts" for a surround disc and "Audio: pcm_s16le" for an ordinary one. Measured over the
// whole of this library's WAVs that distinction is clean, where the bit rule alone kept roughly
// half the false positives.
//
// So a local file whose bytes look like a bitstream is confirmed before it is relabelled. The
// confirmation is bounded and it fails open: no ffmpeg, an unreadable mount, or a slow share
// leaves the byte reading standing, because a surround disc mislabeled as PCM plays as hiss
// while the other way round only costs a transcode. Remote sources never reach this function;
// they are described by ProbeReader from 64 KiB and have to rely on the bytes alone.

// dtsConfirmTimeout bounds the probe process. A dead SMB handle is a known failure mode of this
// codebase's read paths, and a scan must not inherit it.
const dtsConfirmTimeout = 3 * time.Second

// dtsConfirmer is the seam tests use.
var dtsConfirmer = probeDTSWithFFmpeg

// dtsProbeRe picks the identified stream out of ffmpeg's own summary line:
// "Stream #0:0: Audio: dts (dca) (DTS-ES) (...), 44100 Hz, 6.1, fltp, 1411 kb/s".
var dtsProbeRe = regexp.MustCompile(`Audio:\s+([a-z0-9_]+).*?(\d+)\s*Hz(?:,\s*([0-9.()a-z]+))?(?:,[^,]*)?,\s*(\d+)\s*kb/s`)

// confirmDTSFile decides whether a PCM-declared WAV whose payload looked like a bitstream is
// really one. A rejected candidate returns with the codec the container declared, so every
// layer downstream — the decoder switch, the badge, the statistics — sees an ordinary PCM file.
func confirmDTSFile(path string, res ProbeResult) ProbeResult {
	if os.Getenv("HIFIHUB_DTS_CONFIRM") == "0" || dtsConfirmer == nil {
		return res
	}
	info, decided := dtsConfirmer(path)
	if !decided {
		return res
	}
	if !info.isDTS {
		res.Codec = res.PCMCodec
		res.PCMCodec = ""
		return res
	}
	// Confirmed: keep the label and take the parameters off the decoder, which reads them out of
	// the frame header rather than out of the lie in fmt. A 5.1 disc indexed as "2 channels"
	// would otherwise be sent to the terminal as stereo and downmixed by nothing at all.
	if info.rate > 0 {
		res.Rate = info.rate
	}
	if info.channels > 0 {
		res.Channels = info.channels
	}
	if info.bitRate > 0 {
		res.BitRate = info.bitRate
	}
	return res
}

type dtsProbeInfo struct {
	isDTS    bool
	rate     int
	channels int
	bitRate  int
}

// probeDTSWithFFmpeg runs the header probe and reads the verdict off ffmpeg's stream summary.
// Only the first moments of the file are decoded, so the cost is the process spawn.
func probeDTSWithFFmpeg(path string) (dtsProbeInfo, bool) {
	bin, ok := dtsFFmpegPath()
	if !ok {
		return dtsProbeInfo{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), dtsConfirmTimeout)
	defer cancel()
	// One second of real decoding: ffmpeg still probes the stream and prints what it found, and
	// a payload it cannot actually decode never reaches the library as "dts".
	//
	// The probesize pair is not a nicety. Left at its 5 MB default, ffmpeg reads far into a
	// 16-bit WAV to find where the stream ends, and one probe costs ~2.4 s instead of ~43 ms —
	// measured on the disc that started this. A scan of a WAV-heavy library is minutes either way,
	// and a scan that is slow enough is a scan an operator turns off.
	cmd := exec.CommandContext(ctx, bin, "-hide_banner", "-nostdin", "-v", "info",
		"-probesize", "262144", "-analyzeduration", "200000",
		"-i", path, "-map", "0:a:0", "-t", "1", "-f", "null", "-")
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return dtsProbeInfo{}, false
	}
	line := ""
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, "Audio:") {
			line = l
			break
		}
	}
	if line == "" {
		// Nothing identified: a timeout or an unreadable file, not a verdict about the payload.
		return dtsProbeInfo{}, false
	}
	m := dtsProbeRe.FindStringSubmatch(line)
	if m == nil {
		return dtsProbeInfo{}, false
	}
	codec := m[1]
	info := dtsProbeInfo{isDTS: codec == "dts" || codec == "dca"}
	if r, err := strconv.Atoi(m[2]); err == nil {
		info.rate = r
	}
	info.channels = dtsLayoutChannels(m[3])
	if br, err := strconv.Atoi(m[4]); err == nil {
		info.bitRate = br * 1000
	}
	if !info.isDTS && !strings.HasPrefix(codec, "pcm") {
		// Something else lives in the file (the demuxer disagreed with both readings). Leave the
		// byte verdict alone rather than relabelling a payload this package cannot name.
		return dtsProbeInfo{}, false
	}
	return info, true
}

// dtsLayoutChannels turns ffmpeg's channel layout name into a count. Only the layouts a DTS core
// defines are listed; an unrecognised one leaves the indexed count alone rather than guessing.
func dtsLayoutChannels(layout string) int {
	l := strings.ToLower(strings.TrimSpace(layout))
	if i := strings.Index(l, "("); i >= 0 {
		l = strings.TrimSpace(l[:i]) // "5.1(side)", "7.1(wide-side)"
	}
	switch l {
	case "mono":
		return 1
	case "stereo":
		return 2
	case "2.1", "3.0":
		return 3
	case "quad", "4.0":
		return 4
	case "5.0":
		return 5
	case "5.1":
		return 6
	case "6.1":
		return 7
	case "7.1":
		return 8
	}
	return 0
}

// dtsFFmpegPath resolves the binary the same way internal/decode does, then falls back to the
// absolute locations the installers use: a service unit whose PATH lacks /usr/local/bin still
// has ffmpeg, and a confirmation that silently never runs would leave the byte-only verdict in
// the library where nobody looks.
func dtsFFmpegPath() (string, bool) {
	name := "ffmpeg"
	if p := os.Getenv("HIFIHUB_FFMPEG"); p != "" {
		name = p
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, true
	}
	for _, dir := range []string{"/usr/local/bin", "/usr/bin", "/opt/homebrew/bin"} {
		if p := filepath.Join(dir, "ffmpeg"); fileExists(p) {
			return p, true
		}
	}
	return "", false
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
