package media

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Range-only tag readers for the two container families whose tags this package
// otherwise reads through a filesystem path (audiometa): MP4/M4A (moov→udta→
// meta→ilst) and Ogg (the VorbisComment packet in the stream header). A remote
// source can answer positioned reads with HTTP Range requests, so both parsers
// here work on an io.ReaderAt and stop after the metadata: describing one Baidu
// track costs a handful of byte windows instead of the whole-file download the
// ErrLocalFileRequired path forces. The 2026-12 production hang (an unbounded
// materialise of MP4 files) is what made this fallback-first ordering urgent.
//
// What these parsers deliberately do NOT do: pictures (covr/METADATA_BLOCK
// picture segments are skipped), encryption boxes, chained Ogg streams beyond
// the first logical stream, and FLAC-in-Ogg (its mapping header differs; the
// caller falls back to materialisation for anything rejected here).

const (
	// rangeChunk is one fetch of the windowed ReaderAt below. 64 KiB matches the
	// probe's head read and covers a whole moov walk of typical files in one or
	// two requests.
	rangeChunk = 64 << 10
	// rangeFetchBudget caps the bytes ONE tag parse may pull through ReadAt.
	// Metadata lives at the file head and in moov/ilst; anything above this is a
	// pathological file (multi-megabyte embedded art in ilst, a moov of thousands
	// of atoms) and the caller falls back instead of turning a tag read into a
	// download — the same principle as maxRemoteTagFetch one layer up.
	rangeFetchBudget = 8 << 20
	// rangeMaxAtoms bounds one atom-walk level so a corrupt size field cannot
	// spin the loop.
	rangeMaxAtoms = 4096
	// rangeMaxOggScan bounds how far into the stream the packet reassembly walks
	// looking for the comment header (it is packet #2 by spec, but a large
	// identification packet or a padded BOS page pushes it back).
	rangeMaxOggScan = 4 << 20
	// rangeOggTail is the window searched backwards for the last page's
	// granule position, which is the stream's duration.
	rangeOggTail = 128 << 10
)

// errRangeBudget means the parse hit rangeFetchBudget; callers treat it like any
// other parse failure and fall back to a local-file read.
var errRangeBudget = errors.New("media: range read budget exhausted")

// rangeBuf serves positioned reads out of one cached aligned window, so an atom
// walk that reads 8-byte headers back to back costs one fetch per 64 KiB of file
// instead of one per header. Only the most recent window is kept: the parsers
// are sequential walkers with at most one jump (to a moov at the end of the
// file, or to the Ogg tail), and a bigger cache would only hold bytes nobody
// asks for twice.
type rangeBuf struct {
	r       io.ReaderAt
	size    int64
	off     int64 // start of the cached window; -1 when nothing is cached
	buf     []byte
	window  int64 // valid bytes in buf
	fetched int64 // budget accounting: only actual fetches count
}

func newRangeBuf(r io.ReaderAt, size int64) *rangeBuf {
	return &rangeBuf{r: r, size: size, off: -1}
}

func (b *rangeBuf) fill(off int64) error {
	start := off &^ int64(rangeChunk-1)
	n := b.size - start
	if n > rangeChunk {
		n = rangeChunk
	}
	if b.fetched+n > rangeFetchBudget {
		return errRangeBudget
	}
	buf := make([]byte, n)
	got, err := b.r.ReadAt(buf, start)
	if err != nil {
		return err
	}
	if int64(got) < n {
		// An io.ReaderAt that short-reads without an error violates its
		// contract; treat it as a truncated source rather than parsing zeros.
		return io.ErrUnexpectedEOF
	}
	b.fetched += n
	b.buf, b.off, b.window = buf, start, n
	return nil
}

// read fills p from absolute offset off, or returns an error. Unlike io.ReaderAt
// implementations that may short-read at EOF, it treats a short source as
// io.ErrUnexpectedEOF: every parser here needs whole structures.
func (b *rangeBuf) read(p []byte, off int64) error {
	if len(p) == 0 {
		return nil
	}
	if off < 0 || int64(len(p)) > b.size-off {
		return io.ErrUnexpectedEOF
	}
	for len(p) > 0 {
		if b.off < 0 || off < b.off || off >= b.off+b.window {
			if err := b.fill(off); err != nil {
				return err
			}
		}
		n := copy(p, b.buf[off-b.off:b.window])
		p = p[n:]
		off += int64(n)
	}
	return nil
}

// slice reads n fresh bytes at off.
func (b *rangeBuf) slice(off, n int64) ([]byte, error) {
	if n <= 0 {
		return nil, nil
	}
	buf := make([]byte, n)
	if err := b.read(buf, off); err != nil {
		return nil, err
	}
	return buf, nil
}

// ReadTagsRange reads MP4-family and Ogg tags through positioned reads only, so
// a remote object served by HTTP Range never has to be downloaded to be
// described. It returns the tags and, when the container carries it, the
// duration in milliseconds (mvhd for MP4, the last page's granule position for
// Ogg) — the header probe of a remote file cannot see either.
//
// ErrLocalFileRequired is returned when the magic is not one of the two
// families handled here; any other error means the container could not be
// parsed within the range budget, and the caller decides whether a local-file
// read (materialisation) is worth it.
func ReadTagsRange(r io.ReaderAt, size int64, encoding string) (Tags, int, error) {
	if size <= 0 {
		return Tags{}, 0, errInvalidTags
	}
	b := newRangeBuf(r, size)
	var h [12]byte
	if err := b.read(h[:], 0); err != nil {
		return Tags{}, 0, err
	}
	if !needsAudioMeta(h[:]) {
		return Tags{}, 0, ErrLocalFileRequired
	}
	if string(h[:4]) == "OggS" {
		return readOggRangeTags(b, encoding)
	}
	return readMP4RangeTags(b, encoding)
}

// ---------------------------------------------------------------------------
// MP4 family: ftyp ... moov → (mvhd | udta → meta → ilst → items)
// ---------------------------------------------------------------------------

func readMP4RangeTags(b *rangeBuf, encoding string) (Tags, int, error) {
	var tags Tags
	durationMS := 0
	// Walk the top level for moov; it sits either before mdat (faststart) or at
	// the end of the file, and both are one header-read plus one window fetch.
	off := int64(0)
	for i := 0; off+8 <= b.size && i < rangeMaxAtoms; i++ {
		n, kind, hdrLen, err := mp4AtomHeader(b, off, b.size)
		if err != nil {
			return tags, durationMS, err
		}
		if kind == "moov" {
			if err := mp4Walk(b, off+hdrLen, off+n, encoding, &tags, &durationMS, 0); err != nil {
				return tags, durationMS, err
			}
			return tags, durationMS, nil
		}
		off += n
	}
	// No moov: the file is truncated or not really MP4; let the caller fall back.
	return tags, durationMS, errInvalidTags
}

// mp4AtomHeader reads one atom header at off and returns the atom's total size,
// its fourcc and the header length (8, or 16 with a 64-bit largesize). A size
// of 0 means "extends to limit".
func mp4AtomHeader(b *rangeBuf, off, limit int64) (size int64, kind string, hdrLen int64, err error) {
	var h [8]byte
	if err = b.read(h[:], off); err != nil {
		return 0, "", 0, errInvalidTags
	}
	size = int64(binary.BigEndian.Uint32(h[:4]))
	kind = string(h[4:8])
	hdrLen = 8
	switch {
	case size == 1:
		var large [8]byte
		if err = b.read(large[:], off+8); err != nil {
			return 0, "", 0, errInvalidTags
		}
		size = int64(binary.BigEndian.Uint64(large[:]))
		hdrLen = 16
	case size == 0:
		size = limit - off
	}
	if size < hdrLen || off+size > limit {
		return 0, "", 0, errInvalidTags
	}
	return size, kind, hdrLen, nil
}

// mp4Walk descends the metadata-bearing containers below moov. Only moov/udta/
// meta are entered (plus ilst, which is parsed whole): trak and its sample
// tables are the bulk of moov and carry nothing this library indexes.
func mp4Walk(b *rangeBuf, start, end int64, encoding string, tags *Tags, durationMS *int, depth int) error {
	if depth > 6 {
		return errInvalidTags
	}
	off := start
	for i := 0; off+8 <= end && i < rangeMaxAtoms; i++ {
		n, kind, hdrLen, err := mp4AtomHeader(b, off, end)
		if err != nil {
			return err
		}
		body, bodyEnd := off+hdrLen, off+n
		switch kind {
		case "mvhd":
			if ms, ok := mp4DurationMS(b, body, bodyEnd); ok && *durationMS == 0 {
				*durationMS = ms
			}
		case "moov", "udta": // trak holds sample tables only: skipped whole
			if err := mp4Walk(b, body, bodyEnd, encoding, tags, durationMS, depth+1); err != nil {
				return err
			}
		case "meta":
			// meta is a full box: 4 bytes of version/flags before its children.
			if bodyEnd-body < 4 {
				return errInvalidTags
			}
			if err := mp4Walk(b, body+4, bodyEnd, encoding, tags, durationMS, depth+1); err != nil {
				return err
			}
		case "ilst":
			if bodyEnd-body > rangeFetchBudget {
				return errRangeBudget
			}
			buf, err := b.slice(body, bodyEnd-body)
			if err != nil {
				return err
			}
			mp4ParseIlst(buf, encoding, tags)
		}
		off += n
	}
	return nil
}

// mp4DurationMS reads timescale/duration out of an mvhd body (version 0 and 1
// layouts differ in field widths).
func mp4DurationMS(b *rangeBuf, body, bodyEnd int64) (int, bool) {
	var v [1]byte
	if err := b.read(v[:], body); err != nil {
		return 0, false
	}
	var timescale, duration int64
	if v[0] == 1 {
		var f [12]byte
		if bodyEnd-body < 32 || b.read(f[:], body+20) != nil {
			return 0, false
		}
		timescale = int64(binary.BigEndian.Uint32(f[:4]))
		duration = int64(binary.BigEndian.Uint64(f[4:12]))
	} else {
		var f [8]byte
		if bodyEnd-body < 20 || b.read(f[:], body+12) != nil {
			return 0, false
		}
		timescale = int64(binary.BigEndian.Uint32(f[:4]))
		duration = int64(binary.BigEndian.Uint32(f[4:8]))
	}
	if timescale <= 0 || duration <= 0 {
		return 0, false
	}
	ms := duration * 1000 / timescale
	// A corrupt pair could compute centuries; anything past a day is not a track.
	if ms <= 0 || ms > 24*3600*1000 {
		return 0, false
	}
	return int(ms), true
}

// mp4ParseIlst parses the item list from an in-memory copy of the atom.
func mp4ParseIlst(body []byte, encoding string, tags *Tags) {
	off := 0
	for i := 0; off+8 <= len(body) && i < rangeMaxAtoms; i++ {
		n := int(binary.BigEndian.Uint32(body[off : off+4]))
		kind := string(body[off+4 : off+8])
		if n < 8 || off+n > len(body) {
			return
		}
		item := body[off+8 : off+n]
		if kind == "----" {
			mp4ParseFreeform(item, tags)
		} else {
			mp4ParseItem(kind, item, encoding, tags)
		}
		off += n
	}
}

// mp4ParseItem reads an item's data atoms and routes them to Tags.set under the
// same keys the other parsers use. Every data child is offered: multi-valued
// keys (GENRE, COMPOSER) accumulate, single-valued ones keep the first.
func mp4ParseItem(kind string, item []byte, encoding string, tags *Tags) {
	off := 0
	for off+16 <= len(item) {
		n := int(binary.BigEndian.Uint32(item[off : off+4]))
		ck := string(item[off+4 : off+8])
		if n < 16 || off+n > len(item) {
			return
		}
		if ck != "data" {
			off += n
			continue
		}
		val := item[off+16 : off+n] // past size+kind+typeflags(4)+locale(4)
		typeCode := int(binary.BigEndian.Uint32(item[off+8:off+12]) & 0x00FFFFFF)
		switch kind {
		case "\xA9nam":
			tags.set("TITLE", mp4Text(val, typeCode, encoding))
		case "\xA9ART":
			tags.set("ARTIST", mp4Text(val, typeCode, encoding))
		case "\xA9alb":
			tags.set("ALBUM", mp4Text(val, typeCode, encoding))
		case "aART":
			tags.set("ALBUMARTIST", mp4Text(val, typeCode, encoding))
		case "\xA9wrt":
			tags.set("COMPOSER", mp4Text(val, typeCode, encoding))
		case "\xA9gen":
			tags.set("GENRE", mp4Text(val, typeCode, encoding))
		case "\xA9day":
			tags.set("DATE", mp4Text(val, typeCode, encoding))
		case "\xA9lyr":
			if s := mp4Text(val, typeCode, encoding); len(s) <= maxLyricsBytes {
				tags.setLyrics(s)
			}
		case "cpil":
			if len(val) >= 1 {
				if val[0] == 1 {
					tags.set("COMPILATION", "1")
				} else {
					tags.set("COMPILATION", "0")
				}
			}
		case "trkn":
			if len(val) >= 4 {
				if n := binary.BigEndian.Uint16(val[2:4]); n > 0 {
					tags.set("TRACKNUMBER", strconv.Itoa(int(n)))
				}
			}
		case "disk":
			if len(val) >= 4 {
				if n := binary.BigEndian.Uint16(val[2:4]); n > 0 {
					tags.set("DISCNUMBER", strconv.Itoa(int(n)))
				}
			}
		}
		off += n
	}
}

// mp4ParseFreeform handles the "----" item whose meaning lives in its mean/name
// children: the MusicBrainz identifiers Picard writes, and the odd iTunes-style
// COMPILATION. Unknown names are ignored, exactly like audiometa does.
func mp4ParseFreeform(item []byte, tags *Tags) {
	var mean, name, value string
	off := 0
	for off+16 <= len(item) {
		n := int(binary.BigEndian.Uint32(item[off : off+4]))
		ck := string(item[off+4 : off+8])
		if n < 16 || off+n > len(item) {
			return
		}
		switch ck {
		case "mean", "name":
			// Both are full boxes: 4 version/flags bytes, then UTF-8 text.
			s := string(item[off+12 : off+n])
			if ck == "mean" {
				mean = s
			} else {
				name = s
			}
		case "data":
			value = string(item[off+16 : off+n])
		}
		off += n
	}
	if value == "" {
		return
	}
	key := ""
	switch {
	case strings.EqualFold(mean, "com.apple.iTunes"):
		switch {
		case strings.EqualFold(name, "MusicBrainz Album Id"):
			key = "MUSICBRAINZ_ALBUMID"
		case strings.EqualFold(name, "MusicBrainz Release Group Id"):
			key = "MUSICBRAINZ_RELEASEGROUPID"
		case strings.EqualFold(name, "MusicBrainz Track Id"), strings.EqualFold(name, "MusicBrainz Recording Id"):
			key = "MUSICBRAINZ_TRACKID"
		case strings.EqualFold(name, "COMPILATION"):
			key = "COMPILATION"
		}
	}
	if key != "" {
		tags.set(key, value)
	}
}

// mp4Text decodes one data-atom payload: type 2 is UTF-16BE, everything else is
// treated as UTF-8 with the source's legacy-encoding fallback.
func mp4Text(val []byte, typeCode int, encoding string) string {
	if typeCode == 2 {
		u := make([]uint16, 0, len(val)/2)
		for i := 0; i+1 < len(val); i += 2 {
			u = append(u, binary.BigEndian.Uint16(val[i:i+2]))
		}
		return strings.TrimRight(string(utf16.Decode(u)), "\x00")
	}
	return decodeTagText(val, encoding)
}

// ---------------------------------------------------------------------------
// Ogg: pages → packets → Vorbis/Opus comment header
// ---------------------------------------------------------------------------

func readOggRangeTags(b *rangeBuf, encoding string) (Tags, int, error) {
	packets, err := oggHeaderPackets(b)
	if err != nil {
		return Tags{}, 0, err
	}
	ident, comment := packets[0], packets[1]
	switch {
	case len(ident) >= 16 && ident[0] == 0x01 && string(ident[1:7]) == "vorbis":
		if len(comment) < 8 || comment[0] != 0x03 || string(comment[1:7]) != "vorbis" {
			return Tags{}, 0, errInvalidTags
		}
		rate := int64(binary.LittleEndian.Uint32(ident[12:16]))
		tags, err := parseVorbisTags(comment[7:], encoding)
		if err != nil {
			return Tags{}, 0, err
		}
		if granule, ok := oggTailGranule(b); ok && rate > 0 {
			return tags, int(granule * 1000 / rate), nil
		}
		return tags, 0, nil
	case len(ident) >= 12 && string(ident[:8]) == "OpusHead":
		if len(comment) < 8 || string(comment[:8]) != "OpusTags" {
			return Tags{}, 0, errInvalidTags
		}
		tags, err := parseVorbisTags(comment[8:], encoding)
		if err != nil {
			return Tags{}, 0, err
		}
		// Opus granules are always 48 kHz PCM positions; the pre-skip is the
		// encoder padding the player trims, so the audible duration excludes it.
		preskip := int64(binary.LittleEndian.Uint16(ident[10:12]))
		if granule, ok := oggTailGranule(b); ok {
			if g := granule - preskip; g > 0 {
				return tags, int(g * 1000 / 48000), nil
			}
		}
		return tags, 0, nil
	default:
		// FLAC-in-Ogg or an unknown mapping: the path-based reader handles those.
		return Tags{}, 0, errInvalidTags
	}
}

// oggHeaderPackets reassembles the first two Ogg packets (identification and
// comment) from the page stream, following lacing continuations across pages.
func oggHeaderPackets(b *rangeBuf) ([][]byte, error) {
	var packets [][]byte
	var cur []byte
	off, scanned := int64(0), int64(0)
	for len(packets) < 2 && off < b.size && scanned < rangeMaxOggScan {
		var hdr [27]byte
		if err := b.read(hdr[:], off); err != nil {
			return nil, errInvalidTags
		}
		if string(hdr[:4]) != "OggS" {
			return nil, errInvalidTags
		}
		segCount := int(hdr[26])
		table, err := b.slice(off+27, int64(segCount))
		if err != nil {
			return nil, errInvalidTags
		}
		bodyLen := 0
		for _, l := range table {
			bodyLen += int(l)
		}
		bodyOff := off + 27 + int64(segCount)
		if bodyOff+int64(bodyLen) > b.size {
			return nil, errInvalidTags
		}
		body, err := b.slice(bodyOff, int64(bodyLen))
		if err != nil {
			return nil, err
		}
		pos := 0
		for _, l := range table {
			cur = append(cur, body[pos:pos+int(l)]...)
			pos += int(l)
			if l < 255 {
				packets = append(packets, cur)
				cur = nil
				if len(packets) == 2 {
					break
				}
			}
		}
		off = bodyOff + int64(bodyLen)
		scanned = off
	}
	if len(packets) < 2 {
		return nil, errInvalidTags
	}
	return packets, nil
}

// oggTailGranule finds the last complete page header in the file's tail window
// and returns its granule position, which for a finished stream is the total
// PCM sample count. Pages with granule -1 (0xFFFF…) are stream markers, not
// positions, and are skipped in the backward scan.
func oggTailGranule(b *rangeBuf) (int64, bool) {
	n := int64(rangeOggTail)
	if n > b.size {
		n = b.size
	}
	tail, err := b.slice(b.size-n, n)
	if err != nil {
		return 0, false
	}
	for i := len(tail) - 27; i >= 0; i-- {
		if string(tail[i:i+4]) != "OggS" {
			continue
		}
		g := int64(binary.LittleEndian.Uint64(tail[i+6 : i+14]))
		if g >= 0 && g != math.MaxInt64 {
			return g, true
		}
	}
	return 0, false
}
