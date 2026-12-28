package player

// AAudio's PCM format enum mirrored as plain ints so the negotiation rule stays
// testable on the build host: the CGO bindings are android-only. These values
// are Android's ABI, not Go's choice, and TestAAudioFormatConstsMirrorsABI
// re-checks them against the header on the device build.
const (
	aaudioFormatUnspecified = 0
	aaudioFormatInt16       = 1
	aaudioFormatFloat       = 2
	aaudioFormatInt24       = 3
	aaudioFormatInt32       = 4
)

// aaudioBufferCapacityFrames is the hardware ring depth (in frames) to request
// when opening a stream that will run at `rate`; rate 0 means the native device
// clock, unknown until the stream opens. One second absorbs Wi-Fi and scheduler
// jitter on top of the server's 600ms pace cap; the unknown native rate gets the
// same 48kHz-worth of frames, which is ~1s at the common clock rates and — since
// AAudio clamps large requests up to its own maximum rather than failing — still
// far deeper than the one-HAL-period default a direct USB output opens with.
func aaudioBufferCapacityFrames(rate int) int {
	const minimum = 48000
	if rate < minimum {
		return minimum
	}
	return rate
}

// streamFormatAcceptable reports whether a stream that came back as `actual`
// when the builder asked for `requested` can be fed the buffer Write() built.
//
// Write() counts frames with the source's own width, so a stream of any other
// width consumes the PCM byte stream out of step: a 24-bit source on a 16-bit
// stream plays 1.5x fast and thin, and a stream wider than the source reads
// past the end of the Go buffer. PCM_FLOAT is the one substitution the write
// path converts for (aaudioPlayer.floatOut), so it is the only one accepted.
func streamFormatAcceptable(requested, actual int) bool {
	return actual == requested || actual == aaudioFormatFloat
}
