package zatserver

import (
	"sort"
	"strconv"

	"hifihub/server/internal/decode"
	"hifihub/zat"
)

var serverPCMRates = []int{44100, 48000, 88200, 96000, 176400, 192000, 352800, 384000, 705600, 768000}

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

func openConvertedPCM(path string, format zat.Format, rate, channels, durationMS int) (decode.Decoder, error) {
	if format == zat.S24LE {
		return openFallbackPCM(path, rate, channels, durationMS)
	}
	return openFallbackPCMFormat(path, format, rate, channels, durationMS)
}
