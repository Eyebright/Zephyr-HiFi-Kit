package media

import (
	"encoding/binary"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dtsFrame14 lays a DTS-shaped bitstream out the way a real DTS CD is packed on the disc that
// started this: 14 payload bits per 16-bit word, the words little-endian, one fixed frame
// length. The content between syncs is noise, because that is what a compressed bitstream is,
// and each sync is followed by a header that decodes — a real rip carries one per frame too, and
// it is the test for whether a periodic pattern is a stream or just music.
//
// frames is the number of syncs to plant, period the distance between them in bits of the
// 14-bit stream (a DTS CD frame is 3584 stream bytes = 28672 bits, which is 4096 file bytes).
func dtsFrame14(frames, period, seed int) []byte {
	bits := frames*period + 128
	stream := make([]byte, bits/8+1)
	rnd := rand.New(rand.NewSource(int64(seed)))
	for i := range stream {
		stream[i] = byte(rnd.Intn(256))
	}
	for f := 0; f < frames; f++ {
		placeSync(stream, f*period, dtsSync16, dtsSync16Bits)
		plantDTSHeader(stream, f*period)
	}
	out := make([]byte, (bits/14+1)*2)
	pos := 0
	for w := 0; pos+14 <= bits; w++ {
		var v uint16
		for j := 13; j >= 0; j-- {
			if stream[(pos)>>3]&(1<<uint(7-pos&7)) != 0 {
				v |= 1 << uint(j)
			}
			pos++
		}
		out[w*2] = byte(v)
		out[w*2+1] = byte(v >> 8)
	}
	return out
}

// dtsFramePacked16Swapped is the other, more common packing: the bitstream taken 16 bits at a
// time, each word big-endian as DTS defines it, then stored byte-swapped into the WAV because
// the file was written on a little-endian machine.
func dtsFramePacked16Swapped(frames, period int) []byte {
	bits := frames*period + 128
	stream := make([]byte, bits/8+1)
	rnd := rand.New(rand.NewSource(7))
	for i := range stream {
		stream[i] = byte(rnd.Intn(256))
	}
	for f := 0; f < frames; f++ {
		placeSync(stream, f*period, dtsSync16, dtsSync16Bits)
		plantDTSHeader(stream, f*period)
	}
	out := make([]byte, bits/8+2)
	for i := 0; i+16 <= bits; i += 16 {
		var v uint16
		for j := 0; j < 16; j++ {
			if stream[(i+j)>>3]&(1<<uint(7-(i+j)&7)) != 0 {
				v |= 1 << uint(15-j)
			}
		}
		binary.LittleEndian.PutUint16(out[i/8:], v)
	}
	return out
}

// placeSync writes pat into b at the given bit offset, MSB first, zeros included: a planted
// sync has to survive the random filler around it.
func placeSync(b []byte, off int, pat uint64, patLen int) {
	for j := 0; j < patLen; j++ {
		i := off + j
		bit := uint8(1) << uint(7-i&7)
		if pat&uint64(1<<uint(patLen-1-j)) != 0 {
			b[i>>3] |= bit
		} else {
			b[i>>3] &^= bit
		}
	}
}

// plantDTSHeader writes the legacy core header that follows a sync at off, with the values a
// DTS CD carries: 1024 blocks per subframe (coded 31 — the seven bits hold the code, not the
// count), 5.1, 44.1 kHz, 1509 kb/s. The prober reads the block code out of these bits and
// requires the parameter window to agree from frame to frame, so a fixture without them is a
// repeating pattern, not a stream.
func plantDTSHeader(b []byte, off int) {
	for _, f := range []struct{ at, bits, v int }{
		{32, 1, 1},    // FTYPE
		{33, 1, 1},    // SHORT
		{34, 4, 0xF},  // CPF
		{38, 7, 31},   // NBLKS: 1024 blocks
		{45, 5, 0},    // FSIZE high bits (the rest lives further in, unread here)
		{50, 6, 6},    // AMODE: 3/2 + LFE + C
		{56, 4, 9},    // SFREQ: 44100
		{60, 5, 32},   // RATE: 1509 kb/s
		{65, 1, 0},    // DOWNMIX
		{66, 3, 7},    // DYNRNG
		{69, 57, 0},   // the fields the prober does not read, zeroed for determinism
	} {
		for j := 0; j < f.bits; j++ {
			i := off + f.at + j
			bit := uint8(1) << uint(7-i&7)
			if f.v&(1<<uint(f.bits-1-j)) != 0 {
				b[i>>3] |= bit
			} else {
				b[i>>3] &^= bit
			}
		}
	}
}

// wavBytes assembles the smallest WAV the prober will read: RIFF header, one fmt chunk, one
// data chunk.
func wavBytes(t *testing.T, audioFormat uint16, rate, channels, bits int, payload []byte) []byte {
	t.Helper()
	out := make([]byte, 44+len(payload))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+len(payload)))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], audioFormat)
	binary.LittleEndian.PutUint16(out[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(out[24:28], uint32(rate))
	bpf := uint32(channels * bits / 8)
	binary.LittleEndian.PutUint32(out[28:32], uint32(rate)*bpf)
	binary.LittleEndian.PutUint16(out[32:34], uint16(bpf))
	binary.LittleEndian.PutUint16(out[34:36], uint16(bits))
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(len(payload)))
	copy(out[44:], payload)
	return out
}

// toneWAV is genuine PCM: the shape a real recording has, which is what the detector must not
// mistake for a bitstream. Harmonic content repeats, so a scan that only looked for "any
// 30 bits appearing often" would be fooled by it.
func toneWAV(t *testing.T, samples int, amplitude float64, freq float64) []byte {
	t.Helper()
	payload := make([]byte, samples*2)
	for i := 0; i < samples; i++ {
		v := int16(math.Round(amplitude * 32767 * (math.Sin(2*math.Pi*freq*float64(i)/44100) +
			0.5*math.Sin(2*math.Pi*freq*3*float64(i)/44100))))
		binary.LittleEndian.PutUint16(payload[i*2:], uint16(v))
	}
	return wavBytes(t, 1, 44100, 1, 16, payload)
}

func TestProbeWAVDetectsDTSPacked14(t *testing.T) {
	head := wavBytes(t, 1, 44100, 2, 16, dtsFrame14(6, 28672, 3))
	res := Probe(head, int64(len(head)))
	if res.Container != "wav" {
		t.Fatalf("container = %q, want wav", res.Container)
	}
	if res.Codec != "dts" {
		t.Fatalf("codec = %q, want dts", res.Codec)
	}
	if !res.Decodable {
		t.Fatal("a DTS track stays playable through ffmpeg; decodable must remain true")
	}
	// The declared header is what carries the timing, so it must survive relabelling.
	if res.Rate != 44100 || res.Channels != 2 || res.Bits != 16 {
		t.Fatalf("header fields became %d/%d/%d, want 44100/2/16", res.Rate, res.Channels, res.Bits)
	}
}

func TestProbeWAVDetectsDTSPacked16Swapped(t *testing.T) {
	head := wavBytes(t, 1, 44100, 2, 16, dtsFramePacked16Swapped(6, 32768))
	if got := Probe(head, int64(len(head))).Codec; got != "dts" {
		t.Fatalf("codec = %q, want dts", got)
	}
}

// TestProbeWAVRejectsPeriodicPatternWithoutHeaders is the false-positive shape the corpus
// measuring found in real PCM rips: a 30-bit pattern repeating at a fixed distance, with nothing
// legal after it. Relabeling that as DTS would send a playable file down the conversion path.
func TestProbeWAVRejectsPeriodicPatternWithoutHeaders(t *testing.T) {
	period := 28672
	bits := 6*period + 128
	stream := make([]byte, bits/8+1)
	rnd := rand.New(rand.NewSource(5))
	for i := range stream {
		stream[i] = byte(rnd.Intn(256))
	}
	for f := 0; f < 6; f++ {
		placeSync(stream, f*period, dtsSync16, dtsSync16Bits)
	}
	head := wavBytes(t, 1, 44100, 2, 16, stream)
	if got := Probe(head, int64(len(head))).Codec; got == "dts" {
		t.Fatal("a sync train whose frames carry no legal header is not a DTS stream")
	}
}

func TestProbeWAVLeavesPCMAlone(t *testing.T) {
	for _, name := range []string{"quiet tone", "loud tone", "silence"} {
		t.Run(name, func(t *testing.T) {
			var payload []byte
			switch name {
			case "loud tone":
				payload = toneWAV(t, 400000, 1.0, 997)
			case "silence":
				payload = make([]byte, 800000)
			default:
				payload = toneWAV(t, 400000, 0.3, 220)
			}
			head := wavBytes(t, 1, 44100, 1, 16, payload)
			res := Probe(head, int64(len(head)))
			if res.Codec != "pcm_s16le" {
				t.Fatalf("codec = %q, want pcm_s16le for %s", res.Codec, name)
			}
			if res.DurationMS == 0 {
				t.Fatal("duration vanished")
			}
		})
	}
}

// TestProbeWAVLeaves24BitPCMAlone guards the case a false positive would be most expensive in:
// a 24-bit recording, where the decoder already has to pick a container apart bit by bit.
func TestProbeWAVLeaves24BitPCMAlone(t *testing.T) {
	payload := make([]byte, 200000*3)
	rnd := rand.New(rand.NewSource(11))
	for i := range payload {
		payload[i] = byte(rnd.Intn(256))
	}
	head := wavBytes(t, 1, 96000, 2, 24, payload)
	if got := Probe(head, int64(len(head))).Codec; got != "pcm_s24le" {
		t.Fatalf("codec = %q, want pcm_s24le (random PCM must not read as a bitstream)", got)
	}
}

func TestDTSTrainNeedsConstantDistance(t *testing.T) {
	if start, last, gap, ok := dtsTrain([]int{0, 4096, 8192}); !ok || gap != 4096 || start != 0 || last != 8192 {
		t.Fatalf("three hits at one distance is a stream, got start %d last %d gap %d ok %v", start, last, gap, ok)
	}
	if _, _, _, ok := dtsTrain([]int{0, 4096, 9000}); ok {
		t.Fatal("scattered hits are not a stream")
	}
	if _, _, _, ok := dtsTrain([]int{0, 100, 200}); ok {
		t.Fatal("a constant distance too short to be a frame is not a stream")
	}
	if _, _, _, ok := dtsTrain([]int{0, 4096}); ok {
		t.Fatal("two hits are a coincidence, not a train")
	}
}

// TestDTSFileReasons is a diagnosis harness, not a regression test: given a newline-separated
// list of WAV paths, it prints what each one looks like to the detector and what ffmpeg makes of
// it. A wrong "dts" label costs a real recording its native decode path, so this is how a
// suspicion gets settled against files that are not in CI. HIFIHUB_DTS_FILES enables it.
func TestDTSFileReasons(t *testing.T) {
	list := os.Getenv("HIFIHUB_DTS_FILES")
	if list == "" {
		t.Skip("HIFIHUB_DTS_FILES not set")
	}
	names, err := os.ReadFile(list)
	if err != nil {
		t.Fatalf("read list: %v", err)
	}
	for _, line := range strings.Split(string(names), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		f, err := os.Open(line)
		if err != nil {
			t.Logf("SKIP %s: %v", line, err)
			continue
		}
		buf := make([]byte, headRead)
		n, _ := io.ReadFull(f, buf)
		f.Close()
		buf = buf[:n]
		res := Probe(buf, int64(n))
		t.Logf("%s codec=%s reason=%q", line, res.Codec, dtsReason(buf))
	}
}

// TestDetectDTSRealSample runs against the rip that motivated this code. HIFIHUB_DTS_SAMPLE
// points at the leading megabyte of a DTS CD image, HIFIHUB_PCM_SAMPLE at the same amount of a
// genuine PCM WAV; both are optional so CI without the library still passes.
func TestDetectDTSRealSample(t *testing.T) {
	dts := os.Getenv("HIFIHUB_DTS_SAMPLE")
	if dts == "" {
		t.Skip("HIFIHUB_DTS_SAMPLE not set")
	}
	b, err := os.ReadFile(dts)
	if err != nil {
		t.Fatalf("read sample: %v", err)
	}
	size := int64(652529708)
	if st, serr := os.Stat(dts); serr == nil && st.Size() > int64(len(b)) {
		size = st.Size()
	}
	res := Probe(b, size)
	if res.Codec != "dts" {
		t.Fatalf("real DTS CD read as %q", res.Codec)
	}
	if !res.Decodable {
		t.Fatal("real DTS CD must stay playable")
	}
	t.Logf("dts sample: codec=%s rate=%d ch=%d bits=%d dur=%dms bitrate=%d", res.Codec, res.Rate, res.Channels, res.Bits, res.DurationMS, res.BitRate)

	pcm := os.Getenv("HIFIHUB_PCM_SAMPLE")
	if pcm == "" {
		return
	}
	b, err = os.ReadFile(pcm)
	if err != nil {
		t.Fatalf("read pcm sample: %v", err)
	}
	if res := Probe(b, int64(len(b))); res.Codec == "dts" {
		t.Fatalf("genuine PCM sample %s misread as DTS", pcm)
	}
}

// TestProbeFileUsesTheDecoderVerdict covers the second stage of identification: the bits
// nominate a candidate and the decoder settles it. Both directions matter on their own —
// relabelling ordinary PCM as DTS would send a playable recording down the conversion path,
// and refusing to relabel when the probe simply could not run would leave a surround disc
// playing as hiss.
func TestProbeFileUsesTheDecoderVerdict(t *testing.T) {
	head := wavBytes(t, 1, 44100, 2, 16, dtsFrame14(6, 28672, 3))
	path := filepath.Join(t.TempDir(), "candidate.wav")
	if err := os.WriteFile(path, head, 0o644); err != nil {
		t.Fatal(err)
	}
	old := dtsConfirmer
	defer func() { dtsConfirmer = old }()

	if res := Probe(head, int64(len(head))); res.Codec != "dts" || res.PCMCodec != "pcm_s16le" {
		t.Fatalf("bytes alone gave codec=%s pcm=%s, want a nominated candidate keeping what fmt declared", res.Codec, res.PCMCodec)
	}

	dtsConfirmer = func(string) (dtsProbeInfo, bool) { return dtsProbeInfo{}, false }
	if res, err := ProbeFile(path); err != nil || res.Codec != "dts" {
		t.Fatalf("an undecided probe must leave the byte reading standing: %+v %v", res, err)
	}

	dtsConfirmer = func(string) (dtsProbeInfo, bool) { return dtsProbeInfo{isDTS: false}, true }
	res, err := ProbeFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if res.Codec != "pcm_s16le" || res.PCMCodec != "" {
		t.Fatalf("a rejected candidate must come back as the PCM it declared: codec=%s pcm=%q", res.Codec, res.PCMCodec)
	}
	if !res.Decodable {
		t.Error("demotion must not cost the file its playability")
	}

	dtsConfirmer = func(string) (dtsProbeInfo, bool) {
		return dtsProbeInfo{isDTS: true, rate: 48000, channels: 6, bitRate: 1536000}, true
	}
	res, err = ProbeFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The frame header, not the fmt chunk, is what describes the audio: indexing a 5.1 disc
	// as the two channels it claims would leave it downmixed by nothing at all.
	if res.Codec != "dts" || res.Rate != 48000 || res.Channels != 6 || res.BitRate != 1536000 {
		t.Fatalf("confirmed disc reported %+v, want the decoder's parameters", res)
	}
}

// TestDTSLayoutChannels pins the names ffmpeg prints for the layouts a DTS core defines.
func TestDTSLayoutChannels(t *testing.T) {
	for layout, want := range map[string]int{
		"stereo": 2, "5.1": 6, "5.1(side)": 6, "6.1": 7, "7.1(wide-side)": 8, "mono": 1,
	} {
		if got := dtsLayoutChannels(layout); got != want {
			t.Errorf("dtsLayoutChannels(%q) = %d, want %d", layout, got, want)
		}
	}
	// An unrecognised layout leaves the indexed count alone rather than guessing one.
	if got := dtsLayoutChannels("unknown"); got != 0 {
		t.Errorf("dtsLayoutChannels(unknown) = %d, want 0", got)
	}
}

func BenchmarkDetectDTS(b *testing.B) {
	payload := dtsFrame14(1, 4096*14, 5)
	buf := make([]byte, dtsScanWindow)
	rnd := rand.New(rand.NewSource(2))
	for i := range buf {
		buf[i] = byte(rnd.Intn(256))
	}
	_ = payload
	b.SetBytes(int64(len(buf)))
	for i := 0; i < b.N; i++ {
		detectDTS(buf)
	}
}
