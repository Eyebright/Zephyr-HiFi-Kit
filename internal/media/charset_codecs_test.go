package media

import (
	"testing"
	"unicode/utf8"

	"golang.org/x/text/transform"
)

// The round trip goes through the same tables the decoder uses, so the fixture
// cannot drift onto a byte sequence the codepage does not define.
func TestLegacyCodepagesDecodeOnEveryPlatform(t *testing.T) {
	for _, tc := range []struct {
		enc, want string
	}{
		{EncodingGBK, "北风"},
		{EncodingGBK, "音𠀀"},
		{EncodingBig5, "台灣"},
		{EncodingShiftJIS, "音楽"},
		{EncodingCP1251, "Привет"},
	} {
		legacy, _, err := transform.String(legacyCodecs[tc.enc].NewEncoder(), tc.want)
		if err != nil {
			t.Fatalf("%s: encode %q: %v", tc.enc, tc.want, err)
		}
		if utf8.ValidString(legacy) {
			t.Fatalf("%s: fixture is already UTF-8, nothing was decoded", tc.enc)
		}
		got, ok := decodeWithEncoding([]byte(legacy), tc.enc)
		if !ok || got != tc.want {
			t.Fatalf("%s decode = %q, %v; want %q", tc.enc, got, ok, tc.want)
		}
	}
}

func TestLegacyDecodeRejectsBytesTheCodepageCannotRead(t *testing.T) {
	// A candidate that invents a character for an unmapped byte would be scored
	// against the codepage that reads the same bytes correctly, and win.
	if _, ok := decodeWithEncoding([]byte{0xff, 0xfe, 0xfd}, EncodingShiftJIS); ok {
		t.Fatal("unmapped Shift-JIS bytes accepted")
	}
}
