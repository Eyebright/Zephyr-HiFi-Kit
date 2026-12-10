package zatserver

import (
	"testing"

	"hifihub/server/internal/decode"
	"hifihub/zat"
)

// TestConvertedWindowCarriesCueBounds is the plumbing half of "a converted CUE track stops
// where the cue sheet says". Every conversion path used to receive the track's duration but
// not its position in the source, so an ffmpeg conversion of one song out of a whole-disc
// image streamed the image: the terminal was told four minutes, the decoder produced sixty-one,
// and the overrun landed as the next track's opening bars.
func TestConvertedWindowCarriesCueBounds(t *testing.T) {
	old := openFFmpegWindow
	defer func() { openFFmpegWindow = old }()
	var gotPath string
	var gotStart, gotEnd uint64
	var gotRate, gotChannels int
	openFFmpegWindow = func(path string, format zat.Format, rate, channels int, start, end uint64, durationMS int) (decode.Decoder, error) {
		gotPath, gotStart, gotEnd = path, start, end
		gotRate, gotChannels = rate, channels
		return &fakePCMDecoder{format: decode.PCMFormat{Format: format, Rate: rate, Channels: channels},
			total: uint64(end-start)}, nil
	}
	dec, err := openConvertedWindow("/music/CDImage.wav", zat.S24LE, 44100, 2, 11700024, 22127616, 236000)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/music/CDImage.wav" || gotStart != 11700024 || gotEnd != 22127616 {
		t.Fatalf("window = %q %d-%d, want the cue bounds handed down", gotPath, gotStart, gotEnd)
	}
	if gotRate != 44100 || gotChannels != 2 {
		t.Fatalf("conversion target = %d Hz / %d ch", gotRate, gotChannels)
	}
	if dec.TotalSamples() != 22127616-11700024 {
		t.Fatalf("total = %d, want the window length so the progress bar and end-of-track agree", dec.TotalSamples())
	}
}

// TestUnwindowedConversionStillUsesTheFallbackSeams keeps the change additive: the format
// negotiation tests stub openFallbackPCM/openFallbackPCMFormat, and a play with no cue window
// must still reach them rather than a new code path.
func TestUnwindowedConversionStillUsesTheFallbackSeams(t *testing.T) {
	oldPCM, oldFmt := openFallbackPCM, openFallbackPCMFormat
	defer func() { openFallbackPCM, openFallbackPCMFormat = oldPCM, oldFmt }()
	viaS24, viaFormat := false, false
	openFallbackPCM = func(path string, rate, channels, durationMS int) (decode.Decoder, error) {
		viaS24 = true
		return &fakePCMDecoder{format: decode.PCMFormat{Format: zat.S24LE, Rate: rate, Channels: channels}}, nil
	}
	openFallbackPCMFormat = func(path string, format zat.Format, rate, channels, durationMS int) (decode.Decoder, error) {
		viaFormat = true
		return &fakePCMDecoder{format: decode.PCMFormat{Format: format, Rate: rate, Channels: channels}}, nil
	}
	if _, err := openConvertedWindow("/music/a.wav", zat.S24LE, 44100, 2, 0, 0, 1000); err != nil {
		t.Fatal(err)
	}
	if !viaS24 {
		t.Error("an unwindowed S24 conversion must keep going through openFallbackPCM")
	}
	if _, err := openConvertedWindow("/music/a.wav", zat.S32LE, 88200, 2, 0, 0, 1000); err != nil {
		t.Fatal(err)
	}
	if !viaFormat {
		t.Error("an unwindowed S32 conversion must keep going through openFallbackPCMFormat")
	}
}
