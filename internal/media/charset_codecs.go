package media

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

// legacyCodecs maps the encodings a music source can declare onto a decoder.
// GB18030 is used for the gbk/gb2312 setting because it is a superset and reads
// the four-byte sequences that plain GBK tables refuse.
var legacyCodecs = map[string]encoding.Encoding{
	EncodingGBK:      simplifiedchinese.GB18030,
	EncodingBig5:     traditionalchinese.Big5,
	EncodingShiftJIS: japanese.ShiftJIS,
	EncodingCP1251:   charmap.Windows1251,
}

// decodeWithEncoding converts bytes that are known not to be UTF-8. A sequence
// the codepage cannot read is reported as a failure rather than decoded into
// U+FFFD: the candidates in autoDecode are scored against each other, and
// substituted garbage would score as a partially correct answer and win.
func decodeWithEncoding(b []byte, enc string) (string, bool) {
	if enc == EncodingUTF8 || enc == EncodingAuto || enc == "" {
		if utf8.Valid(b) {
			return string(b), true
		}
		return "", false
	}
	codec, ok := legacyCodecs[enc]
	if !ok || len(b) == 0 {
		return "", false
	}
	out, _, err := transform.Bytes(codec.NewDecoder(), b)
	if err != nil || !utf8.Valid(out) || strings.ContainsRune(string(out), utf8.RuneError) {
		return "", false
	}
	return string(out), true
}
