package media

import (
	"bytes"
	"encoding/binary"
	"testing"
	"unicode/utf16"
)

func TestDecodeCueTextUTF16(t *testing.T) {
	text := "REM DATE 1999\nFILE \"image.wav\" WAVE\nTRACK 01 AUDIO\nTITLE \"摇篮曲\"\nINDEX 01 00:00:00\n"
	data := []byte{0xff, 0xfe}
	for _, u := range utf16.Encode([]rune(text)) {
		data = binary.LittleEndian.AppendUint16(data, u)
	}
	sheet, err := ParseCue(decodeCueText(data, EncodingAuto))
	if err != nil || sheet.Year != 1999 {
		t.Fatalf("utf-16 cue = %+v, %v", sheet, err)
	}
	if got := sheet.Files[0].Tracks[0].Title; got != "摇篮曲" {
		t.Fatalf("utf-16 title = %q", got)
	}
}

func TestDecodeCueTextDecodesPerLine(t *testing.T) {
	if _, ok := decodeWithEncoding([]byte{0xb1, 0xb1, 0xb7, 0xe7}, EncodingGBK); !ok {
		t.Skip("legacy code-page transcoding is unavailable on this platform")
	}
	// One unreadable comment byte must not push the whole release onto the
	// wrong codepage: a line-based decode keeps the ASCII keywords parseable
	// and still reads the GBK title.
	var data bytes.Buffer
	data.WriteString("REM GENRE \xff\xfe\xfd Pop\n")
	data.WriteString("FILE \"image.wav\" WAVE\nTRACK 01 AUDIO\nTITLE \"")
	data.Write([]byte{0xb1, 0xb1, 0xb7, 0xe7}) // GBK 北风
	data.WriteString("\"\nINDEX 01 00:00:00\n")
	sheet, err := ParseCue(decodeCueText(data.Bytes(), EncodingAuto))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(sheet.Files) != 1 || len(sheet.Files[0].Tracks) != 1 {
		t.Fatalf("sheet = %+v", sheet)
	}
	if got := sheet.Files[0].Tracks[0].Title; got != "北风" {
		t.Fatalf("title = %q, want 北风", got)
	}
}

func TestParseCueTracksAndMetadata(t *testing.T) {
	text := "\uFEFFREM GENRE \"Jazz\"\nREM DATE 1999\nPERFORMER \"Album Artist\"\nTITLE \"Album Title\"\n" +
		"FILE \"album image.wav\" WAVE\n" +
		"  TRACK 01 AUDIO\n    TITLE \"First Live Song\"\n    INDEX 01 00:00:00\n" +
		"  TRACK 02 AUDIO\n    TITLE \"Second\"\n    PERFORMER \"Guest\"\n    INDEX 01 00:02:37\n"
	sheet, err := ParseCue(text)
	if err != nil {
		t.Fatal(err)
	}
	if sheet.Album != "Album Title" || sheet.Performer != "Album Artist" || sheet.Genre != "Jazz" || sheet.Year != 1999 {
		t.Fatalf("sheet = %+v", sheet)
	}
	if len(sheet.Files) != 1 || sheet.Files[0].Name != "album image.wav" {
		t.Fatalf("files = %+v", sheet.Files)
	}
	tracks := sheet.Files[0].Tracks
	if len(tracks) != 2 || tracks[0].Number != 1 || tracks[1].Number != 2 {
		t.Fatalf("tracks = %+v", tracks)
	}
	if tracks[0].Title != "First Live Song" || tracks[0].StartFrames != 0 {
		t.Fatalf("track1 = %+v", tracks[0])
	}
	// 00:02:37 = 2*75 + 37 frames.
	if tracks[1].StartFrames != 187 || tracks[1].Performer != "Guest" {
		t.Fatalf("track2 = %+v", tracks[1])
	}
	if FramesToSamples(75, 44100) != 44100 || FramesToSamples(0, 44100) != 0 {
		t.Fatal("frame conversion")
	}
}

func TestParseCueRejectsEmptySheet(t *testing.T) {
	if _, err := ParseCue("TITLE \"no tracks\"\n"); err != ErrInvalidCue {
		t.Fatalf("err = %v", err)
	}
}
