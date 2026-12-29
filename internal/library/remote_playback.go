package library

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"hifihub/server/internal/remotestream"
	"hifihub/server/internal/webdav"
)

// PlaybackSource is the playback entry point: it answers "what can a decoder open for this
// track?" for every source kind, and hands back the release that revokes the answer.
//
// A local folder or an SMB share gives back the real path PlaybackPath always returned, with
// a no-op release. A WebDAV source has no file to hand over — its Track.Path is a scratch
// location that does not exist — so it gets a loopback URL instead
// (http://127.0.0.1:<port>/<token>/<trackID>) that internal/remotestream turns into range
// requests against the mount. internal/decode cannot open such a URL and neither can a
// terminal: ffmpeg is the only decoder in this build that reads HTTP, which is why the
// caller must force it. PlaybackSource reports `remote` explicitly rather than leaving the
// caller to string-match a loopback prefix — the API layer needs the same flag to explain a
// refusal, and a prefix test would quietly stop being true the day the broker listens
// somewhere else.
//
// PlaybackPath stays as it was: it is a pure read of the track and mount rows, and the other
// callers (lyrics, the import paths) have no business starting a stream.
func (s *Service) PlaybackSource(ctx context.Context, trackID string) (playbackPath string, remote bool, release func(), err error) {
	noop := func() {}
	// The rows decide the kind, and both reads are pure: taking sourceMu here would queue a
	// play request behind a forty-minute NAS walk.
	t, err := s.GetTrack(trackID)
	if err != nil {
		return "", false, noop, err
	}
	m, err := s.GetMount(t.SourceID)
	if err != nil {
		return "", false, noop, err
	}
	if m.Kind != kindWebDAV && m.Kind != kindBaidu {
		p, perr := s.PlaybackPath(trackID)
		if perr != nil {
			return "", false, noop, perr
		}
		return p, false, noop, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return s.remotePlaybackSource(ctx, t, m)
}

// remotePlaybackSource is the common gate for every cloud play. Everything that can make a
// remote track unplayable is checked HERE, before the caller spends a decoder on it, because
// the alternative is a play that fails inside ffmpeg after the terminal has been handed a
// SETUP: the user hears nothing and the log says "invalid data".
//
// WebDAV has an extra pre-flight: the NAS must prove it honours Range, or every seek would
// download the whole file. Baidu's dlink is a CDN URL that is known to support Range, so the
// probe is skipped and the broker goes straight to opening the stream.
func (s *Service) remotePlaybackSource(ctx context.Context, t Track, m Mount) (string, bool, func(), error) {
	noop := func() {}
	if m.Status != StatusMounted {
		return "", false, noop, fmt.Errorf("%w（%s）", ErrRemoteOffline, remoteFirstOf(m.Share, m.Host))
	}
	if err := remoteFormatRefusal(t); err != nil {
		return "", false, noop, err
	}
	rel, ok := cleanRemotePath(t.RelPath)
	if !ok || rel == "" {
		return "", false, noop, fmt.Errorf("%w：%s", ErrRemotePath, t.RelPath)
	}
	// A CUE sheet indexes whole-album tracks out of one audio file. The remote walk does not
	// read sidecars at all, so a row with a cue window is stale or hand-made, and streaming
	// the audio file behind it would play the entire album from second zero.
	if t.CueEnd > t.CueStart {
		return "", false, noop, fmt.Errorf("%w（CUE 分轨）", ErrRemotePath)
	}
	// WebDAV needs the Range probe: a NAS that answers 200 to a range request turns every
	// seek into a full download that the decoder then misreads as the track. Baidu's dlink
	// is a CDN URL that is known to support Range, so the probe is skipped.
	if m.Kind == kindWebDAV {
		client, err := s.mountedRemoteRaw(m)
		if err != nil {
			return "", false, noop, remoteCredentialError(err)
		}
		defer client.Close()
		probe, cancel := context.WithTimeout(ctx, remoteProbeTimeout)
		defer cancel()
		supports, err := client.SupportsRange(probe, rel)
		if err != nil {
			return "", false, noop, remoteUpstreamError(err)
		}
		if !supports {
			return "", false, noop, ErrRemoteNoRange
		}
	}
	broker, err := s.remoteBroker(func(ctx context.Context, trackID string) (remotestream.ReaderAtCloser, int64, string, error) {
		return s.openCloudStream(ctx, m.ID, trackID)
	})
	if err != nil {
		return "", false, noop, fmt.Errorf("%w：%s", ErrRemoteUnavailable, remoteDetail(err))
	}
	streamURL, release, err := broker.Open(t.ID)
	if err != nil {
		return "", false, noop, remoteBrokerError(err)
	}
	// A pause stops the decoder pulling ranges, and the idle deadline would otherwise
	// collect a session that the play still owns: the user resumes into a 404 and a silent
	// terminal. The hold lives exactly as long as the release the caller was handed, so a
	// play that forgets to release leaks one slot instead of hiding a bug behind a timer.
	hold := broker.Hold(t.ID)
	return streamURL, true, func() {
		hold()
		release()
	}, nil
}

// remoteFormatRefusal is the out-of-scope gate for a remote source, and the only place a
// user learns WHY a track they can see cannot be played.
//
// DSD is refused because a bit-perfect DoP stream must not be resampled on the way, and this
// build's only HTTP-capable decoder is ffmpeg, which decodes DSD to PCM: the terminal would
// hear noise where an album should be. MQA is refused because its original-rate unfold needs
// the first seconds of PCM analysed at play time, and a loopback stream cannot be rewound
// for that. WavPack is refused because no decoder in this build reads it, so the row can
// never become playable.
func remoteFormatRefusal(t Track) error {
	ext := strings.ToLower(path.Ext(filepath.ToSlash(t.RelPath)))
	switch ext {
	case ".dsf", ".dff", ".isds":
		return RemoteDSDRefusal(nil, strings.TrimPrefix(ext, "."))
	case ".wv":
		return RemoteCodecRefusal(ext)
	}
	if t.Codec == "dsd" {
		return RemoteDSDRefusal(nil, remoteFirstOf(t.Container, "dsd"))
	}
	if t.MQA {
		return RemoteMQAError
	}
	// A row the probe could not decode is a row the stream cannot deliver either, and saying
	// so here beats a decoder error three seconds into the play.
	if !t.Decodable && t.Codec != "dsd" {
		return RemoteCodecRefusal(remoteFirstOf(t.Codec, "未知"))
	}
	return nil
}

// The operator-facing refusals. Every one names the fix, because "网盘播放失败" is a message
// that sends someone to a forum rather than to the settings page. They are exported so the
// play entry points can build the exact same sentence instead of paraphrasing it.
var (
	// ErrRemoteOffline is a source that exists but is not reachable right now.
	ErrRemoteOffline = errors.New("未连接网盘源，请先在「音乐源」中连接后播放")
	// ErrRemoteAuth is a credential the server accepted for storage and the NAS refuses.
	ErrRemoteAuth = errors.New("网盘拒绝了账号或密码，请重新填写凭据")
	// ErrRemoteNoRange is the source-level blocker: a server that answers a Range request
	// with the whole file cannot be streamed from at all, and pretending otherwise would
	// play a truncated body as if it were the track.
	ErrRemoteNoRange = errors.New("该网盘不支持分段播放，无法在线播放，请改用 SMB 或本地音乐源")
	// RemoteMQAError is the MQA refusal, named as the API layer wants to call it.
	RemoteMQAError = errors.New("网盘源暂不支持 MQA 在线播放，请改用本地或 SMB 音乐源")
	// ErrRemoteDSD is the DSD refusal; use RemoteDSDRefusal to name the file.
	ErrRemoteDSD = errors.New("网盘源暂不支持 DSD（.dsf/.dff）在线播放，请改用本地或 SMB 音乐源")
	// ErrRemoteCodec is the unsupported-format refusal; use RemoteCodecRefusal to name it.
	ErrRemoteCodec = errors.New("服务端不支持该格式的网盘在线播放，请改用本地或 SMB 音乐源")
	// ErrRemotePath is a row whose remote location cannot be addressed.
	ErrRemotePath = errors.New("该曲目的网盘路径无效，请重新扫描音乐源")
	// ErrRemoteTooMany is the concurrency cap, which clears on its own.
	ErrRemoteTooMany = errors.New("网盘在线播放的并发流已满，请稍后重试")
	// ErrRemoteUnavailable is the honest "the source is there but did not answer".
	ErrRemoteUnavailable = errors.New("网盘源暂时无法读取，请稍后重试")
)

// RemoteDSDRefusal words the DSD refusal, naming the file when the caller knows it. err is
// wrapped when given, so an upstream failure stays reachable with errors.Is.
func RemoteDSDRefusal(err error, name string) error {
	return remoteNamedRefusal(ErrRemoteDSD, err, name)
}

// RemoteCodecRefusal words the unsupported-format refusal for one extension or codec.
func RemoteCodecRefusal(name string) error { return remoteNamedRefusal(ErrRemoteCodec, nil, name) }

func remoteNamedRefusal(base error, err error, name string) error {
	if err != nil {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("%w：%s", base, remoteDetail(err))
		}
		return fmt.Errorf("%w（%s）：%s", base, name, remoteDetail(err))
	}
	if strings.TrimSpace(name) == "" {
		return base
	}
	return fmt.Errorf("%w（%s）", base, name)
}

// remotePlaybackErrors is the closed set of refusals this file produces, kept as a slice so
// a new message cannot be added without also being classified.
var remotePlaybackErrors = []error{
	ErrRemoteOffline, ErrRemoteAuth, ErrRemoteNoRange, ErrRemoteDSD, RemoteMQAError,
	ErrRemoteCodec, ErrRemotePath, ErrRemoteTooMany, ErrRemoteUnavailable,
	remotestream.ErrNotFound,
}

// IsRemotePlayback reports whether a playback failure is permanent for this source kind: the
// stream would never work, however often it is retried. The play entry points need the
// distinction — a refusal must not fall through to a retry that asks the user to tap again,
// and a dead NAS must not be reported as an unsupported format.
func IsRemotePlayback(err error) bool {
	for _, target := range remotePlaybackErrors {
		if errors.Is(err, target) {
			return true
		}
	}
	return errors.Is(err, ErrNotMounted) || errors.Is(err, ErrCredentialUnreadable)
}

// UnsupportedRemotePlayback reports whether the refusal is about the format or the source's
// capabilities (rather than a source that is merely asleep right now), plus the text to show.
func UnsupportedRemotePlayback(err error) (bool, string) {
	if err == nil || !IsRemotePlayback(err) {
		return false, ""
	}
	for _, target := range []error{ErrRemoteDSD, RemoteMQAError, ErrRemoteCodec, ErrRemoteNoRange,
		ErrRemotePath, remotestream.ErrNotFound} {
		if errors.Is(err, target) {
			return true, err.Error()
		}
	}
	return false, err.Error()
}

// openCloudStream is the remotestream dealer: it turns a track id into one opened remote
// object for the lifetime of one range request. It dispatches by mount kind so the broker
// does not need to know whether the bytes come from a WebDAV NAS or a Baidu dlink.
//
// The client is built per request rather than cached with the session on purpose. The
// credential is decrypted here and handed straight to the client; caching would keep the
// password for as long as the session lives, across pauses and source edits, and a source
// whose password was changed would keep being read with the old one. One HEAD per range
// request is the price, and a decoder asks for a handful of ranges per track.
func (s *Service) openCloudStream(ctx context.Context, mountID, trackID string) (remotestream.ReaderAtCloser, int64, string, error) {
	t, err := s.GetTrack(trackID)
	if err != nil {
		return nil, 0, "", err
	}
	m, err := s.GetMount(remoteFirstOf(mountID, t.SourceID))
	if err != nil {
		return nil, 0, "", err
	}
	switch m.Kind {
	case kindWebDAV:
		return s.openRemoteStream(ctx, m, t)
	case kindBaidu:
		return s.openBaiduStream(ctx, m, t)
	default:
		return nil, 0, "", ErrRemoteOffline
	}
}

// openRemoteStream opens one WebDAV track for streaming. The credential is decrypted from
// the mount row, a fresh client is built, and the file is opened. The returned object wraps
// the webdav.Object so Close releases both the body and the idle connection.
func (s *Service) openRemoteStream(ctx context.Context, m Mount, t Track) (remotestream.ReaderAtCloser, int64, string, error) {
	if m.Kind != kindWebDAV || m.Status != StatusMounted {
		return nil, 0, "", ErrRemoteOffline
	}
	rel, ok := cleanRemotePath(t.RelPath)
	if !ok || rel == "" {
		return nil, 0, "", ErrRemotePath
	}
	client, err := s.mountedRemoteRaw(m)
	if err != nil {
		return nil, 0, "", remoteCredentialError(err)
	}
	obj, err := client.Open(ctx, rel)
	if err != nil {
		client.Close()
		return nil, 0, "", remoteUpstreamError(err)
	}
	size := obj.Size()
	if size <= 0 {
		// A gateway may omit Content-Length on HEAD; the indexed size is the only other
		// number available, and it is what the scan recorded from PROPFIND.
		size = t.Size
	}
	return &remoteObject{Object: obj, client: client}, size, remoteContentType(rel), nil
}

// openBaiduStream opens one Baidu track for streaming. The dlink returned by the Baidu API
// is a CDN URL that supports Range requests, which is what makes streaming possible. The
// access token is refreshed as part of Open (the dlink itself is unauthenticated), and the
// returned object wraps the baiduObject so Close releases the client.
func (s *Service) openBaiduStream(ctx context.Context, m Mount, t Track) (remotestream.ReaderAtCloser, int64, string, error) {
	if m.Kind != kindBaidu || m.Status != StatusMounted {
		return nil, 0, "", ErrRemoteOffline
	}
	rel, ok := cleanRemotePath(t.RelPath)
	if !ok || rel == "" {
		return nil, 0, "", ErrRemotePath
	}
	rc, err := s.mountedCloudClient(m)
	if err != nil {
		return nil, 0, "", remoteCredentialError(err)
	}
	// Persist the token after use: Open may have refreshed an expired access token, and
	// the refreshed value must survive to the next play so it does not refresh again.
	defer s.saveBaiduToken(m.ID, rc)
	obj, err := rc.Open(ctx, rel)
	if err != nil {
		rc.Close()
		return nil, 0, "", baiduUpstreamError(err)
	}
	size := obj.Size()
	if size <= 0 {
		size = t.Size
	}
	return &baiduStreamObject{obj: obj, client: rc}, size, remoteContentType(rel), nil
}

// remoteObject couples an opened WebDAV object to the client that made it: Close has to
// release the idle connection as well as the body, or a long queue leaks one connection per
// played track.
type remoteObject struct {
	*webdav.Object
	client *webdav.Client
}

func (o *remoteObject) Close() error {
	err := o.Object.Close()
	o.client.Close()
	return err
}

// ReadAt is the last place a per-request refusal can still become an honest status code.
// webdav classifies "the server answered my Range with the whole file" as its own kind, and
// the proxy only understands its own sentinels: without this translation the decoder gets a
// 502 it will retry forever, instead of the 501 that says this share cannot be streamed at
// all. The object may be shared across goroutines, so the lock the embedded Object uses
// internally is kept by delegating rather than reimplementing.
func (o *remoteObject) ReadAt(p []byte, off int64) (int, error) {
	n, err := o.Object.ReadAt(p, off)
	if err == nil {
		return n, nil
	}
	switch webdav.Kind(err) {
	case webdav.KindRangeUnsupported:
		return n, fmt.Errorf("%w：%s", remotestream.ErrNoRange, remoteDetail(err))
	case webdav.KindNotFound:
		return n, fmt.Errorf("%w：%s", remotestream.ErrNotFound, remoteDetail(err))
	}
	return n, err
}

var _ remotestream.ReaderAtCloser = (*remoteObject)(nil)

// baiduStreamObject couples an opened Baidu object to the client that made it: Close has to
// release the client as well as the body, or a long queue leaks one HTTP client per track.
type baiduStreamObject struct {
	obj    RemoteObject
	client RemoteClient
}

func (o *baiduStreamObject) ReadAt(p []byte, off int64) (int, error) {
	return o.obj.ReadAt(p, off)
}

func (o *baiduStreamObject) Close() error {
	err := o.obj.Close()
	o.client.Close()
	return err
}

var _ remotestream.ReaderAtCloser = (*baiduStreamObject)(nil)

// baiduUpstreamError maps a Baidu API failure onto the message a play request returns.
func baiduUpstreamError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrCredentialUnreadable) {
		return err
	}
	msg := err.Error()
	if strings.Contains(msg, "token") || strings.Contains(msg, "31045") {
		return fmt.Errorf("%w：%s", ErrRemoteAuth, baiduDetail(err))
	}
	if strings.Contains(msg, "not found") || strings.Contains(msg, "errno 6") {
		return fmt.Errorf("%w：%s", remotestream.ErrNotFound, baiduDetail(err))
	}
	if strings.Contains(msg, "connection") || strings.Contains(msg, "dial") {
		return fmt.Errorf("%w：%s", ErrRemoteOffline, baiduDetail(err))
	}
	return fmt.Errorf("%w：%s", ErrRemoteUnavailable, baiduDetail(err))
}

// remoteContentType names the container for the proxy response. ffmpeg probes the bytes
// either way; the header exists so a browser or a support log pointed at the loopback port
// learns what the stream is supposed to be.
func remoteContentType(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".flac":
		return "audio/flac"
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a", ".mp4", ".m4b":
		return "audio/mp4"
	case ".ogg", ".oga":
		return "audio/ogg"
	case ".aif", ".aiff":
		return "audio/aiff"
	case ".ape":
		return "audio/ape"
	case ".dsf", ".dff":
		return "audio/x-dsf"
	default:
		return "application/octet-stream"
	}
}

// remoteCredentialError keeps a sealed-credential failure distinct from a NAS failure: one
// means "retype the password here", the other means "look at your server". remoteDetail is
// used for the text because a net/http error quotes the request URL, which can carry the
// user name.
func remoteCredentialError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrCredentialUnreadable) {
		return err
	}
	if webdav.Kind(err) == webdav.KindAuth {
		return fmt.Errorf("%w：%s", ErrRemoteAuth, remoteDetail(err))
	}
	return remoteUpstreamError(err)
}

// remoteUpstreamError maps a WebDAV failure onto the message a play request returns.
// remoteDetail is already the operator-facing one-liner the source card uses, so a play and
// a card never describe the same outage in two different ways.
func remoteUpstreamError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrCredentialUnreadable) {
		return err
	}
	switch webdav.Kind(err) {
	case webdav.KindRangeUnsupported:
		return ErrRemoteNoRange
	case webdav.KindNotFound:
		return fmt.Errorf("%w：%s", remotestream.ErrNotFound, remoteDetail(err))
	case webdav.KindAuth:
		return fmt.Errorf("%w：%s", ErrRemoteAuth, remoteDetail(err))
	case webdav.KindUnreachable:
		return fmt.Errorf("%w：%s", ErrRemoteOffline, remoteDetail(err))
	}
	return fmt.Errorf("%w：%s", ErrRemoteUnavailable, remoteDetail(err))
}

// remoteBrokerError translates the proxy's own failures. The cap is the one the user can act
// on, so it keeps its own sentence instead of looking like a dead NAS.
func remoteBrokerError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, remotestream.ErrTooManySessions):
		return ErrRemoteTooMany
	case errors.Is(err, remotestream.ErrBadTrackID):
		return fmt.Errorf("%w：%s", ErrRemotePath, remoteDetail(err))
	default:
		return fmt.Errorf("%w：%s", ErrRemoteUnavailable, remoteDetail(err))
	}
}

// The broker registry. internal/library cannot grow a field for it (the Service struct is
// declared in library.go, which this file must not touch), and a broker is not a value: it
// owns a listening socket and a session table that must survive from the first remote play
// to server shutdown. Keying a process-wide map by *Service gives every instance its own
// proxy — so a test's service can neither borrow nor shut down the production one — and
// CloseRemoteSources removes the entry again.
var (
	remoteBrokersMu sync.Mutex
	remoteBrokers   = map[*Service]*remotestream.Broker{}
)

const (
	// remoteStreamSessionTTL is how long a session survives without traffic. A play that is
	// merely paused is not at risk: remotePlaybackSource holds its session until the release
	// runs. The deadline is the backstop for the ones that never got a release at all — a
	// decoder process killed outside this server, or a broker left after a crash.
	remoteStreamSessionTTL = 5 * time.Minute
	// remoteStreamMaxSessions bounds simultaneous remote plays: each holds a loopback
	// connection, an upstream connection and a read buffer. A queue that wants more than
	// this is a queue against a NAS that should not be hammered anyway.
	remoteStreamMaxSessions = 8
	// remoteStreamReadAhead is the per-request prefetch bank in bytes. Baidu answers a
	// cloud play with a burst and then throttles below the track bitrate; keeping ~20
	// seconds of the object in server memory (fetched over several concurrent ranges)
	// converts the burst into slack that rides out the crawl, and stops the upstream
	// socket idling whenever the terminal's own buffer is momentarily full.
	remoteStreamReadAhead = 8 << 20
)

// remoteBroker returns the service's stream proxy, starting it on first use. A server that
// never plays a remote track never binds the loopback port.
//
// The dealer is passed in rather than stored because it closes over the mount whose
// credential it must decrypt, and that credential is never kept: it is read from the row on
// every request.
func (s *Service) remoteBroker(dial remotestream.DealerFunc) (*remotestream.Broker, error) {
	remoteBrokersMu.Lock()
	defer remoteBrokersMu.Unlock()
	if b, ok := remoteBrokers[s]; ok {
		return b, nil
	}
	if dial == nil {
		return nil, ErrRemoteUnavailable
	}
	b, err := remotestream.New(dial,
		remotestream.WithMaxSessions(remoteStreamMaxSessions),
		remotestream.WithIdleTimeout(remoteStreamSessionTTL),
		remotestream.WithReadAhead(remoteStreamReadAhead),
		remotestream.WithThroughput(s.recordRemoteThroughput))
	if err != nil {
		return nil, err
	}
	if err := b.Start(); err != nil {
		return nil, err
	}
	remoteBrokers[s] = b
	return b, nil
}

// RemoteBroker exposes the live proxy for a host that owns the service lifecycle, without
// handing out a way to mint sessions. nil means this instance never played a remote track.
func (s *Service) RemoteBroker() *remotestream.Broker {
	remoteBrokersMu.Lock()
	defer remoteBrokersMu.Unlock()
	return remoteBrokers[s]
}

// CloseRemoteSources stops the stream proxy and forgets the instance. Call it on the way out
// of the process so the loopback port dies with the server instead of outliving it across a
// supervisor restart. Idempotent, and safe for a service that never played a remote track.
func (s *Service) CloseRemoteSources() error {
	remoteBrokersMu.Lock()
	b := remoteBrokers[s]
	delete(remoteBrokers, s)
	remoteBrokersMu.Unlock()
	remoteRatesMu.Lock()
	delete(remoteRates, s)
	remoteRatesMu.Unlock()
	if b == nil {
		return nil
	}
	return b.Shutdown()
}

// The measured-throughput store. Every range request the stream proxy answers carries the
// bytes and the wall time of the upstream reads, which is a free, continuous measurement of
// the real link speed to a mount. The play path consults it to decide how much audio to
// buffer before sound starts, so it lives next to the broker registry and follows the same
// process-wide map convention (the Service struct is declared in library.go, untouched here).
var (
	remoteRatesMu sync.Mutex
	remoteRates   = map[*Service]map[string]*remoteRate{}
)

type remoteRate struct {
	bytesPerSec float64
	seenAt      time.Time
}

const (
	// remoteRateAlpha weights a fresh measurement in the EMA. A single range request is
	// one read burst, not the whole track's average, so the estimate must move gradually;
	// 0.35 still lets a slowed-down link show up within a handful of requests.
	remoteRateAlpha = 0.35
	// remoteRateTTL bounds how stale a reading may be before the play path treats the
	// mount as unmeasured again. Half an hour covers an album's queue and forgets a link
	// whose conditions (VPN, congestion, a different NAS load) have long since changed.
	remoteRateTTL = 30 * time.Minute
)

// recordRemoteThroughput folds one proxied request's measurement into its mount's EMA.
// Runs on a stream request goroutine; GetTrack is a pure read, so it never queues behind a
// scan. Unknown tracks (deleted mid-stream) and non-positive windows are dropped.
func (s *Service) recordRemoteThroughput(trackID string, bytes int64, spent time.Duration) {
	if trackID == "" || bytes <= 0 || spent <= 0 {
		return
	}
	t, err := s.GetTrack(trackID)
	if err != nil || t.SourceID == "" {
		return
	}
	sample := float64(bytes) / spent.Seconds()
	now := time.Now()
	remoteRatesMu.Lock()
	defer remoteRatesMu.Unlock()
	bySource := remoteRates[s]
	if bySource == nil {
		bySource = map[string]*remoteRate{}
		remoteRates[s] = bySource
	}
	r := bySource[t.SourceID]
	if r == nil || now.Sub(r.seenAt) > remoteRateTTL {
		bySource[t.SourceID] = &remoteRate{bytesPerSec: sample, seenAt: now}
		return
	}
	r.bytesPerSec += (sample - r.bytesPerSec) * remoteRateAlpha
	r.seenAt = now
}

// RemoteThroughput reports the measured streaming rate (bytes/second) for one track's mount,
// or ok=false when the mount is unmeasured or the reading went stale.
func (s *Service) RemoteThroughput(trackID string) (bytesPerSec float64, ok bool) {
	t, err := s.GetTrack(trackID)
	if err != nil {
		return 0, false
	}
	return s.remoteSourceThroughput(t.SourceID)
}

func (s *Service) remoteSourceThroughput(sourceID string) (float64, bool) {
	if sourceID == "" {
		return 0, false
	}
	remoteRatesMu.Lock()
	defer remoteRatesMu.Unlock()
	r := remoteRates[s][sourceID]
	if r == nil || time.Since(r.seenAt) > remoteRateTTL {
		return 0, false
	}
	return r.bytesPerSec, true
}

// IsCloudSource reports whether a mount is a public cloud drive (currently Baidu Netdisk)
// rather than a self-hosted remote (WebDAV). The adaptive start-up buffering targets cloud
// links, whose speed the user cannot provision; a LAN NAS stream keeps the historic pacing.
func (s *Service) IsCloudSource(sourceID string) bool {
	if sourceID == "" {
		return false
	}
	m, err := s.GetMount(sourceID)
	return err == nil && m.Kind == kindBaidu
}

func remoteFirstOf(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
