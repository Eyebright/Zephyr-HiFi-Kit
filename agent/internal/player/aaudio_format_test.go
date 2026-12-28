package player

import "testing"

func TestAAudioBufferCapacityFrames(t *testing.T) {
	cases := []struct {
		rate int
		want int
	}{
		{0, 48000},     // native-clock rung: fixed ~1s floor
		{8000, 48000},  // tiny rates still get the floor
		{44100, 48000}, // 44.1k sources round up to the floor
		{48000, 48000},
		{96000, 96000},   // one second at the stream's own rate
		{768000, 768000}, // hi-res clock: AAudio clamps, never fails
		{-1, 48000},      // never non-positive: a 0 request would mean "unset"
	}
	for _, c := range cases {
		if got := aaudioBufferCapacityFrames(c.rate); got != c.want {
			t.Errorf("aaudioBufferCapacityFrames(%d) = %d, want %d", c.rate, got, c.want)
		}
	}
}

func TestStreamFormatAcceptable(t *testing.T) {
	cases := []struct {
		name      string
		requested int
		actual    int
		want      bool
	}{
		{"16-bit honored", aaudioFormatInt16, aaudioFormatInt16, true},
		{"24-bit honored", aaudioFormatInt24, aaudioFormatInt24, true},
		{"32-bit honored", aaudioFormatInt32, aaudioFormatInt32, true},
		{"float honored", aaudioFormatFloat, aaudioFormatFloat, true},
		// pcmToFloat converts this one, so it is the only substitution Write()'s
		// source-width frame count survives.
		{"integer request answered float", aaudioFormatInt24, aaudioFormatFloat, true},
		// The reported symptom: a shared 16-bit mixer under a packed-24 request
		// plays 1.5x fast and thin.
		{"24-bit request answered 16-bit", aaudioFormatInt24, aaudioFormatInt16, false},
		// Wider than the source means AAudio reads past the end of the Go buffer.
		{"24-bit request answered 32-bit", aaudioFormatInt24, aaudioFormatInt32, false},
		{"32-bit request answered 16-bit", aaudioFormatInt32, aaudioFormatInt16, false},
		{"16-bit request answered 24-bit", aaudioFormatInt16, aaudioFormatInt24, false},
		{"request answered unspecified", aaudioFormatInt16, aaudioFormatUnspecified, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := streamFormatAcceptable(c.requested, c.actual); got != c.want {
				t.Errorf("streamFormatAcceptable(%d, %d) = %v, want %v", c.requested, c.actual, got, c.want)
			}
		})
	}
}
