//go:build cgo && android

package player

import (
	"testing"

	"hifihub/zat"
)

// TestAAudioLoopback exercises the real AAudio bindings against the default
// output. It runs on an Android emulator/device in CI (CGO + NDK, API 26+).
// Exclusive sharing may be unavailable on the emulator; Open falls back to
// shared, so the test still validates the full open/write/drain/close path.
func TestAAudioLoopback(t *testing.T) {
	for _, format := range []zat.Format{zat.S16LE, zat.S24LE, zat.S32LE} {
		t.Run(string(format), func(t *testing.T) {
			p := New()
			if err := p.Open(format, 44100, 2, "default"); err != nil {
				t.Fatalf("open AAudio (%s): %v", format, err)
			}
			defer p.Close()
			ap, ok := p.(*aaudioPlayer)
			if !ok {
				t.Fatalf("player = %T, want *aaudioPlayer", p)
			}
			streamRate := ap.ActualSampleRate()
			if streamRate <= 0 {
				t.Fatal("AAudio reported no stream sample rate")
			}
			if streamRate != 44100 && ap.rs == nil {
				t.Fatalf("stream rate %d differs from source 44100 without a resampler", streamRate)
			}
			bpf := format.BytesPerSample() * 2
			pcm := make([]byte, 4800*bpf) // 100 ms of silence
			// Shared mode folds the system mixer gaps into getXRunCount, so the
			// absolute number is device-dependent; what must hold everywhere is
			// that the accumulated counter never walks backwards across a write.
			before := p.Underruns()
			if err := p.Write(pcm); err != nil {
				t.Fatalf("write: %v", err)
			}
			if err := p.Drain(); err != nil {
				t.Fatalf("drain: %v", err)
			}
			if after := p.Underruns(); after < before {
				t.Fatalf("xrun counter went backwards across a write: %d -> %d", before, after)
			}
			rp, ok := p.(ReactivatePlayer)
			if !ok {
				t.Fatalf("platform player %T does not implement Reactivate", p)
			}
			if err := rp.Reactivate(); err != nil {
				t.Fatalf("reactivate after drain: %v", err)
			}
			if err := p.Write(pcm); err != nil {
				t.Fatalf("write after reactivate: %v", err)
			}
		})
	}
}

func TestAAudioOpenBadFormat(t *testing.T) {
	p := New()
	if err := p.Open(zat.Format("bogus"), 48000, 2, "default"); err == nil {
		p.Close()
		t.Fatal("expected error opening an unsupported format")
	}
}

// TestAAudioFormatConstsMirrorABI ties the plain-int copies in aaudio_format.go
// to AAudio's header. streamFormatAcceptable compares a mirrored 4 against the
// value getFormat returns, so a drifted copy would silently reopen the very
// width-desync hole the check closes.
func TestAAudioFormatConstsMirrorABI(t *testing.T) {
	mirrors := map[string]int{
		"UNSPECIFIED":    aaudioFormatUnspecified,
		"PCM_I16":        aaudioFormatInt16,
		"PCM_I24_PACKED": aaudioFormatInt24,
		"PCM_I32":        aaudioFormatInt32,
		"PCM_FLOAT":      aaudioFormatFloat,
	}
	for name, abi := range aaudioFormatABI() {
		if abi != mirrors[name] {
			t.Errorf("AAUDIO_FORMAT_%s = %d, mirror says %d", name, abi, mirrors[name])
		}
	}
}
