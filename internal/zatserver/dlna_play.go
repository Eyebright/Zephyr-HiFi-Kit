package zatserver

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"hifihub/server/internal/dlna"
	"hifihub/server/internal/library"
	"hifihub/zat"

	"github.com/google/uuid"
)

// A renderer play is a URL, two SOAP calls, and then a question asked over and over.
//
// The ZAT path owns its clock: it paces frames, so it knows where playback has got to because
// it put it there. A renderer does the opposite — it pulls at its own rate through a buffer
// nobody can see — so everything about a live DLNA session has to be asked of the device. This
// file is that asking: the position poll behind the console's progress bar, the wall-clock
// extrapolation between two answers, the translation of a control frame into the action it
// names, and the re-push that keeps a track playing when its renderer changed address.

// ErrRendererRemoteSource says a renderer cannot be handed a track whose bytes live on a
// WebDAV mount. A pull URL has to be dialled by the device, and the loopback stream that stands
// in for a remote file is reachable only from this machine — so the honest answer is a refusal,
// not a silent track.
var ErrRendererRemoteSource = errors.New("DLNA 设备无法播放网盘曲目：音频由设备自行拉取，网盘流地址仅对本机可见")

// dlnaPollInterval is how often a live renderer is asked where it has reached. Two seconds is
// what a console progress bar needs, and one pair of requests per playing device per two
// seconds is nothing on a LAN — while anything faster starts looking like a monitoring system.
const dlnaPollInterval = 2 * time.Second

// dlnaMissesTolerated is how many unanswered polls end a session. One is a speaker that was
// busy answering something else; four is a device that has left the network.
const dlnaMissesTolerated = 4

// dlnaEndGrace bounds how long past the end of its audio a session is kept open for a renderer
// that never leaves PLAYING. A queue that advances half a minute late is the cheaper failure
// than one that never advances.
const dlnaEndGrace = 30 * time.Second

// dlnaStartGrace is how long a freshly pushed renderer is allowed to answer STOPPED while it
// buffers. Ending the session there would drop the track the user just asked for.
const dlnaStartGrace = 15 * time.Second

// dlnaClockTolerance is how far a device's answer may disagree with this side's estimate before
// the estimate is thrown out and the answer taken outright. Inside it, a disagreement is treated
// as the rounding of a clock that is running at the right speed; outside it, something happened —
// a seek, a restarted track, a speaker that paused without saying so.
const dlnaClockTolerance = 2 * time.Second

// dlnaClockBlend is the fraction of a small disagreement applied per poll, and the weight given
// to one round-trip measurement. Four is enough to settle a drifted estimate within a couple of
// polls while making a device that reports whole seconds read as a smooth line instead of a
// sawtooth.
const dlnaClockBlend = 4

// dlnaSession is the pull side of one renderer play.
type dlnaSession struct {
	mu sync.Mutex
	// stream is what the device fetches. A reconnect mints it again under a new address, so
	// the same bytes stay reachable without a second decision about the format.
	stream dlna.Stream
	pf     pullFormat
	url    string
	// protocol is the DIDL resource descriptor; it is remembered because the device is told it
	// again on every re-push, and a second opinion would be a second decision.
	protocol string
	artURL   string
	track    library.Track
	rate     int
	total    uint64
	// baseSample and baseAt are the last confirmed position and the moment it was confirmed:
	// between two polls the clock carries the position forward.
	baseSample uint64
	baseAt     time.Time
	// rttEMA is the filtered round trip of the position poll. What the device answers describes
	// where it was when it composed the reply, not when this side finished reading it, so the
	// clock is based half a round trip back — otherwise a slow reply is mistaken for a speaker
	// that has fallen behind.
	rttEMA    time.Duration
	playing   bool
	startedAt time.Time
	release   func()
}

// position is where the track has reached, in samples. While the device says it is playing the
// answer advances with wall time; when it says anything else it does not advance at all, so a
// paused speaker stops moving in the console instead of drifting ahead of itself.
func (ds *dlnaSession) position(now time.Time) uint64 {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	return ds.positionLocked(now)
}

func (ds *dlnaSession) positionLocked(now time.Time) uint64 {
	if !ds.playing || ds.rate <= 0 {
		return ds.baseSample
	}
	elapsed := now.Sub(ds.baseAt)
	if elapsed <= 0 {
		return ds.baseSample
	}
	pos := ds.baseSample + uint64(elapsed)/uint64(time.Second)*uint64(ds.rate)
	pos += uint64(elapsed%time.Second) * uint64(ds.rate) / uint64(time.Second)
	if ds.total > 0 && pos > ds.total {
		pos = ds.total
	}
	return pos
}

// confirm records what the device just answered.
func (ds *dlnaSession) confirm(pos uint64, playing bool, now time.Time) {
	ds.mu.Lock()
	ds.baseSample, ds.baseAt, ds.playing = pos, now, playing
	ds.mu.Unlock()
}

// report records a position the device answered and returns the position to publish.
//
// The answer is the truth about the track, but it is a truth sampled every couple of seconds and
// usually rounded: plenty of renderers report RelTime in whole seconds, so snapping the clock to
// each one makes the console's bar step back and forth. While the two agree to within
// dlnaClockTolerance the estimate is moved a fraction of the way toward the answer, which is what
// stops a long play from accumulating a visible error — each poll removes a quarter of what is
// left. Past that window the answer wins outright, because a disagreement that large is an event,
// not jitter, and smoothing it would hide a seek.
//
// rtt is the round trip of the call that produced the answer; the clock is based at the moment
// the device was at that position rather than at the moment the reply was read.
func (ds *dlnaSession) report(answer uint64, playing bool, now time.Time, rtt time.Duration) uint64 {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	ds.rttEMA += (rtt - ds.rttEMA) / dlnaClockBlend
	based := now.Add(-ds.rttEMA / 2)
	if ds.rate <= 0 {
		ds.baseSample, ds.baseAt, ds.playing = answer, based, playing
		return answer
	}
	estimate := ds.positionLocked(now)
	tolerance := uint64(dlnaClockTolerance) * uint64(ds.rate) / uint64(time.Second)
	gap := int64(answer) - int64(estimate)
	if gap < 0 {
		gap = -gap
	}
	if uint64(gap) > tolerance {
		ds.baseSample, ds.baseAt, ds.playing = answer, based, playing
		return ds.positionLocked(now)
	}
	blended := int64(estimate) + (int64(answer)-int64(estimate))/dlnaClockBlend
	if blended < 0 {
		blended = 0
	}
	ds.baseSample, ds.baseAt, ds.playing = uint64(blended), based, playing
	return ds.positionLocked(now)
}

func (ds *dlnaSession) isPlaying() bool {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	return ds.playing
}

func (ds *dlnaSession) currentURL() string {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	return ds.url
}

// moveURL points the live session at a new address and remembers the release that retires it.
func (ds *dlnaSession) moveURL(url string, release func()) {
	ds.mu.Lock()
	ds.url, ds.release = url, release
	ds.mu.Unlock()
}

// drop releases the pull session. Idempotent: the broker's own release is, and so is this.
func (ds *dlnaSession) drop() {
	ds.mu.Lock()
	rel := ds.release
	ds.release = nil
	ds.mu.Unlock()
	if rel != nil {
		rel()
	}
}

// expectedDuration is how long this session's audio should take, from the sample count rather
// than the library row: a CUE segment or a resampled track does not last what its file does.
func (ds *dlnaSession) expectedDuration() time.Duration {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if ds.rate > 0 && ds.total > 0 {
		return time.Duration(ds.total) * time.Second / time.Duration(ds.rate)
	}
	return time.Duration(ds.track.DurationMS) * time.Millisecond
}

// dlnaPlay hands one track to one renderer.
//
// The order is the whole craft here: the stream is published before the device is told its
// address, so the first range request resolves; the seek happens before PLAY, so a start
// position is not heard as a skip back after a second of audio.
func (s *Server) dlnaPlay(e *endpoint, target playbackTarget, track library.Track, path string, remote bool, startMS uint64, paused bool) (string, error) {
	o := e.dlna
	pull := s.pullBroker()
	if pull == nil {
		return "", ErrRendererNotPlayable
	}
	stream, pf, err := s.dlnaStreamFor(o, track, path, remote)
	if err != nil {
		return "", err
	}
	host, err := s.dlnaHost(o)
	if err != nil {
		return "", err
	}
	url, release, err := pull.Mint(net.JoinHostPort(host, strconv.Itoa(pull.Port())), target.DeviceKey, stream)
	if err != nil {
		return "", err
	}
	now := time.Now()
	ds := &dlnaSession{
		stream: stream, pf: pf, url: url, protocol: pf.protocolInfo(),
		artURL: s.dlnaArtworkURL(host, track), track: track, rate: pf.Rate, total: pf.Samples,
		baseAt: now, startedAt: now, release: release,
	}
	r := o.renderer()
	didl := s.dlnaDIDL(ds)
	if err := r.SetAVTransportURI(context.Background(), o.client, url, didl); err != nil {
		release()
		return "", err
	}
	sessionID := "dlna-" + uuid.NewString()
	playCtx, cancel := context.WithCancel(context.Background())
	ps := &playState{
		ctx: playCtx, cancel: cancel, done: make(chan struct{}), sessionID: sessionID,
		trackID: track.ID, deviceKey: target.DeviceKey, resumeCh: make(chan struct{}), seekWake: make(chan struct{}),
		format: pf.Format, channels: pf.Channels, device: target.HW, totalSamples: pf.Samples,
		rate: pf.Rate, dlna: ds, releaseStream: ds.drop,
	}
	if startMS > 0 {
		if serr := r.Seek(context.Background(), o.client, time.Duration(startMS)*time.Millisecond); serr != nil {
			// The audio will start from the beginning instead. That is worth a log, not a
			// failed play: a renderer that rejects an absolute seek is still a renderer.
			slog.Debug("dlna start seek", "node", e.nodeID, "err", serr)
		} else {
			ds.confirm(samplesOf(startMS, pf.Rate), false, time.Now())
		}
	}
	if err := r.Play(context.Background(), o.client, "1"); err != nil {
		release()
		cancel()
		close(ps.done)
		return "", err
	}
	if paused {
		// Play-then-pause, because a renderer that has never started has no pause to take.
		if perr := r.Pause(context.Background(), o.client); perr != nil {
			slog.Debug("dlna pause at start", "node", e.nodeID, "err", perr)
		}
		ps.mu.Lock()
		ps.paused = true
		ps.mu.Unlock()
	}
	if volume := s.deviceVolume(e.nodeID, target.HW); volume != 100 {
		if verr := r.SetVolume(context.Background(), o.client, volume); verr != nil {
			slog.Debug("dlna set volume", "node", e.nodeID, "err", verr)
		}
	}
	s.installDLNAPlay(e, ps, ds, paused)
	return sessionID, nil
}

// dlnaDIDL builds the metadata document for a session from what the session itself decided, so
// a re-push cannot describe the stream differently than the play did.
func (s *Server) dlnaDIDL(ds *dlnaSession) string {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	return dlna.DIDL(dlna.Meta{
		ID: ds.track.ID, Title: ds.track.Title, Artist: ds.track.Artist, Album: ds.track.Album,
		Res: ds.url, Protocol: ds.protocol, ResSize: ds.pf.length(),
		Duration: time.Duration(ds.track.DurationMS) * time.Millisecond, ArtURL: ds.artURL,
	})
}

// installDLNAPlay supersedes whatever this output was doing and publishes the new session. It
// mirrors the ZAT path's single playMu section: reading the old session, cancelling it and
// installing this one have to be one step, or two requests that start together each leave a
// live session pointed at one device.
func (s *Server) installDLNAPlay(e *endpoint, ps *playState, ds *dlnaSession, paused bool) {
	volume := s.deviceVolume(e.nodeID, ps.device)
	e.playMu.Lock()
	old := e.play
	if old != nil {
		old.cancel()
	}
	if old != nil {
		select {
		case <-old.done:
		case <-time.After(8 * time.Second):
			slog.Warn("dlna superseded play did not finish in time", "node", e.nodeID, "session", old.sessionID)
		}
	}
	if ps.ctx.Err() != nil {
		e.playMu.Unlock()
		ps.revokeStream()
		close(ps.done)
		return
	}
	state := zat.StatePlaying
	if paused {
		state = zat.StatePaused
	}
	e.mu.Lock()
	e.play = ps
	e.trackID = ps.trackID
	e.title = ds.track.Title
	e.meta = zat.TrackMeta{
		TrackID: ds.track.ID, Title: ds.track.Title, Artist: ds.track.Artist, Album: ds.track.Album,
		DurationMS: ds.track.DurationMS, Codec: ds.pf.Token, Rate: ds.rate, Channels: ds.pf.Channels,
		SourceRate: ds.track.Rate, SourceBits: ds.track.Bits, BitRate: ds.track.EffectiveBitRate(),
	}
	e.state = state
	e.pts = ds.position(time.Now())
	e.volume = volume
	e.mqa, e.dop, e.dsdRate, e.bitPerfect = false, false, 0, false
	e.converted = ds.pf.Container != "file"
	e.outputRate = ds.rate
	s.syncNodePlayingLocked(e)
	e.mu.Unlock()
	e.playMu.Unlock()

	now := time.Now().Unix()
	_, _ = s.db.Exec(`INSERT INTO sessions
		(id,node_id,proto,source_client,state,format,volume,dac_device,device_key,started_at,ended_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,0)`,
		ps.sessionID, e.nodeID, "upnp", "library", string(state), string(ds.pf.Format), volume, ps.device, ps.deviceKey, now)
	historyID := "h-" + uuid.NewString()
	if _, err := s.db.Exec(`INSERT INTO play_history
		(id,node_id,device_key,track_id,started_at,title,artist,group_artist,album,genre,cover_hash,measured) VALUES(?,?,?,?,?,?,?,?,?,?,?,1)`,
		historyID, e.nodeID, ps.deviceKey, ds.track.ID, now, ds.track.Title, ds.track.Artist, library.AlbumGroupArtistKey(ds.track), ds.track.Album, ds.track.Genre, ds.track.CoverHash); err != nil {
		slog.Warn("dlna record history", "node", e.nodeID, "err", err)
	} else {
		// Same stats-only invalidation as the ZAT path's history write: badges and the
		// history list move, the browse caches a play cannot make wrong stay served.
		if s.lib != nil {
			s.lib.BumpStatsGeneration()
		}
		ps.listening.start(historyID, ds.rate, time.Now())
		if paused {
			ps.listening.gate(false)
		}
	}
	slog.Info("dlna play", "node", e.nodeID, "track", ds.track.ID,
		"format", ds.pf.Token, "rate", ds.rate, "bytes", ds.pf.length())
	go s.monitorDLNA(e, ps)
}

// monitorDLNA follows one renderer play to its end, then tears the session down. Everything it
// decides came from the device; that is what makes a DLNA session's progress bar move.
func (s *Server) monitorDLNA(e *endpoint, ps *playState) {
	reason := s.dlnaFollow(e, ps)
	if reason != "eof" {
		// The device may still be fetching. Telling it to stop is the difference between a
		// queue that moved on and a speaker that plays the next track's first seconds twice.
		o := e.dlna
		if err := o.renderer().Stop(context.Background(), o.client); err != nil {
			slog.Debug("dlna stop on teardown", "node", e.nodeID, "err", err)
		}
	}
	ps.listening.gate(false)
	// Claim the advance while the session still owns the endpoint, exactly as the
	// ZAT stream teardown does, so an idle observer never races the advance start.
	if reason == "eof" {
		s.spawnAdvance(ps.deviceKey, ps.trackID)
	}
	e.mu.Lock()
	if e.play == ps {
		e.state = zat.StateStopped
		e.play = nil
		s.syncNodePlayingLocked(e)
	}
	e.mu.Unlock()
	_, _ = s.db.Exec(`UPDATE sessions SET state=?,ended_at=? WHERE id=?`,
		string(zat.StateStopped), time.Now().Unix(), ps.sessionID)
	ps.revokeStream()
	close(ps.done)
	slog.Info("dlna session ended", "node", e.nodeID, "track", ps.trackID, "reason", reason)
}

// dlnaFollow polls until the track ends, the session is cancelled, or the device stops
// answering. The reasons it returns are the ones the ZAT stream already uses.
func (s *Server) dlnaFollow(e *endpoint, ps *playState) string {
	ds, o := ps.dlna, e.dlna
	misses := 0
	for {
		select {
		case <-ps.ctx.Done():
			return "stopped"
		case <-time.After(dlnaPollInterval):
		}
		if ps.ctx.Err() != nil {
			return "stopped"
		}
		r := o.renderer()
		asked := time.Now()
		uri, _, rel, err := r.GetPositionInfo(context.Background(), o.client)
		rtt := time.Since(asked)
		if err != nil {
			misses++
			if ds.position(time.Now()) >= ds.total && ds.total > 0 {
				return "eof" // it finished and only then went quiet: the music is over
			}
			if misses >= dlnaMissesTolerated {
				slog.Warn("dlna renderer stopped answering", "node", e.nodeID, "err", err)
				return "error"
			}
			continue
		}
		misses = 0
		if uri != "" && uri != ds.currentURL() {
			// The device is playing something else — its own queue, another server, a selection
			// made on the speaker. Polling it as though it were still ours would lie.
			slog.Info("dlna renderer changed source", "node", e.nodeID)
			return "stopped"
		}
		now := time.Now()
		// The estimate first, because the transport branch below asks whether the track is over:
		// that question belongs to the clock this side keeps, not to the answer being filtered.
		pos := ds.position(now)
		playing := ds.isPlaying()
		state, _, sterr := r.GetTransportInfo(context.Background(), o.client)
		if sterr != nil {
			slog.Debug("dlna transport poll", "node", e.nodeID, "err", sterr)
		}
		switch state {
		case "PLAYING", "TRANSITIONING":
			playing = state == "PLAYING"
		case "PAUSED_PLAYING":
			playing = false
		case "NO_MEDIA":
			slog.Info("dlna renderer has no media", "node", e.nodeID)
			return "stopped"
		case "STOPPED":
			if ds.total > 0 && pos+uint64(ps.rate) >= ds.total {
				return "eof"
			}
			if now.Sub(ds.startedAt) < dlnaStartGrace {
				playing = false
				break
			}
			slog.Info("dlna renderer stopped by itself", "node", e.nodeID)
			return "stopped"
		}
		ps.mu.Lock()
		held := ps.paused
		ps.mu.Unlock()
		if held {
			playing = false
		}
		if secs, ok := dlna.ClockSeconds(rel); ok && ps.rate > 0 {
			answer := uint64(secs * float64(ps.rate))
			if ds.total > 0 && answer > ds.total {
				answer = ds.total
			}
			pos = ds.report(answer, playing, now, rtt)
		} else {
			ds.confirm(pos, playing, now)
		}
		ps.listening.gate(playing)
		e.mu.Lock()
		e.pts = pos
		switch {
		case held || state == "PAUSED_PLAYING":
			e.state = zat.StatePaused
		case state == "STOPPED" || state == "NO_MEDIA":
			e.state = zat.StateStopped
		default:
			e.state = zat.StatePlaying
		}
		e.mu.Unlock()
		if ds.total > 0 && pos >= ds.total {
			return "eof"
		}
		if now.After(ds.startedAt.Add(ds.expectedDuration() + dlnaEndGrace)) {
			slog.Debug("dlna end by clock", "node", e.nodeID, "position", pos)
			return "eof"
		}
	}
}

// dlnaControl turns a ZAT control frame into the SOAP action it names, so the shared transport
// paths — pause, resume, stop, seek, volume — drive a renderer without knowing they are doing
// it. A frame with no renderer equivalent answers nothing: SETUP and TRACK_META describe a
// stream the device fetches, not something it can be told over a socket.
func (e *endpoint) dlnaControl(t zat.Type, v any) error {
	o := e.dlna
	r := o.renderer()
	ctx := context.Background()
	switch msg := v.(type) {
	case zat.Play:
		if msg.StartPTS > 0 {
			if err := r.Seek(ctx, o.client, e.sampleTime(msg.StartPTS)); err != nil {
				return err
			}
		}
		if err := r.Play(ctx, o.client, "1"); err != nil {
			return err
		}
		e.dlnaMarkPlaying(true)
		return nil
	case zat.Pause:
		if err := r.Pause(ctx, o.client); err != nil {
			return err
		}
		e.dlnaMarkPlaying(false)
		return nil
	case zat.Stop:
		e.dlnaMarkPlaying(false)
		return r.Stop(ctx, o.client)
	case zat.Seek:
		if err := r.Seek(ctx, o.client, e.sampleTime(msg.PTS)); err != nil {
			return err
		}
		e.dlnaSeekTo(msg.PTS)
		return nil
	case zat.Volume:
		return r.SetVolume(ctx, o.client, msg.Volume)
	default:
		return nil
	}
}

// sampleTime converts a sample position into the clock a renderer seeks by.
func (e *endpoint) sampleTime(samples uint64) time.Duration {
	rate := e.playRate()
	if rate <= 0 {
		return 0
	}
	return time.Duration(samples) * time.Second / time.Duration(rate)
}

func (e *endpoint) playRate() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.play != nil {
		return e.play.rate
	}
	return 0
}

// dlnaMarkPlaying keeps the extrapolation in step with what was just asked for, so the console
// does not show a paused speaker walking forward for the next two seconds.
func (e *endpoint) dlnaMarkPlaying(playing bool) {
	e.mu.Lock()
	ps := e.play
	e.mu.Unlock()
	if ps == nil || ps.dlna == nil {
		return
	}
	ps.dlna.confirm(ps.dlna.position(time.Now()), playing, time.Now())
}

// dlnaSeekTo re-bases the position after a seek the device accepted.
func (e *endpoint) dlnaSeekTo(samples uint64) {
	e.mu.Lock()
	ps := e.play
	if ps != nil {
		e.pts = samples
	}
	e.mu.Unlock()
	if ps == nil || ps.dlna == nil {
		return
	}
	ps.dlna.confirm(samples, ps.dlna.isPlaying(), time.Now())
}

// dlnaRepush puts the current track back on a renderer that moved. A DHCP lease or a bridge
// restart changes the control URLs while a session is alive; without this the console shows a
// track that stopped playing minutes ago.
func (s *Server) dlnaRepush(nodeID string) {
	pull := s.pullBroker()
	e := s.endpoint(nodeID)
	if e == nil || e.dlna == nil || pull == nil {
		return
	}
	e.mu.Lock()
	ps := e.play
	e.mu.Unlock()
	if ps == nil || ps.dlna == nil {
		return
	}
	ds := ps.dlna
	host, err := s.dlnaHost(e.dlna)
	if err != nil {
		slog.Warn("dlna reconnect has no address", "node", nodeID, "err", err)
		return
	}
	hostPort := net.JoinHostPort(host, strconv.Itoa(pull.Port()))
	url, ok := pull.Rehost(ps.deviceKey, hostPort)
	if !ok {
		// The session expired while the device was gone. A fresh stream object for the same
		// track is what a long outage looks like from here.
		minted, release, err := pull.Mint(hostPort, ps.deviceKey, ds.stream)
		if err != nil {
			slog.Warn("dlna reconnect stream", "node", nodeID, "err", err)
			return
		}
		ds.moveURL(minted, release)
		url = minted
	} else {
		// Same token, new address: the release that retires this stream still refers to it.
		ds.setURL(url)
	}
	ds.mu.Lock()
	ds.artURL = s.dlnaArtworkURL(host, ds.track)
	position, playing := ds.baseSample, ds.playing
	ds.mu.Unlock()

	r := e.dlna.renderer()
	ctx := context.Background()
	if err := r.SetAVTransportURI(ctx, e.dlna.client, url, s.dlnaDIDL(ds)); err != nil {
		slog.Warn("dlna reconnect uri", "node", nodeID, "err", err)
		return
	}
	if position > 0 {
		if serr := r.Seek(ctx, e.dlna.client, e.sampleTime(position)); serr != nil {
			slog.Debug("dlna reconnect seek", "node", nodeID, "err", serr)
		}
	}
	if err := r.Play(ctx, e.dlna.client, "1"); err != nil {
		slog.Warn("dlna reconnect play", "node", nodeID, "err", err)
		return
	}
	ds.confirm(position, playing, time.Now())
	e.mu.Lock()
	if e.play == ps {
		e.pts = position
	}
	e.mu.Unlock()
	slog.Info("dlna renderer reconnected", "node", nodeID, "track", ds.track.ID)
}

// setURL records the address a rehosted session is now served at. The token, and with it the
// release that retires the stream, are unchanged.
func (ds *dlnaSession) setURL(url string) {
	ds.mu.Lock()
	ds.url = url
	ds.mu.Unlock()
}

func samplesOf(ms uint64, rate int) uint64 {
	if rate <= 0 {
		return 0
	}
	return ms * uint64(rate) / 1000
}
