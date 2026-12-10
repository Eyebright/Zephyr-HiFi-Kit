package decode

import (
	"bytes"
	"io"
	"testing"

	"hifihub/zat"
)

func TestOpenSegmentReadsSampleWindow(t *testing.T) {
	frames := 8
	pcm := make([]byte, 0, frames*4)
	for i := 0; i < frames; i++ {
		pcm = append(pcm, byte(i), 0, byte(255-i), 0)
	}
	path := buildWAV(t, zat.S16LE, 44100, 2, pcm)

	seg, err := OpenSegment(path, 2, 6)
	if err != nil {
		t.Fatalf("OpenSegment: %v", err)
	}
	defer seg.Close()
	if seg.TotalSamples() != 4 {
		t.Fatalf("TotalSamples = %d", seg.TotalSamples())
	}
	got, err := io.ReadAll(seg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, pcm[2*4:6*4]) {
		t.Fatalf("segment payload = %x, want %x", got, pcm[2*4:6*4])
	}
}

func TestOpenSegmentStreamKeepsLocalClock(t *testing.T) {
	frames := 8
	pcm := make([]byte, frames*4)
	path := buildWAV(t, zat.S16LE, 44100, 2, pcm)
	seg, err := OpenSegment(path, 3, 7)
	if err != nil {
		t.Fatal(err)
	}
	defer seg.Close()
	played, err := StreamFramesFrom(func(f zat.Frame) error { return nil }, seg, "trk-cue", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if played != 4 {
		t.Fatalf("played samples = %d", played)
	}
}

func TestOpenSegmentRejectsEmptyWindow(t *testing.T) {
	path := buildWAV(t, zat.S16LE, 44100, 2, make([]byte, 4*4))
	if _, err := OpenSegment(path, 4, 4); err == nil {
		t.Fatal("expected error for empty window")
	}
}

// spyDecoder is a whole-file stream whose frames are numbered, so a window can be
// checked by content rather than by length alone. It answers SeekSample.
type spyDecoder struct {
	format PCMFormat
	frames uint64
	pos    uint64
	seeked []uint64
}

func (d *spyDecoder) Format() PCMFormat    { return d.format }
func (d *spyDecoder) TotalSamples() uint64 { return d.frames }
func (d *spyDecoder) Close() error         { return nil }

func (d *spyDecoder) Read(p []byte) (int, error) {
	bpf := d.format.BytesPerFrame()
	if bpf <= 0 || len(p) < bpf {
		return 0, io.EOF
	}
	if d.pos >= d.frames {
		return 0, io.EOF
	}
	frames := uint64(len(p)) / uint64(bpf)
	if frames > d.frames-d.pos {
		frames = d.frames - d.pos
	}
	for i := uint64(0); i < frames; i++ {
		v := d.pos + i
		for j := 0; j < bpf; j++ {
			p[int(i)*bpf+j] = byte(v >> (8 * j))
		}
	}
	d.pos += frames
	return int(frames) * bpf, nil
}

func (d *spyDecoder) SeekSample(n uint64) error {
	d.seeked = append(d.seeked, n)
	d.pos = n
	return nil
}

// forwardOnly wraps a stream decoder without promoting SeekSample, which is how a
// decoder that can only be read ahead presents itself to the segment wrapper.
type forwardOnly struct{ d *spyDecoder }

func (f *forwardOnly) Format() PCMFormat    { return f.d.format }
func (f *forwardOnly) TotalSamples() uint64 { return f.d.frames }
func (f *forwardOnly) Close() error         { return nil }
func (f *forwardOnly) Read(p []byte) (int, error) { return f.d.Read(p) }

// TestSegmentSeekUsesNativeSeekOfSource is the DTS-on-CUE case: a seek must reach the
// target through the source, not by decoding everything before it. The window offset is
// included because the source is the whole disc while the seek target is track-relative.
func TestSegmentSeekUsesNativeSeekOfSource(t *testing.T) {
	src := &spyDecoder{format: PCMFormat{Format: zat.S32LE, Rate: 44100, Channels: 2}, frames: 1000}
	seg := &segmentDecoder{Decoder: src, start: 200, end: 600}
	if err := seg.SeekSample(50); err != nil {
		t.Fatal(err)
	}
	if len(src.seeked) != 1 || src.seeked[0] != 250 {
		t.Fatalf("seeked = %v, want one seek to window start + target", src.seeked)
	}
	got, err := io.ReadAll(seg)
	if err != nil {
		t.Fatal(err)
	}
	if want := (600 - 200 - 50) * 8; len(got) != want {
		t.Fatalf("delivered %d bytes after seek, want %d", len(got), want)
	}
	if got[0] != 250 {
		t.Fatalf("first sample is %d, want the seek target (250) and not the window start", got[0])
	}
}

// TestSegmentSeekWithoutNativeSeekStillCrossesTheWindowOffset guards the arithmetic that
// is easy to get wrong: when nothing has been read yet, the source is at the head of the
// file, so discarding only the seek target would stop short by the length of the previous
// tracks on the disc.
func TestSegmentSeekWithoutNativeSeekStillCrossesTheWindowOffset(t *testing.T) {
	src := &spyDecoder{format: PCMFormat{Format: zat.S32LE, Rate: 44100, Channels: 2}, frames: 1000}
	seg := &segmentDecoder{Decoder: &forwardOnly{src}, start: 200, end: 600}
	if err := seg.SeekSample(50); err != nil {
		t.Fatal(err)
	}
	if src.pos != 250 {
		t.Fatalf("source is at %d, want 250 (window start plus target)", src.pos)
	}
	got, err := io.ReadAll(seg)
	if err != nil {
		t.Fatal(err)
	}
	if want := (600 - 200 - 50) * 8; len(got) != want {
		t.Fatalf("delivered %d bytes, want %d", len(got), want)
	}
	if got[0] != 250 {
		t.Fatalf("first sample is %d, want 250", got[0])
	}
}

func TestSegmentBackwardSeekNeedsNativeSupport(t *testing.T) {
	// Reading forward then asking for an earlier position: a stream that cannot rewind has
	// to say so. Delivering from wherever the pipe happened to be would play the wrong
	// audio with the right timestamps, which is the failure nobody notices until they hear it.
	src := &spyDecoder{format: PCMFormat{Format: zat.S32LE, Rate: 44100, Channels: 2}, frames: 1000}
	seg := &segmentDecoder{Decoder: &forwardOnly{src}, start: 200, end: 600}
	if _, err := seg.Read(make([]byte, 8)); err != nil {
		t.Fatal(err)
	}
	if err := seg.SeekSample(0); err == nil {
		t.Fatal("a backward seek on a forward-only source must be refused")
	}
	// The same request on a seekable source is a rewind.
	seekable := &spyDecoder{format: PCMFormat{Format: zat.S32LE, Rate: 44100, Channels: 2}, frames: 1000}
	seg2 := &segmentDecoder{Decoder: seekable, start: 200, end: 600}
	if _, err := seg2.Read(make([]byte, 8)); err != nil {
		t.Fatal(err)
	}
	if err := seg2.SeekSample(0); err != nil {
		t.Fatal(err)
	}
	if len(seekable.seeked) != 2 || seekable.seeked[1] != 200 {
		t.Fatalf("seeked = %v, want the rewind to land on the window start", seekable.seeked)
	}
}

func TestSegmentSeekPastWindowEndDeliversNothing(t *testing.T) {
	src := &spyDecoder{format: PCMFormat{Format: zat.S32LE, Rate: 44100, Channels: 2}, frames: 1000}
	seg := &segmentDecoder{Decoder: src, start: 200, end: 600}
	if err := seg.SeekSample(9999); err != nil {
		t.Fatal(err)
	}
	if n, err := seg.Read(make([]byte, 64)); n != 0 || err != io.EOF {
		t.Fatalf("read past the window = (%d, %v), want (0, EOF)", n, err)
	}
}

