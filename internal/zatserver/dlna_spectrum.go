package zatserver

import (
	"errors"
	"io"
	"log/slog"
	"time"

	"hifihub/server/internal/decode"
	"hifihub/server/internal/library"
	"hifihub/zat"
)

// The console backdrop follows the melody for every output the server drives. A ZAT terminal is
// fed from the PCM pump, which paces frames at the rate they are heard. A renderer does the
// opposite: it pulls its own bytes through a buffer nobody can see, and a prefetching device runs
// ahead of the clock, so the bytes it fetches are not the bytes being heard. The DLNA backdrop is
// therefore fed from a shadow decode paced to the position the device reports — that is what makes
// the curve follow the music rather than the fetch. It covers both serving shapes: PCM the server
// decoded for the pull stream, and the original file passed through untouched.

const (
	// dlnaAnalysisTick is how often the shadow decode advances. Ten times a second is finer than the
	// console's spectrum poll and coarse enough that the decode never outruns the clock it follows.
	dlnaAnalysisTick = 100 * time.Millisecond
	// dlnaAnalysisDrift is how far the shadow decode may sit from the reported position before it is
	// repositioned rather than decoded forward. A seek jumps the clock, and decoding across the gap
	// would feed the wrong music; two seconds tolerates poll rounding without chasing every answer.
	dlnaAnalysisDrift = 2 * time.Second
)

// openAnalysisDecoder opens a cheap sequential decode of the track for the backdrop. The native
// decoder is tried first (FLAC/WAV/DTS, CUE segments included); a format it cannot read falls back
// to ffmpeg at mono and a capped rate, which is all a 48-band spectrum needs. DSD stays neutral,
// the same as the ZAT path's bitstream handling.
func openAnalysisDecoder(path string, track library.Track) (decode.Decoder, error) {
	if track.Codec == "dsd" {
		return nil, errors.New("dlna: DSD backdrop stays neutral")
	}
	if dec, err := openTrackFile(path, track); err == nil {
		if !decode.IsBitstream(dec) {
			return dec, nil
		}
		_ = dec.Close()
	}
	if track.CueEnd > track.CueStart {
		// A CUE segment the native decoder cannot read has no bounded ffmpeg fallback: the window
		// opener carries no segment bounds, and decoding the whole side would analyse the wrong
		// music. Stay neutral rather than guess.
		return nil, errors.New("dlna: no analysis decoder for this CUE segment")
	}
	rate := track.Rate
	if rate <= 0 || rate > 48000 {
		rate = 44100
	}
	return decode.OpenFFmpegPCMFormat(path, zat.S16LE, rate, 1, track.DurationMS)
}

// analyzeDLNA feeds ps.spectrum from a shadow decode aligned to the renderer's reported position.
// It runs for the life of the session and exits when the session is cancelled, so a superseded or
// finished play stops decoding immediately. A track with no readable decode leaves the backdrop
// neutral rather than failing the play — the curve is cosmetic, the music is not.
func analyzeDLNA(ps *playState, ds *dlnaSession) {
	path := ds.path
	if path == "" || ds.rate <= 0 {
		return
	}
	dec, err := openAnalysisDecoder(path, ds.track)
	if err != nil {
		slog.Debug("dlna backdrop decode", "track", ds.track.ID, "err", err)
		return
	}
	// The decoder is replaced on a seek, so the close must follow the variable, not the value it
	// held when the goroutine started.
	defer func() { _ = dec.Close() }()
	pf := dec.Format()
	if pf.Rate <= 0 || pf.Channels <= 0 || !pf.Format.Valid() {
		return
	}
	spec := newSpectrumAnalyzer(pf.Rate, pf.Channels, pf.Format)
	if spec == nil {
		return
	}
	ps.mu.Lock()
	ps.spectrum = spec
	ps.mu.Unlock()

	bpf := pf.Format.BytesPerSample() * pf.Channels
	if bpf <= 0 {
		return
	}
	var fed uint64
	buf := make([]byte, 32*1024)
	maxFrames := uint64(len(buf) / bpf)
	driftSamples := int64(dlnaAnalysisDrift/time.Second) * int64(pf.Rate)
	ticker := time.NewTicker(dlnaAnalysisTick)
	defer ticker.Stop()
	for {
		select {
		case <-ps.ctx.Done():
			return
		// A renderer play that reaches its end is torn down by monitorDLNA closing ps.done without
		// cancelling ps.ctx (a superseded play or a stop does cancel). Watching both is what lets the
		// shadow decode release its file on the natural EOF path instead of sitting at the capped
		// position holding an open handle after the session has already ended.
		case <-ps.done:
			return
		case <-ticker.C:
		}
		ps.mu.Lock()
		paused := ps.paused
		ps.mu.Unlock()
		if paused {
			// A paused speaker holds its position; the console idles the backdrop on the same flag,
			// so feeding silence here would only fight the decay the frontend already paints.
			continue
		}
		target := ds.position(time.Now()) * uint64(pf.Rate) / uint64(ds.rate)
		drift := int64(target) - int64(fed)
		if drift < -driftSamples || drift > driftSamples {
			dec, fed = repositionAnalysis(dec, path, ds.track, target, bpf)
			if dec == nil {
				return
			}
			continue
		}
		// Signed here: a rewind inside the drift window makes target - fed negative, which as uint64
		// would look like an enormous forward read. Ahead of the clock, simply hold.
		if drift <= 0 {
			continue
		}
		want := uint64(drift)
		if want > maxFrames {
			want = maxFrames
		}
		n, rerr := io.ReadFull(dec, buf[:want*uint64(bpf)])
		frames := uint64(n / bpf)
		if frames > 0 {
			spec.Feed(buf[:frames*uint64(bpf)])
			fed += frames
		}
		if rerr != nil && frames == 0 {
			// The track is exhausted. The monitor ends the session shortly; holding the last bands
			// until then is what the console expects of a stream that has run out.
			return
		}
	}
}

// repositionAnalysis moves the shadow decode to a sought position. A decoder that can seek does so
// in place; one that cannot is reopened and advanced by discarding, the same fallback the pull
// stream's openAt uses. A reopen failure ends the analysis rather than feeding the wrong position.
func repositionAnalysis(dec decode.Decoder, path string, track library.Track, target uint64, bpf int) (decode.Decoder, uint64) {
	if sk, ok := dec.(interface{ SeekSample(uint64) error }); ok {
		if err := sk.SeekSample(target); err == nil {
			return dec, target
		}
	}
	nd, err := openAnalysisDecoder(path, track)
	if err != nil {
		_ = dec.Close()
		return nil, 0
	}
	_ = dec.Close()
	if target > 0 {
		_, _ = io.CopyN(io.Discard, nd, int64(target)*int64(bpf))
	}
	return nd, target
}