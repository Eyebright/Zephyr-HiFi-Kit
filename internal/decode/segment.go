package decode

import (
	"fmt"
	"io"
)

// segmentDecoder exposes [start, end) samples of a source decoder as a new
// track with its own sample clock starting at zero. Leading samples are skipped
// once; the stream stops at the end of the window.
type segmentDecoder struct {
	Decoder
	start    uint64
	end      uint64
	produced uint64
	skipped  bool
}

// TotalSamples reports the window length, not the whole file.
func (d *segmentDecoder) TotalSamples() uint64 { return d.end - d.start }

// OpenSegment opens path and limits decoding to [start, end) samples.
func OpenSegment(path string, start, end uint64) (Decoder, error) {
	d, err := Open(path)
	if err != nil {
		return nil, err
	}
	return segmentWindow(d, start, end)
}

// segmentWindow wraps an already-open decoder as the [start, end) window of its own sample
// clock. It is OpenSegment's second half, separated so a decoder that was opened against a
// specific target contract (the bitstream re-aim) can be windowed without a second probe.
func segmentWindow(d Decoder, start, end uint64) (Decoder, error) {
	total := d.TotalSamples()
	if end == 0 || end > total {
		end = total
	}
	if total == 0 || start >= end {
		d.Close()
		return nil, fmt.Errorf("decode: empty sample window %d-%d", start, end)
	}
	return &segmentDecoder{Decoder: d, start: start, end: end}, nil
}

// Reaimable is the optional interface of a decoder whose output contract can be changed
// without opening a different source.
type Reaimable interface {
	Reaim(target PCMFormat) (Decoder, error)
}

// Reaim is defined on the wrapper rather than promoted from the inner decoder: the window is
// a property of this track, and a cue segment of a surround disc has to keep it while its
// sample format changes.
func (d *segmentDecoder) Reaim(target PCMFormat) (Decoder, error) {
	inner, ok := d.Decoder.(Reaimable)
	if !ok {
		return nil, fmt.Errorf("decode: this source cannot be served as %s", target.Format)
	}
	n, err := inner.Reaim(target)
	if err != nil {
		return nil, err
	}
	return &segmentDecoder{Decoder: n, start: d.start, end: d.end}, nil
}

// Format reports the inner decoder's contract, which is the one the window is measured in.
func (d *segmentDecoder) Bitstream() bool {
	b, ok := d.Decoder.(interface{ Bitstream() bool })
	return ok && b.Bitstream()
}

// Reaim re-aims a decoder at the terminal's PCM contract. ok is false when the decoder is a
// plain file decoder, which is the caller's signal to use the generic conversion it would have
// used before; err is set only when the source *is* a bitstream but the target is impossible.
func Reaim(d Decoder, target PCMFormat) (nd Decoder, ok bool, err error) {
	r, can := d.(Reaimable)
	if !can {
		return nil, false, nil
	}
	n, err := r.Reaim(target)
	if err != nil {
		return nil, true, err
	}
	return n, true, nil
}

// SeekSample moves the window's read head to a position inside the window.
//
// Without this, a seek asked of a segmented track has no way to reach the inner
// decoder: the streamer only looks for SeekSample on the Decoder it was handed, finds
// none, and reads-and-discards its way there — which for a DTS disc means decoding
// minutes of audio to move two minutes along. Forward motion is answered the same way
// the first read was (native seek when the source has one, discarding when it does
// not); a backward move on a source that cannot rewind is reported rather than
// silently played from wherever the pipe happened to be.
func (d *segmentDecoder) SeekSample(target uint64) error {
	bpf := uint64(d.Format().BytesPerFrame())
	if bpf == 0 {
		return fmt.Errorf("decode: invalid frame size")
	}
	window := d.end - d.start
	if target > window {
		target = window
	}
	sk, seekable := d.Decoder.(interface{ SeekSample(uint64) error })
	if !d.skipped {
		// Nothing has been consumed: the source still sits at the head of the file, so the
		// window's own offset has to be crossed together with the seek target.
		d.skipped, d.produced = true, target
		if seekable {
			return sk.SeekSample(d.start + target)
		}
		_, err := io.CopyN(io.Discard, d.Decoder, int64((d.start+target)*uint64(bpf)))
		if err == io.EOF {
			return nil
		}
		return err
	}
	at := d.start + d.produced
	want := d.start + target
	if want == at {
		return nil
	}
	if want > at && !seekable {
		d.produced = target
		_, err := io.CopyN(io.Discard, d.Decoder, int64((want-at)*uint64(bpf)))
		if err == io.EOF {
			return nil
		}
		return err
	}
	if !seekable {
		return fmt.Errorf("decode: cannot rewind this stream to sample %d", want)
	}
	if err := sk.SeekSample(want); err != nil {
		return err
	}
	d.produced = target
	return nil
}

func (d *segmentDecoder) Read(p []byte) (int, error) {
	bpf := uint64(d.Format().BytesPerFrame())
	if bpf == 0 {
		return 0, fmt.Errorf("decode: invalid frame size")
	}
	if !d.skipped {
		var err error
		if sk, ok := d.Decoder.(interface{ SeekSample(uint64) error }); ok {
			err = sk.SeekSample(d.start)
		} else {
			_, err = io.CopyN(io.Discard, d.Decoder, int64(d.start*bpf))
		}
		if err != nil {
			return 0, err
		}
		d.skipped = true
	}
	window := d.end - d.start
	if d.produced >= window {
		return 0, io.EOF
	}
	if remain := (window - d.produced) * bpf; uint64(len(p)) > remain {
		p = p[:remain]
	}
	n, err := d.Decoder.Read(p)
	d.produced += uint64(n) / bpf
	return n, err
}
