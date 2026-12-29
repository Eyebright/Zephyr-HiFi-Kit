package zatclient

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"hifihub/agent/internal/audio"
	"hifihub/agent/internal/player"
	"hifihub/agent/internal/usbplayer"
	"hifihub/zat"
)

const (
	pcmQueueChunks = 8 // bounded PCM queue: full queue backpressures the source
	// pcmQueueAssumedChunkBytes is the chunk granularity used when a SETUP asks
	// for a deeper buffer: decoded frames stream in well under MaxAudioPCM at
	// playback pace, so counting slots at 16 KiB each buys the byte reservoir the
	// source intends to bank without the memory of a 64 KiB worst case per slot.
	pcmQueueAssumedChunkBytes = 16 * 1024
	// pcmQueueChunksMax bounds the widened queue on the smallest endpoints:
	// 256 slots x 64 KiB worst case, and in practice the source's own pacing
	// ceiling stops the fill far below that.
	pcmQueueChunksMax = 256
	statusEvery       = 500 * time.Millisecond
	// prebufferPollEvery is how often the render loop re-checks the first-write
	// gate while it is waiting for the queue to reach PrebufferMS.
	prebufferPollEvery = 20 * time.Millisecond
	// Fallback re-enumeration when /proc/asound/cards is unavailable.
	devRefreshEvery = 60 * time.Second
)

// trackReuseWindow bounds how long an advance STOP parks the output handle
// open awaiting the auto-advance SETUP that may reuse it. Past it the source
// was not advancing the queue and the DAC is handed back. A var so tests can
// shrink the wait (same pattern as disconnectHoldWindow).
var trackReuseWindow = 5 * time.Second

// cardsSignature is a seam for tests; production reads procfs.
var cardsSignature = audio.CardsSignature

type audioChunk struct {
	pcm     []byte
	pts     uint64
	samples int
}

type renderCmdKind int

const (
	cmdSetup renderCmdKind = iota
	cmdPlay
	cmdPause
	cmdStop
	// cmdHoldExpire closes a parked advance-STOP handle whose reuse window expired.
	cmdHoldExpire
)

type renderCmd struct {
	kind   renderCmdKind
	setup  zat.Setup
	device string
	drain  bool
	// advance marks a STOP the source follows with the next queued track's
	// SETUP (T10 gapless phase one): the drained handle stays open pending a
	// same-format reuse instead of being closed.
	advance bool
	// gen tags a hold-expiry command so a stale timer cannot close a newer hold.
	gen int
	ack chan openResult
}

// heldHandle is the parked output handle after an advance STOP: the exact
// output the live player was opened for, plus the open result the next
// same-format SETUP should report back instead of re-opening the device.
type heldHandle struct {
	setup  zat.Setup
	device string
	res    openResult
}

// sameOutput reports whether a new SETUP negotiated the identical output the
// held handle drives: same PCM format/rate/channels, same DSD/DoP/MQA path and
// the same output device. Any difference (including crossing the PCM/DoP/MQA
// boundary) forces the full close/reopen path.
func (h *heldHandle) sameOutput(setup zat.Setup, device string) bool {
	return h.setup.Format == setup.Format && h.setup.Rate == setup.Rate &&
		h.setup.Channels == setup.Channels && h.setup.MQA == setup.MQA &&
		h.setup.DoP == setup.DoP && h.setup.DSDRate == setup.DSDRate &&
		h.device == device
}

type openResult struct {
	err          error
	opened       zat.OpenedParams
	bitPerfect   bool
	hwVolume     bool
	detail       string
	bufferFrames int
}

// session holds one connection's playback state. The render goroutine owns the
// player; readLoop owns frame reads and the shared scalars below (guarded by mu).
type session struct {
	c      *Client
	conn   net.Conn
	nodeID string
	// secure marks a session that reached the source over TLS. It only shows up as
	// FlagTLS on outbound frames; the protocol itself is identical either way.
	secure bool

	wmu sync.Mutex // serializes frame writes
	seq uint32

	mu          sync.Mutex
	state       zat.State
	detail      string
	sessionID   string
	meta        zat.TrackMeta
	setup       zat.Setup
	device      string
	pts         uint64
	volume      int
	// A strict session on a DAC with an armed UAC2 master volume moves the
	// hardware instead of a gain stage: hwVolume marks that owner and
	// hwPosition remembers the last position sent, so the shell's slider can
	// follow the loudness the listener actually hears (the software scale stays
	// pinned at unity for the bits).
	hwVolume  bool
	hwPosition int
	// Gain ramp: a mid-stream volume change slides the software scale from the
	// value the next chunk would have used to the new target over
	// volumeRampWindow, instead of stepping it and clicking the cone.
	rampFrom  float64
	rampStart time.Time
	rampOn    bool
	paused    bool
	skipUntil   uint64
	queuedBytes int64
	bytesPerMS  int
	frameBytes  int
	prebufferMS int
	// prebufferLatched records that PLAY's prebuffer target was met once, so the
	// render loop stops gating until the next SETUP or STOP.
	prebufferLatched bool
	bitPerfect       bool
	actualRate       int // real output sample rate reported by the player (0 = use setup)

	// Underrun accounting: livePlayer is the player the render loop currently
	// owns (nil between open/close), underrunBase accumulates the counts of
	// players already released, so a pause that closes the device does not
	// lose its history. Both are guarded by mu; statusLoop reads them.
	livePlayer   player.Player
	underrunBase uint64

	// Hotplug reporting state, owned by statusLoop.
	cardsSig   string
	capsSig    string
	devRefresh time.Time

	pcmCh      chan audioChunk
	ctrlCh     chan renderCmd
	stopRender chan struct{}
	renderDone chan struct{}
	closeOnce  sync.Once
	// held marks the "waiting out a network outage" state entered when the source
	// connection drops mid-playback: the render loop stops consuming PCM but keeps
	// the output device open, so the current track's context (and what is already
	// queued) survives until the reconnect decides the next instruction.
	held bool
}

func newSession(c *Client, conn net.Conn, nodeID string) *session {
	return &session{
		c: c, conn: conn, nodeID: nodeID,
		state: zat.StateAuthenticated, volume: 100,
		pcmCh: make(chan audioChunk, pcmQueueChunks), ctrlCh: make(chan renderCmd, 4),
		stopRender: make(chan struct{}), renderDone: make(chan struct{}),
	}
}

func (s *session) start() { go s.renderLoop() }

// queueChan reads the live PCM queue handle under the session lock: handleSetup
// may swap in a wider channel when a SETUP advertises a deeper buffer ceiling.
func (s *session) queueChan() chan audioChunk {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pcmCh
}

// pcmQueueChunksFor sizes the PCM queue for a buffer ceiling of ceilMS at
// bytesPerMS: one slot per assumed chunk, floored at the historical depth and
// capped at the memory budget of the smallest endpoints. Zero on either input
// (an older source, or a stream without byte accounting) keeps the default.
func pcmQueueChunksFor(ceilMS, bytesPerMS int) int {
	if ceilMS <= 0 || bytesPerMS <= 0 {
		return pcmQueueChunks
	}
	need := (ceilMS*bytesPerMS + pcmQueueAssumedChunkBytes - 1) / pcmQueueAssumedChunkBytes
	if need < pcmQueueChunks {
		return pcmQueueChunks
	}
	if need > pcmQueueChunksMax {
		return pcmQueueChunksMax
	}
	return need
}

func (s *session) close() {
	s.closeOnce.Do(func() {
		close(s.stopRender)
		select {
		case <-s.renderDone:
		case <-time.After(2 * time.Second):
		}
		_ = s.conn.Close()
	})
}

// write sends one control frame, serialized against the STATUS loop.
func (s *session) write(t zat.Type, v any) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.seq++
	f, err := zat.ControlFrame(t, s.seq, v)
	if err != nil {
		return err
	}
	if s.secure {
		f.Flags |= zat.FlagTLS
	}
	return zat.WriteFrame(s.conn, f)
}

func (s *session) addQueued(n int64) {
	s.mu.Lock()
	s.queuedBytes += n
	if s.queuedBytes < 0 {
		s.queuedBytes = 0
	}
	s.mu.Unlock()
}

func usbDeviceGone(err error) bool {
	return errors.Is(err, syscall.ENODEV) || errors.Is(err, syscall.EBADF)
}

// deviceGoneReason classifies a render error as an output-device removal and
// names it with the machine-readable token the source demotes on (T13):
// raw-USB DAC loss, an ALSA write against a card that vanished, or a backend
// (AAudio) that reports its stream as gone. Any other error — a recoverable
// starvation on a live device — reports no reason.
func deviceGoneReason(p player.Player, err error) string {
	if err == nil {
		return ""
	}
	if _, usb := p.(*usbplayer.Player); usb && usbDeviceGone(err) {
		return zat.DeviceGoneUSB
	}
	if usbDeviceGone(err) {
		return zat.DeviceGoneAlsa
	}
	if errors.Is(err, player.ErrDeviceGone) {
		return zat.DeviceGoneAAudio
	}
	return ""
}

func (s *session) bufferMSLocked() int {
	queueMS, hwMS := s.bufferSplitLocked()
	return queueMS + hwMS
}

// bufferSplitLocked reports the two stages audio sits in before it becomes
// sound: PCM received but not yet handed to the device, and what the device has
// accepted but not rendered. Backends without a delay signal report an empty
// second stage, so the total degrades to what the terminal has always measured
// rather than guessing at the hardware.
func (s *session) bufferSplitLocked() (queueMS, hwMS int) {
	if s.bytesPerMS > 0 {
		queueMS = int(s.queuedBytes / int64(s.bytesPerMS))
	}
	if dp, ok := s.livePlayer.(player.DelayPlayer); ok {
		hwMS = max(dp.DelayMS(), 0)
	}
	return queueMS, hwMS
}

// prebufferReadyLocked reports whether the render loop may hand the device its
// first sample of this session. HELLO_ACK and SETUP both carry the target, so the
// server can tune it per stream; the latch stays open once the queue has reached
// it, so a momentary dip never stalls playback into a stutter. A full software
// queue opens the gate regardless — the read loop is blocked there anyway, so
// waiting would buy nothing and would keep control frames behind the backlog.
func (s *session) prebufferReadyLocked() bool {
	if s.prebufferLatched || s.prebufferMS <= 0 || s.bytesPerMS <= 0 {
		return true
	}
	if len(s.pcmCh) == cap(s.pcmCh) {
		return true
	}
	need := int64(s.prebufferMS) * int64(s.bytesPerMS)
	// A track shorter than the prebuffer must still start: ask for what exists.
	if rate := int64(s.setup.Rate); rate > 0 && s.setup.TotalSamples > 0 {
		if remain := int64(s.setup.TotalSamples) - int64(s.pts); remain > 0 {
			if remainMS := remain * 1000 / rate; remainMS < int64(s.prebufferMS) {
				need = remainMS * int64(s.bytesPerMS)
			}
		}
	}
	if s.queuedBytes < need {
		return false
	}
	s.prebufferLatched = true
	return true
}

// adoptPlayer publishes the player the render loop just opened so statusLoop
// can read its live underrun count.
func (s *session) adoptPlayer(p player.Player) {
	s.mu.Lock()
	s.livePlayer = p
	s.mu.Unlock()
}

// retirePlayer folds a released player's underrun count into the session total.
func (s *session) retirePlayer(p player.Player) {
	if p == nil {
		return
	}
	count := p.Underruns()
	s.mu.Lock()
	if s.livePlayer == p {
		s.livePlayer = nil
	}
	s.underrunBase += count
	s.mu.Unlock()
}

// underrunsLocked totals the released players and the live one.
func (s *session) underrunsLocked() uint64 {
	total := s.underrunBase
	if s.livePlayer != nil {
		total += s.livePlayer.Underruns()
	}
	return total
}

func (s *session) snapshotLocked() Snapshot {
	trackID := s.meta.TrackID
	if trackID == "" {
		trackID = s.setup.TrackID
	}
	rate := s.setup.Rate
	outputRate := 0
	if s.device == "" {
		rate = 0
	} else if s.actualRate > 0 {
		outputRate = s.actualRate
	}
	snap := Snapshot{
		Connected: true, State: string(s.state), SessionID: s.sessionID,
		TrackID: trackID, Title: s.meta.Title, Artist: s.meta.Artist, Album: s.meta.Album,
		DurationMS: s.meta.DurationMS, Codec: s.meta.Codec, Rate: rate, OutputRate: outputRate,
		Channels:   s.setup.Channels,
		SourceRate: s.meta.SourceRate, SourceBits: s.meta.SourceBits, BitRate: s.meta.BitRate,
		PTS: s.pts, BufferMS: s.bufferMSLocked(), ALSADevice: s.device,
		PrefDevice: s.c.PreferredDevice(), Detail: s.detail, Cover: s.meta.CoverURL,
		MQA: s.setup.MQA, DoP: s.setup.DoP,
		DSDRate: s.setup.DSDRate, BitPerfect: s.bitPerfect && (s.setup.MQA || s.setup.DoP || s.volume >= 100),
		HwVolume: s.hwVolume,
	}
	if snap.HwVolume {
		// The DAC owns the loudness: the shell shows the hardware position,
		// not the pinned unity of the untouched software scale.
		snap.Volume = s.hwPosition
	} else {
		snap.Volume = s.volume
	}
	return snap
}

func (s *session) publish() {
	s.mu.Lock()
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.c.setSnap(func(sn *Snapshot) { *sn = snap })
}

// renderLoop owns the player: it opens on SETUP or resume, writes PCM at the
// sample clock, and drops/closes on pause or STOP. An advance STOP instead
// drains the handle and parks it (heldHandle) so the next same-format SETUP
// reuses the open device without a close/reopen — the T10 gapless path. A
// dropped source connection parks in the held state (enterHold): paused
// consumption, device open, and that state machine is untouched by the reuse
// path (a parked-for-reuse session is already STOPPED, so it never holds).
// Paused chunks stay in the software queue; ALSA is closed so its DAC is no
// longer occupied, and a PauseQuiescePlayer keeps its handle but stops the
// stream and flushes the ring, so the audible tail ends with the click instead
// of with the seconds of PCM the device was holding.
func (s *session) renderLoop() {
	defer close(s.renderDone)
	var p player.Player
	// cur* remember the output the live handle was opened for, so an advance
	// STOP can park it and a following SETUP can decide reuse vs reopen.
	var curSetup zat.Setup
	var curDevice string
	var curRes openResult
	var held *heldHandle
	holdGen := 0
	// quiesced marks a handle a pause left open but stopped; the loop must not
	// write a stopped stream, and the next PLAY reactivates before resuming.
	quiesced := false
	// Gating the first write must not put the loop to sleep: nothing else wakes it
	// when the queue crosses the target, so a waiting gate polls on this ticker.
	prebufferPoll := time.NewTicker(prebufferPollEvery)
	defer prebufferPoll.Stop()
	for {
		s.mu.Lock()
		paused, heldOn := s.paused, s.held
		ready := s.prebufferReadyLocked()
		queue := s.pcmCh
		s.mu.Unlock()
		var pcmCh chan audioChunk
		var pollCh <-chan time.Time
		if !paused && !heldOn && !quiesced {
			if ready {
				pcmCh = queue
			} else {
				pollCh = prebufferPoll.C
			}
		}
		select {
		case <-s.stopRender:
			if p != nil {
				_ = p.Drop()
				closeWithin(p)
				s.retirePlayer(p)
			}
			return
		case <-pollCh:
			// Re-evaluate the prebuffer gate; no work to do here.
		case cmd := <-s.ctrlCh:
			switch cmd.kind {
			case cmdSetup:
				// Gapless reuse: an advance STOP parked this exact output, so keep the
				// handle open. The buffers were flushed by the stop (drain/drop), the
				// software queue purge below clears stragglers, and handleSetup has
				// already reset pts, the prebuffer latch and the queued-byte ledger —
				// the "position reset" of the reuse path lives there, not here.
				// Drain left the backend inactive (ALSA SETUP, AAudio stopped, USB
				// pump ended), so the handle must be reactivated before the next
				// track's audio arrives; if it cannot be, fall back to a full reopen.
				// Volume and track metadata are not part of the format signature:
				// they keep flowing through VOLUME/TRACK_META and the fresh SETUP.
				if held != nil && p != nil && held.sameOutput(cmd.setup, cmd.device) {
					if rp, ok := p.(player.ReactivatePlayer); ok {
						if err := rp.Reactivate(); err == nil {
							held = nil
							quiesced = false
							q := s.queueChan()
							for {
								select {
								case <-q:
									continue
								default:
								}
								break
							}
							cmd.ack <- curRes
							curSetup, curDevice = cmd.setup, cmd.device
							s.mu.Lock()
							s.device = curDevice
							s.actualRate = curRes.opened.Rate
							s.livePlayer = p
							s.mu.Unlock()
							continue
						}
					}
				}
				held = nil
				if p != nil {
					_ = p.Drop()
					closeWithin(p)
					s.retirePlayer(p)
					p = nil
				}
				q := s.queueChan()
				for {
					select {
					case <-q:
						continue
					default:
					}
					break
				}
				np, outputDevice, res := s.openPlayer(cmd.setup, cmd.device)
				cmd.ack <- res
				if res.err != nil {
					closeWithin(np)
					continue
				}
				p = np
				quiesced = false
				curSetup, curDevice, curRes = cmd.setup, outputDevice, res
				s.mu.Lock()
				s.device = outputDevice
				s.actualRate = res.opened.Rate
				s.livePlayer = p
				s.mu.Unlock()
			case cmdPlay:
				res := openResult{}
				if p == nil {
					s.mu.Lock()
					setup, device := s.setup, s.device
					s.mu.Unlock()
					if device == "" {
						device = "default"
					}
					np, outputDevice, opened := s.openPlayer(setup, device)
					res = opened
					if res.err != nil {
						closeWithin(np)
					} else {
						p = np
						curSetup, curDevice, curRes = setup, outputDevice, res
						s.mu.Lock()
						s.device = outputDevice
						s.actualRate = res.opened.Rate
						s.bitPerfect = res.bitPerfect
						s.detail = res.detail
						s.livePlayer = p
						s.mu.Unlock()
					}
				} else if quiesced {
					// A pause left this handle open but stopped; writing a
					// stopped stream fails, so wake it first.
					if rp, ok := p.(player.ReactivatePlayer); ok {
						if err := rp.Reactivate(); err != nil {
							res.err = err
						} else {
							quiesced = false
						}
					} else {
						res.err = errors.New("player: quiesced handle cannot reactivate")
					}
				}
				cmd.ack <- res
			case cmdPause:
				if p != nil {
					if _, ok := p.(player.PauseReleasePlayer); ok {
						_ = p.Drop()
						closeWithin(p)
						s.retirePlayer(p)
						p = nil
					} else if pq, ok := p.(player.PauseQuiescePlayer); ok {
						// Silence the device ring now but keep the handle:
						// closing this backend re-enumerates the DAC.
						if err := pq.Quiesce(); err == nil {
							quiesced = true
						}
					}
				}
				cmd.ack <- openResult{}
			case cmdStop:
				quiesced = false
				if p != nil {
					if cmd.drain {
						_ = p.Drain()
					} else {
						_ = p.Drop()
					}
					if cmd.advance && cmd.drain {
						// The tail is rendered and the source promises the next queued
						// track's SETUP: park the handle instead of releasing the DAC.
						held = &heldHandle{setup: curSetup, device: curDevice, res: curRes}
						holdGen++
						gen := holdGen
						time.AfterFunc(trackReuseWindow, func() { s.expireReuseHold(gen) })
					} else {
						closeWithin(p)
						s.retirePlayer(p)
						p = nil
						held = nil
					}
				}
				s.mu.Lock()
				s.queuedBytes = 0
				s.prebufferLatched = false
				s.mu.Unlock()
				cmd.ack <- openResult{}
			case cmdHoldExpire:
				// A stale timer (a newer hold exists) or a handle that has already
				// been reused or closed must not touch the live pipeline.
				if cmd.gen != holdGen || held == nil || p == nil {
					if cmd.ack != nil {
						cmd.ack <- openResult{}
					}
					continue
				}
				held = nil
				closeWithin(p)
				s.retirePlayer(p)
				p = nil
				s.mu.Lock()
				s.actualRate = 0
				s.bitPerfect = false
				s.mu.Unlock()
				if cmd.ack != nil {
					cmd.ack <- openResult{}
				}
			}
		case chunk := <-pcmCh:
			if p == nil {
				s.addQueued(-int64(len(chunk.pcm)))
				continue
			}
			s.mu.Lock()
			format, isMQA, isDoP, bp := s.setup.Format, s.setup.MQA, s.setup.DoP, s.bitPerfect
			vol := s.volume
			var pct float64
			ramping := false
			if !isMQA && !isDoP {
				pct, ramping = s.rampedPercentLocked(time.Now())
			}
			s.mu.Unlock()
			pcm := chunk.pcm
			if !isMQA && !isDoP {
				if ramping {
					pcm = applyVolumeGain(chunk.pcm, format, percentToGain(pct), !bp)
				} else {
					pcm = applyVolume(chunk.pcm, format, vol, !bp)
				}
			}
			err := p.Write(pcm)
			if err != nil {
				if reason := deviceGoneReason(p, err); reason != "" {
					s.reportDeviceGone(p, reason, err)
					p, held = nil, nil
					curRes = openResult{}
					continue
				}
				// A write failure on a live handle (stale/stopped backend state,
				// backend-specific error) is recovered by rebuilding the output once
				// and retrying the same chunk instead of only reporting an underrun.
				np, outputDevice, res, ok := s.replacePlayer(p, curSetup, curDevice)
				if ok {
					p, curDevice, curRes = np, outputDevice, res
					err = p.Write(pcm)
					if err == nil {
						s.refreshActualRate(p)
						s.addQueued(-int64(len(chunk.pcm)))
						s.mu.Lock()
						s.pts = chunk.pts + uint64(chunk.samples)
						s.mu.Unlock()
						s.publish()
						continue
					}
					if reason := deviceGoneReason(p, err); reason != "" {
						s.reportDeviceGone(p, reason, err)
						p, held = nil, nil
						curRes = openResult{}
						continue
					}
				} else {
					if res.err != nil {
						err = res.err
					}
					p = nil
				}
				if p != nil {
					closeWithin(p)
					s.retirePlayer(p)
					p = nil
				}
				held = nil
				curRes = openResult{}
				s.mu.Lock()
				s.device = ""
				s.actualRate = 0
				s.bitPerfect = false
				s.mu.Unlock()
				s.addQueued(-int64(len(chunk.pcm)))
				_ = s.write(zat.TypeError, zat.Error{SessionID: s.sessionID, Code: zat.ErrUnderrun, Detail: err.Error(), Fatal: false})
				s.publish()
				continue
			}
			s.refreshActualRate(p)
			s.addQueued(-int64(len(chunk.pcm)))
			s.mu.Lock()
			s.pts = chunk.pts + uint64(chunk.samples)
			s.mu.Unlock()
			s.publish()
		}
	}
}

func (s *session) openPlayer(setup zat.Setup, device string) (player.Player, string, openResult) {
	usbTarget := strings.HasPrefix(device, "usb:")
	np, outputDevice := s.c.playerFor(device)
	res := openResult{}
	if setup.MQA || setup.DoP {
		if setup.DoP {
			if dp, ok := np.(player.DoPPlayer); ok {
				res.err = openWithin(func() error { return dp.OpenDoP(setup.Format, setup.Rate, setup.Channels, outputDevice, setup.DSDRate) })
			} else if bp, ok := np.(player.BitPerfectPlayer); ok {
				res.err = openWithin(func() error { return bp.OpenBitPerfect(setup.Format, setup.Rate, setup.Channels, outputDevice) })
			} else {
				res.err = errors.New("此终端构建不支持 MQA/DSD 位完美输出")
			}
		} else if bp, ok := np.(player.BitPerfectPlayer); ok {
			res.err = openWithin(func() error { return bp.OpenBitPerfect(setup.Format, setup.Rate, setup.Channels, outputDevice) })
		} else {
			res.err = errors.New("此终端构建不支持 MQA 位完美输出")
		}
		if res.err == nil {
			if info, ok := np.(interface {
				BitPerfect() (bool, string)
			}); ok {
				res.bitPerfect, res.detail = info.BitPerfect()
			} else {
				res.bitPerfect = true
			}
		}
	} else {
		res.err = openWithin(func() error { return np.Open(setup.Format, setup.Rate, setup.Channels, outputDevice) })
		if res.err != nil && usbTarget {
			closeWithin(np)
			np, outputDevice = s.c.newPlayer(), "default"
			res = openResult{err: openWithin(func() error { return np.Open(setup.Format, setup.Rate, setup.Channels, outputDevice) })}
		}
		if res.err == nil {
			// Normal opens adopt the player's own verdict: an exclusive usbfs
			// claim (and an alsa hw: handle) is a raw path, while the plug and
			// AAudio fallbacks report false and only file their detail. The
			// snapshot masks this with the session volume, so a soft-volume
			// turn-down still drops the badge.
			if info, ok := np.(interface {
				BitPerfect() (bool, string)
			}); ok {
				res.bitPerfect, res.detail = info.BitPerfect()
			}
		}
	}
	if res.err == nil {
		res.opened = openedParams(np, setup)
		if bf, ok := np.(interface{ BufferFrames() int }); ok {
			res.bufferFrames = bf.BufferFrames()
		}
		// A strict session on a DAC with a proven master volume reports the
		// capability instead of forcing the server's software degrade.
		if setup.MQA || setup.DoP {
			if hv, ok := np.(interface{ HardwareVolume() bool }); ok && hv.HardwareVolume() {
				res.hwVolume = true
			}
		}
	}
	return np, outputDevice, res
}

// openWithin bounds one player open. Some streamer firmwares hold the audio
// output exclusively and AAudioStream_open blocks forever; without this guard
// the SETUP ack never returns and the server reports a bare timeout with no
// reason. The abandoned open finishes (and leaks its goroutine) only when the
// platform lets go, which is strictly better than a mute, unanswerable terminal.
// The budget stays under the server's 8s setupWait even with a bounded close.
func openWithin(fn func() error) error {
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		return errors.New("播放器打开超时：系统可能正独占音频输出（数播固件持有 DAC），请改用 usb: 独占设备或释放系统播放器")
	}
}

// closeWithin bounds a player close. Streamer firmware (the DMP-A6 among them)
// can block AAudioStream_close indefinitely; the render goroutine is the single
// serial point for SETUP/PLAY/STOP, so one hung close mutes every later
// command. Abandoning it leaks at most that goroutine.
func closeWithin(p player.Player) {
	if p == nil {
		return
	}
	done := make(chan struct{})
	go func() { _ = p.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func openedParams(np player.Player, setup zat.Setup) zat.OpenedParams {
	opened := zat.OpenedParams{Format: setup.Format, Rate: setup.Rate, Channels: setup.Channels}
	if params, ok := np.(interface{ OpenedParams() zat.OpenedParams }); ok {
		opened = params.OpenedParams()
	}
	if actual, ok := np.(interface{ ActualSampleRate() int }); ok {
		if rate := actual.ActualSampleRate(); rate > 0 {
			opened.Rate = rate
		}
	}
	return opened
}

func (s *session) refreshActualRate(p player.Player) {
	actual, ok := p.(interface{ ActualSampleRate() int })
	if !ok {
		return
	}
	rate := actual.ActualSampleRate()
	if rate <= 0 {
		return
	}
	s.mu.Lock()
	s.actualRate = rate
	s.mu.Unlock()
}

// replacePlayer releases the failed output and opens a fresh handle for the
// current setup, publishing it for status reporting. It is the write-failure
// self-heal path; a failed open leaves the render loop without a live player so
// the source can time out the session and recover on the next SETUP.
func (s *session) replacePlayer(old player.Player, setup zat.Setup, device string) (player.Player, string, openResult, bool) {
	if old != nil {
		closeWithin(old)
		s.retirePlayer(old)
	}
	np, outputDevice, res := s.openPlayer(setup, device)
	if res.err != nil {
		closeWithin(np)
		return nil, outputDevice, res, false
	}
	s.mu.Lock()
	s.device = outputDevice
	s.actualRate = res.opened.Rate
	s.bitPerfect = res.bitPerfect
	if res.detail != "" {
		s.detail = res.detail
	}
	s.livePlayer = np
	s.mu.Unlock()
	return np, outputDevice, res, true
}

// reportDeviceGone releases the dead handle, parks the session in STOPPED, and
// files a NON-fatal device_gone ERROR whose detail leads with the
// machine-readable reason. The connection stays open on purpose: the source
// demotes this session to the node's fallback output over it (a fatal report
// would drop the endpoint and leave the track dead).
func (s *session) reportDeviceGone(p player.Player, reason string, err error) {
	closeWithin(p)
	s.retirePlayer(p)
	detail := zat.DeviceGoneDetail(reason, err.Error())
	s.mu.Lock()
	device, sid := s.device, s.sessionID
	s.state = zat.StateStopped
	s.paused = false
	s.device = ""
	s.actualRate = 0
	s.bitPerfect = false
	s.queuedBytes = 0
	s.detail = detail
	s.mu.Unlock()
	_ = s.write(zat.TypeError, zat.Error{
		SessionID: sid, Code: zat.ErrDeviceGone, Detail: detail, Fatal: false,
	})
	s.c.clearPreferredDevice(device)
	s.publish()
}

func (s *session) renderCommand(ctx context.Context, kind renderCmdKind) (openResult, error) {
	ackCh := make(chan openResult, 1)
	select {
	case s.ctrlCh <- renderCmd{kind: kind, ack: ackCh}:
	case <-ctx.Done():
		return openResult{}, ctx.Err()
	}
	select {
	case res := <-ackCh:
		return res, nil
	case <-time.After(7500 * time.Millisecond):
		// Longer than the bounded close+open worst case (2s+5s+slack) so the
		// real open reason reaches the source, yet inside its 8s setup wait.
		return openResult{}, errors.New("终端播放器控制超时")
	case <-ctx.Done():
		return openResult{}, ctx.Err()
	}
}

// readLoop consumes source frames until the connection closes or ctx is cancelled.
func (s *session) readLoop(ctx context.Context, prebufferMS int) error {
	s.mu.Lock()
	s.prebufferMS = prebufferMS
	s.mu.Unlock()
	go s.statusLoop(ctx)
	go func() {
		<-ctx.Done()
		_ = s.conn.Close()
	}()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		fr, err := zat.ReadFrame(s.conn)
		if err != nil {
			return err
		}
		switch fr.Type {
		case zat.TypeSetup:
			if err := s.handleSetup(ctx, fr); err != nil {
				return err
			}
		case zat.TypePlay:
			var pl zat.Play
			_ = json.Unmarshal(fr.Payload, &pl)
			s.mu.Lock()
			if pl.StartPTS > 0 {
				s.skipUntil = pl.StartPTS
				s.pts = pl.StartPTS
			}
			s.paused = false
			s.mu.Unlock()
			res, err := s.renderCommand(ctx, cmdPlay)
			if err != nil {
				return err
			}
			if res.err != nil {
				s.mu.Lock()
				s.state = zat.StateStopped
				s.paused = false
				s.detail = res.err.Error()
				s.mu.Unlock()
				_ = s.write(zat.TypeError, zat.Error{SessionID: s.sessionID, Code: zat.ErrInternal, Detail: res.err.Error(), Fatal: true})
				s.publish()
				return res.err
			}
			s.mu.Lock()
			s.state = zat.StatePlaying
			s.paused = false
			s.mu.Unlock()
			s.publish()
		case zat.TypePause:
			s.mu.Lock()
			s.paused = true
			s.mu.Unlock()
			if _, err := s.renderCommand(ctx, cmdPause); err != nil {
				return err
			}
			s.mu.Lock()
			s.state = zat.StatePaused
			s.mu.Unlock()
			s.publish()
		case zat.TypeSeek:
			var sk zat.Seek
			_ = json.Unmarshal(fr.Payload, &sk)
			s.seek(sk.PTS)
		case zat.TypeStop:
			var st zat.Stop
			_ = json.Unmarshal(fr.Payload, &st)
			s.stopPlayback(st.Advance)
			// T13: the source stopped this terminal for good (an abandoned
			// resume files exactly this frame). A session parked by an earlier
			// outage waits on the same output device — release it now instead
			// of holding the DAC idle until disconnectHoldWindow expires.
			s.c.releaseHeld(nil)
		case zat.TypeVolume:
			var v zat.Volume
			_ = json.Unmarshal(fr.Payload, &v)
			s.setVolume(v.Volume)
		case zat.TypeSetDevice:
			var d zat.SetDevice
			_ = json.Unmarshal(fr.Payload, &d)
			s.c.SetDevice(d.Device)
		case zat.TypeHostAction:
			var a zat.HostAction
			_ = json.Unmarshal(fr.Payload, &a)
			s.hostAction(a)
		case zat.TypeClockSync:
			var msg zat.ClockSyncMessage
			if json.Unmarshal(fr.Payload, &msg) == nil {
				s.c.clockSync.SetOffset(msg.OffsetNS)
			}
		case zat.TypeTrackMeta:
			var m zat.TrackMeta
			if json.Unmarshal(fr.Payload, &m) == nil {
				s.mu.Lock()
				s.meta = m
				s.mu.Unlock()
				s.publish()
			}
		case zat.TypeAudio:
			s.handleAudio(ctx, fr)
		case zat.TypePing:
			var p zat.Ping
			_ = json.Unmarshal(fr.Payload, &p)
			_ = s.write(zat.TypePong, zat.Pong{Nonce: p.Nonce})
		case zat.TypeTeardown:
			s.stopPlayback(false)
			return nil
		case zat.TypeError:
			var ze zat.Error
			_ = json.Unmarshal(fr.Payload, &ze)
			if ze.Fatal {
				return errors.New("zat source error: " + ze.Code)
			}
		}
	}
}

func (s *session) handleSetup(ctx context.Context, fr zat.Frame) error {
	var su zat.Setup
	if err := json.Unmarshal(fr.Payload, &su); err != nil {
		return nil
	}
	device := su.ALSADevice
	if !su.LockDevice {
		if pref := s.c.PreferredDevice(); pref != "" {
			device = pref
		}
	}
	if device == "" {
		device = "default"
	}
	bpf := su.Format.BytesPerSample() * su.Channels
	if su.MQA || su.DoP {
		su.GainDB = 0
	}
	s.mu.Lock()
	s.sessionID = su.SessionID
	s.setup = su
	s.device = device
	s.pts = 0
	s.skipUntil = 0
	s.paused = false
	s.queuedBytes = 0
	s.frameBytes = bpf
	s.bytesPerMS = su.Rate * bpf / 1000
	s.actualRate = 0
	s.detail = ""
	s.state = zat.StateReady
	// SETUP re-tunes the first-write target for this stream. A zero keeps the
	// HELLO_ACK value, which is what a source that never tunes it sends.
	if su.PrebufferMS > 0 {
		s.prebufferMS = su.PrebufferMS
	}
	s.prebufferLatched = false
	// A deeply paced stream can only bank what the queue can physically hold, so
	// grow the channel to the ceiling the source advertises before any audio for
	// this SETUP can arrive. Swapping here is race-free: the read loop is the
	// only pusher and runs this handler, the render loop re-reads the handle
	// under mu each iteration, and a stale handle with parked chunks is simply
	// dropped (position state was reset above).
	if want := pcmQueueChunksFor(su.BufferCeilMS, s.bytesPerMS); want > cap(s.pcmCh) {
		s.pcmCh = make(chan audioChunk, want)
	}
	if su.MQA || su.DoP {
		s.volume = 100
	}
	s.hwVolume, s.hwPosition = false, 100
	// A fresh session starts at its settled gain: a ramp parked mid-slide by
	// the old track must not bleed into the first chunks of the new one.
	s.rampOn, s.rampFrom, s.rampStart = false, 0, time.Time{}
	s.mu.Unlock()

	ackCh := make(chan openResult, 1)
	select {
	case s.ctrlCh <- renderCmd{kind: cmdSetup, setup: su, device: device, ack: ackCh}:
	case <-ctx.Done():
		return ctx.Err()
	}
	var res openResult
	select {
	case res = <-ackCh:
	case <-time.After(5 * time.Second):
		res.err = errors.New("ALSA 设备打开超时")
	case <-ctx.Done():
		return ctx.Err()
	}
	bufFrames := res.bufferFrames
	if bufFrames <= 0 {
		bufFrames = 4096 // players without a real buffer report keep the historical claim
	}
	ack := zat.SetupAck{
		SessionID: su.SessionID, OK: res.err == nil, BufferFrames: bufFrames, BitPerfect: res.bitPerfect,
		HwVolume: res.hwVolume, Opened: res.opened,
	}
	if res.err != nil {
		ack.Detail = res.err.Error()
	} else if res.detail != "" {
		ack.Detail = res.detail
	}
	s.mu.Lock()
	s.bitPerfect = res.bitPerfect
	// The open probe says whether this handle took ownership of the DAC's
	// master volume; only a strict passthrough hands it the loudness slider.
	s.hwVolume = res.hwVolume && (su.MQA || su.DoP)
	s.hwPosition = 100
	s.mu.Unlock()
	_ = s.write(zat.TypeSetupAck, ack)
	s.publish()
	return nil
}

func (s *session) handleAudio(ctx context.Context, fr zat.Frame) {
	ap, err := zat.DecodeAudio(fr.Payload)
	if err != nil {
		return
	}
	s.mu.Lock()
	fb := s.frameBytes
	paused := s.paused
	skip := s.skipUntil
	playing := s.state == zat.StatePlaying
	s.mu.Unlock()
	if fb <= 0 {
		return
	}
	samples := len(ap.PCM) / fb
	endPTS := ap.PTS + uint64(samples)
	// Discard while paused, before PLAY, or before a forward-seek target. Keeping
	// the read loop draining (rather than blocking) lets control frames through
	// and avoids a pause deadlock; the bounded queue below paces the source.
	if paused || !playing || endPTS <= skip {
		return
	}
	select {
	case s.pcmCh <- audioChunk{pcm: ap.PCM, pts: ap.PTS, samples: samples}:
		s.addQueued(int64(len(ap.PCM)))
	case <-ctx.Done():
	}
}

// hostAction serves HOST_ACTION. A verb this agent never advertised is refused
// on the wire, non-fatally, so the session survives a wrong click. Anything the
// machine does accept stops the stream first: PCM still in flight when logind
// takes the box down comes back as noise, and on suspend the ALSA handle is
// simply gone.
func (s *session) hostAction(a zat.HostAction) {
	s.mu.Lock()
	sid := s.sessionID
	s.mu.Unlock()
	if s.c.powerRun == nil || s.c.powerActions == nil || !slices.Contains(s.c.powerActions(), a.Action) {
		_ = s.write(zat.TypeError, zat.Error{
			SessionID: sid, Code: zat.ErrPowerUnsupported, Fatal: false,
			Detail: "power action " + a.Action + " is not advertised here",
		})
		return
	}
	s.stopPlayback(false)
	if err := s.c.powerRun(a.Action); err != nil {
		_ = s.write(zat.TypeError, zat.Error{SessionID: sid, Code: zat.ErrInternal, Fatal: false, Detail: err.Error()})
	}
}

// enterHold parks a session whose source connection fell over mid-playback: the
// render loop stops writing to the device (queued PCM stays in the software
// buffer) and the current track context survives until the client's reconnect
// either releases this session or the hold window expires. It reports false when
// nothing was actively rendering, so the caller can close the session as usual.
func (s *session) enterHold() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != zat.StatePlaying {
		return false
	}
	s.held = true
	return true
}

// stopPlayback releases the player immediately, except at EOF where the final
// hardware buffer is drained before close. With advance the drained handle is
// instead parked for the auto-advance SETUP that may reuse it (T10 gapless);
// TEARDOWN, host actions and local stops never park.
func (s *session) stopPlayback(advance bool) {
	s.mu.Lock()
	drain := s.setup.TotalSamples > 0 && s.pts >= s.setup.TotalSamples
	s.state = zat.StateStopped
	s.paused = false
	s.mu.Unlock()
	ackCh := make(chan openResult, 1)
	select {
	case s.ctrlCh <- renderCmd{kind: cmdStop, drain: drain, advance: advance, ack: ackCh}:
		<-ackCh
	case <-time.After(2 * time.Second):
	}
	s.publish()
}

// expireReuseHold closes a parked reuse handle whose follow-up SETUP never
// arrived within trackReuseWindow, so a queue that stops at EOF hands the DAC
// back. The render loop ignores the command when its generation no longer
// matches the current hold (the handle was reused, replaced or closed).
func (s *session) expireReuseHold(gen int) {
	select {
	case s.ctrlCh <- renderCmd{kind: cmdHoldExpire, gen: gen}:
	case <-s.stopRender:
	}
}

// deviceReport re-enumerates ALSA outputs when the sound card list changes
// (DAC hotplug) so STATUS refreshes the source's device picker without a
// reconnect. Returns nil when nothing changed.
func (s *session) deviceReport(now time.Time) ([]string, []zat.ALSADevice) {
	sig := cardsSignature()
	if sig == s.cardsSig && !s.devRefresh.IsZero() && (sig != "" || now.Sub(s.devRefresh) < devRefreshEvery) {
		return nil, nil
	}
	s.cardsSig, s.devRefresh = sig, now
	var devs []zat.ALSADevice
	if s.c.devices != nil {
		devs = s.c.devices()
	}
	// The exclusive "usb:" outputs ship only through the USB provider, exactly
	// as in capabilities(); without them the first STATUS tick would wipe them
	// from the source's reported-device registry and gate later plays.
	if s.c.usb != nil {
		for _, d := range s.c.usb.Devices() {
			devs = append(devs, zat.ALSADevice{HW: d.ID, Name: d.Name})
		}
	}
	hws := make([]string, 0, len(devs))
	info := make([]zat.ALSADevice, 0, len(devs))
	for _, d := range devs {
		hws = append(hws, d.HW)
		info = append(info, d)
	}
	return hws, info
}

func (s *session) capabilityReport() *zat.Caps {
	caps := s.c.capabilities()
	encoded, _ := json.Marshal(caps)
	if string(encoded) == s.capsSig {
		return nil
	}
	s.capsSig = string(encoded)
	return &caps
}

func (s *session) statusLoop(ctx context.Context) {
	t := time.NewTicker(statusEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			hws, info := s.deviceReport(time.Now())
			caps := s.capabilityReport()
			s.mu.Lock()
			sid := s.sessionID
			underruns := s.underrunsLocked()
			queueMS, hwMS := s.bufferSplitLocked()
			st := zat.Status{
				SessionID: sid, State: string(s.state), PTS: s.pts,
				BufferMS: queueMS + hwMS, QueueMS: queueMS, HwMS: hwMS,
				ALSADevice: s.device, OutputRate: s.actualRate,
				PrefDevice:  s.c.PreferredDevice(),
				ALSADevices: hws, ALSADeviceInfo: info, Caps: caps,
				ClockOffsetNS: s.c.clockSync.Offset(),
				ClockPPM:      s.c.clockSync.DriftPPM(),
				Underruns:     int(min(underruns, uint64(math.MaxInt32))),
			}
			s.mu.Unlock()
			// Report even before the first SETUP so the source can monitor the
			// live connection and the preferred device while idle.
			if err := s.write(zat.TypeStatus, st); err != nil {
				return
			}
		}
	}
}

// --- local controls ---

func (s *session) togglePause() (bool, error) {
	s.mu.Lock()
	state := s.state
	s.mu.Unlock()
	switch state {
	case zat.StatePlaying:
		s.mu.Lock()
		s.paused = true
		s.mu.Unlock()
		if _, err := s.renderCommand(context.Background(), cmdPause); err != nil {
			s.mu.Lock()
			s.paused = false
			s.mu.Unlock()
			s.publish()
			return false, err
		}
		s.mu.Lock()
		s.state = zat.StatePaused
		s.mu.Unlock()
	case zat.StatePaused:
		s.mu.Lock()
		s.paused = false
		s.mu.Unlock()
		res, err := s.renderCommand(context.Background(), cmdPlay)
		if err != nil {
			s.publish()
			return true, err
		}
		if res.err != nil {
			s.mu.Lock()
			s.state = zat.StateStopped
			s.paused = false
			s.detail = res.err.Error()
			s.mu.Unlock()
			_ = s.write(zat.TypeError, zat.Error{SessionID: s.sessionID, Code: zat.ErrInternal, Detail: res.err.Error(), Fatal: true})
			s.publish()
			return true, res.err
		}
		s.mu.Lock()
		s.state = zat.StatePlaying
		s.paused = false
		s.mu.Unlock()
	}
	s.mu.Lock()
	paused := s.paused
	s.mu.Unlock()
	s.publish()
	return paused, nil
}

func (s *session) localStop() {
	s.mu.Lock()
	sid := s.sessionID
	s.mu.Unlock()
	_ = s.write(zat.TypeTeardown, zat.Teardown{SessionID: sid, Reason: "user_stop"})
	s.stopPlayback(false)
}

func (s *session) seek(pts uint64) {
	s.mu.Lock()
	s.skipUntil = pts
	s.mu.Unlock()
	s.publish()
}

func (s *session) setVolume(v int) {
	if v < 0 {
		v = 0
	}
	if v > 100 {
		v = 100
	}
	s.mu.Lock()
	strict := s.setup.MQA || s.setup.DoP
	target := v
	if strict {
		v = 100 // bit-perfect passthrough must not be scaled in software
	}
	if !strict && v != s.volume {
		// Slide from wherever the ramp currently is, so consecutive drags
		// chain smoothly instead of restarting from the old endpoint.
		cur, _ := s.rampedPercentLocked(time.Now())
		s.rampFrom, s.rampStart, s.rampOn = cur, time.Now(), true
	}
	if strict {
		s.rampOn = false
	}
	s.volume = v
	live := s.livePlayer
	hw := s.hwVolume
	s.mu.Unlock()
	if strict {
		// A DAC whose master volume was armed at open takes the position as a
		// SET_CUR instead: the console moves the hardware, not a gain stage.
		if hvp, ok := live.(interface {
			HardwareVolume() bool
			SetHardwareVolume(int) error
		}); ok && hvp.HardwareVolume() {
			if err := hvp.SetHardwareVolume(target); err == nil {
				s.mu.Lock()
				if s.hwVolume {
					s.hwPosition = target
				} else {
					// First accepted position on a handle that only now proves
					// the control: claim the ownership the open probe deferred.
					s.hwVolume, s.hwPosition = true, target
				}
				s.mu.Unlock()
			}
		} else if hw {
			// The handle lost its hardware control since the probe (unplug into
			// a plain DAC); the slider falls back to reporting the pinned unity.
			s.mu.Lock()
			s.hwVolume, s.hwPosition = false, 100
			s.mu.Unlock()
		}
	}
	s.publish()
}

// volumeRampWindow is how long a software-gain change takes to land: long
// enough that a 60-point step spans several chunks (no cone click), short
// enough that a drag still feels immediate.
const volumeRampWindow = 150 * time.Millisecond

// rampedPercentLocked returns the gain position the next chunk should use.
// Without an active ramp it is the settled volume; at the window's end the
// ramp retires itself and reports the target. Caller holds s.mu.
func (s *session) rampedPercentLocked(now time.Time) (float64, bool) {
	if !s.rampOn {
		return float64(s.volume), false
	}
	el := now.Sub(s.rampStart)
	if el >= volumeRampWindow {
		s.rampOn = false
		return float64(s.volume), false
	}
	f := float64(el) / float64(volumeRampWindow)
	return s.rampFrom + (float64(s.volume)-s.rampFrom)*f, true
}

// percentToGain maps the console's 0..100 position onto a loudness-uniform
// amplitude curve: the MPD exponential (exp(v/25)-1, normalised so 100 lands
// exactly on unity). A linear slider wastes most of its travel on the loudest
// few dB and jumps audibly in the last notches; the curve moves equal distances
// in perceived level. The Android endpoint's dB readout mirrors this formula so
// both shells quote the same loudness for the same position.
func percentToGain(pct float64) float64 {
	if pct >= 100 {
		return 1
	}
	if pct <= 0 {
		return 0
	}
	// e⁴−1 ≈ 53.598 normalises position 100 onto exact unity.
	return (math.Exp(pct/25) - 1) / (math.Exp(4) - 1)
}

// applyVolume scales interleaved little-endian PCM by the soft-volume gain
// (PROTOCOL.md §8). The 0..100 position lands on percentToGain's exponential
// curve; unity (100) returns the input unchanged and 0 returns silence.
// The scale runs in float64 and lands on the output word with round-to-nearest:
// the old integer multiply-truncate pulled negative samples toward zero and
// threw the remainder away, which biased quiet material downward. dither adds
// ±1 LSB TPDF noise before that single rounding, on 16-bit output only — the
// last quantisation step — because wider words leave enough resolution that
// rounding alone stays inaudible (the librespot converter's convention). The
// caller leaves it off for bit-perfect paths, which must stay exact.
func applyVolume(pcm []byte, format zat.Format, volume int, dither bool) []byte {
	if volume >= 100 {
		return pcm
	}
	return applyVolumeGain(pcm, format, percentToGain(float64(volume)), dither)
}

// applyVolumeGain is applyVolume with the gain as a continuous factor already
// mapped through percentToGain: the ramp interpolates in position space and
// maps per chunk instead of quantising to one percent per step. Unity and
// silence keep the callers' shortcuts.
func applyVolumeGain(pcm []byte, format zat.Format, gain float64, dither bool) []byte {
	if gain >= 1 {
		return pcm
	}
	bps := format.BytesPerSample()
	if bps == 0 {
		return pcm
	}
	out := make([]byte, len(pcm))
	if gain <= 0 {
		return out
	}
	for i := 0; i+bps <= len(pcm); i += bps {
		switch bps {
		case 2:
			s := float64(int16(binary.LittleEndian.Uint16(pcm[i:]))) * gain
			if dither {
				s += float64(tpdfLSB())
			}
			binary.LittleEndian.PutUint16(out[i:], uint16(int16(roundClamp(s, math.MaxInt16))))
		case 3:
			v := int32(pcm[i]) | int32(pcm[i+1])<<8 | int32(pcm[i+2])<<16
			if v&0x800000 != 0 {
				v |= ^0xFFFFFF
			}
			r := roundClamp(float64(v)*gain, 0x7FFFFF)
			out[i], out[i+1], out[i+2] = byte(r), byte(r>>8), byte(r>>16)
		case 4:
			v := int32(binary.LittleEndian.Uint32(pcm[i:]))
			binary.LittleEndian.PutUint32(out[i:], uint32(roundClamp(float64(v)*gain, math.MaxInt32)))
		}
	}
	return out
}

// roundClamp rounds to nearest (halves away from zero, so the map is symmetric
// about silence) and keeps the value inside the signed range of the word.
func roundClamp(v float64, max int32) int32 {
	r := math.Round(v)
	if r > float64(max) {
		return max
	}
	if r < -float64(max)-1 {
		return -max - 1
	}
	return int32(r)
}

// ditherState feeds splitmix64: cheap, decorrelated across concurrent
// sessions through the shared atomic counter — good enough for ±1 LSB noise.
var ditherState atomic.Uint64

func ditherNext() uint64 {
	z := ditherState.Add(0x9E3779B97F4A7C15)
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

// tpdfLSB is a triangular dither value in {-1, 0, +1}.
func tpdfLSB() int32 { return int32(ditherNext()&1) + int32(ditherNext()&1) - 1 }
