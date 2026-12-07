package media

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func testPNG(t *testing.T) []byte {
	t.Helper()
	return testPNGSize(t, 2)
}

func testPNGSize(t *testing.T, n int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, n, n))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func synchsafe(n int) []byte {
	return []byte{byte(n >> 21 & 0x7f), byte(n >> 14 & 0x7f), byte(n >> 7 & 0x7f), byte(n & 0x7f)}
}

func apicFrame(mime string, typ byte, img []byte) []byte {
	payload := append([]byte{0}, mime...)
	payload = append(payload, 0, typ)
	payload = append(payload, "desc"...)
	payload = append(payload, 0)
	payload = append(payload, img...)
	f := append([]byte("APIC"), byte(len(payload)>>24), byte(len(payload)>>16), byte(len(payload)>>8), byte(len(payload)))
	f = append(f, 0, 0)
	return append(f, payload...)
}

func id3Blob(frames ...[]byte) []byte {
	var body []byte
	for _, f := range frames {
		body = append(body, f...)
	}
	out := append([]byte("ID3"), 3, 0, 0)
	out = append(out, synchsafe(len(body))...)
	return append(out, body...)
}

func pictureBlock(typ int, mime string, img []byte) []byte {
	be32 := func(n int) []byte {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(n))
		return b[:]
	}
	out := be32(typ)
	out = append(out, be32(len(mime))...)
	out = append(out, mime...)
	out = append(out, be32(0)...)
	out = append(out, make([]byte, 16)...)
	out = append(out, be32(len(img))...)
	return append(out, img...)
}

func writeTemp(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func le64(n int64) []byte {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(n))
	return b[:]
}

func coverDSF(data []byte, pointer uint64) []byte {
	out := append([]byte("DSD "), le64(28)...)
	out = append(out, le64(int64(28+len(data)))...)
	out = append(out, make([]byte, 8)...)
	binary.LittleEndian.PutUint64(out[20:28], pointer)
	return append(out, data...)
}

func coverID3Chunk(id string, data []byte, order binary.ByteOrder, wide bool) []byte {
	headerSize := 8
	if wide {
		headerSize = 12
	}
	out := make([]byte, headerSize)
	copy(out, id)
	if wide {
		order.PutUint64(out[4:], uint64(len(data)))
	} else {
		order.PutUint32(out[4:], uint32(len(data)))
	}
	out = append(out, data...)
	if len(data)%2 != 0 {
		out = append(out, 0)
	}
	return out
}

func coverID3Container(container string, chunks ...[]byte) []byte {
	var out []byte
	switch container {
	case "wav":
		out = []byte("RIFF\x00\x00\x00\x00WAVE")
	case "aiff":
		out = []byte("FORM\x00\x00\x00\x00AIFF")
	case "dff":
		out = []byte("FRM8\x00\x00\x00\x00\x00\x00\x00\x00DSD ")
	}
	for _, chunk := range chunks {
		out = append(out, chunk...)
	}
	switch container {
	case "wav":
		binary.LittleEndian.PutUint32(out[4:8], uint32(len(out)-8))
	case "aiff":
		binary.BigEndian.PutUint32(out[4:8], uint32(len(out)-8))
	case "dff":
		binary.BigEndian.PutUint64(out[4:12], uint64(len(out)-12))
	}
	return out
}

func TestReadID3CoverContainers(t *testing.T) {
	img := testPNG(t)
	blob := id3Blob(apicFrame("image/png", 3, img))
	wav := coverID3Container("wav",
		coverID3Chunk("fmt ", make([]byte, 16), binary.LittleEndian, false),
		coverID3Chunk("data", make([]byte, 32), binary.LittleEndian, false),
		coverID3Chunk("JUNK", []byte{1, 2, 3}, binary.LittleEndian, false),
		coverID3Chunk("id3 ", blob, binary.LittleEndian, false))
	dff := coverID3Container("dff",
		coverID3Chunk("FVER", []byte{1, 5, 0, 0}, binary.BigEndian, true),
		coverID3Chunk("DSD ", []byte{1, 2, 3}, binary.BigEndian, true),
		coverID3Chunk("ID3 ", blob, binary.BigEndian, true))
	aiff := coverID3Container("aiff",
		coverID3Chunk("COMM", make([]byte, 18), binary.BigEndian, false),
		coverID3Chunk("NAME", []byte("odd"), binary.BigEndian, false),
		coverID3Chunk("ID3 ", blob, binary.BigEndian, false))
	cases := []struct {
		container string
		data      []byte
	}{
		{"mp3", blob},
		{"dsf", coverDSF(blob, 28)},
		{"wav", wav},
		{"dff", dff},
		{"aiff", aiff},
	}
	for _, c := range cases {
		t.Run(c.container, func(t *testing.T) {
			p := writeTemp(t, "t."+c.container, c.data)
			got, err := ReadEmbeddedCover(p, c.container)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got.Data, img) || got.MIME != "image/png" {
				t.Fatal("cover mismatch")
			}
		})
	}
}

func TestID3LocationDSF(t *testing.T) {
	for _, data := range [][]byte{{1}, {1, 0, 0, 0, 0, 0, 0, 0, 0, 0}} {
		dsf := coverDSF(data, 28)
		off, n, err := id3Location(bytes.NewReader(dsf), int64(len(dsf)))
		if err != nil || off != 28 || n != int64(len(data)) {
			t.Fatalf("payload %d: got (%d, %d, %v)", len(data), off, n, err)
		}
	}
	blob := id3Blob(apicFrame("image/png", 3, testPNG(t)))
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"no metadata", coverDSF(blob, 0)},
		{"header only", coverDSF(nil, 0)},
		{"pointer inside header", coverDSF(blob, 27)},
		{"pointer at EOF", coverDSF(blob, uint64(28+len(blob)))},
		{"pointer beyond EOF", coverDSF(blob, uint64(29+len(blob)))},
		{"pointer high bit", coverDSF(blob, 1<<63)},
		{"pointer overflow", coverDSF(blob, ^uint64(0))},
		{"short header", coverDSF(nil, 28)[:27]},
		{"short tag", coverDSF([]byte("ID3"), 28)},
		{"oversized tag", coverDSF(id3Blob(apicFrame("image/png", 3, testPNG(t)), make([]byte, maxTagBytes)), 28)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := writeTemp(t, "t.dsf", tc.data)
			if _, err := ReadEmbeddedCover(p, "dsf"); err != ErrNoCover {
				t.Fatalf("want ErrNoCover, got %v", err)
			}
		})
	}
}

func TestReadID3CoverChunkBounds(t *testing.T) {
	blob := id3Blob(apicFrame("image/png", 3, testPNG(t)))
	for _, container := range []string{"wav", "aiff", "dff"} {
		t.Run(container, func(t *testing.T) {
			var order binary.ByteOrder = binary.BigEndian
			if container == "wav" {
				order = binary.LittleEndian
			}
			wide := container == "dff"
			chunk := func(id string, data []byte) []byte {
				return coverID3Chunk(id, data, order, wide)
			}
			id3 := chunk("ID3 ", blob)
			headerSize := len(chunk("JUNK", nil))
			badSize := func(id string, n uint64) []byte {
				out := chunk(id, nil)
				if wide {
					order.PutUint64(out[4:], n)
				} else {
					order.PutUint32(out[4:], uint32(n))
				}
				return coverID3Container(container, out, id3)
			}
			shortForm := coverID3Container(container, id3)
			longForm := bytes.Clone(shortForm)
			if wide {
				order.PutUint64(shortForm[4:], 4)
				order.PutUint64(longForm[4:], ^uint64(0))
			} else {
				order.PutUint32(shortForm[4:], 4)
				order.PutUint32(longForm[4:], ^uint32(0))
			}
			for _, tc := range []struct {
				name string
				data []byte
			}{
				{"short form header", coverID3Container(container)[:11]},
				{"tag outside form", shortForm},
				{"form length overflow", longForm},
				{"short chunk header", coverID3Container(container, id3[:headerSize-1])},
				{"ID3 beyond EOF", badSize("ID3 ", 1<<32-1)},
				{"non-ID3 beyond EOF", badSize("JUNK", 1<<32-1)},
				{"ID3 length overflow", badSize("ID3 ", ^uint64(0))},
				{"non-ID3 length overflow", badSize("JUNK", ^uint64(0))},
				{"ID3 signed overflow", badSize("ID3 ", 1<<63-1)},
				{"non-ID3 high bit", badSize("JUNK", 1<<63|1<<32-1)},
				{"missing padding", coverID3Container(container, chunk("JUNK", []byte{1})[:headerSize+1])},
				{"oversized ID3", coverID3Container(container, chunk("ID3 ", append(bytes.Clone(blob), make([]byte, maxTagBytes)...)))},
				{"too many chunks", coverID3Container(container, bytes.Repeat(chunk("JUNK", nil), maxTagBlocks), id3)},
			} {
				t.Run(tc.name, func(t *testing.T) {
					p := writeTemp(t, "t."+container, tc.data)
					if _, err := ReadEmbeddedCover(p, container); err != ErrNoCover {
						t.Fatalf("want ErrNoCover, got %v", err)
					}
				})
			}
		})
	}
}

func TestReadID3CoverPrefersFront(t *testing.T) {
	other, front := testPNGSize(t, 3), testPNG(t)
	blob := id3Blob(apicFrame("image/png", 0, other), apicFrame("image/png", 3, front))
	p := writeTemp(t, "t.mp3", blob)
	got, err := ReadID3Cover(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Data, front) {
		t.Fatal("expected front cover (type 3)")
	}
}

func TestReadID3CoverV22PIC(t *testing.T) {
	img := testPNG(t)
	payload := append([]byte{0}, "PNG"...)
	payload = append(payload, 3)
	payload = append(payload, "d"...)
	payload = append(payload, 0)
	payload = append(payload, img...)
	frame := append([]byte("PIC"), byte(len(payload)>>16), byte(len(payload)>>8), byte(len(payload)))
	frame = append(frame, payload...)
	body := frame
	blob := append([]byte("ID3"), 2, 0, 0)
	blob = append(blob, synchsafe(len(body))...)
	blob = append(blob, body...)
	p := writeTemp(t, "t.mp3", blob)
	got, err := ReadID3Cover(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Data, img) {
		t.Fatal("v2.2 PIC cover mismatch")
	}
}

func coverMP4Atom(typ string, payload []byte) []byte {
	out := make([]byte, 4)
	binary.BigEndian.PutUint32(out, uint32(8+len(payload)))
	out = append(out, typ...)
	return append(out, payload...)
}

func TestReadMP4Cover(t *testing.T) {
	img := testPNG(t)
	data := make([]byte, 4)
	binary.BigEndian.PutUint32(data, 13)
	data = append(data, 0, 0, 0, 0)
	data = append(data, img...)
	covr := coverMP4Atom("covr", coverMP4Atom("data", data))
	ilst := coverMP4Atom("ilst", covr)
	meta := coverMP4Atom("meta", append([]byte{0, 0, 0, 0}, ilst...))
	moov := coverMP4Atom("moov", coverMP4Atom("udta", meta))
	file := append(coverMP4Atom("ftyp", []byte("M4A ")), moov...)
	p := writeTemp(t, "t.m4a", file)
	got, err := ReadEmbeddedCover(p, "m4a")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Data, img) {
		t.Fatal("m4a covr mismatch")
	}
}

func coverOggPage(packet []byte) []byte {
	var seg []byte
	n := len(packet)
	for n >= 255 {
		seg = append(seg, 255)
		n -= 255
	}
	seg = append(seg, byte(n))
	page := append([]byte("OggS"), 0, 0)
	page = append(page, make([]byte, 8)...)
	page = append(page, 1, 0, 0, 0)
	page = append(page, 0, 0, 0, 0)
	page = append(page, 0, 0, 0, 0)
	page = append(page, byte(len(seg)))
	page = append(page, seg...)
	return append(page, packet...)
}

func TestReadOggCover(t *testing.T) {
	img := testPNG(t)
	entry := "METADATA_BLOCK_PICTURE=" + base64.StdEncoding.EncodeToString(pictureBlock(3, "image/png", img))
	pkt := append([]byte("OpusTags"), 0, 0, 0, 0)
	pkt = append(pkt, 1, 0, 0, 0)
	pkt = append(pkt, byte(len(entry)), byte(len(entry)>>8), byte(len(entry)>>16), byte(len(entry)>>24))
	pkt = append(pkt, entry...)
	p := writeTemp(t, "t.opus", coverOggPage(pkt))
	got, err := ReadEmbeddedCover(p, "ogg")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Data, img) {
		t.Fatal("ogg picture mismatch")
	}
}

func TestReadAPECover(t *testing.T) {
	img := testPNG(t)
	val := append([]byte("cover.png"), 0)
	val = append(val, img...)
	key := append([]byte("Cover Art (Front)"), 0)
	item := make([]byte, 4)
	binary.LittleEndian.PutUint32(item, uint32(len(val)))
	item = append(item, 0, 0, 0, 0)
	item = append(item, key...)
	item = append(item, val...)
	footer := make([]byte, 32)
	copy(footer, "APETAGEX")
	binary.LittleEndian.PutUint32(footer[8:12], 2000)
	binary.LittleEndian.PutUint32(footer[12:16], uint32(len(item)+32))
	binary.LittleEndian.PutUint32(footer[16:20], 1)
	p := writeTemp(t, "t.ape", append(item, footer...))
	got, err := ReadEmbeddedCover(p, "ape")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Data, img) {
		t.Fatal("ape cover mismatch")
	}
}

func TestReadEmbeddedCoverNoArt(t *testing.T) {
	wav := append([]byte("RIFF"), 0, 0, 0, 0)
	wav = append(wav, "WAVEfmt "...)
	wav = append(wav, 16, 0, 0, 0)
	wav = append(wav, make([]byte, 16)...)
	binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
	for _, c := range []struct{ name, container string }{{"t.wav", "wav"}, {"t.mp3", "mp3"}, {"t.m4a", "m4a"}} {
		p := writeTemp(t, c.name, wav)
		if _, err := ReadEmbeddedCover(p, c.container); err != ErrNoCover {
			t.Fatalf("%s: want ErrNoCover, got %v", c.name, err)
		}
	}
}
