package media

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/text/transform"
)

func TestDecodeCueTextUTF16(t *testing.T) {
	text := "REM DATE 1999\nFILE \"重逢.wav\" WAVE\nTRACK 01 AUDIO\nTITLE \"摇篮曲\"\nINDEX 01 00:02:37\n"
	for _, tc := range []struct {
		name  string
		bom   []byte
		order binary.AppendByteOrder
	}{
		{"little_endian", utf16LEBOM, binary.LittleEndian},
		{"big_endian", utf16BEBOM, binary.BigEndian},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := append([]byte(nil), tc.bom...)
			for _, u := range utf16.Encode([]rune(text)) {
				data = tc.order.AppendUint16(data, u)
			}
			for _, enc := range []string{EncodingAuto, EncodingUTF8, EncodingGBK} {
				decoded := decodeCueText(data, enc)
				if decoded != text {
					t.Fatalf("encoding %s: decoded = %q, want %q", enc, decoded, text)
				}
				sheet, err := ParseCue(decoded)
				if err != nil || sheet.Year != 1999 || len(sheet.Files) != 1 || len(sheet.Files[0].Tracks) != 1 {
					t.Fatalf("utf-16 cue = %+v, %v", sheet, err)
				}
				track := sheet.Files[0].Tracks[0]
				if sheet.Files[0].Name != "重逢.wav" || track.Title != "摇篮曲" || track.StartFrames != 187 {
					t.Fatalf("utf-16 cue = %+v", sheet)
				}
			}
		})
	}
}

func TestDecodeCueTextDecodesPerLine(t *testing.T) {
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

func TestDecodeCueTextPayloads(t *testing.T) {
	for _, tc := range []struct {
		name, codec, line string
	}{
		{"short_performer", EncodingGBK, " \tPERFORMER \"古漩\"\r"},
		{"album_hdcd", EncodingGBK, "  TITLE \"漩曲重逢 (HDCD)\""},
		{"short_title", EncodingGBK, "    TITLE \"重逢\""},
		{"long_ascii_suffix", EncodingGBK, "    TITLE \"漩曲重逢 (HDCD Original Master Recording 24bit 96kHz)\""},
		{"quoted_file", EncodingGBK, "  FILE \"重逢.wav\" WAVE\r"},
		{"unquoted_file", EncodingGBK, "\tfile 重逢.wav WAVE"},
		{"unquoted_title", EncodingGBK, "\ttitle 重逢\r"},
		{"genre", EncodingGBK, " \tREM GENRE \"古漩\""},
		{"russian_performer", EncodingCP1251, "  PERFORMER \"Привет\""},
		{"russian_title", EncodingCP1251, "    TITLE \"Привет мир (HDCD)\""},
		{"russian_file", EncodingCP1251, "FILE \"Привет.wav\" WAVE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, _, err := transform.String(legacyCodecs[tc.codec].NewEncoder(), tc.line)
			if err != nil {
				t.Fatal(err)
			}
			encodings := []string{tc.codec}
			// Short CP1251 words can also be valid GBK and require an explicit source setting.
			if tc.codec != EncodingCP1251 || tc.name == "russian_title" {
				encodings = append(encodings, EncodingAuto)
			}
			for _, enc := range encodings {
				t.Run(enc, func(t *testing.T) {
					if got := decodeCueText([]byte(data), enc); got != tc.line {
						t.Errorf("decoded line = %q, want %q", got, tc.line)
					}
				})
			}
		})
	}
}

func TestDecodeCueTextGBKMetadataWithDamagedREM(t *testing.T) {
	text := "REM DATE 1999\r\nPERFORMER \"古漩\"\r\nTITLE \"漩曲重逢 (HDCD)\"\r\n" +
		"FILE \"重逢.wav\" WAVE\r\n  TRACK 01 AUDIO\r\n    TITLE \"重逢\"\r\n" +
		"    PERFORMER \"古漩\"\r\n    INDEX 01 00:02:37\r\n"
	data, _, err := transform.String(legacyCodecs[EncodingGBK].NewEncoder(), text)
	if err != nil {
		t.Fatal(err)
	}
	for _, comment := range []string{"", "REM COMMENT \xff\xfe\xfd\r\n", "REM GENRE \xff\xfe\xfd Pop\r\n"} {
		for _, enc := range []string{EncodingAuto, EncodingGBK, "gb2312"} {
			sheet, err := ParseCue(decodeCueText([]byte(comment+data), enc))
			if err != nil {
				t.Fatalf("encoding %s, comment %q: %v", enc, comment, err)
			}
			if sheet.Album != "漩曲重逢 (HDCD)" || sheet.Performer != "古漩" || sheet.Year != 1999 {
				t.Errorf("encoding %s, comment %q: sheet = %+v", enc, comment, sheet)
			}
			if len(sheet.Files) != 1 || len(sheet.Files[0].Tracks) != 1 {
				t.Fatalf("sheet = %+v", sheet)
			}
			file := sheet.Files[0]
			track := file.Tracks[0]
			if file.Name != "重逢.wav" || track.Number != 1 || track.Title != "重逢" || track.Performer != "古漩" || track.StartFrames != 187 {
				t.Errorf("encoding %s, comment %q: file = %+v", enc, comment, file)
			}
		}
	}
}

func TestDecodeCueTextUTF8WithDamagedREM(t *testing.T) {
	text := "PERFORMER \"古漩\"\nTITLE \"漩曲重逢 (HDCD)\"\n" +
		"FILE \"重逢.wav\" WAVE\n  TRACK 01 AUDIO\n    TITLE \"重逢\"\n    INDEX 01 00:02:37\n"
	for _, bom := range []string{"", string(utf8BOM)} {
		for _, comment := range []string{"", "REM COMMENT \xff\xfe\xfd\n"} {
			for _, enc := range []string{EncodingAuto, EncodingUTF8, EncodingGBK, EncodingCP1251} {
				decoded := decodeCueText([]byte(bom+comment+text), enc)
				if !strings.HasSuffix(decoded, text) {
					t.Errorf("encoding %s, bom %q, comment %q: decoded = %q", enc, bom, comment, decoded)
				}
				sheet, err := ParseCue(decoded)
				if err != nil || sheet.Album != "漩曲重逢 (HDCD)" || sheet.Performer != "古漩" {
					t.Fatalf("sheet = %+v, %v", sheet, err)
				}
				if len(sheet.Files) != 1 || sheet.Files[0].Name != "重逢.wav" || len(sheet.Files[0].Tracks) != 1 || sheet.Files[0].Tracks[0].StartFrames != 187 {
					t.Fatalf("sheet = %+v", sheet)
				}
			}
		}
	}
}

func TestDecodeCueTextExplicitUTF8RejectsLegacyPayload(t *testing.T) {
	text := "FILE \"image.wav\" WAVE\n  TRACK 01 AUDIO\n    TITLE \"重逢\"\n    INDEX 01 00:02:37\n"
	data, _, err := transform.String(legacyCodecs[EncodingGBK].NewEncoder(), text)
	if err != nil {
		t.Fatal(err)
	}
	sheet, err := ParseCue(decodeCueText([]byte(data), EncodingUTF8))
	if err != nil || len(sheet.Files) != 1 || len(sheet.Files[0].Tracks) != 1 {
		t.Fatalf("sheet = %+v, %v", sheet, err)
	}
	track := sheet.Files[0].Tracks[0]
	if sheet.Files[0].Name != "image.wav" || track.Title != "" || track.StartFrames != 187 {
		t.Fatalf("sheet = %+v", sheet)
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
