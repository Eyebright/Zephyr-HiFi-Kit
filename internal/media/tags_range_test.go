package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
	"unicode/utf16"
)

// countingReaderAt records how many bytes a parser actually pulls, so the tests
// can prove a Range-only read stays a Range-only read: a moov at the end of a
// multi-megabyte file must be reachable without touching the mdat.
type countingReaderAt struct {
	data  []byte
	calls int
	bytes int
}

func (c *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	c.calls++
	c.bytes += len(p)
	return bytes.NewReader(c.data).ReadAt(p, off)
}

// mvhdAtom builds a version-0 movie header: timescale/duration only, the fields
// the range parser reads.
func mvhdAtom(timescale, duration uint32) []byte {
	var body []byte
	body = append(body, 0, 0, 0, 0)               // version + flags
	body = binary.BigEndian.AppendUint32(body, 0) // creation time
	body = binary.BigEndian.AppendUint32(body, 0) // modification time
	body = binary.BigEndian.AppendUint32(body, timescale)
	body = binary.BigEndian.AppendUint32(body, duration)
	return mp4Atom("mvhd", body)
}

func mp4TextItems() [][]byte {
	textItem := func(id, value string) []byte { return mp4Atom(id, mp4Data(1, []byte(value))) }
	return [][]byte{
		textItem("\xa9nam", "标签标题"), textItem("\xa9ART", "表演者"), textItem("\xa9alb", "专辑"),
		textItem("aART", "专辑艺术家"), textItem("\xa9wrt", "作曲者"), textItem("\xa9day", "2020-05-06"),
		mp4Atom("\xa9gen", mp4Data(1, []byte("Jazz")), mp4Data(1, []byte("Rock"))),
		mp4Atom("trkn", mp4Data(0, []byte{0, 0, 0, 7, 0, 12, 0, 0})),
		mp4Atom("disk", mp4Data(0, []byte{0, 0, 0, 2, 0, 3, 0, 0})),
		mp4Atom("cpil", mp4Data(21, []byte{1})),
	}
}

func mp4FullTags() Tags {
	return Tags{
		Title: "标签标题", Artist: "表演者", Album: "专辑", Genre: "Jazz; Rock",
		AlbumArtist: "专辑艺术家", Composer: "作曲者", Year: 2020,
		DiscNumber: 2, TrackNumber: 7, Compilation: true,
	}
}

// TestReadTagsRangeMP4MoovFirst parses an iTunes-style M4A whose moov sits at
// the head, covering every item type the walker maps.
func TestReadTagsRangeMP4MoovFirst(t *testing.T) {
	ftyp := mp4Atom("ftyp", []byte("M4A "), []byte{0, 0, 0, 0}, []byte("M4A isom"))
	meta := mp4Atom("meta", []byte{0, 0, 0, 0}, mp4Atom("ilst", mp4TextItems()...))
	moov := mp4Atom("moov", mvhdAtom(1000, 215000), mp4Atom("udta", meta))
	data := append(ftyp, moov...)
	data = append(data, mp4Atom("mdat", make([]byte, 4096))...)

	tags, durMS, err := ReadTagsRange(bytes.NewReader(data), int64(len(data)), EncodingAuto)
	if err != nil {
		t.Fatalf("ReadTagsRange: %v", err)
	}
	if tags != mp4FullTags() {
		t.Fatalf("tags = %+v, want %+v", tags, mp4FullTags())
	}
	if durMS != 215000 {
		t.Fatalf("duration = %d ms, want 215000", durMS)
	}
}

// TestReadTagsRangeMP4MoovAtEndFetchesLittle is the efficiency contract: with a
// 2 MiB mdat before moov, the parse must jump over the audio data instead of
// streaming through it.
func TestReadTagsRangeMP4MoovAtEndFetchesLittle(t *testing.T) {
	ftyp := mp4Atom("ftyp", []byte("M4A "), []byte{0, 0, 0, 0}, []byte("M4A isom"))
	meta := mp4Atom("meta", []byte{0, 0, 0, 0}, mp4Atom("ilst", mp4TextItems()...))
	moov := mp4Atom("moov", mvhdAtom(44100, 9446400), mp4Atom("udta", meta))
	data := append(ftyp, mp4Atom("mdat", make([]byte, 2<<20))...)
	data = append(data, moov...)

	cr := &countingReaderAt{data: data}
	tags, durMS, err := ReadTagsRange(cr, int64(len(data)), EncodingAuto)
	if err != nil {
		t.Fatalf("ReadTagsRange: %v", err)
	}
	if tags != mp4FullTags() {
		t.Fatalf("tags = %+v, want %+v", tags, mp4FullTags())
	}
	if durMS != 214204 { // 9446400 samples at 44.1 kHz
		t.Fatalf("duration = %d ms, want 214204", durMS)
	}
	if cr.bytes >= 512<<10 {
		t.Fatalf("range parse fetched %d bytes in %d reads; want well under 512 KiB (mdat must be skipped)", cr.bytes, cr.calls)
	}
}

// TestReadTagsRangeMP4Freeform covers the "----" items Picard writes: the
// MusicBrainz identifiers and the freeform COMPILATION flag.
func TestReadTagsRangeMP4Freeform(t *testing.T) {
	freeform := func(name, value string) []byte {
		return mp4Atom("----",
			mp4Atom("mean", []byte{0, 0, 0, 0}, []byte("com.apple.iTunes")),
			mp4Atom("name", []byte{0, 0, 0, 0}, []byte(name)),
			mp4Data(1, []byte(value)))
	}
	ftyp := mp4Atom("ftyp", []byte("M4A "), []byte{0, 0, 0, 0}, []byte("M4A isom"))
	meta := mp4Atom("meta", []byte{0, 0, 0, 0}, mp4Atom("ilst",
		freeform("MusicBrainz Album Id", "6ba7b810-9dad-11d1-80b4-00c04fd430c8"),
		freeform("MusicBrainz Release Group Id", "6ba7b811-9dad-11d1-80b4-00c04fd430c8"),
		freeform("MusicBrainz Track Id", "6ba7b812-9dad-11d1-80b4-00c04fd430c8"),
		freeform("COMPILATION", "1"),
		mp4Atom("\xa9nam", mp4Data(1, []byte("自由格式"))),
	))
	data := append(ftyp, mp4Atom("moov", mp4Atom("udta", meta))...)

	tags, _, err := ReadTagsRange(bytes.NewReader(data), int64(len(data)), EncodingAuto)
	if err != nil {
		t.Fatalf("ReadTagsRange: %v", err)
	}
	if tags.Title != "自由格式" {
		t.Errorf("Title = %q", tags.Title)
	}
	if tags.MusicBrainzAlbumID != "6ba7b810-9dad-11d1-80b4-00c04fd430c8" {
		t.Errorf("MusicBrainzAlbumID = %q", tags.MusicBrainzAlbumID)
	}
	if tags.MusicBrainzReleaseGroupID != "6ba7b811-9dad-11d1-80b4-00c04fd430c8" {
		t.Errorf("MusicBrainzReleaseGroupID = %q", tags.MusicBrainzReleaseGroupID)
	}
	if tags.MusicBrainzRecordingID != "6ba7b812-9dad-11d1-80b4-00c04fd430c8" {
		t.Errorf("MusicBrainzRecordingID = %q", tags.MusicBrainzRecordingID)
	}
	if !tags.Compilation {
		t.Error("freeform COMPILATION=1 did not set the flag")
	}
}

// TestReadTagsRangeMP4UTF16 covers data atoms of type 2 (UTF-16BE), which
// iTunes writes for non-ASCII text on older versions.
func TestReadTagsRangeMP4UTF16(t *testing.T) {
	var be []byte
	for _, r := range utf16.Encode([]rune("标题歌曲")) {
		be = binary.BigEndian.AppendUint16(be, r)
	}
	ftyp := mp4Atom("ftyp", []byte("M4A "), []byte{0, 0, 0, 0}, []byte("M4A isom"))
	meta := mp4Atom("meta", []byte{0, 0, 0, 0}, mp4Atom("ilst", mp4Atom("\xa9nam", mp4Data(2, be))))
	data := append(ftyp, mp4Atom("moov", mp4Atom("udta", meta))...)

	tags, _, err := ReadTagsRange(bytes.NewReader(data), int64(len(data)), EncodingAuto)
	if err != nil {
		t.Fatalf("ReadTagsRange: %v", err)
	}
	if tags.Title != "标题歌曲" {
		t.Fatalf("Title = %q, want 标题歌曲", tags.Title)
	}
}

// TestReadTagsRangeMP4NoIlst proves a tags-less but structurally valid file is a
// success with empty tags (not a fallback trigger), while mvhd still yields the
// duration.
func TestReadTagsRangeMP4NoIlst(t *testing.T) {
	ftyp := mp4Atom("ftyp", []byte("M4A "), []byte{0, 0, 0, 0}, []byte("M4A isom"))
	data := append(ftyp, mp4Atom("moov", mvhdAtom(1000, 42000))...)

	tags, durMS, err := ReadTagsRange(bytes.NewReader(data), int64(len(data)), EncodingAuto)
	if err != nil {
		t.Fatalf("ReadTagsRange: %v", err)
	}
	if tags != (Tags{}) {
		t.Fatalf("tags = %+v, want empty", tags)
	}
	if durMS != 42000 {
		t.Fatalf("duration = %d ms, want 42000", durMS)
	}
}

// Ogg page helpers with explicit granule/lacing control — the shared oggPage in
// tags_test.go pins granule 0 and one packet per page, which cannot express the
// duration or cross-page-continuation cases.
func oggRawPage(granule int64, seq uint32, flags byte, table, body []byte) []byte {
	b := append([]byte("OggS"), 0, flags)
	b = binary.LittleEndian.AppendUint64(b, uint64(granule))
	b = binary.LittleEndian.AppendUint32(b, 1)   // serial
	b = binary.LittleEndian.AppendUint32(b, seq) // sequence
	b = binary.LittleEndian.AppendUint32(b, 0)   // crc (the parser does not check it)
	b = append(b, byte(len(table)))
	b = append(b, table...)
	return append(b, body...)
}

func oggLacing(packets ...[]byte) (table, body []byte) {
	for _, p := range packets {
		for n := len(p); n >= 255; n -= 255 {
			table = append(table, 255)
		}
		table = append(table, byte(len(p)%255))
		body = append(body, p...)
	}
	return
}

func vorbisIDPacket() []byte {
	id := append([]byte("\x01vorbis"), 0, 0, 0, 0, 2) // version 0, 2 channels
	id = binary.LittleEndian.AppendUint32(id, 44100)
	id = append(id, make([]byte, 12)...) // bitrates
	return append(id, 0x11, 1)
}

func opusIDPacket(preskip uint16) []byte {
	id := append([]byte("OpusHead"), 1, 2) // version 1, 2 channels
	id = binary.LittleEndian.AppendUint16(id, preskip)
	id = binary.LittleEndian.AppendUint32(id, 48000)
	id = binary.LittleEndian.AppendUint16(id, 0) // gain
	return append(id, 0)                         // mapping family
}

// TestReadTagsRangeOggVorbisDuration parses an Ogg Vorbis stream and reads the
// duration from the tail's granule position, skipping a final granule -1 marker
// page the way a real encoder leaves behind on some streams.
func TestReadTagsRangeOggVorbisDuration(t *testing.T) {
	comments := vorbisComments("TITLE=标签标题", "ARTIST=表演者", "ALBUM=专辑", "TRACKNUMBER=7/12", "DATE=2020-05-06")
	comment := append([]byte("\x03vorbis"), comments...)

	var data []byte
	tbl, body := oggLacing(vorbisIDPacket())
	data = append(data, oggRawPage(0, 0, 2, tbl, body)...) // BOS
	tbl, body = oggLacing(comment)
	data = append(data, oggRawPage(0, 1, 0, tbl, body)...)
	tbl, body = oggLacing(make([]byte, 200)) // one audio packet
	data = append(data, oggRawPage(441000, 2, 0, tbl, body)...)
	tbl, body = oggLacing(make([]byte, 10))
	data = append(data, oggRawPage(-1, 3, 4, tbl, body)...) // EOS marker, granule -1

	tags, durMS, err := ReadTagsRange(bytes.NewReader(data), int64(len(data)), EncodingAuto)
	if err != nil {
		t.Fatalf("ReadTagsRange: %v", err)
	}
	want := Tags{Title: "标签标题", Artist: "表演者", Album: "专辑", Year: 2020, TrackNumber: 7}
	if tags != want {
		t.Fatalf("tags = %+v, want %+v", tags, want)
	}
	if durMS != 10000 { // 441000 samples at 44.1 kHz, the -1 page skipped
		t.Fatalf("duration = %d ms, want 10000", durMS)
	}
}

// TestReadTagsRangeOggCommentSpansPages proves the packet reassembly follows a
// lacing continuation across a page boundary: page 1 ends on a full 255-byte
// segment (packet unfinished), page 2 carries the continuation flag and the
// terminating segment.
func TestReadTagsRangeOggCommentSpansPages(t *testing.T) {
	comment := append([]byte("\x03vorbis"), vorbisComments(
		"TITLE=跨页标题", "ARTIST=表演者",
		"COMMENT="+strings.Repeat("长", 100))...) // padding to cross a page boundary
	const split = 255
	if len(comment) <= split {
		t.Fatalf("test premise: comment packet is only %d bytes", len(comment))
	}

	var data []byte
	tbl, body := oggLacing(vorbisIDPacket())
	data = append(data, oggRawPage(0, 0, 2, tbl, body)...)
	// Page 1: one full 255 segment, no terminator — the packet continues.
	data = append(data, oggRawPage(0, 1, 0, []byte{255}, comment[:split])...)
	// Page 2: continuation flag, remainder with terminating segment.
	tbl, body = oggLacing(comment[split:])
	data = append(data, oggRawPage(0, 2, 1, tbl, body)...)
	tbl, body = oggLacing(make([]byte, 50))
	data = append(data, oggRawPage(88200, 3, 4, tbl, body)...)

	tags, durMS, err := ReadTagsRange(bytes.NewReader(data), int64(len(data)), EncodingAuto)
	if err != nil {
		t.Fatalf("ReadTagsRange: %v", err)
	}
	if tags.Title != "跨页标题" || tags.Artist != "表演者" {
		t.Fatalf("tags = %+v", tags)
	}
	if durMS != 2000 { // 88200 samples at 44.1 kHz
		t.Fatalf("duration = %d ms, want 2000", durMS)
	}
}

// TestReadTagsRangeOggOpus covers the Opus mapping, including the pre-skip
// subtraction from the 48 kHz granule clock.
func TestReadTagsRangeOggOpus(t *testing.T) {
	comment := append([]byte("OpusTags"), vorbisComments("TITLE=opus标题", "ALBUMARTIST=专辑艺术家")...)

	var data []byte
	tbl, body := oggLacing(opusIDPacket(312))
	data = append(data, oggRawPage(0, 0, 2, tbl, body)...)
	tbl, body = oggLacing(comment)
	data = append(data, oggRawPage(0, 1, 0, tbl, body)...)
	tbl, body = oggLacing(make([]byte, 100))
	data = append(data, oggRawPage(960000, 2, 4, tbl, body)...)

	tags, durMS, err := ReadTagsRange(bytes.NewReader(data), int64(len(data)), EncodingAuto)
	if err != nil {
		t.Fatalf("ReadTagsRange: %v", err)
	}
	if tags.Title != "opus标题" || tags.AlbumArtist != "专辑艺术家" {
		t.Fatalf("tags = %+v", tags)
	}
	want := (960000 - 312) * 1000 / 48000
	if durMS != want {
		t.Fatalf("duration = %d ms, want %d", durMS, want)
	}
}

// TestReadTagsRangeRejects collects the shapes that must produce an error (so
// the caller falls back to materialisation) or ErrLocalFileRequired (so the
// caller never enters this path at all).
func TestReadTagsRangeRejects(t *testing.T) {
	flac := append([]byte("fLaC"), make([]byte, 60)...)
	truncatedMP4 := taggedMP4(mp4Atom("\xa9nam", mp4Data(1, []byte("标题"))))
	truncatedMP4 = truncatedMP4[:len(truncatedMP4)-12] // cut inside ilst

	oggGarbage := append([]byte{}, oggPage(vorbisIDPacket())...)
	oggGarbage = append(oggGarbage, []byte("OggS\x00\x00broken-page")...)
	oggGarbage = append(oggGarbage, make([]byte, 64)...)

	flacInOgg := append([]byte("OggS"), make([]byte, 200)...) // not Vorbis/Opus packets

	for _, tc := range []struct {
		name    string
		data    []byte
		size    int64
		wantErr error
	}{
		{"zero size", flac, 0, nil},
		{"negative size", flac, -1, nil},
		{"flac magic", flac, int64(len(flac)), ErrLocalFileRequired},
		{"truncated mp4", truncatedMP4, int64(len(truncatedMP4)), nil},
		{"ogg garbage page", oggGarbage, int64(len(oggGarbage)), nil},
		{"ogg unknown codec", flacInOgg, int64(len(flacInOgg)), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ReadTagsRange(bytes.NewReader(tc.data), tc.size, EncodingAuto)
			if err == nil {
				t.Fatal("want an error, got nil")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil && errors.Is(err, ErrLocalFileRequired) {
				t.Fatalf("err = %v, want a parse failure, not ErrLocalFileRequired", err)
			}
		})
	}
}

// TestReadTagsRangeShortReadsFailCleanly proves a ReaderAt that short-reads
// (a truncated remote body) yields an error instead of garbage or a hang.
func TestReadTagsRangeShortReadsFailCleanly(t *testing.T) {
	data := taggedMP4(mp4Atom("\xa9nam", mp4Data(1, []byte("标题"))))
	short := &shortReaderAt{data: data, limit: int64(len(data)) - 30}
	_, _, err := ReadTagsRange(short, int64(len(data)), EncodingAuto)
	if err == nil || errors.Is(err, ErrLocalFileRequired) {
		t.Fatalf("err = %v, want a parse failure", err)
	}
}

// shortReaderAt reports io.EOF past limit even though the declared size is
// larger — the shape of a truncated download.
type shortReaderAt struct {
	data  []byte
	limit int64
}

func (s *shortReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off >= s.limit {
		return 0, io.EOF
	}
	if off+int64(len(p)) > s.limit {
		p = p[:s.limit-off]
	}
	return bytes.NewReader(s.data).ReadAt(p, off)
}
