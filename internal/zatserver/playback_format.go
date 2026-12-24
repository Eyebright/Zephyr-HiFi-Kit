package zatserver

import (
	"sort"
	"strconv"

	"hifihub/server/internal/decode"
	"hifihub/zat"
)

var serverPCMRates = []int{44100, 48000, 88200, 96000, 176400, 192000, 352800, 384000, 705600, 768000}

// ErrDTSNoFFmpeg re-exports the decoder's missing-dependency sentinel. Playing a DTS
// disc has no pure-Go path in this build, so the operator has to be told to install
// something; the alias is what lets the API layer map it to a localisable code without
// importing internal/decode, which the request layer otherwise never touches.
var ErrDTSNoFFmpeg = decode.ErrNoFFmpeg

// advertisedCodecs is the codec set the server promises, in the HELLO_ACK caps
// and in the mDNS TXT record. One list so the two announcements cannot drift.
var advertisedCodecs = []string{"flac", "pcm_s16le", "pcm_s24le", "pcm_s32le"}

// AdvertisedCodecs returns a copy: callers publish the list and must not be able
// to mutate what later connections are told.
func AdvertisedCodecs() []string { return append([]string(nil), advertisedCodecs...) }

// ProtoVersion is the ZAT wire version this server speaks, as the discovery TXT
// `ver` field. PROTOCOL.md §4.
func ProtoVersion() string { return strconv.Itoa(int(zat.Version)) }

func availableRates(caps zat.Caps) []int {
	rates := append([]int(nil), caps.Rates...)
	if len(rates) == 0 {
		rates = append([]int(nil), serverPCMRates...)
	}
	seen := make(map[int]bool, len(rates))
	out := make([]int, 0, len(rates))
	for _, rate := range rates {
		if rate > 0 && !seen[rate] {
			seen[rate] = true
			out = append(out, rate)
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(out)))
	return out
}

func selectRate(rate int, caps zat.Caps) int {
	rates := availableRates(caps)
	if len(rates) == 0 || rate <= 0 {
		return rate
	}
	for _, candidate := range rates {
		if candidate <= rate {
			return candidate
		}
	}
	return rates[len(rates)-1]
}

func selectFormat(format zat.Format, caps zat.Caps) zat.Format {
	if len(caps.Formats) == 0 {
		if format.Valid() {
			return format
		}
		return zat.S24LE
	}
	for _, candidate := range caps.Formats {
		if candidate == format && candidate.Valid() {
			return candidate
		}
	}
	for _, candidate := range caps.Formats {
		if candidate == zat.S24LE {
			return candidate
		}
	}
	for _, candidate := range caps.Formats {
		if candidate.Valid() {
			return candidate
		}
	}
	return zat.S24LE
}

func selectChannels(channels int, caps zat.Caps) int {
	if channels <= 0 {
		channels = 2
	}
	if caps.MaxChannels > 0 && channels > caps.MaxChannels {
		return caps.MaxChannels
	}
	return channels
}

func negotiatePCM(format decode.PCMFormat, caps zat.Caps) decode.PCMFormat {
	return decode.PCMFormat{
		Format:   selectFormat(format.Format, caps),
		Rate:     selectRate(format.Rate, caps),
		Channels: selectChannels(format.Channels, caps),
	}
}

func pcmMatchesCaps(format decode.PCMFormat, caps zat.Caps) bool {
	if !format.Format.Valid() || format.Rate <= 0 || format.Channels <= 0 {
		return false
	}
	if caps.MaxChannels > 0 && format.Channels > caps.MaxChannels {
		return false
	}
	if len(caps.Formats) > 0 {
		found := false
		for _, candidate := range caps.Formats {
			if candidate == format.Format {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if len(caps.Rates) > 0 {
		found := false
		for _, candidate := range caps.Rates {
			if candidate == format.Rate {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func nextLowerRate(caps zat.Caps, current int) (int, bool) {
	for _, rate := range availableRates(caps) {
		if rate < current {
			return rate, true
		}
	}
	return 0, false
}

// openConvertedPCM converts a whole file (or a loopback stream URL, which is already
// one track) to the terminal's PCM.
func openConvertedPCM(path string, format zat.Format, rate, channels, durationMS int) (decode.Decoder, error) {
	return openConvertedWindow(path, format, rate, channels, 0, 0, durationMS)
}

// openConvertedWindow converts [start, end) samples of a local file, which is what a
// CUE virtual track is: the source is one image file and the track is a window in it.
// Without the window, an ffmpeg conversion of a CUE track streams the whole disc while
// the terminal is told the length of one song.
//
// It is a var so the format-negotiation tests can keep stubbing the two decode seams
// below; the no-window case still routes through them, and a windowed conversion is
// exercised against the real decoder boundary in internal/decode's own tests.
var openConvertedWindow = func(path string, format zat.Format, rate, channels int, start, end uint64, durationMS int) (decode.Decoder, error) {
	if start == 0 && end == 0 {
		if format == zat.S24LE {
			return openFallbackPCM(path, rate, channels, durationMS)
		}
		return openFallbackPCMFormat(path, format, rate, channels, durationMS)
	}
	return openFFmpegWindow(path, format, rate, channels, start, end, durationMS)
}

// openFFmpegWindow is the windowed conversion seam, kept separate from the two above
// because those are stubbed by capability-negotiation tests that predate CUE windows.
var openFFmpegWindow = decode.OpenFFmpegPCMWindow
