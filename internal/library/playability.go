package library

import (
	"log/slog"
	"sync"

	"hifihub/server/internal/decode"
	"hifihub/server/internal/media"
)

// convertibleOf reports whether the server could still turn this probed file into
// PCM with ffmpeg, which is a different question from "a decoder exists for it".
//
// The predicate is the format's own facts rather than a codec whitelist, because
// decode.OpenFFmpegPCMWindow has to be told an output rate and channel count: it
// refuses rate<=0||channels<=0. A format therefore joins the conversion path the
// moment media.Probe describes its rate and channels, with no playback-side change.
//
// DSD is excluded even when both numbers are present. Those rows are refused by
// the DSD reader itself, not by decode.ErrUnsupported, so the fallback that reads
// this flag never runs for them and marking them playable would be a promise the
// server cannot keep.
func convertibleOf(pr media.ProbeResult) bool {
	return !pr.Decodable && pr.Rate > 0 && pr.Channels > 0 && pr.Codec != "dsd"
}

// ffmpegPresent is the runtime dependency check, kept as a var so a test can
// answer both ways on a machine that may or may not have ffmpeg on PATH.
var ffmpegPresent = decode.FFmpegAvailable

// ffmpegUsable caches that answer for the life of the process. A whole-library
// walk must not run exec.LookPath per file, and a value that changed mid-scan
// would write two different verdicts into one index. Installing or removing the
// dependency takes effect at the next start, which is when
// SyncConvertibleDecodable runs too.
var ffmpegUsable = sync.OnceValue(func() bool { return ffmpegPresent() })

// playableAt is the decodable column for one probe result: a native decoder, or
// the conversion path this build can actually run.
func playableAt(pr media.ProbeResult) bool {
	return pr.Decodable || (ffmpegUsable() && convertibleOf(pr))
}

// SyncConvertibleDecodable reconciles tracks.decodable with the two facts it is
// derived from: the native decoder set, stored per row, and whether this server
// can run ffmpeg, which is not a format property and changes when the operator
// installs the dependency or the container image is replaced.
//
// Rows indexed before the convertible column existed carry 0, so the first
// statement rebuilds the flag from the columns the scan already stored — the
// same predicate convertibleOf applies. The second moves decodable in whichever
// direction ffmpeg availability points, touching only convertible rows: a row a
// native decoder reads is never revoked, and a row that was never convertible is
// left exactly as the probe described it. The pair is idempotent, so a repeat
// start changes nothing.
func (s *Service) SyncConvertibleDecodable() (int64, error) {
	if _, err := s.db.Exec(`UPDATE tracks SET convertible=1
		WHERE convertible=0 AND decodable=0 AND rate>0 AND channels>0 AND codec<>'dsd'`); err != nil {
		return 0, err
	}
	want := 0
	if ffmpegUsable() {
		want = 1
	}
	res, err := s.db.Exec(`UPDATE tracks SET decodable=? WHERE convertible=1 AND decodable<>?`, want, want)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n > 0 {
		// The durable browse snapshots key on the library generation, and this write is not
		// a scan, so nothing else would retire them: without the bump an MP3 made playable by
		// installing ffmpeg stays greyed out in the cached folder page until the next scan.
		s.BumpLibraryGeneration()
		slog.Info("转换可播曲目数已随 ffmpeg 可用性更新", "tracks", n, "ffmpeg", want == 1)
	}
	return n, nil
}
