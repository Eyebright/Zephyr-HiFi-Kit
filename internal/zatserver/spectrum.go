package zatserver

import (
	"encoding/binary"
	"errors"
	"math"
	"sync"

	"hifihub/zat"
)

// SpectrumBandCount is the number of log-spaced frequency bands reported to
// the playback console. The console resamples the list onto its waterfall rows,
// so the count only trades JSON size and FFT bin coverage against vertical
// resolution: 48 bands over 32 Hz–16 kHz keeps at least one bin per band at the
// 2048-point window and stops the lowest octaves collapsing into one step.
const SpectrumBandCount = 48

const (
	spectrumFFTSize    = 2048
	spectrumUpdateHz   = 12
	spectrumMinHz      = 32.0
	spectrumMaxHz      = 16000.0
	spectrumFloorDB    = -54.0
	spectrumSilenceRMS = 2e-4
)

// SpectrumState is the live frequency content of the active playback stream,
// sampled from the PCM the server is sending to the terminal.
type SpectrumState struct {
	NodeID    string    `json:"node_id"`
	DeviceKey string    `json:"device_key,omitempty"`
	Active    bool      `json:"active"`
	SessionID string    `json:"session_id"`
	TrackID   string    `json:"track_id"`
	Playing   bool      `json:"playing"`
	Paused    bool      `json:"paused"`
	Rate      int       `json:"rate,omitempty"`
	Level     float64   `json:"level"`
	Bands     []float64 `json:"bands"`
	Seq       uint64    `json:"seq"`
}

type spectrumSnapshot struct {
	Bands []float64
	Level float64
	Seq   uint64
}

type spectrumAnalyzer struct {
	mu           sync.Mutex
	format       zat.Format
	channels     int
	factor       int
	analysisRate int
	fftSize      int
	hop          int
	ring         []float64
	ringPos      int
	filled       int
	since        int
	decSum       float64
	decN         int
	window       []float64
	windowSum    float64
	cosTab       []float64
	sinTab       []float64
	re           []float64
	im           []float64
	bandBins     [][2]int
	bands        []float64
	targets      []float64
	level        float64
	seq          uint64
}

func newSpectrumAnalyzer(rate, channels int, format zat.Format) *spectrumAnalyzer {
	if rate <= 0 || channels <= 0 || !format.Valid() {
		return nil
	}
	factor := 1
	for rate/factor > 48000 {
		factor++
	}
	analysisRate := rate / factor
	if analysisRate <= 0 {
		return nil
	}
	n := spectrumFFTSize
	hop := analysisRate / spectrumUpdateHz
	if hop < 1 {
		hop = 1
	}
	maxFreq := math.Min(spectrumMaxHz, 0.45*float64(analysisRate))
	minFreq := spectrumMinHz
	if maxFreq <= minFreq*2 {
		minFreq = maxFreq / 8
	}
	if minFreq <= 0 {
		return nil
	}
	bands := make([][2]int, SpectrumBandCount)
	lastBin := n/2 - 1
	for i := range bands {
		loHz := minFreq * math.Pow(maxFreq/minFreq, float64(i)/float64(SpectrumBandCount))
		hiHz := minFreq * math.Pow(maxFreq/minFreq, float64(i+1)/float64(SpectrumBandCount))
		lo := int(math.Round(loHz * float64(n) / float64(analysisRate)))
		hi := int(math.Round(hiHz * float64(n) / float64(analysisRate)))
		if lo < 1 {
			lo = 1
		}
		if hi < lo {
			hi = lo
		}
		if lo > lastBin {
			lo = lastBin
		}
		if hi > lastBin {
			hi = lastBin
		}
		bands[i] = [2]int{lo, hi}
	}
	window := make([]float64, n)
	var windowSum float64
	for i := range window {
		window[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n-1))
		windowSum += window[i]
	}
	cosTab := make([]float64, n/2)
	sinTab := make([]float64, n/2)
	for k := 0; k < n/2; k++ {
		ang := -2 * math.Pi * float64(k) / float64(n)
		cosTab[k] = math.Cos(ang)
		sinTab[k] = math.Sin(ang)
	}
	return &spectrumAnalyzer{
		format: format, channels: channels, factor: factor, analysisRate: analysisRate,
		fftSize: n, hop: hop, ring: make([]float64, n),
		window: window, windowSum: windowSum, cosTab: cosTab, sinTab: sinTab,
		re: make([]float64, n), im: make([]float64, n), bandBins: bands,
		bands: make([]float64, SpectrumBandCount), targets: make([]float64, SpectrumBandCount),
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func decodePCMSample(b []byte, f zat.Format) float64 {
	switch f {
	case zat.S16LE:
		return float64(int16(binary.LittleEndian.Uint16(b[:2]))) / 32768
	case zat.S24LE:
		v := int32(uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16)
		if v&0x800000 != 0 {
			v |= ^0xffffff
		}
		return float64(v) / 8388608
	case zat.S32LE:
		return float64(int32(binary.LittleEndian.Uint32(b[:4]))) / 2147483648
	default:
		return 0
	}
}

// Feed consumes one interleaved PCM chunk as it leaves the server's pump.
func (a *spectrumAnalyzer) Feed(pcm []byte) {
	if a == nil || len(pcm) == 0 {
		return
	}
	bps := a.format.BytesPerSample()
	frameBytes := bps * a.channels
	if bps == 0 || frameBytes <= 0 {
		return
	}
	frames := len(pcm) / frameBytes
	if frames <= 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	channels := float64(a.channels)
	for i := 0; i < frames; i++ {
		base := i * frameBytes
		var sum float64
		for ch := 0; ch < a.channels; ch++ {
			off := base + ch*bps
			sum += decodePCMSample(pcm[off:off+bps], a.format)
		}
		mono := sum / channels
		if a.factor <= 1 {
			a.pushLocked(mono)
			continue
		}
		a.decSum += mono
		a.decN++
		if a.decN >= a.factor {
			a.pushLocked(a.decSum / float64(a.decN))
			a.decSum, a.decN = 0, 0
		}
	}
}

func (a *spectrumAnalyzer) pushLocked(v float64) {
	n := a.fftSize
	a.ring[a.ringPos] = v
	a.ringPos++
	if a.ringPos == n {
		a.ringPos = 0
	}
	if a.filled < n {
		a.filled++
	}
	a.since++
	if a.since >= a.hop && a.filled == n {
		a.since = 0
		a.computeLocked()
	}
}

func (a *spectrumAnalyzer) computeLocked() {
	n := a.fftSize
	re, im := a.re, a.im
	var sumSq float64
	pos := a.ringPos
	for i := 0; i < n; i++ {
		idx := pos + i
		if idx >= n {
			idx -= n
		}
		v := a.ring[idx]
		sumSq += v * v
		re[i] = v * a.window[i]
		im[i] = 0
	}
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			re[i], re[j] = re[j], re[i]
			im[i], im[j] = im[j], im[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half := size >> 1
		step := n / size
		for start := 0; start < n; start += size {
			for k := 0; k < half; k++ {
				wr := a.cosTab[k*step]
				wi := a.sinTab[k*step]
				u := start + k
				v := u + half
				tr := re[v]*wr - im[v]*wi
				ti := re[v]*wi + im[v]*wr
				re[v] = re[u] - tr
				im[v] = im[u] - ti
				re[u] += tr
				im[u] += ti
			}
		}
	}
	rms := math.Sqrt(sumSq / float64(n))
	levelTarget := 0.0
	if rms > 1e-6 {
		levelTarget = clamp01((20*math.Log10(rms) - spectrumFloorDB) / -spectrumFloorDB)
	}
	silent := rms < spectrumSilenceRMS
	scale := 2 / a.windowSum
	for b, span := range a.bandBins {
		target := 0.0
		if !silent {
			var mag float64
			for k := span[0]; k <= span[1]; k++ {
				if m := math.Hypot(re[k], im[k]) * scale; m > mag {
					mag = m
				}
			}
			db := 20 * math.Log10(mag+1e-9)
			target = clamp01((db - spectrumFloorDB) / -spectrumFloorDB)
		}
		a.targets[b] = target
	}
	for b := range a.bands {
		cur := a.bands[b]
		target := a.targets[b]
		if target >= cur {
			cur += (target - cur) * 0.6
		} else {
			cur += (target - cur) * 0.2
		}
		a.bands[b] = cur
	}
	if levelTarget >= a.level {
		a.level += (levelTarget - a.level) * 0.6
	} else {
		a.level += (levelTarget - a.level) * 0.2
	}
	a.seq++
}

func (a *spectrumAnalyzer) Snapshot() spectrumSnapshot {
	if a == nil {
		return spectrumSnapshot{Bands: []float64{}}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	bands := make([]float64, len(a.bands))
	for i, v := range a.bands {
		bands[i] = math.Round(v*1000) / 1000
	}
	return spectrumSnapshot{Bands: bands, Level: math.Round(a.level*1000) / 1000, Seq: a.seq}
}

// attachSpectrumAnalyzer installs the live analyzer for the stream's final PCM
// contract. DoP and surround bitstreams are not ordinary PCM and stay silent.
func (ps *playState) attachSpectrumAnalyzer() {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	bitstream := ps.bitstream.Format != "" || ps.bitstream.Rate > 0 || ps.bitstream.Channels > 0
	if ps.dop || bitstream || ps.rate <= 0 || ps.channels <= 0 {
		ps.spectrum = nil
		return
	}
	ps.spectrum = newSpectrumAnalyzer(ps.rate, ps.channels, ps.format)
}

// SpectrumDevice reports the live spectrum of a terminal's active stream. A
// terminal without an active session answers inactive rather than an error so
// the console can fall back to its neutral backdrop.
func (s *Server) SpectrumDevice(nodeID, deviceKey string) (SpectrumState, error) {
	if deviceKey != "" {
		if _, err := parseDeviceKey(nodeID, deviceKey); err != nil {
			return SpectrumState{}, err
		}
	}
	out := SpectrumState{NodeID: nodeID, DeviceKey: deviceKey, Bands: []float64{}}
	e, target, err := s.resolveConnectedTarget(nodeID, deviceKey)
	if err != nil {
		if errors.Is(err, ErrNotConnected) || errors.Is(err, ErrNoSession) {
			return out, nil
		}
		return SpectrumState{}, err
	}
	e.mu.Lock()
	ps := e.play
	e.mu.Unlock()
	if ps == nil || ps.deviceKey != target.DeviceKey {
		return out, nil
	}
	out.DeviceKey = target.DeviceKey
	out.Active = true
	ps.mu.Lock()
	out.SessionID = ps.sessionID
	out.TrackID = ps.trackID
	out.Rate = ps.rate
	out.Paused = ps.paused
	out.Playing = !ps.paused
	spec := ps.spectrum
	ps.mu.Unlock()
	if spec != nil {
		snap := spec.Snapshot()
		out.Bands = snap.Bands
		out.Level = snap.Level
		out.Seq = snap.Seq
	}
	return out, nil
}
