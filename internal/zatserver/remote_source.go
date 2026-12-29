package zatserver

import (
	"fmt"
	"log/slog"

	"hifihub/server/internal/decode"
	"hifihub/server/internal/library"
	"hifihub/zat"
)

// ErrRemoteNoFFmpeg names the missing tool instead of the symptom. A WebDAV track has no
// file, and ffmpeg is the only decoder in this build that speaks HTTP and issues Range
// requests, so without it remote playback has no fallback at all: "install ffmpeg" is the
// fix, and "decode failed" would send the operator looking at the NAS.
var ErrRemoteNoFFmpeg = fmt.Errorf("在线播放需要 ffmpeg：服务器上未找到 ffmpeg，请安装后重试，或改用 SMB/本地音乐源")

// openTrackSource opens the decoder a play request starts with.
//
// A local folder or an SMB path goes through internal/decode unchanged: bit-perfect
// FLAC/WAV, a real probe, and the DoP/MQA branches that need to be able to re-read the
// beginning of the stream. A remote track is a loopback URL from internal/remotestream,
// and nothing in internal/decode reads one, so ffmpeg is forced and it is forced once, up
// front: the terminal's capabilities are already known here, and an ffmpeg that has to be
// restarted to change depth means a second SETUP on a terminal that is already rendering.
func (s *Server) openTrackSource(path string, track library.Track, remote bool, caps zat.Caps) (decode.Decoder, error) {
	if !remote {
		return openTrackFile(path, track)
	}
	if track.Rate <= 0 {
		// Guessing 44.1 kHz would quietly resample whatever the share really holds, and the
		// resampling is exactly what a Hi-Fi user cannot hear after the fact but will blame
		// the NAS for. The scan knows the rate; if it did not, the row needs a rescan.
		return nil, fmt.Errorf("网盘音轨缺少采样率信息，请在「音乐源」中重新扫描后播放")
	}
	if !decode.FFmpegAvailable() {
		return nil, ErrRemoteNoFFmpeg
	}
	want := negotiatePCM(decode.PCMFormat{Format: remotePCMFormat(track), Rate: track.Rate, Channels: track.Channels}, caps)
	if want.Channels <= 0 {
		want.Channels = 2
	}
	dec, err := openConvertedPCM(path, want.Format, want.Rate, want.Channels, track.DurationMS)
	if err != nil {
		return nil, fmt.Errorf("网盘在线播放解码失败（ffmpeg）：%w", err)
	}
	return dec, nil
}

// remotePCMFormat picks the PCM depth ffmpeg is asked for from the indexed bit depth, with
// the same thresholds internal/decode uses when it reads the file itself
// (decode.OpenFLAC/decode.OpenWAV map 16-bit to S16LE, 24-bit to S24LE, 32-bit to S32LE).
// 16-bit material asks for S24LE on purpose: the server's own PCM fallback has always been
// S24 (openFallbackPCM = decode.OpenFFmpegPCM), terminals advertise it unconditionally, and
// a depth that survives the DSP/volume path unchanged is worth more than one byte per frame
// on a loopback link.
func remotePCMFormat(track library.Track) zat.Format {
	if track.Bits > 24 {
		return zat.S32LE
	}
	return zat.S24LE
}

// The start-up buffering tiers for a cloud play, as (prebuffer, pace ceiling) in ms. The
// ratio is measured download rate over track bitrate. Cloud links — Baidu Netdisk above
// all — answer with a fast burst and then throttle to a crawl mid-track, so every tier
// banks seconds of audio rather than surviving only LAN jitter: the ceiling decides how
// long a throttle dip playback rides out, and the prebuffer decides what is already in
// the terminal when the first sample goes out. The terminal grows its PCM queue to the
// advertised ceiling (Setup.BufferCeilMS), so these numbers are reachable, not aspirational.
// A link slower than ~1.2x the bitrate cannot sustain playback, and the deep tier at least
// delays the stall long enough for the console to matter less than the warning it logs.
const (
	remoteTierFastPrebufferMS, remoteTierFastCeilMS = 800, 1400
	remoteTierGoodPrebufferMS, remoteTierGoodCeilMS = 1200, 2200
	remoteTierFairPrebufferMS, remoteTierFairCeilMS = 1600, 3000
	remoteTierPoorPrebufferMS, remoteTierPoorCeilMS = 2200, 4000
	// remoteTierCold* is the unmeasured cloud play: the first track of a mount has no
	// history, and a stutter is worse than a second of extra waiting, so it errs deep.
	remoteTierColdPrebufferMS, remoteTierColdCeilMS = 1400, 2600
)

// remotePrebufferPlan decides how much audio a terminal should accumulate before starting a
// remote play, and how high the server's pacing ceiling must rise to let the pump deliver
// it. Only public cloud drives get an adaptive plan: WebDAV runs on the user's LAN and SMB
// and local files are not streams at all, so both keep the historic 200 ms/600 ms pair
// (returned here as 0/0, meaning "defaults").
func (s *Server) remotePrebufferPlan(track library.Track) (prebufferMS, paceCeilMS int) {
	if !s.lib.IsCloudSource(track.SourceID) {
		return 0, 0
	}
	bytesPerSec, measured := s.lib.RemoteThroughput(track.ID)
	var bitrate float64
	if track.Size > 0 && track.DurationMS > 0 {
		bitrate = float64(track.Size) * 1000 / float64(track.DurationMS)
	}
	prebufferMS, paceCeilMS = remotePrebufferTier(bitrate, bytesPerSec, measured)
	if !measured || bitrate <= 0 {
		return prebufferMS, paceCeilMS
	}
	if ratio := bytesPerSec / bitrate; ratio < 1.2 {
		// No buffer fixes a link that is slower than the stream needs; say so in the log,
		// because the user will experience dropouts no matter what.
		slog.Warn("zat cloud link slower than track bitrate",
			"track", track.ID, "source", track.SourceID,
			"bitrate_Bps", int64(bitrate), "measured_Bps", int64(bytesPerSec))
	}
	return prebufferMS, paceCeilMS
}

// remotePrebufferTier maps (bitrate, measured rate) to the tier pair. measured=false or a
// bitrate the index never learned is the cold case: buffer deep rather than gamble.
func remotePrebufferTier(bitrate, bytesPerSec float64, measured bool) (prebufferMS, paceCeilMS int) {
	if !measured || bitrate <= 0 {
		return remoteTierColdPrebufferMS, remoteTierColdCeilMS
	}
	switch ratio := bytesPerSec / bitrate; {
	case ratio >= 8:
		return remoteTierFastPrebufferMS, remoteTierFastCeilMS
	case ratio >= 3:
		return remoteTierGoodPrebufferMS, remoteTierGoodCeilMS
	case ratio >= 1.6:
		return remoteTierFairPrebufferMS, remoteTierFairCeilMS
	default:
		return remoteTierPoorPrebufferMS, remoteTierPoorCeilMS
	}
}
