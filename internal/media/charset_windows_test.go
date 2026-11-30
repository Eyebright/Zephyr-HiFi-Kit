//go:build windows

package media

import "testing"

func TestDecodeLegacyTagEncoding(t *testing.T) {
	gbk := []byte{0xD6, 0xD0, 0xCE, 0xC4, 0xB8, 0xE8, 0xC7, 0xFA} // 中文歌曲
	if got := decodeTagText(gbk, EncodingAuto); got != "中文歌曲" {
		t.Fatalf("auto GBK = %q", got)
	}
	if got := decodeTagText(gbk, EncodingGBK); got != "中文歌曲" {
		t.Fatalf("manual GBK = %q", got)
	}
	if got := decodeTagText([]byte("纯正 UTF-8"), EncodingGBK); got != "纯正 UTF-8" {
		t.Fatalf("valid UTF-8 must not be converted: %q", got)
	}
}

// TestAutoDecodePrefersCJKCodec covers tags taken from WAV+CUE releases whose
// RIFF INFO text is GBK. Read as CP932 or CP1251 the same bytes turn into
// half-width katakana or Cyrillic welded onto Latin letters, and a scorer that
// rewarded raw character count always chose the wrong codepage.
func TestAutoDecodePrefersCJKCodec(t *testing.T) {
	samples := []struct {
		name string
		raw  []byte
		want string
	}{
		{"shen hen", []byte{0xC9, 0xCB, 0xBA, 0xDB}, "伤痕"},
		{"yong qing", []byte{0xD3, 0xC3, 0xC7, 0xE9, 0x48, 0x51, 0xA2, 0xF2}, "用情HQⅡ"},
		{"tian ruo you qing", []byte{0xCC, 0xEC, 0xC8, 0xF4, 0xD3, 0xD0, 0xC7, 0xE9}, "天若有情"},
		{"zhong wen ge qu", []byte{0xD6, 0xD0, 0xCE, 0xC4, 0xB8, 0xE8, 0xC7, 0xFA}, "中文歌曲"},
	}
	for _, s := range samples {
		if got := decodeTagText(s.raw, EncodingAuto); got != s.want {
			t.Errorf("%s: auto decode = %q, want %q", s.name, got, s.want)
		}
	}
}
