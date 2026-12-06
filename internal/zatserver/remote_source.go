package zatserver

import (
	"fmt"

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
