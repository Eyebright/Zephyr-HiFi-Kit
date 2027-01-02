package zatserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"time"

	"hifihub/server/internal/library"
)

// Radio ("随意听") keeps a device's queue fed instead of stopping at its tail.
// It is deliberately not a fifth queue mode: the picker appends ordinary entries
// through the same batched-enqueue path the console uses, so terminals, DLNA,
// handoff, queue/next and the four existing modes keep their current meanings and
// the only new thing in the system is "who appended what to the tail".
//
// Nothing new is invented for storage either. The cooldown signal already lives in
// play_history, and the session marker lives in server_state, which the library
// export never includes: losing a marker costs one restarted sequence, whereas a new
// table would have joined an export that is already over its size ceiling.

const (
	// radioBatch tops the unplayed tail up to this many entries.
	radioBatch = 5
	// radioCountMax caps a listener-set batch size: the console offers a closed dial, and a
	// caller that sends more than this is treated as having lost track of what it meant.
	radioCountMax = 12
	// radioLowWater is how much runway must stay ahead of the cursor: filling only when
	// the tail is empty would race the end-of-track advance and lose that race.
	radioLowWater = 2
	// radioDefaultFrac caps one artist's share of a batch; ceil turns it into a count,
	// so a five-track batch allows two from the same artist.
	radioDefaultFrac = 0.4
	// radioGap is how many recent picks an album stays excluded afterwards.
	radioGap = 2
	// radioArtistSpacing is how many consecutive picks one artist may not appear in. The
	// per-batch quota alone lets a big artist land in every batch back to back, which is
	// the clustering listeners name first, so the tail of the served sequence is held
	// apart as a hard rule that only the last relaxation may break.
	radioArtistSpacing = 4
	// radioFloor keeps a cooled-down row reachable: the claim is that radio downweights
	// rather than buries, so no weight may vanish.
	radioFloor = 0.1
	// radioHalfLife is how long a play keeps holding a track back, and radioPenFloor is
	// the strongest penalty the soft curve may apply.
	radioHalfLife = 18 * time.Hour
	radioPenFloor = 0.5
	// radioTemp spreads the integer score into a weight. A low temperature makes radio a
	// repeat machine, a high one washes the ranking out; the novelty dial moves the
	// cooldown curve instead, so the ranking keeps meaning something.
	radioTemp = 6.0
	// radioFreshShare is the default share of unheard rows in a batch, carried in
	// hundredths of a track between batches so 40% of 5 does not round up forever.
	radioFreshShare = 40
	// radioStateKey is the single server_state row holding every session.
	radioStateKey = "radio_v1"
	// radioStaleAfter is how long without a play makes a known track fresh again.
	radioStaleAfter = 90 * 24 * time.Hour
	// radioReasonKeep is how many served entries keep a reason. A batch is five rows and
	// the console only annotates what the queue can still show, so eight batches of
	// memory covers every visible row without letting the marker grow.
	radioReasonKeep = 40
	// radioReasonCredits caps how many score factors one row may name, keeping the queue
	// sub-line one line. The two status tokens still append, since a cooled-down or
	// relaxed pick needs the part the credits cannot explain.
	radioReasonCredits = 3
	// radioCoolMark is how much a row has to be held back before the console says so. A
	// one percent drag is the curve's tail, not a decision the listener can hear.
	radioCoolMark = 0.9
	// radioRotateEligible is how few servable rows may be left in the slice currently in
	// view before radio re-rolls its seed and reads a different face of the library. One
	// batch's worth is the point where the next fill starts scraping the bottom.
	radioRotateEligible = radioBatch
	// radioRotateHold stops a pool barely larger than the read cap — where a new face buys
	// nothing — from paying a second candidate read on every single fill.
	radioRotateHold = 30 * time.Minute
	// radioBlockMax caps the 「不再推荐」 veto list. The rows ride the same server_state marker
	// as the sessions, so the ceiling is about the marker staying a rounding error in the
	// backup: a few hundred ids is years of refusals for a home library.
	radioBlockMax = 300
)

// radioBatchOf turns a caller's batch-size wish into one the engine can serve: unset or
// unknown values fall back to the default batch, anything past the cap is clamped.
func radioBatchOf(n int) int {
	if n <= 0 {
		return radioBatch
	}
	return min(n, radioCountMax)
}

// Why a fill stopped. The console can only offer one remedy — widening the selection back to
// the whole library — and that is only true for a used-up pool: a failed read and a queue at
// its capacity both keep the listener exactly where they are.
const (
	radioStallPool  = "pool"
	radioStallRead  = "read"
	radioStallQueue = "queue"
)

// radioPoolMax mirrors the library's read cap as a seam, so a test can exhaust a slice
// without a 1,200-row corpus. Production reads the library's own number.
var radioPoolMax = library.RadioPoolMax

// radioFloat64 is a seam for tests; production uses the global math/rand/v2 source.
var radioFloat64 = rand.Float64

// ErrRadioEmpty means radio could not seed a queue: the scope excludes everything,
// nothing in it is playable, or every candidate is already queued.
var ErrRadioEmpty = errors.New("没有可随意听的曲目")

// RadioScope narrows the candidate pool. Empty fields are unrestricted and set ones
// combine with AND, the way the browse filters do.
type RadioScope struct {
	SourceID string `json:"source_id,omitempty"`
	Artist   string `json:"artist,omitempty"`
	Album    string `json:"album,omitempty"`
	Genre    string `json:"genre,omitempty"`
	// Narrow names the axis to read off the seed track instead of naming its values. The
	// console keeps the listener's preference as an axis because all it holds is the track id
	// — the seed's genre and music source live server-side — so the fields get filled in where
	// the anchor snapshot is. Never serialized: a session stores the resolved narrowing only.
	Narrow string `json:"-"`
}

// radioNarrowRungs walks a requested axis down to the wider ones the seed can still carry,
// widest last. A saved preference degrades rather than quietly opening the mix up to the
// whole library, which is not what the listener asked for.
var radioNarrowRungs = map[string][]string{
	"genre":  {"genre", "artist", "source"},
	"album":  {"album", "artist", "source"},
	"artist": {"artist", "source"},
	"source": {"source"},
}

// resolveNarrow turns Narrow into the fields on hand. "library" and an unknown axis both
// mean no narrowing, and no field is read off a seed that does not carry it.
func (sc RadioScope) resolveNarrow(a radioAnchor) RadioScope {
	want := sc.Narrow
	if want == "" {
		sc.Narrow = ""
		return sc
	}
	for _, axis := range radioNarrowRungs[want] {
		switch axis {
		case "genre":
			for _, g := range library.RadioGenres(a.Genres) {
				if g = strings.TrimSpace(g); g != "" {
					return RadioScope{Genre: g}
				}
			}
		case "album":
			if a.Album != "" {
				return RadioScope{Album: a.Album}
			}
		case "artist":
			if a.Artist != "" {
				return RadioScope{Artist: a.Artist}
			}
		case "source":
			if a.SourceID != "" {
				return RadioScope{SourceID: a.SourceID}
			}
		}
	}
	return RadioScope{}
}

// RadioSession is one device's live radio: what it was seeded from, how far it may
// wander, and the bookkeeping that stops consecutive batches from clustering.
type RadioSession struct {
	DeviceKey string      `json:"device_key"`
	NodeID    string      `json:"node_id"`
	Seed      string      `json:"seed"`
	Scope     RadioScope  `json:"scope"`
	Novelty   int         `json:"novelty"`
	// Batch is how many rows one fill aims to leave ahead of the cursor. Zero means the
	// engine default: sessions persisted before the dial existed simply read as default.
	Batch    int         `json:"batch,omitempty"`
	Frac     float64     `json:"max_artist_fraction"`
	FreshPct  int         `json:"fresh_share"`
	AnchorID  string      `json:"anchor_id,omitempty"`
	Anchor    radioAnchor `json:"anchor"`
	CreatedAt int64       `json:"created_at"`
	UpdatedAt int64       `json:"updated_at"`
	Served    int         `json:"served"`
	// FreshCarry is hundredths of a track the fresh quota still owes; LastArtists and
	// LastAlbums hold the tail of the previous batch so the anti-cluster windows survive
	// a batch boundary.
	FreshCarry  int      `json:"fresh_carry"`
	LastArtists []string `json:"last_artists,omitempty"`
	LastAlbums  []string `json:"last_albums,omitempty"`
	// Reasons carries the "why this track" tokens of the entries served so far, newest
	// last. It lives on the session marker rather than on the queue rows because the
	// queue is a plain linear list every terminal reads, and it is bounded: a reason
	// older than the visible tail is worthless.
	Reasons []radioReason `json:"reasons,omitempty"`
	LastErr string        `json:"last_error,omitempty"`
	// Stall names which kind of stop LastErr is, so the console can offer the one remedy that
	// fits. Empty means the last fill succeeded.
	Stall     string `json:"stall,omitempty"`
	LastTopUp int64  `json:"last_top_up,omitempty"`
	// RotatedAt is when the seed was last re-rolled because the slice it cut had too little
	// left to serve. Zero means the session is still on the face it started with.
	RotatedAt int64 `json:"rotated_at,omitempty"`
	// Hints marks a genre-narrowed face that fell back to derived labels (§14.5 mode B): the
	// true-tag pool ran dry, so rows the neighbours label are being admitted too. The console
	// has to say so — a face that quietly widened past the genre the listener picked is the
	// exact disagreement F.8.2 was written against.
	Hints bool `json:"hints,omitempty"`
}

// radioReason is one served entry's disclosure, kept in serving order so the oldest can
// be dropped without a second index.
type radioReason struct {
	TrackID string `json:"track_id"`
	Reason  string `json:"reason"`
}

// radioAnchor is the seed's stored metadata snapshot. Like the listening statistics it
// reads the derived columns, so retagging a library cannot move an established radio
// sideways.
type radioAnchor struct {
	SourceID string `json:"source_id,omitempty"`
	Artist   string `json:"artist,omitempty"`
	Album    string `json:"album,omitempty"`
	Genres   string `json:"genres,omitempty"`
	DurMS    int    `json:"dur_ms,omitempty"`
	// Campaigns are the 企划 keys the seed's own folder path carries. They come from the same
	// dictionary the scan stores, read straight off the path here so starting a radio on a track
	// needs no extra query, and they are the second axis: a seed with no genre at all can still
	// say it is a 发烧 recording.
	Campaigns []string `json:"campaigns,omitempty"`
}

func (a radioAnchor) genreSet() map[string]bool {
	out := make(map[string]bool, 4)
	for _, g := range library.RadioGenres(a.Genres) {
		// An absent genre splits to one empty value; counting it would hand a +10
		// overlap bonus to every pair of untagged tracks.
		if key := strings.ToLower(strings.TrimSpace(g)); key != "" {
			out[key] = true
		}
	}
	return out
}

// RadioStatus is what the console polls alongside the playback state.
type RadioStatus struct {
	Active   bool          `json:"active"`
	Session  *RadioSession `json:"session,omitempty"`
	QueueLen int           `json:"queue_len"`
	Tail     int           `json:"tail"`
	// Draft is a previewed batch waiting for the listener to swap it or confirm it, in queue-row
	// shape so the console renders it with the rows it already knows. Empty when there is no
	// session either, because then the handler leaves the radio field off the response entirely.
	Draft []QueueTrack `json:"draft,omitempty"`
	// DraftUnit names the granularity of the previewed batch: "" is the track batch,
	// "album" means the rows live in DraftAlbums instead and Draft is empty.
	DraftUnit string `json:"draft_unit,omitempty"`
	// DraftAlbums is the album-granular batch: one entry per previewed album, carrying the
	// full track ids so the console can push a selected subset without another round trip.
	DraftAlbums []DraftAlbum `json:"draft_albums,omitempty"`
}

// DraftAlbum is one album of an album-granular draft, already minus whatever the
// queue held when the batch was cut. TrackIDs is what a confirm (or a selected push)
// queues, so the console never has to re-derive an album's membership.
type DraftAlbum struct {
	Artist     string   `json:"artist"`
	Album      string   `json:"album"`
	CoverHash  string   `json:"cover_hash,omitempty"`
	TrackIDs   []string `json:"track_ids"`
	TrackCount int      `json:"track_count"`
	DurationMS int      `json:"duration_ms"`
	Reason     string   `json:"reason,omitempty"`
}

// radioStore guards the in-memory session map, the drafted batches waiting for a confirm, the
// veto list, the top-up single-flight flag and the lazy read of the persisted marker. There is
// at most one session and one draft per playing device, so the whole map is re-marshalled
// whenever it changes.
type radioStore struct {
	mu       sync.Mutex
	loaded   bool
	sessions map[string]*RadioSession
	drafts   map[string]*radioDraft
	// blocked is the 「不再推荐」 veto list, library-wide rather than per-device: refusing a
	// track is a statement about taste, and the listener means it for every speaker. The values
	// are the veto's unix time, which is what the size cap evicts on.
	blocked map[string]int64
	busy    map[string]bool
}

type radioStateFile struct {
	Sessions []*RadioSession  `json:"sessions"`
	Drafts   []*radioDraft    `json:"drafts,omitempty"`
	Blocked  map[string]int64 `json:"blocked,omitempty"`
}

// load reads the server_state marker once per process. A malformed marker is logged and
// dropped rather than blocking playback: radio is an optional layer, and it is reached
// from inside the step paths. Callers hold st.mu.
func (st *radioStore) load(s *Server) {
	if st.loaded {
		return
	}
	st.loaded = true
	if st.sessions == nil {
		st.sessions = map[string]*RadioSession{}
	}
	if st.drafts == nil {
		st.drafts = map[string]*radioDraft{}
	}
	if st.busy == nil {
		st.busy = map[string]bool{}
	}
	if st.blocked == nil {
		st.blocked = map[string]int64{}
	}
	var raw string
	err := s.db.QueryRow(`SELECT value FROM server_state WHERE key=?`, radioStateKey).Scan(&raw)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return
	case err != nil:
		slog.Warn("radio state unreadable", "err", err)
		return
	case raw == "":
		return
	}
	var file radioStateFile
	if err := json.Unmarshal([]byte(raw), &file); err != nil {
		slog.Warn("radio state corrupt, starting clean", "err", err)
		return
	}
	for _, sess := range file.Sessions {
		if sess == nil || sess.DeviceKey == "" {
			continue
		}
		if sess.Frac <= 0 || math.IsNaN(sess.Frac) {
			sess.Frac = radioDefaultFrac
		}
		st.sessions[sess.DeviceKey] = sess
	}
	// Vetoes outlive the sessions they were refused from: a stop closes a face, not a taste.
	if file.Blocked != nil {
		st.blocked = file.Blocked
	}
	// A draft that outlived the process it was made in has usually outlived the mood too, so
	// the freshness rule is applied on the way in rather than trusting the stored timestamp.
	now := time.Now().Unix()
	for _, d := range file.Drafts {
		if d == nil || d.DeviceKey == "" || !radioDraftFresh(d, now) {
			continue
		}
		st.drafts[d.DeviceKey] = d
	}
}

// persist writes the marker. Callers hold st.mu.
func (st *radioStore) persist(s *Server) error {
	file := radioStateFile{
		Sessions: make([]*RadioSession, 0, len(st.sessions)),
		Drafts:   make([]*radioDraft, 0, len(st.drafts)),
	}
	if len(st.blocked) > 0 {
		file.Blocked = make(map[string]int64, len(st.blocked))
		for id, ts := range st.blocked {
			file.Blocked[id] = ts
		}
	}
	for _, sess := range st.sessions {
		file.Sessions = append(file.Sessions, sess)
	}
	for _, d := range st.drafts {
		file.Drafts = append(file.Drafts, d)
	}
	sort.Slice(file.Sessions, func(i, j int) bool { return file.Sessions[i].DeviceKey < file.Sessions[j].DeviceKey })
	sort.Slice(file.Drafts, func(i, j int) bool { return file.Drafts[i].DeviceKey < file.Drafts[j].DeviceKey })
	raw, err := json.Marshal(file)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO server_state(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, radioStateKey, string(raw))
	return err
}

// radioSessionFor builds what a start or a draft would run: the seed naming one face of the
// candidate pool, the anchor snapshot read off the requested track, and the saved narrowing
// resolved against that anchor. It writes nothing, so a drafted batch scores exactly the way a
// served one would without the device holding a session.
func (s *Server) radioSessionFor(target playbackTarget, anchorTrackID string, scope RadioScope, novelty int) (*RadioSession, error) {
	now := time.Now().Unix()
	sess := &RadioSession{
		DeviceKey: target.DeviceKey,
		NodeID:    target.NodeID,
		Seed:      radioNewSeed(),
		Scope:     scope,
		Novelty:   novelty,
		Frac:      radioDefaultFrac,
		FreshPct:  radioFreshShare,
		AnchorID:  anchorTrackID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if anchorTrackID != "" {
		t, err := s.lib.GetTrack(anchorTrackID)
		if err != nil {
			return nil, err
		}
		sess.Anchor = radioAnchor{
			SourceID: t.SourceID,
			Artist:   radioFirstNonEmpty(t.AlbumGroupArtist, t.AlbumArtist, t.Artist),
			Album:    t.Album,
			Genres:   t.Genre,
			DurMS:    t.DurationMS,
		}
		sess.Anchor.Campaigns = library.MatchCampaignsFor(t.RelPath)
	}
	// Read the requested axis off the seed before any pick is made, so a saved preference
	// narrows the very entries the listener sees rather than only the ones after.
	sess.Scope = sess.Scope.resolveNarrow(sess.Anchor)
	return sess, nil
}

// RadioStart opens (or reopens) radio for one playback target and seeds the queue.
// anchorTrackID may be empty for a library-wide mix; when it names a track, that track's
// stored snapshot becomes the coherence anchor and the track itself is not requeued.
func (s *Server) RadioStart(ctx context.Context, nodeID, deviceKey, anchorTrackID string, scope RadioScope, novelty, batch int) (*RadioSession, QueueState, error) {
	if s.lib == nil {
		return nil, QueueState{}, ErrNoSession
	}
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return nil, QueueState{}, err
	}
	novelty = min(max(novelty, 0), 10)
	sess, err := s.radioSessionFor(target, anchorTrackID, scope, novelty)
	if err != nil {
		return nil, QueueState{}, err
	}
	sess.Batch = radioBatchOf(batch)
	s.radio.mu.Lock()
	s.radio.load(s)
	s.radio.sessions[target.DeviceKey] = sess
	// Starting is a decision to stop previewing: a draft left behind would keep showing a
	// batch the listener never confirmed while the session serves a different one.
	delete(s.radio.drafts, target.DeviceKey)
	if err := s.radio.persist(s); err != nil {
		slog.Warn("radio state persist failed", "err", err)
	}
	s.radio.mu.Unlock()
	// Starting radio must make sound even on an empty queue, so this one call may start
	// playback; a device that is already playing is never idle and stays untouched. What it
	// starts is the oldest unplayed row, so a queue with runway keeps hearing itself out
	// before the first radio entry.
	s.radioTopUp(ctx, target, startQueuedRow)
	// The snapshot is a copy, since the caller hands what it returns straight to JSON.
	snap := s.RadioSnapshot(target.DeviceKey)
	q, err := s.QueueDevice(nodeID, deviceKey)
	if err != nil {
		return snap, QueueState{}, err
	}
	// Nothing queued at all is worth reporting: the listener pressed the button and no
	// sound would follow. A queue that already has runway is left alone, since radio
	// starts appending as it drains — that is what "随意听 while a playlist is loaded"
	// has to mean.
	if len(q.Tracks) == 0 {
		msg := "没有可排入队列的曲目"
		if snap != nil && snap.LastErr != "" {
			msg = snap.LastErr
		}
		return snap, q, fmt.Errorf("%w：%s", ErrRadioEmpty, msg)
	}
	return snap, q, nil
}

// RadioSnapshot clones the live session so a caller can read or encode it while a
// background top-up keeps updating the original. Reasons stay behind: the queue view owns
// them, and repeating forty entries in every status poll buys nothing.
func (s *Server) RadioSnapshot(deviceKey string) *RadioSession {
	s.radio.mu.Lock()
	defer s.radio.mu.Unlock()
	s.radio.load(s)
	sess := s.radio.sessions[deviceKey]
	if sess == nil {
		return nil
	}
	clone := *sess
	clone.Reasons = nil
	clone.LastArtists = append([]string(nil), sess.LastArtists...)
	clone.LastAlbums = append([]string(nil), sess.LastAlbums...)
	return &clone
}

// RadioReasons maps the served ids to their disclosure tokens for the web queue read. The
// map is a copy: the handler writes it onto its own queue view, never onto the session.
func (s *Server) RadioReasons(deviceKey string) map[string]string {
	s.radio.mu.Lock()
	defer s.radio.mu.Unlock()
	s.radio.load(s)
	sess := s.radio.sessions[deviceKey]
	if sess == nil || len(sess.Reasons) == 0 {
		return nil
	}
	out := make(map[string]string, len(sess.Reasons))
	for _, r := range sess.Reasons {
		out[r.TrackID] = r.Reason
	}
	return out
}

// RadioSetPrefs retunes a live session in place. Narrowing the pool or pushing the
// novelty dial must not restart the radio: a fresh session drops the served counter and
// the reason table, so the entries already sitting in the queue would lose their "why
// this track" without the tracks themselves moving. The anti-cluster carry stays too —
// the artist spacing describes what the listener just heard, not which filter produced it.
func (s *Server) RadioSetPrefs(ctx context.Context, nodeID, deviceKey string, scope RadioScope, novelty, batch int) (*RadioSession, error) {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return nil, err
	}
	if err := s.radioRetune(target.DeviceKey, scope, novelty, batch); err != nil {
		return nil, err
	}
	// Same fill rule as at start, but never auto-playing: retuning an idle device is still
	// just queue maintenance. A pool the new scope emptied surfaces here as a stall.
	s.radioTopUp(ctx, target, noAutoStart)
	return s.RadioSnapshot(target.DeviceKey), nil
}

func (s *Server) radioRetune(deviceKey string, scope RadioScope, novelty, batch int) error {
	s.radio.mu.Lock()
	defer s.radio.mu.Unlock()
	s.radio.load(s)
	sess, ok := s.radio.sessions[deviceKey]
	if !ok {
		return ErrNoSession
	}
	scope = scope.resolveNarrow(sess.Anchor)
	if sess.Scope.Genre != scope.Genre {
		// A different genre is a fresh promise, so it starts on true labels again and only
		// falls back once that face runs dry.
		sess.Hints = false
	}
	sess.Scope = scope
	sess.Novelty = min(max(novelty, 0), 10)
	// A caller that sends no batch keeps the size the session already runs on: retuning one
	// dial must not silently reset another.
	if batch > 0 {
		sess.Batch = radioBatchOf(batch)
	}
	sess.UpdatedAt = time.Now().Unix()
	if err := s.radio.persist(s); err != nil {
		slog.Warn("radio state persist failed", "err", err)
	}
	return nil
}

// RadioStatus reports the live session and how much queue is left behind it.
func (s *Server) RadioStatus(nodeID, deviceKey string) (RadioStatus, error) {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return RadioStatus{}, err
	}
	out := RadioStatus{}
	if sess := s.RadioSnapshot(target.DeviceKey); sess != nil {
		out.Session, out.Active = sess, true
	}
	out.Draft, out.DraftUnit, out.DraftAlbums = s.RadioDraftRows(target.DeviceKey)
	s.qmu.Lock()
	row, err := s.loadQueue(target.DeviceKey)
	s.qmu.Unlock()
	if err != nil {
		return out, err
	}
	out.QueueLen = len(row.IDs)
	if tail := len(row.IDs) - row.Position - 1; tail > 0 {
		out.Tail = tail
	}
	return out, nil
}

// RadioStop closes the session and drops any drafted batch with it. Entries radio already
// appended stay: stopping radio is not "clear the queue", and the listener may still want to
// hear what was served.
func (s *Server) RadioStop(nodeID, deviceKey string) (bool, error) {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return false, err
	}
	return s.radioStopTarget(target)
}

// radioStopTarget is RadioStop for a caller that already resolved the device. Queue writers use
// this form: they hold the target they were about to persist for, and re-resolving inside the
// lock would let the active device switch underneath them.
func (s *Server) radioStopTarget(target playbackTarget) (bool, error) {
	s.radio.mu.Lock()
	defer s.radio.mu.Unlock()
	s.radio.load(s)
	_, on := s.radio.sessions[target.DeviceKey]
	_, preview := s.radio.drafts[target.DeviceKey]
	if !on && !preview {
		return false, nil
	}
	delete(s.radio.sessions, target.DeviceKey)
	delete(s.radio.drafts, target.DeviceKey)
	if err := s.radio.persist(s); err != nil {
		slog.Warn("radio state persist failed", "err", err)
	}
	return on, nil
}

// radioDraftKeep is how long a drafted batch stays committable. The listener is meant to answer
// it at a glance; a batch older than that describes a mood, a queue and a pool that have all
// moved on, so the panel goes back to offering a fresh read.
const radioDraftKeep = 15 * 60

// ErrRadioNoDraft means a confirm arrived for a batch that was never drafted, was already
// served, or aged out. The console's answer is the same in every case: draft again.
var ErrRadioNoDraft = errors.New("没有待确认的随意听曲目")

// radioDraft is one previewed batch waiting for the listener to swap it or confirm it. It is a
// separate map rather than a flag on RadioSession because every existing session path reads
// "session present" as "radio is on" — the top-up挂点, the retune, the queue view and the stop
// would each need a second condition, and a preview must not be able to append anything to a
// queue on its own. Like the sessions it lives in the server_state marker the library export
// never includes, so losing it costs one re-draft and nothing else.
type radioDraft struct {
	DeviceKey string      `json:"device_key"`
	NodeID    string      `json:"node_id"`
	Seed      string      `json:"seed"`
	Scope     RadioScope  `json:"scope"`
	Novelty   int         `json:"novelty"`
	AnchorID  string      `json:"anchor_id,omitempty"`
	Anchor    radioAnchor `json:"anchor"`
	// Hints carries the widened face a genre-narrowed draft fell back to, so the session the
	// confirm starts keeps reading from it instead of stalling on the dry pool next fill.
	Hints bool `json:"hints,omitempty"`
	// Unit is "album" when the batch was cut album-granular; the Picks are then the best
	// representative track of each album and Albums carries each one's full membership.
	// Empty means the plain track batch. Old persisted drafts simply read as track mode.
	Unit      string            `json:"unit,omitempty"`
	// Count is the batch size this preview was cut at, so 换一批 and veto backfill keep the
	// same rows-on-board the listener agreed to. Zero reads as the engine default.
	Count     int               `json:"count,omitempty"`
	Albums    []radioDraftAlbum `json:"albums,omitempty"`
	CreatedAt int64             `json:"created_at"`
	Picks     []radioPick       `json:"picks"`
}

// radioDraftAlbum is the persisted form of one previewed album: the card the console
// draws plus the ids a confirm queues. TrackIDs already excludes what was queued when
// the batch was cut; a confirm re-checks them, since the library can move under a draft.
type radioDraftAlbum struct {
	Artist     string   `json:"artist"`
	Album      string   `json:"album"`
	CoverHash  string   `json:"cover_hash,omitempty"`
	TrackIDs   []string `json:"track_ids"`
	TrackCount int      `json:"track_count"`
	DurationMS int      `json:"duration_ms"`
	Reason     string   `json:"reason,omitempty"`
}

func radioDraftFresh(d *radioDraft, now int64) bool {
	return d.CreatedAt > 0 && now-d.CreatedAt <= radioDraftKeep
}

// RadioDraft previews one batch for a device that has no radio session: the same candidate read,
// scoring and sampling a fill would run, with nothing written to the queue. The batch already on
// screen is excluded, so 换一批 moves to different rows instead of reshuffling the same five.
// RadioDraft previews one batch for a device: the same candidate read, scoring and sampling a
// fill would run, with nothing written to the queue. The batch already on screen is excluded, so
// 换一批 moves to different rows instead of reshuffling the same five. Behind a running session
// the preview adopts the session's own face rather than the request's — the list stays swappable
// while radio is on, and the confirm there queues to the tail instead of opening a second session.
func (s *Server) RadioDraft(ctx context.Context, nodeID, deviceKey, anchorTrackID string, scope RadioScope, novelty int, unit string, batch int) (string, []QueueTrack, []DraftAlbum, error) {
	if s.lib == nil {
		return "", nil, nil, ErrNoSession
	}
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return "", nil, nil, err
	}
	if unit == "" {
		unit = "track"
	}
	if unit != "track" && unit != "album" {
		return "", nil, nil, fmt.Errorf("未知的预览粒度：%s", unit)
	}
	novelty = min(max(novelty, 0), 10)
	// The queue is read and the previous draft consulted before any library call, so no lock is
	// held across the candidate read — the same ordering the fill path keeps.
	s.qmu.Lock()
	row, err := s.loadQueue(target.DeviceKey)
	s.qmu.Unlock()
	if err != nil {
		return unit, nil, nil, err
	}
	s.radio.mu.Lock()
	s.radio.load(s)
	live := s.radio.sessions[target.DeviceKey]
	prev := s.radio.drafts[target.DeviceKey]
	s.radio.mu.Unlock()
	// Behind a live session the preview keeps the batch size that session tops up at, the
	// same way it adopts the session's face: one dial, one meaning.
	size := radioBatchOf(batch)
	if live != nil {
		size = radioBatchOf(live.Batch)
	}
	var sess *RadioSession
	if live != nil {
		// A value copy: the hint widening below writes through sess, and a preview read
		// must never nudge the running session's bookkeeping.
		c := *live
		sess = &c
	} else {
		sess, err = s.radioSessionFor(target, anchorTrackID, scope, novelty)
		if err != nil {
			return unit, nil, nil, err
		}
	}
	queued := append([]string(nil), row.IDs...)
	// Rows from the batch on screen must not come back on the next press: the pool excludes what
	// is queued, and this excludes what the listener has already looked at and refused.
	if prev != nil && radioDraftFresh(prev, time.Now().Unix()) {
		for _, p := range prev.Picks {
			queued = append(queued, p.ID)
		}
	}
	// Vetoed rows never come back at all: unlike the queue's exclusions, a 「不再推荐」 id is a
	// hard out for as long as the veto stands.
	queued = append(queued, s.radioBlockedCopy()...)
	now := time.Now().Unix()
	poolScope := library.RadioScope{
		SourceID: sess.Scope.SourceID, Artist: sess.Scope.Artist,
		Album: sess.Scope.Album, Genre: sess.Scope.Genre,
		AllowHints: prev != nil && prev.Hints,
	}
	cands, err := s.lib.RadioCandidates(sess.Seed, poolScope, radioPoolMax)
	if err != nil {
		return unit, nil, nil, err
	}
	scored := radioScoreAll(cands, sess, queued, now)
	if len(scored) == 0 && !sess.Hints && poolScope.Genre != "" {
		// Same §14.5 mode B fallback a fill uses: a genre the true tags cannot serve is read from
		// derived labels rather than leaving the listener with an empty preview.
		widened := poolScope
		widened.AllowHints = true
		if picks, ok := s.radioFace(sess.Seed, sess, widened, queued, now); ok && len(picks) > 0 {
			scored, sess.Hints = picks, true
		}
	}
	var picked []radioPick
	var albums []radioDraftAlbum
	if unit == "album" {
		picked, albums, err = s.radioAlbumBatch(prev, queued, scored, size)
		if err != nil {
			return unit, nil, nil, err
		}
	} else {
		if len(scored) == 0 {
			return unit, nil, nil, fmt.Errorf("%w：这个范围内没有可排的曲目", ErrRadioEmpty)
		}
		picked = radioSample(scored, size, radioArtistCap(size, sess.Frac), sess, radioFloat64)
		if len(picked) == 0 {
			return unit, nil, nil, fmt.Errorf("%w：这个范围内没有可排的曲目", ErrRadioEmpty)
		}
	}
	// Titles are the one thing a scorer's row does not carry, and only a preview needs them.
	// In album mode they stand on the representatives; the cards read their names off the album.
	for i := range picked {
		if t, err := s.lib.GetTrack(picked[i].ID); err == nil {
			picked[i].Title = t.Title
		}
	}
	draft := &radioDraft{
		DeviceKey: target.DeviceKey, NodeID: target.NodeID, Seed: sess.Seed,
		Scope: sess.Scope, Novelty: sess.Novelty, AnchorID: sess.AnchorID, Anchor: sess.Anchor,
		Hints: sess.Hints, Unit: unit, Count: size, Albums: albums, CreatedAt: now, Picks: picked,
	}
	s.radio.mu.Lock()
	s.radio.load(s)
	s.radio.drafts[target.DeviceKey] = draft
	if err := s.radio.persist(s); err != nil {
		slog.Warn("radio state persist failed", "err", err)
	}
	s.radio.mu.Unlock()
	return unit, radioDraftRows(draft), draftAlbumView(draft), nil
}

// radioAlbumBatch folds a scored track pool into whole albums. scored arrives ordered by
// score, so walking it once takes the best album first; one album per artist keeps the
// batch from turning into a discography crawl, and the previous batch's albums are skipped
// so 换一批 lands on different records. Each chosen album is then expanded through the
// library — the card queues the whole record, not just the slice the pool happened to hold.
func (s *Server) radioAlbumBatch(prev *radioDraft, queued []string, scored []radioPick, size int) ([]radioPick, []radioDraftAlbum, error) {
	seenAlbums := make(map[string]bool)
	seenArtists := make(map[string]bool)
	if prev != nil && prev.Unit == "album" && radioDraftFresh(prev, time.Now().Unix()) {
		for _, a := range prev.Albums {
			seenAlbums[radioAlbumKey(a.Artist, a.Album)] = true
		}
	}
	skip := make(map[string]bool, len(queued))
	for _, id := range queued {
		skip[id] = true
	}
	reps := make([]radioPick, 0, size)
	out := make([]radioDraftAlbum, 0, size)
	for _, p := range scored {
		if len(out) >= size {
			break
		}
		if p.Album == "" || seenAlbums[radioAlbumKey(p.Artist, p.Album)] || seenArtists[p.Artist] {
			continue
		}
		b, err := s.lib.RadioAlbumBatch(p.Artist, p.Album)
		if err != nil {
			return nil, nil, err
		}
		ids := make([]string, 0, len(b.Tracks))
		dur := 0
		cover := ""
		for _, t := range b.Tracks {
			if skip[t.ID] {
				continue
			}
			ids = append(ids, t.ID)
			dur += t.DurationMS
			if cover == "" {
				cover = t.CoverHash
			}
		}
		if len(ids) == 0 {
			continue
		}
		seenAlbums[radioAlbumKey(p.Artist, p.Album)] = true
		seenArtists[p.Artist] = true
		reps = append(reps, p)
		out = append(out, radioDraftAlbum{
			Artist: p.Artist, Album: p.Album, CoverHash: cover,
			TrackIDs: ids, TrackCount: len(ids), DurationMS: dur, Reason: p.Reason,
		})
	}
	if len(out) == 0 {
		return nil, nil, fmt.Errorf("%w：这个范围内没有可整碟排入的专辑", ErrRadioEmpty)
	}
	return reps, out, nil
}

func radioAlbumKey(artist, album string) string { return artist + "\x00" + album }

// RadioBlock records the row-level 「不再推荐」 vetoes, or removes them again when undo is set.
// A veto is library-wide rather than queue-scoped, and it lands on the live preview at once: the
// refused rows leave the batch and the same face backfills a fresh row, because a one-row veto
// should not leave a half-empty board. Every backfill failure — a read error, a dry pool, a
// confirm that landed meanwhile — simply returns the smaller batch: the veto itself is already
// persisted and this verb never fails on account of the fill.
func (s *Server) RadioBlock(nodeID, deviceKey string, trackIDs []string, undo bool) (string, []QueueTrack, []DraftAlbum, error) {
	if s.lib == nil {
		return "", nil, nil, ErrNoSession
	}
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return "", nil, nil, err
	}
	now := time.Now().Unix()
	s.radio.mu.Lock()
	s.radio.load(s)
	if s.radio.blocked == nil {
		s.radio.blocked = map[string]int64{}
	}
	for _, id := range trackIDs {
		if id == "" {
			continue
		}
		if undo {
			delete(s.radio.blocked, id)
			continue
		}
		s.radio.blocked[id] = now
	}
	if !undo {
		radioEvictBlocked(s.radio.blocked)
	}
	var draft *radioDraft
	if !undo {
		draft = s.radio.drafts[target.DeviceKey]
		if draft != nil && !radioDraftFresh(draft, now) {
			delete(s.radio.drafts, target.DeviceKey)
			draft = nil
		}
		if draft != nil {
			if trimmed := radioDraftWithoutBlocked(draft, s.radio.blocked); trimmed != draft {
				if len(trimmed.Picks) == 0 && len(trimmed.Albums) == 0 {
					delete(s.radio.drafts, target.DeviceKey)
					draft = nil
				} else {
					s.radio.drafts[target.DeviceKey] = trimmed
					draft = trimmed
				}
			}
		}
	}
	if err := s.radio.persist(s); err != nil {
		slog.Warn("radio state persist failed", "err", err)
	}
	s.radio.mu.Unlock()
	if draft != nil {
		s.radioFillDraft(target, draft, now)
	}
	rows, unit, albums := s.RadioDraftRows(target.DeviceKey)
	return unit, rows, albums, nil
}

// radioEvictBlocked caps the veto list by its oldest timestamps: a veto aged far enough is more
// likely a mood the listener grew out of than a standing refusal, and the marker has to stay a
// rounding error in the backup.
func radioEvictBlocked(blocked map[string]int64) {
	if len(blocked) <= radioBlockMax {
		return
	}
	type veto struct {
		id string
		ts int64
	}
	all := make([]veto, 0, len(blocked))
	for id, ts := range blocked {
		all = append(all, veto{id, ts})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].ts != all[j].ts {
			return all[i].ts < all[j].ts
		}
		return all[i].id < all[j].id
	})
	for _, v := range all[:len(all)-radioBlockMax] {
		delete(blocked, v.id)
	}
}

// radioBlockedCopy snapshots the veto list in stable order for an exclusion parameter. Sorted so
// a rescoring under the same face stays byte-identical between reads.
func (s *Server) radioBlockedCopy() []string {
	s.radio.mu.Lock()
	defer s.radio.mu.Unlock()
	s.radio.load(s)
	if len(s.radio.blocked) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.radio.blocked))
	for id := range s.radio.blocked {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// RadioBlockMax is the veto list's ceiling, exported so the API layer can cap a request at the
// storage's own limit rather than a second number that can drift.
func RadioBlockMax() int { return radioBlockMax }

// radioDraftWithoutBlocked copies a drafted batch minus the vetoed rows. An album card is
// whole-record semantics: one vetoed id drops the entire card, because backfilling a half-
// refused record would queue rows the listener never previewed.
func radioDraftWithoutBlocked(d *radioDraft, blocked map[string]int64) *radioDraft {
	out := *d
	touched := false
	picks := make([]radioPick, 0, len(d.Picks))
	for _, p := range d.Picks {
		if blocked[p.ID] > 0 {
			touched = true
			continue
		}
		picks = append(picks, p)
	}
	if touched {
		out.Picks = picks
	}
	if len(d.Albums) > 0 {
		albums := make([]radioDraftAlbum, 0, len(d.Albums))
		for _, a := range d.Albums {
			blockedCard := false
			for _, id := range a.TrackIDs {
				if blocked[id] > 0 {
					blockedCard = true
					break
				}
			}
			if blockedCard {
				touched = true
				continue
			}
			albums = append(albums, a)
		}
		if touched {
			out.Albums = albums
		}
	}
	if !touched {
		return d
	}
	return &out
}

// radioFillDraft brings a vetoed preview back to a full batch off the face the batch was cut
// from. It writes nothing but the draft itself, and a draft that vanished or was swapped while
// the pool was being read is left alone — the fresh batch on screen is not ours to top up.
func (s *Server) radioFillDraft(target playbackTarget, draft *radioDraft, now int64) {
	size := radioBatchOf(draft.Count)
	need := size - len(draft.Picks)
	if draft.Unit == "album" {
		need = size - len(draft.Albums)
	}
	if need <= 0 {
		return
	}
	blockedList := s.radioBlockedCopy()

	s.qmu.Lock()
	row, err := s.loadQueue(target.DeviceKey)
	s.qmu.Unlock()
	if err != nil {
		return
	}
	sess := &RadioSession{
		DeviceKey: target.DeviceKey, NodeID: target.NodeID, Seed: draft.Seed, Scope: draft.Scope,
		Novelty: draft.Novelty, Frac: radioDefaultFrac, FreshPct: radioFreshShare,
		AnchorID: draft.AnchorID, Anchor: draft.Anchor, Hints: draft.Hints,
		CreatedAt: draft.CreatedAt, UpdatedAt: now,
	}
	excl := append([]string(nil), row.IDs...)
	excl = append(excl, blockedList...)
	for _, p := range draft.Picks {
		excl = append(excl, p.ID)
	}
	for _, a := range draft.Albums {
		excl = append(excl, a.TrackIDs...)
	}
	poolScope := library.RadioScope{
		SourceID: sess.Scope.SourceID, Artist: sess.Scope.Artist,
		Album: sess.Scope.Album, Genre: sess.Scope.Genre,
		AllowHints: sess.Hints,
	}
	cands, err := s.lib.RadioCandidates(sess.Seed, poolScope, radioPoolMax)
	if err != nil {
		return
	}
	scored := radioScoreAll(cands, sess, excl, now)
	if len(scored) == 0 && !sess.Hints && poolScope.Genre != "" {
		// The same §14.5 mode B widening the draft and the fill paths fall back to.
		widened := poolScope
		widened.AllowHints = true
		if picks, ok := s.radioFace(sess.Seed, sess, widened, excl, now); ok {
			scored = picks
		}
	}
	if len(scored) == 0 {
		return
	}
	var picked []radioPick
	var albums []radioDraftAlbum
	if draft.Unit == "album" {
		picked, albums, err = s.radioAlbumBatch(draft, excl, scored, size)
		if err != nil || len(albums) == 0 {
			return
		}
		// The batch builder cuts a full batch; the board only has room for the vetoed card's
		// place. reps and cards stay index-aligned, so one cut serves both.
		if len(albums) > need {
			picked, albums = picked[:need], albums[:need]
		}
	} else {
		picked = radioSample(scored, need, radioArtistCap(need, sess.Frac), sess, radioFloat64)
		if len(picked) == 0 {
			return
		}
	}
	for i := range picked {
		if t, err := s.lib.GetTrack(picked[i].ID); err == nil {
			picked[i].Title = t.Title
		}
	}
	s.radio.mu.Lock()
	defer s.radio.mu.Unlock()
	s.radio.load(s)
	if cur := s.radio.drafts[target.DeviceKey]; cur != draft || !radioDraftFresh(cur, now) {
		return
	}
	draft.Picks = append(draft.Picks, picked...)
	if draft.Unit == "album" {
		draft.Albums = append(draft.Albums, albums...)
	}
	if err := s.radio.persist(s); err != nil {
		slog.Warn("radio state persist failed", "err", err)
	}
}

// RadioCommit queues the drafted batch and opens the session it was previewed from, so the next
// tail keeps filling on its own. A batch that aged out or vanished reports ErrRadioNoDraft: the
// panel then offers a fresh read rather than guessing at rows the listener never saw. When the
// device is already on radio there is no session to open, so the batch goes to the tail of the
// queue that session is filling and the running one is returned untouched.
func (s *Server) RadioCommit(ctx context.Context, nodeID, deviceKey string) (*RadioSession, QueueState, error) {
	if s.lib == nil {
		return nil, QueueState{}, ErrNoSession
	}
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return nil, QueueState{}, err
	}
	s.radio.mu.Lock()
	s.radio.load(s)
	draft := s.radio.drafts[target.DeviceKey]
	if draft != nil && !radioDraftFresh(draft, time.Now().Unix()) {
		delete(s.radio.drafts, target.DeviceKey)
		draft = nil
	}
	if draft == nil {
		s.radio.mu.Unlock()
		return nil, QueueState{}, ErrRadioNoDraft
	}
	live := s.radio.sessions[target.DeviceKey]
	s.radio.mu.Unlock()
	if live != nil {
		// The session already tops this device's tail up on its own: 全部推送 with radio on
		// queues the batch behind the same queue rather than opening a second session the
		// listener never asked for. The draft is consumed either way; a failed write puts it
		// back so the press can be retried.
		return s.radioTailPush(ctx, target, nodeID, deviceKey, draft)
	}
	s.radio.mu.Lock()
	sess := &RadioSession{
		DeviceKey: target.DeviceKey, NodeID: target.NodeID, Seed: draft.Seed, Scope: draft.Scope,
		Novelty: draft.Novelty, Frac: radioDefaultFrac, FreshPct: radioFreshShare,
		Batch: radioBatchOf(draft.Count),
		AnchorID: draft.AnchorID, Anchor: draft.Anchor, Hints: draft.Hints,
		CreatedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix(),
	}
	// The batch is dropped before the queue write: a listener pressing confirm twice would
	// otherwise append the same rows twice, and a write that fails restores it explicitly.
	delete(s.radio.drafts, target.DeviceKey)
	s.radio.sessions[target.DeviceKey] = sess
	if err := s.radio.persist(s); err != nil {
		slog.Warn("radio state persist failed", "err", err)
	}
	s.radio.mu.Unlock()

	picked, ids, err := s.radioCommittablePicks(draft)
	if err != nil {
		s.radioRollback(target, sess, draft)
		return nil, QueueState{}, err
	}
	if _, _, err := s.enqueueManyDevice(ctx, target, ids, false, startQueuedRow); err != nil {
		s.radioRollback(target, sess, draft)
		return nil, QueueState{}, err
	}
	now := time.Now().Unix()
	// Advisory, exactly as in the fill path: a failed marker costs at most one repeated pick
	// much later, since the queue itself already holds these rows.
	if err := s.lib.MarkRadioPicks(ids, now); err != nil {
		slog.Warn("radio pick marker failed", "err", err)
	}
	// reseed is true because a draft with no anchor has nothing else to lean on: the first row
	// the listener confirmed is what the rest of the session should cohere around.
	s.commitRadioPicks(target.DeviceKey, sess, picked, true, now)
	snap := s.RadioSnapshot(target.DeviceKey)
	q, err := s.QueueDevice(nodeID, deviceKey)
	if err != nil {
		return snap, QueueState{}, err
	}
	return snap, q, nil
}

// radioCommittable re-checks the drafted ids against the library before they are queued: a row
// deleted or made undecodable since it was previewed is dropped rather than failing the whole
// batch, which would strand the listener with a button that never works.
func (s *Server) radioCommittable(picks []radioPick) ([]radioPick, error) {
	out := make([]radioPick, 0, len(picks))
	for _, p := range picks {
		t, err := s.lib.GetTrack(p.ID)
		if err != nil || !t.Decodable {
			continue
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w：这些曲目已不在可播曲库里", ErrRadioEmpty)
	}
	return out, nil
}

// radioCommittablePicks turns a drafted batch into the ids a confirm queues plus the picks the
// session books. A track draft is its previewed rows. An album draft is the whole records it
// previewed, because that is what the card promised: each surviving track of the album carries
// the album's own disclosure, so the queue rows explain themselves the same way the list did.
func (s *Server) radioCommittablePicks(draft *radioDraft) ([]radioPick, []string, error) {
	if draft.Unit != "album" {
		picked, err := s.radioCommittable(draft.Picks)
		if err != nil {
			return nil, nil, err
		}
		ids := make([]string, 0, len(picked))
		for _, p := range picked {
			ids = append(ids, p.ID)
		}
		return picked, ids, nil
	}
	anchor := make(map[string]radioPick, len(draft.Picks))
	for _, p := range draft.Picks {
		anchor[radioAlbumKey(p.Artist, p.Album)] = p
	}
	out := make([]radioPick, 0, len(draft.Picks))
	for _, a := range draft.Albums {
		seed := anchor[radioAlbumKey(a.Artist, a.Album)]
		for _, id := range a.TrackIDs {
			t, err := s.lib.GetTrack(id)
			if err != nil || !t.Decodable {
				continue
			}
			p := seed
			p.ID, p.Title = id, t.Title
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, nil, fmt.Errorf("%w：这些专辑已不在可播曲库里", ErrRadioEmpty)
	}
	ids := make([]string, 0, len(out))
	for _, p := range out {
		ids = append(ids, p.ID)
	}
	return out, ids, nil
}

// radioTailPush answers a confirm that arrived while radio was already serving the device: the
// batch goes to the tail of the queue it is already filling, and the session keeps running. No
// second session is opened, and the drafted batch is consumed whether the write lands or not.
func (s *Server) radioTailPush(ctx context.Context, target playbackTarget, nodeID, deviceKey string, draft *radioDraft) (*RadioSession, QueueState, error) {
	s.radio.mu.Lock()
	delete(s.radio.drafts, target.DeviceKey)
	if err := s.radio.persist(s); err != nil {
		slog.Warn("radio state persist failed", "err", err)
	}
	s.radio.mu.Unlock()
	picked, ids, err := s.radioCommittablePicks(draft)
	if err != nil {
		return s.RadioSnapshot(target.DeviceKey), QueueState{}, err
	}
	if _, _, err := s.enqueueManyDevice(ctx, target, ids, false, startQueuedRow); err != nil {
		s.radio.mu.Lock()
		if s.radio.drafts[target.DeviceKey] == nil {
			s.radio.drafts[target.DeviceKey] = draft
		}
		s.radio.persist(s)
		s.radio.mu.Unlock()
		return s.RadioSnapshot(target.DeviceKey), QueueState{}, err
	}
	now := time.Now().Unix()
	if err := s.lib.MarkRadioPicks(ids, now); err != nil {
		slog.Warn("radio pick marker failed", "err", err)
	}
	// The listener pushed these rows, so they count toward the batch the session has served but
	// do not move its anchor: the mood it is filling toward was never the listener's to edit.
	s.radio.mu.Lock()
	if sess := s.radio.sessions[target.DeviceKey]; sess != nil {
		sess.Served += len(picked)
		sess.LastArtists = radioTailWindow(sess.LastArtists, picked, radioArtistSpacing, func(p radioPick) string { return p.Artist })
		sess.LastAlbums = radioTailWindow(sess.LastAlbums, picked, radioGap, func(p radioPick) string { return p.Album })
		radioRecordReasons(sess, picked)
		sess.UpdatedAt = now
		if err := s.radio.persist(s); err != nil {
			slog.Warn("radio state persist failed", "err", err)
		}
	}
	s.radio.mu.Unlock()
	snap := s.RadioSnapshot(target.DeviceKey)
	q, err := s.QueueDevice(nodeID, deviceKey)
	if err != nil {
		return snap, QueueState{}, err
	}
	return snap, q, nil
}

// radioRollback undoes a committed session whose queue write failed, keeping the drafted batch so
// the press can be retried. A session that a concurrent start replaced is left alone.
func (s *Server) radioRollback(target playbackTarget, sess *RadioSession, draft *radioDraft) {
	s.radio.mu.Lock()
	defer s.radio.mu.Unlock()
	if s.radio.sessions[target.DeviceKey] == sess {
		delete(s.radio.sessions, target.DeviceKey)
	}
	if _, ok := s.radio.sessions[target.DeviceKey]; !ok {
		s.radio.drafts[target.DeviceKey] = draft
	}
	if err := s.radio.persist(s); err != nil {
		slog.Warn("radio state persist failed", "err", err)
	}
}

// RadioDraftRows is the drafted batch as the console sees it: (rows, unit, albums). Track
// drafts answer in rows, album drafts in albums, and the unit says which half is live. Expired
// drafts are dropped on the way out so a poll never shows a stale batch a later fill contradicts.
func (s *Server) RadioDraftRows(deviceKey string) ([]QueueTrack, string, []DraftAlbum) {
	s.radio.mu.Lock()
	defer s.radio.mu.Unlock()
	s.radio.load(s)
	d := s.radio.drafts[deviceKey]
	if d == nil {
		return nil, "", nil
	}
	if !radioDraftFresh(d, time.Now().Unix()) {
		delete(s.radio.drafts, deviceKey)
		return nil, "", nil
	}
	return radioDraftRows(d), d.Unit, draftAlbumView(d)
}

func radioDraftRows(d *radioDraft) []QueueTrack {
	if d.Unit == "album" {
		// The album cards carry everything the listener reads; repeating the whole membership
		// as queue rows would ship sixty objects a poll to show five cards.
		return nil
	}
	out := make([]QueueTrack, 0, len(d.Picks))
	for _, p := range d.Picks {
		out = append(out, QueueTrack{
			TrackID: p.ID, Title: p.Title, Artist: p.Artist, Album: p.Album,
			DurationMS: p.DurationMS, Decodable: true, Reason: p.Reason,
		})
	}
	return out
}

func draftAlbumView(d *radioDraft) []DraftAlbum {
	if d.Unit != "album" {
		return nil
	}
	out := make([]DraftAlbum, 0, len(d.Albums))
	for _, a := range d.Albums {
		out = append(out, DraftAlbum{
			Artist: a.Artist, Album: a.Album, CoverHash: a.CoverHash,
			TrackIDs: a.TrackIDs, TrackCount: a.TrackCount, DurationMS: a.DurationMS, Reason: a.Reason,
		})
	}
	return out
}

// radioNewSeed names a fresh slice of the candidate pool. The pool is cut by hashing
// seed+"/"+id, so a new seed lands on a nearly disjoint set of rows rather than nudging the
// same window.
func radioNewSeed() string {
	return fmt.Sprintf("rs_%x", time.Now().UnixNano())
}

// radioShouldRotate reports whether the slice in view has too little left to keep serving.
// A read that came back short of the cap proves the pool is exactly what the listener's
// scope allows, so re-rolling the seed would change nothing and the answer is no — running
// out of a narrowed pool is a stop, not a slice to swap.
func radioShouldRotate(read, eligible int, sess *RadioSession, now int64) bool {
	if read < radioPoolMax || eligible >= radioRotateEligible {
		return false
	}
	return now-sess.RotatedAt >= int64(radioRotateHold.Seconds())
}

// radioReroll reads the candidate pool under a fresh seed and rescores it. The queued-id
// exclusion and the anti-cluster tails describe what the listener heard rather than what
// this seed happened to show, so they carry over untouched. A failed read reports false and
// leaves the old face in place: serving from a slice that is running dry beats stalling the
// queue over a read error.
func (s *Server) radioReroll(sess *RadioSession, scope library.RadioScope, queued []string, now int64) ([]radioPick, bool) {
	seed := radioNewSeed()
	picks, ok := s.radioFace(seed, sess, scope, queued, now)
	if ok {
		sess.Seed, sess.RotatedAt = seed, now
	}
	return picks, ok
}

// radioFace reads one candidate slice under a given seed and scores it. A failed read reports
// false and changes nothing: the caller keeps the face it has, because serving from a slice
// that is running dry beats stalling the queue over a read error.
func (s *Server) radioFace(seed string, sess *RadioSession, scope library.RadioScope, queued []string, now int64) ([]radioPick, bool) {
	cands, err := s.lib.RadioCandidates(seed, scope, radioPoolMax)
	if err != nil {
		slog.Warn("radio slice read failed", "err", err)
		return nil, false
	}
	return radioScoreAll(cands, sess, queued, now), true
}

// radioTopUp appends entries until the unplayed tail clears the low-water mark. Both step
// paths call it, which is what makes sequence mode's end-of-queue stop unreachable while a
// session is on. With no session it costs one map read, so ordinary playback sees no
// library traffic at all.
//
// start is startQueuedRow only for RadioStart: a top-up runs inside a step, and letting it
// pick the next track would race the one that step is about to begin. Even on that path the
// rows already queued play before the batch does.
func (s *Server) radioTopUp(ctx context.Context, target playbackTarget, start autoStart) {
	if s.lib == nil {
		return
	}
	s.radio.mu.Lock()
	s.radio.load(s)
	sess := s.radio.sessions[target.DeviceKey]
	if sess == nil || s.radio.busy[target.DeviceKey] {
		s.radio.mu.Unlock()
		return
	}
	s.radio.busy[target.DeviceKey] = true
	s.radio.mu.Unlock()
	defer func() {
		s.radio.mu.Lock()
		delete(s.radio.busy, target.DeviceKey)
		s.radio.mu.Unlock()
	}()

	s.qmu.Lock()
	row, err := s.loadQueue(target.DeviceKey)
	s.qmu.Unlock()
	if err != nil {
		s.markRadioErr(target.DeviceKey, radioStallRead, err)
		return
	}
	tail := len(row.IDs) - row.Position - 1
	if tail >= radioLowWater {
		return
	}
	scope := library.RadioScope{
		SourceID: sess.Scope.SourceID, Artist: sess.Scope.Artist,
		Album: sess.Scope.Album, Genre: sess.Scope.Genre,
		// A face that already fell back stays widened: reading the dry true-tag pool again
		// would refill nothing and the next top-up would stall on a pool that has rows in it.
		AllowHints: sess.Hints,
	}
	cands, err := s.lib.RadioCandidates(sess.Seed, scope, radioPoolMax)
	if err != nil {
		s.markRadioErr(target.DeviceKey, radioStallRead, err)
		return
	}
	now := time.Now().Unix()
	// Vetoed rows are hard exclusions for the fill too: unlike the queue's own ids, they stay
	// out across a seed re-roll and the widening fallback alike.
	excl := append(append([]string(nil), row.IDs...), s.radioBlockedCopy()...)
	scored := radioScoreAll(cands, sess, excl, now)
	if radioShouldRotate(len(cands), len(scored), sess, now) {
		// This face is used up; roll the seed and read a different slice.
		if fresh, ok := s.radioReroll(sess, scope, excl, now); ok {
			scored = fresh
		}
	}
	if len(scored) == 0 && !sess.Hints && scope.Genre != "" {
		// The face the listener narrowed is dry. §14.5 mode B fills it from derived labels
		// rather than stalling — on this library that is the difference between a genre radio
		// and nothing, since the SMB half resolves a genre for barely a fifth of its rows. The
		// flag is what the console needs to say the face went past the genre it was given.
		widened := scope
		widened.AllowHints = true
		if picks, ok := s.radioFace(sess.Seed, sess, widened, excl, now); ok && len(picks) > 0 {
			scored, sess.Hints = picks, true
		}
	}
	if len(scored) == 0 {
		s.markRadioErr(target.DeviceKey, radioStallPool, errors.New("候选池已空"))
		return
	}
	need := max(1, radioBatchOf(sess.Batch)-max(tail, 0))
	picked := radioSample(scored, need, radioArtistCap(need, sess.Frac), sess, radioFloat64)
	if len(picked) == 0 {
		s.markRadioErr(target.DeviceKey, radioStallPool, errors.New("没有可选曲目"))
		return
	}
	ids := make([]string, 0, len(picked))
	for _, p := range picked {
		ids = append(ids, p.ID)
	}
	if _, _, err := s.enqueueManyDevice(ctx, target, ids, false, start); err != nil {
		s.markRadioErr(target.DeviceKey, radioStallQueue, err)
		return
	}
	// Advisory: a failed marker costs at most one repeated pick much later, since the
	// queued-id exclusion above already covers the visible duplicates.
	if err := s.lib.MarkRadioPicks(ids, now); err != nil {
		slog.Warn("radio pick marker failed", "err", err)
	}
	s.commitRadioPicks(target.DeviceKey, sess, picked, tail < 0, now)
}

// commitRadioPicks advances the session bookkeeping once the queue write succeeded. A
// stop/restart that replaced the session meanwhile is not written back.
func (s *Server) commitRadioPicks(deviceKey string, sess *RadioSession, picked []radioPick, reseed bool, now int64) {
	s.radio.mu.Lock()
	defer s.radio.mu.Unlock()
	if s.radio.sessions[deviceKey] != sess {
		return
	}
	sess.Served += len(picked)
	sess.LastArtists = radioTailWindow(sess.LastArtists, picked, radioArtistSpacing, func(p radioPick) string { return p.Artist })
	sess.LastAlbums = radioTailWindow(sess.LastAlbums, picked, radioGap, func(p radioPick) string { return p.Album })
	// Reasons keep the serving order so the oldest rows drop off first, and the cap keeps
	// the marker one bounded row rather than a growing log.
	radioRecordReasons(sess, picked)
	sess.LastTopUp = now
	sess.UpdatedAt = now
	sess.LastErr = ""
	sess.Stall = ""
	// A context-free radio adopts the first entry it served as its anchor, so the next
	// batch leans on something coherent instead of an unbounded genre cloud.
	if reseed && sess.AnchorID == "" && sess.Anchor.Artist == "" {
		sess.AnchorID = picked[0].ID
		sess.Anchor = radioAnchor{SourceID: picked[0].SourceID, Artist: picked[0].Artist, Album: picked[0].Album,
			Genres: picked[0].Genres, DurMS: picked[0].DurationMS, Campaigns: picked[0].Campaigns}
	}
	if err := s.radio.persist(s); err != nil {
		slog.Warn("radio state persist failed", "err", err)
	}
}

func (s *Server) markRadioErr(deviceKey, kind string, err error) {
	s.radio.mu.Lock()
	defer s.radio.mu.Unlock()
	if sess := s.radio.sessions[deviceKey]; sess != nil {
		sess.LastErr = err.Error()
		sess.Stall = kind
		sess.UpdatedAt = time.Now().Unix()
	}
}

// radioPick is one scored candidate carried through the sampler.
type radioPick struct {
	ID     string
	Artist string
	Album  string
	// Title is filled only for a drafted batch, whose rows are shown to the listener before
	// they are queued. The scoring path never needs it: the candidate read is a scorer's row,
	// and a fill writes ids into an ordinary queue that resolves its own titles.
	Title      string
	Genres     string
	SourceID   string
	DurationMS int
	Campaigns  []string
	Weight     float64
	Fresh      bool
	Score      int
	Reason     string
}

// radioScoreAll turns candidate rows into picks ordered for the sampler to draw from.
// Rows already in the queue are dropped outright: the queue is what the listener can
// see, so a repeat there is a visible bug rather than a matter of taste.
func radioScoreAll(cands []library.RadioCandidate, sess *RadioSession, queued []string, now int64) []radioPick {
	anchor := sess.Anchor.genreSet()
	skip := make(map[string]bool, len(queued))
	for _, id := range queued {
		skip[id] = true
	}
	out := make([]radioPick, 0, len(cands))
	for _, c := range cands {
		if c.ID == sess.AnchorID || skip[c.ID] {
			continue
		}
		score, fresh, why := radioScore(c, sess, anchor)
		weight := radioWeight(score, c, sess, now)
		// The cooldown is read twice — once inside radioWeight, once here for the label —
		// because the label has to describe the penalty the weight actually carries.
		if pen, cooled := radioCooldown(c, sess, now); cooled && pen < radioCoolMark {
			why = radioAddToken(why, radioTokenCooling)
		}
		out = append(out, radioPick{
			ID: c.ID, Artist: c.Artist, Album: c.Album, Genres: c.Genre, SourceID: c.SourceID,
			DurationMS: c.DurationMS, Campaigns: c.Campaigns,
			Weight: weight, Fresh: fresh, Score: score, Reason: why,
		})
	}
	// Equal scores must not decide by primary key, so scramble first and then sort
	// stably by score.
	shuffleShuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

// The reason tokens form a closed set the console translates. They name credits only — a
// penalty explains what was pushed down, not why this row won — plus the two status flags
// that would otherwise read as a bug: a row served despite a recent play, and a batch whose
// anti-cluster rules had to give way.
const (
	radioTokenGenre   = "genre"
	radioTokenGenre2  = "genre2"
	radioTokenUnheard = "unheard"
	radioTokenArtist  = "artist"
	radioTokenLoved   = "loved"
	radioTokenFav     = "fav"
	radioTokenAway    = "away"
	radioTokenPace    = "pace"
	radioTokenCooling = "cooling"
	radioTokenLoose   = "loose"
	// Derived-label credits. A hint may never name a genre: it says what the rows around this
	// file are tagged with, not what this file is. Two tokens cover the four grouping sources
	// because the listener can check both the same way — the artist, or the folder an album
	// sits in.
	radioTokenHintArtist = "hint_artist"
	radioTokenHintNear   = "hint_near"
	// Campaign credits name which 企划 the two rows share, and that is the checkable kind of
	// claim: the word sits in the folder the file lives in, so the listener can open it. One
	// token per dictionary key keeps the set closed — the console owns the wording in three
	// languages, so renaming a chip never touches a stored row.
	radioTokenPlanTest     = "plan_test_pressing"
	radioTokenPlanLive     = "plan_live"
	radioTokenPlanAudio    = "plan_audiophile"
	radioTokenPlanInstr    = "plan_instrumental"
	radioTokenPlanRemaster = "plan_remaster"
)

const (
	// radioHintStrong is a derived label at or above the routeable tier (§14.1: dominance ≥0.8).
	// Half of a real genre credit, because it is an inference about neighbours.
	radioHintStrong = 5
	// radioHintWeak is a derived label in the ranking-only band (0.6–0.8). It moves the ranking
	// and stays silent, which is what §14.5 asks of a guess that is not decisive.
	radioHintWeak = 2
)

const (
	// radioCampaignCredit is a shared 企划: the same kind of release. It is a fact about the two
	// rows rather than an inference about neighbours — that is why it is not tiered like a hint —
	// but it says how a disc was made, not what the listener is in the mood for, so it sits below
	// the artist link (5) and beside a completion signal (4).
	radioCampaignCredit = 4
)

// radioSharedCampaign returns the first campaign key both rows carry, in the seed's order. Two
// slices of at most two keys, so this stays a scan rather than a set built per candidate.
func radioSharedCampaign(cams []string, anchor []string) string {
	for _, a := range anchor {
		for _, c := range cams {
			if a == c {
				return a
			}
		}
	}
	return ""
}

// radioCampaignToken maps a dictionary key onto its reason token. An unknown key credits nothing:
// the console drops a token it has no wording for, and a chip with no text reads as a bug.
func radioCampaignToken(key string) string {
	switch key {
	case library.CampaignTestPressing:
		return radioTokenPlanTest
	case library.CampaignLive:
		return radioTokenPlanLive
	case library.CampaignAudiophile:
		return radioTokenPlanAudio
	case library.CampaignInstrumental:
		return radioTokenPlanInstr
	case library.CampaignRemaster:
		return radioTokenPlanRemaster
	}
	return ""
}

// radioScore is the explainable integer half of the ranking: shared genre, artist,
// favourite and freshness bonuses against an album penalty, plus a completion signal only
// when there is more than one sample to average. The third result names the credits, which
// is the same arithmetic read backwards, so it cannot drift from the score.
func radioScore(c library.RadioCandidate, sess *RadioSession, anchor map[string]bool) (int, bool, string) {
	s := 0
	why := make([]string, 0, radioReasonCredits+2)
	mark := func(points int, token string) {
		s += points
		// Credits are issued in descending point order, so the cap drops the weakest
		// factor rather than the one that actually decided the pick. A silent credit
		// (radioHintWeak) passes no token on purpose: the score moves, the sentence does not.
		if points > 0 && token != "" && len(why) < radioReasonCredits {
			why = append(why, token)
		}
	}
	// "Fresh" drives the discovery quota, so it is a flag the sampler enforces, not just
	// another bonus.
	fresh := c.PlayCount == 0 || (c.LastPlayed > 0 && time.Since(time.Unix(c.LastPlayed, 0)) > radioStaleAfter)
	if shared := min(radioGenreOverlap(c.Genre, anchor), 2); shared > 0 {
		if shared > 1 {
			mark(10*shared, radioTokenGenre2)
		} else {
			mark(10*shared, radioTokenGenre)
		}
	} else if pts, tok := radioHintCredit(c.Hints, anchor); pts > 0 {
		// Only a row that earns nothing from its own labels borrows the neighbours'. A row that
		// is tagged and overlaps would otherwise claim a genre it never carried.
		mark(pts, tok)
	}
	if c.PlayCount == 0 {
		mark(6, radioTokenUnheard)
	}
	if sess.Anchor.Artist != "" && radioSameName(c.Artist, sess.Anchor.Artist) {
		mark(5, radioTokenArtist)
	}
	if tok := radioCampaignToken(radioSharedCampaign(c.Campaigns, sess.Anchor.Campaigns)); tok != "" {
		mark(radioCampaignCredit, tok)
	}
	if c.PlaysWindow >= 2 {
		// One sample is not a rate. muse averages the whole history; in a home library a
		// single unlucky skip would otherwise move a track by three points permanently.
		rate := float64(c.Measured) / float64(c.PlaysWindow)
		if rate >= 0.8 {
			mark(4, radioTokenLoved)
		} else if rate <= 0.3 {
			s -= 3
		}
	}
	if c.Favorited {
		mark(3, radioTokenFav)
	}
	if fresh && c.PlayCount > 0 {
		mark(3, radioTokenAway)
	}
	if sess.Anchor.DurMS > 0 && c.DurationMS > 0 {
		if r := float64(c.DurationMS) / float64(sess.Anchor.DurMS); r >= 0.7 && r <= 1.3 {
			mark(1, radioTokenPace)
		}
	}
	if sess.Anchor.Album != "" && radioSameName(c.Album, sess.Anchor.Album) {
		s -= 2
	}
	return s, fresh, strings.Join(why, "|")
}

// radioAddToken appends a status flag to a row's reason, keeping the list duplicate-free and
// bounded. Reasons are short by contract: the console renders them inline in a queue row.
func radioAddToken(reason, token string) string {
	if token == "" {
		return reason
	}
	if reason == "" {
		return token
	}
	if len(strings.Split(reason, "|")) >= radioReasonCredits+2 {
		return reason
	}
	for _, t := range strings.Split(reason, "|") {
		if t == token {
			return reason
		}
	}
	return reason + "|" + token
}

// radioWeight turns the integer score into a sampling weight, then applies the cooldown
// curve. exp() alone would be fatal for cooled-down rows: a score of -12 at this
// temperature is e^-2 and anything below the floor is unreachable, which would quietly
// turn "downweight" into "excluded".
func radioWeight(score int, c library.RadioCandidate, sess *RadioSession, now int64) float64 {
	w := math.Exp(float64(score) / radioTemp)
	if pen, ok := radioCooldown(c, sess, now); ok {
		w *= pen
	}
	switch {
	case math.IsNaN(w), math.IsInf(w, 0):
		return radioFloor
	case w < radioFloor:
		return radioFloor
	case w > 1e6:
		return 1e6
	}
	return w
}

// radioCooldown borrows GrooveIQ's multiplicative shape: the penalty decays with a
// half-life and saturates on a burst of plays. Two departures are deliberate. The burst
// factor starts above zero instead of at a third of a play, because in a home library a
// single recent listen is still a strong "just heard that". And the gap is measured from
// whichever came later, the play or the queueing, so an unheard batch does not read as
// untouched.
func radioCooldown(c library.RadioCandidate, sess *RadioSession, now int64) (float64, bool) {
	at := max(c.LastPlayed, c.LastPicked)
	if at <= 0 {
		return 0, false
	}
	gap := time.Duration(now-at) * time.Second
	if gap < 0 {
		gap = 0
	}
	burst := min(1.0, 0.5+float64(c.PlaysRecent)/3)
	strength := radioAlpha(sess.Novelty) * math.Pow(0.5, gap.Hours()/radioHalfLife.Hours()) * burst
	return min(max(1-strength, radioPenFloor), 1.0), true
}

// radioAlpha maps the novelty dial onto cooldown strength: a conservative radio keeps
// known tracks held back longer, an exploratory one lets them cool back in faster.
func radioAlpha(novelty int) float64 {
	return 0.95 - 0.06*float64(min(max(novelty, 0), 10))
}

// radioHintCredit turns a row's derived labels into a credit against the anchor's genres.
// The strongest overlapping hint decides both the size and whether anything is said at all:
// at the routeable tier the disclosure names the source (同藝人 / 同專輯), below it the credit
// stays silent. A hint never yields a genre claim, and an anchor with no genre of its own
// cannot be matched by a guess about someone else's.
func radioHintCredit(hints []library.GenreHint, anchor map[string]bool) (int, string) {
	if len(anchor) == 0 {
		return 0, ""
	}
	best := 0
	for _, h := range hints {
		if h.Weight < library.GenreHintFloor || !anchor[strings.ToLower(strings.TrimSpace(h.Genre))] {
			continue
		}
		if h.Weight > best {
			best = h.Weight
		}
	}
	switch {
	case best >= library.GenreHintRouteable:
		return radioHintStrong, radioHintToken(hints, best)
	case best >= library.GenreHintFloor:
		return radioHintWeak, ""
	}
	return 0, ""
}

// radioHintToken reports the source behind the winning weight. Two hints tied at one weight
// take the stronger grouping rule, which is the order §14.1 measured them in.
func radioHintToken(hints []library.GenreHint, weight int) string {
	tok := ""
	rank := func(source string) string {
		switch source {
		case library.HintArtist:
			return radioTokenHintArtist
		case library.HintFolder, library.HintAlbum, library.HintCover:
			return radioTokenHintNear
		}
		return ""
	}
	for _, h := range hints {
		if h.Weight != weight {
			continue
		}
		candidate := rank(h.Source)
		if candidate == "" {
			continue
		}
		if tok == "" || candidate == radioTokenHintArtist {
			tok = candidate
		}
	}
	return tok
}

// radioGenreOverlap counts shared logical genres, skipping the empty sentinel so two untagged
// rows never credit each other.
func radioGenreOverlap(genre string, anchor map[string]bool) int {
	if len(anchor) == 0 {
		return 0
	}
	seen := make(map[string]bool, 4)
	for _, g := range library.RadioGenres(genre) {
		if key := strings.ToLower(strings.TrimSpace(g)); key != "" && anchor[key] {
			seen[key] = true
		}
	}
	return len(seen)
}

// radioArtistCap turns the fraction into a per-batch count. A nonsense fraction must not
// silently mean "no artist limit", so it collapses to the strictest useful value.
func radioArtistCap(batch int, frac float64) int {
	if math.IsNaN(frac) || math.IsInf(frac, -1) || frac <= 0 {
		return 1
	}
	if frac >= 1 {
		return batch
	}
	return max(1, int(math.Ceil(float64(batch)*frac)))
}

// radioSample draws n rows without replacement from a scored pool, honouring the artist
// cap, the artist spacing window and the album gap, and filling the fresh quota before
// the free slots. When the visible window cannot satisfy the constraints it relaxes in a
// fixed order — quota, album gap, artist cap, then widen the window one candidate at a
// time, and only then the artist spacing — and never touches the caller's scope, which is
// a filter the listener asked for, not a preference.
//
// A face that fell back to derived labels (§14.5 mode B) stops one step short of that
// ladder: the album gap may give way and the window may widen, but the artist cap and the
// no-repeat spacing do not, so a short batch is served instead. Those rows cluster by
// artist by construction — a hint is only emitted when the neighbours agree — so a B face
// that relaxed like an A face would turn the radio into one artist's greatest hits, which
// is the cost the charter names and rules out.
func radioSample(scored []radioPick, n, artistCap int, sess *RadioSession, rnd func() float64) []radioPick {
	if n <= 0 || len(scored) == 0 {
		return nil
	}
	n = min(n, len(scored))
	artists := map[string]int{}
	// The spacing window comes from the tail of what was already served, so it holds
	// across batch boundaries; the quota below only counts this batch.
	spaced := map[string]bool{}
	for _, a := range sess.LastArtists {
		if a != "" {
			spaced[a] = true
		}
	}
	albums := map[string]int{}
	for _, a := range sess.LastAlbums {
		albums[a]++
	}
	freshTarget, carry := radioFreshTarget(n, sess.FreshPct, sess.FreshCarry)
	// Only 3n rows are visible at a time: the pool is sorted by score, so widening is a
	// cheap walk down the ranking rather than a re-scan of the candidate read.
	edge := min(3*n, len(scored))
	window := append(make([]radioPick, 0, edge+1), scored[:edge]...)
	next, out, gotFresh := edge, make([]radioPick, 0, n), 0
	dropFresh, dropAlbum, dropArtist, dropSpacing := false, false, false, false
	// relaxed tracks only the rules the listener can hear as a repeat. Dropping the
	// discovery quota is pacing, not a broken promise, so it stays out.
	relaxed := false
	for len(out) < n {
		needFresh := !dropFresh && gotFresh < freshTarget
		eligible := make([]int, 0, len(window))
		for i := range window {
			if !dropArtist && window[i].Artist != "" && artists[window[i].Artist] >= artistCap {
				continue
			}
			if !dropSpacing && spaced[window[i].Artist] {
				continue
			}
			if !dropAlbum && window[i].Album != "" && albums[window[i].Album] > 0 {
				continue
			}
			if needFresh && !window[i].Fresh {
				continue
			}
			eligible = append(eligible, i)
		}
		if len(eligible) == 0 {
			switch {
			case !dropFresh:
				dropFresh = true
			case !dropAlbum:
				dropAlbum, relaxed = true, true
			case !dropArtist && !sess.Hints:
				dropArtist, relaxed = true, true
			// Widening comes before breaking the spacing: an anchor artist can own the top
			// of the ranking, and walking further down it is better than the listener
			// hearing the same name again.
			case next < len(scored):
				window = append(window, scored[next])
				next++
				relaxed = true
			case !dropSpacing && !sess.Hints:
				dropSpacing, relaxed = true, true
			default:
				return radioFinish(sess, radioMarkLoose(out, relaxed), gotFresh, freshTarget, carry)
			}
			continue
		}
		at := eligible[0]
		if rnd != nil {
			if drew, ok := radioRoulette(window, eligible, rnd); ok {
				at = drew
			}
		}
		chosen := window[at]
		out = append(out, chosen)
		if chosen.Fresh {
			gotFresh++
		}
		if chosen.Artist != "" {
			artists[chosen.Artist]++
		}
		if chosen.Album != "" {
			albums[chosen.Album]++
		}
		window = append(window[:at], window[at+1:]...)
		if next < len(scored) && len(window) < 3*n {
			window = append(window, scored[next])
			next++
		}
	}
	return radioFinish(sess, radioMarkLoose(out, relaxed), gotFresh, freshTarget, carry)
}

// radioMarkLoose labels a batch whose anti-cluster rules had to give way, so a repeat the
// listener hears reads as "间隔放宽了" rather than as a broken rule.
func radioMarkLoose(out []radioPick, relaxed bool) []radioPick {
	if !relaxed {
		return out
	}
	for i := range out {
		out[i].Reason = radioAddToken(out[i].Reason, radioTokenLoose)
	}
	return out
}

// radioFinish settles the fresh quota: serving fewer fresh rows than owed keeps a bounded
// debt for the next batch, serving more grants credit, so a run of familiar picks cannot
// drift past the configured share unnoticed.
func radioFinish(sess *RadioSession, out []radioPick, gotFresh, freshTarget, carry int) []radioPick {
	sess.FreshCarry = radioClampCarry(carry + (freshTarget-gotFresh)*100)
	return out
}

// radioFreshTarget turns the percentage into whole tracks plus the carry from the previous
// batch, in hundredths. 30% of a five-track batch yields 2, then 1, then 2: rounding up
// every batch would deliver 40% where 30% was asked for.
func radioFreshTarget(batch, pct, carry int) (int, int) {
	if pct <= 0 {
		return 0, radioClampCarry(carry)
	}
	desired := batch*min(pct, 100) + radioClampCarry(carry)
	target := min(batch, max(0, (desired+50)/100))
	return target, radioClampCarry(desired - target*100)
}

// radioClampCarry bounds the quota debt: half a track either way, so one starved batch
// nudges the next one instead of forcing a whole fresh run.
func radioClampCarry(c int) int {
	return min(50, max(-50, c))
}

// radioRoulette draws one index from the eligible set proportional to Weight. Invalid
// weights are skipped rather than poisoning the sum; if nothing is drawable the caller
// falls back to the best-scoring row.
func radioRoulette(window []radioPick, eligible []int, rnd func() float64) (int, bool) {
	total := 0.0
	for _, i := range eligible {
		if w := window[i].Weight; radioDrawable(w) {
			total += w
		}
	}
	if !(total > 0) {
		return 0, false
	}
	r := rnd()
	if math.IsNaN(r) || r < 0 {
		r = 0
	}
	acc := 0.0
	for _, i := range eligible {
		w := window[i].Weight
		if !radioDrawable(w) {
			continue
		}
		acc += w / total
		if r < acc || i == eligible[len(eligible)-1] {
			return i, true
		}
	}
	return eligible[0], true
}

func radioDrawable(w float64) bool {
	return w > 0 && !math.IsNaN(w) && !math.IsInf(w, 0)
}

// radioRecordReasons appends this batch's disclosures and trims the oldest past the cap. A
// pick that earned no credit keeps no reason, so the console shows no guess.
func radioRecordReasons(sess *RadioSession, picked []radioPick) {
	for _, p := range picked {
		if p.Reason != "" {
			sess.Reasons = append(sess.Reasons, radioReason{TrackID: p.ID, Reason: p.Reason})
		}
	}
	if over := len(sess.Reasons) - radioReasonKeep; over > 0 {
		sess.Reasons = sess.Reasons[over:]
	}
}

// radioTailWindow rolls a batch into the tail of the served sequence and trims it to
// keep entries. Batches vary in size, so the window has to be the tail of everything
// served rather than of the last batch: after a one-track top-up the artist that came
// three tracks earlier is still inside its spacing.
func radioTailWindow(prev []string, picked []radioPick, keep int, key func(radioPick) string) []string {
	out := make([]string, 0, keep+len(picked))
	out = append(out, prev...)
	for _, p := range picked {
		if v := key(p); v != "" {
			out = append(out, v)
		}
	}
	if len(out) > keep {
		out = out[len(out)-keep:]
	}
	return out
}

func radioSameName(a, b string) bool {
	return strings.TrimSpace(a) != "" && strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

func radioFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
