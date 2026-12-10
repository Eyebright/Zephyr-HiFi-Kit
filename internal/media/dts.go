package media

import (
	"encoding/binary"
	"fmt"
	"math/bits"
)

// DTS-on-CD ("DTS CD", the disc the packaging calls DTS surround) rips as a plain WAV whose
// fmt chunk promises 44.1 kHz / 16 bit / stereo PCM — that lie is what lets any CD tool read
// the disc — while the data chunk carries a DTS bitstream instead of samples. Streaming that
// payload as PCM sends the bitstream to the DAC: a hiss or dead silence, and not one error in
// the log, because every layer above believes it is delivering ordinary PCM.
//
// The fmt chunk therefore cannot be trusted, and the payload has to speak. A byte-aligned
// search for the DTS sync word is not enough either: on the rips that matter here the stream
// is packed 14 bits per 16-bit word, so the sync never lands where a naive scan looks.
// Measured on a real disc (古璇《试音古璇》, CDImage.wav): the payload begins FF 1F 00 E8,
// whose little-endian words are 0x1FFF 0xE800, and taking the top fourteen bits of each word
// reconstructs a stream in which 0x7FFE8001 sits at bit offset 2 and repeats every 28672 bits
// — 2048 words, 4096 file bytes, exactly one 1024-block DTS frame at 44.1 kHz. Nothing in the
// raw or byte-swapped view produces that.
//
// So each plausible reconstruction is scanned at every bit offset, and a candidate has to
// survive two tests that music alone does not. The first is periodicity: DTS frames are fixed
// size, so the sync recurs at one constant distance, whereas audio that merely happens to
// contain the same 30 bits a few times shows scattered hits (over a megabyte of real PCM it
// does). The second is the frame header: every sync in the run must open a legal block count,
// and the parameter bits behind it must agree with the first frame's. Periodicity by itself is
// not enough, because loud heavily quantised PCM can repeat a 32-bit pattern at a fixed
// distance — but it cannot repeat forty bits of plausible frame parameters, and a real stream
// does it on every frame because its parameters genuinely do not change.

const (
	// dtsScanWindow bounds how much payload is inspected. The largest DTS frame in a CD or
	// 96/24 rip is 8 KiB, so 32 KiB still holds three syncs at the real spacing while staying
	// inside the 64 KiB ProbeFile reads even behind a chunky BWF header. A smaller window is
	// also the cheaper choice, because it leaves less room for a coincidence.
	dtsScanWindow = 32 * 1024
	// dtsMinHits is the number of syncs, at one constant distance, that counts as a stream.
	dtsMinHits = 3
	// dtsMaxHits caps collection: past this the answer is already obvious.
	dtsMaxHits = 96
	// dtsHeaderFrames is how many syncs of a candidate train get their frame header compared.
	// Every real frame carries one; three agreeing is already implausible for music.
	dtsHeaderFrames = 6
	// dtsCmpBits is the width of the parameter window compared between frames: the seven-bit
	// block count, five frame-size bits, six channel-mode bits, four sampling-frequency bits,
	// five bitrate bits and the fields that follow them. All of them are constant across the
	// frames of one stream and all of them are audio-shaped data in a false positive.
	dtsCmpBits = 34
	// dtsMaxDiff is how far one frame may drift from the first: CPF is a "these fields
	// changed" mask and the header carries parity bits, so a real stream is allowed to differ
	// in a bit or two while still describing the same format.
	dtsMaxDiff = 2
	// dtsMinGap/dtsMaxGap bound the distance between syncs, in bits of the scanned
	// reconstruction. Real DTS frames are 95..16383 bytes, which is 760..131064 bits of stream
	// and up to 149520 bits once a word view stretches it. The range is left slightly wider than
	// that, and far short of "anything": a small constant distance is a repeating waveform, not
	// a frame header, and a distance near the window size cannot be measured at all.
	dtsMinGap = 512
	dtsMaxGap = 1 << 18
)

const (
	dtsSync16     = 0x7FFE8001 // 16-bit packed DTS, 32 bits
	dtsSync16Bits = 32
	dtsSync14     = 0x1FFFE800 // 14-bit packed DTS, 30 bits
	dtsSync14Bits = 30
	// dtsScanMinByte is the least payload worth reading: below one DTS frame the run test
	// cannot be answered either way.
	dtsScanMinByte = 512
)

// detectDTS reports whether data holds a DTS bitstream rather than PCM samples. It reads only
// the bytes it is given, so the same call works on a local file head and on the 64 KiB a
// remote probe fetches for range identification.
func detectDTS(data []byte) bool {
	return dtsReason(data) != ""
}

// dtsReason names the view, spacing and header check that made the payload look like a
// bitstream, or returns an empty string. Kept separate from detectDTS because a wrong "dts"
// label costs a real PCM recording its native decode path, and explaining a positive is the only
// way to tell whether the rule needs another gate.
func dtsReason(data []byte) string {
	if len(data) > dtsScanWindow {
		data = data[:dtsScanWindow]
	}
	if len(data) < dtsScanMinByte {
		return ""
	}
	// The four views a DTS-CD image is actually found in: the payload as stored, the same
	// words byte-swapped, and the two 14-bit-per-word regroupings.
	names := []string{"raw", "swap16", "lo14", "hi14"}
	views := [][]byte{data, swapWAV16(data), pack14(data, false), pack14(data, true)}
	for i, s := range views {
		if r := dtsTrainInView(s, names[i]); r != "" {
			return r
		}
	}
	return ""
}

// dtsTrainInView scans one bitstream at every offset for either sync word and reports the run
// whose members all open a legal, mutually agreeing frame header. An empty string means no
// convincing stream.
func dtsTrainInView(b []byte, view string) string {
	n := len(b) * 8
	if n < dtsSync16Bits {
		return ""
	}
	var r16, r14 uint64
	var h16, h14 []int
	m16 := uint64(1)<<dtsSync16Bits - 1
	m14 := uint64(1)<<dtsSync14Bits - 1
	for i := 0; i < n; i++ {
		bit := uint64(b[i>>3]>>uint(7-i&7)) & 1
		r16 = (r16<<1 | bit) & m16
		r14 = (r14<<1 | bit) & m14
		// The 30-bit word is the 32-bit word without its last two bits, so a full sync also
		// completes the short one at the same position. Taking the wide match first keeps the
		// two lists from describing one hit twice.
		switch {
		case i >= dtsSync16Bits-1 && r16 == dtsSync16:
			if len(h16) < dtsMaxHits {
				h16 = append(h16, i-dtsSync16Bits+1)
			}
		case i >= dtsSync14Bits-1 && r14 == dtsSync14:
			if len(h14) < dtsMaxHits {
				h14 = append(h14, i-dtsSync14Bits+1)
			}
		}
	}
	for _, p := range []struct {
		name string
		hits []int
		bits int
	}{{"sync32", h16, dtsSync16Bits}, {"sync30", h14, dtsSync14Bits}} {
		off, end, gap, ok := dtsTrain(p.hits)
		if !ok {
			continue
		}
		checked, worst, nblks, ok := dtsCoreFrames(b, off, end, gap, p.bits)
		if !ok {
			continue
		}
		return fmt.Sprintf("%s/%s gap=%d off=%d shift=%d nblks=%d agree=%d/%d diff=%d",
			view, p.name, gap, off, off%8, nblks, checked+1, dtsHeaderFrames, worst)
	}
	return ""
}

// dtsTrain finds a run of at least dtsMinHits equally spaced entries and reports its first and
// last positions along with the spacing.
func dtsTrain(hits []int) (start, last, gap int, ok bool) {
	if len(hits) < dtsMinHits {
		return 0, 0, 0, false
	}
	run := 1 // gap and start are named results, so they begin at zero
	for i := 1; i < len(hits); i++ {
		if g := hits[i] - hits[i-1]; g == gap {
			run++
		} else {
			gap, run, start = g, 2, hits[i-1]
		}
		if run >= dtsMinHits && gap >= dtsMinGap && gap <= dtsMaxGap {
			return start, hits[i], gap, true
		}
	}
	return 0, 0, 0, false
}

// dtsCoreFrames reads the core frame header that follows every sync of a candidate train and
// reports how many frames agreed with the first one, the widest disagreement seen, and the block
// count the first frame declares.
//
// Layout (ETSI TS 102 114 §5.2), MSB first after the sync word: FTYPE(1) SHORT(1) CPF(4)
// NBLKS(7) FSIZE(5) AMODE(6) SFREQ(4) RATE(5). The comparison window therefore starts six bits
// past the sync, at NBLKS, whatever length sync matched: the short sync is the long one with its
// two trailing bits taken out of the frame, not a field inserted before them.
func dtsCoreFrames(b []byte, first, last, gap, syncBits int) (checked, worst, nblks int, ok bool) {
	base := first + syncBits + 6
	if base+dtsCmpBits > len(b)*8 {
		return 0, 0, 0, false
	}
	ref := dtsBits(b, base, dtsCmpBits)
	// NBLKS is not a sample count but the code for one, and it is the field with the shortest
	// legal list, which is what makes the header worth reading at all.
	nblks = int(ref >> (dtsCmpBits - 7))
	if !dtsValidNblks[nblks] {
		return 0, 0, nblks, false
	}
	for s := first + gap; s <= last && checked < dtsHeaderFrames; s += gap {
		p := s + syncBits + 6
		if p+dtsCmpBits > len(b)*8 {
			break
		}
		d := bits.OnesCount64(dtsBits(b, p, dtsCmpBits) ^ ref)
		if d > dtsMaxDiff {
			return checked, d, nblks, false
		}
		if d > worst {
			worst = d
		}
		checked++
	}
	return checked, worst, nblks, true
}

// dtsValidNblks is the set of block-count codes the format defines (ETSI TS 102 114 Table 5.4),
// for 96, 128, 256, 512, 1024, 2048 and 4096 blocks per subframe. A DTS CD at 44.1 kHz carries
// 1024, coded 31; the code, not the count, is what the seven bits hold.
var dtsValidNblks = map[int]bool{2: true, 3: true, 7: true, 15: true, 31: true, 63: true, 127: true}

// dtsBits reads n bits, MSB first, from bit offset off.
func dtsBits(b []byte, off, n int) uint64 {
	var v uint64
	for i := 0; i < n; i++ {
		j := off + i
		v = v<<1 | uint64(b[j>>3]>>uint(7-j&7))&1
	}
	return v
}

// swapWAV16 returns b with the bytes of every 16-bit word exchanged: the view a big-endian
// bitstream takes when a rip writes the words in the wrong order.
func swapWAV16(b []byte) []byte {
	out := make([]byte, len(b))
	for i := 0; i+1 < len(b); i += 2 {
		out[i], out[i+1] = b[i+1], b[i]
	}
	return out
}

// pack14 concatenates 14 bits of each little-endian 16-bit word — the top fourteen, or the low
// fourteen — which is how a DTS bitstream is stored when a ripper packs one frame into a
// 14-bit-per-sample container. The real rip measured above is the "high" form, and it carries
// two padding bits in front of the sync.
func pack14(b []byte, high bool) []byte {
	words := len(b) / 2
	out := make([]byte, words*14/8+1)
	pos := 0
	for w := 0; w < words; w++ {
		v := binary.LittleEndian.Uint16(b[w*2:])
		if high {
			v >>= 2
		} else {
			v &= 0x3FFF
		}
		for j := 13; j >= 0; j-- {
			if v&(1<<uint(j)) != 0 {
				out[pos>>3] |= 1 << uint(7-pos&7)
			}
			pos++
		}
	}
	return out
}
