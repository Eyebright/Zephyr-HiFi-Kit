package airplay

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"hifihub/zat/mdns"
)

// The two DNS-SD service types an AirPlay receiver advertises. A legacy RAOP-only device
// answers the first; a modern one answers both, on different ports, and cliairplay's route
// auto-selection is what turns that into one session.
const (
	// ServiceRAOP is the legacy audio service, whose instance label is "<MAC>@<name>".
	ServiceRAOP = "_raop._tcp"
	// ServiceAirPlay is the AirPlay 2 service, whose instance label is the device name.
	ServiceAirPlay = "_airplay._tcp"
)

const (
	// DefaultInterval is how often the loop browses. It is longer than the DLNA search
	// interval because an mDNS browse is a burst of queries on a shared port: a pass every
	// minute would be the loudest thing on the LAN's UDP/5353.
	DefaultInterval = 3 * time.Minute
	// browseWindow is how long one browse listens for answers. Two seconds is the point
	// where a busy home network still returns its speakers and a dead one is noticed without
	// the pass dragging.
	browseWindow = 2 * time.Second
	// PendingTTL is how long a speaker stays on the candidate list after being seen. It is
	// generously longer than the interval because a receiver that answers every other pass is
	// the normal case, not a fault, and dropping it from the list would make the console blink.
	PendingTTL = 3 * DefaultInterval
	// ignoreTTL is how long a dismissed speaker stays away, matching the DLNA list so one
	// operator habit covers both kinds of output.
	ignoreTTL = 24 * time.Hour
	// searchBudget bounds one on-demand browse round run in the background, so the console's
	// search button and the refresh probe never hold an HTTP request open for the browse window.
	searchBudget = 15 * time.Second
)

// ErrNotFound means a speaker is neither on the candidate list nor remembered.
var ErrNotFound = errors.New("airplay: speaker is not on the candidate list")

// Store is the discovery loop's view of the device registry, the same shape the DLNA loop
// uses so two kinds of network output are registered by the same kind of call. Keeping it an
// interface stops this package from importing the node service and leaves the loop testable
// without a database file.
type Store interface {
	// Registered reports whether a speaker id is already in the registry.
	Registered(id string) bool
	// Register puts one drivable speaker in the registry as an output that is switched off.
	// Being found is not being chosen: the operator's switch decides that.
	Register(s Speaker) error
	// Remove deletes a dismissed speaker's registry rows. A speaker that is merely offline is
	// never removed by this path.
	Remove(id string) error
	// Presence records where a registered speaker was seen just now, including the
	// advertisement fields a playback session needs. It is the only heartbeat these rows can
	// have: nothing dials in from a speaker.
	Presence(s Speaker) error
}

// Service is the speaker list plus the browse loop that keeps it honest.
type Service struct {
	interval   time.Duration
	ignorePath string
	store      Store
	now        func() time.Time

	// browseType is the seam for the DNS question. Tests replace it; production calls
	// mdns.BrowseType, the same resolver the ZAT discovery uses, which is why browsing costs
	// this server no extra socket on UDP/5353.
	browseType func(context.Context, time.Duration, string) ([]mdns.Entry, error)

	// sidecar reports the binary that would drive a speaker and, when there is none, why.
	// Discovery means nothing without it, and the reason belongs on the console rather than
	// only in the log.
	sidecar func() (string, string)

	mu       sync.Mutex
	onChange func()
	pending  map[string]*Speaker
	ignored  map[string]int64
	warned   bool
	// searching is true while any browse round is in flight — scheduled, on-demand or a refresh
	// probe. It is the single-flight guard: a second request attaches to the running round rather
	// than asking the same DNS question twice on the shared port.
	searching bool
	// searchRequested marks an operator-facing search (the button or a refresh probe) that wants
	// to hear when the round lands. A scheduled browse nobody asked for stays silent.
	searchRequested bool
	// lastPass is when the loop last finished a browse, which is what lets the console tell
	// "no speakers found" from "the browse has not run yet".
	lastPass int64
}

// New builds the discovery loop. An empty ignorePath keeps dismissals in memory, which is
// right for tests and wrong for a server whose operator expects to stay quiet about a
// speaker they dismissed.
func New(interval time.Duration, ignorePath string, store Store) (*Service, error) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	s := &Service{
		interval:   interval,
		ignorePath: ignorePath,
		store:      store,
		now:        time.Now,
		browseType: mdns.BrowseType,
		pending:    map[string]*Speaker{},
		ignored:    map[string]int64{},
	}
	if ignorePath == "" {
		return s, nil
	}
	raw, err := os.ReadFile(ignorePath)
	switch {
	case err == nil:
		if len(raw) > 256*1024 {
			return nil, errors.New("airplay: ignore state is too large")
		}
		if err := json.Unmarshal(raw, &s.ignored); err != nil {
			return nil, err
		}
		if s.ignored == nil {
			s.ignored = map[string]int64{}
		}
	case !os.IsNotExist(err):
		return nil, err
	}
	return s, nil
}

// SetOnChange registers the callback a changed speaker list fires, the way the DLNA service
// does.
func (s *Service) SetOnChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// SetSidecar tells the loop how to find the binary that would drive a speaker. It is a setter
// rather than a constructor argument because the search order is the server's configuration
// business — environment override, packaged directory, PATH — and this package must not
// import that configuration.
func (s *Service) SetSidecar(fn func() (path, reason string)) {
	s.mu.Lock()
	s.sidecar = fn
	s.mu.Unlock()
}

// Sidecar returns the binary this server would use and the reason it would not. Both are
// empty when the loop was never given a way to look, which the console reads as "no answer
// yet" rather than as a failure.
func (s *Service) Sidecar() (path, reason string) {
	s.mu.Lock()
	fn := s.sidecar
	s.mu.Unlock()
	if fn == nil {
		return "", ""
	}
	return fn()
}

// Available reports whether this machine could drive a speaker at all: the browse loop is
// running and the sidecar binary is where it should be. The console shows the reason instead
// of a switch, because offering an output nothing can feed is a bug report waiting to happen.
func (s *Service) Available() bool {
	path, _ := s.Sidecar()
	return path != ""
}

// Run browses once immediately and then on the interval until the context ends.
func (s *Service) Run(ctx context.Context) {
	s.Search(ctx)
	t := time.NewTicker(s.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Search(ctx)
		}
	}
}

// Search runs one browse round synchronously. The scheduled loop uses it; a round already in
// flight is skipped rather than duplicated, because two overlapping browses would ask the same
// question twice on the same port. It announces nothing on its own: only the inventory changes a
// round makes fire the callback, so a quiet browse costs the console no reload.
func (s *Service) Search(ctx context.Context) {
	if !s.beginRound(false) {
		return
	}
	s.pass(ctx)
	s.endRound()
}

// SearchAsync kicks one browse round in the background and returns at once, so the console's
// search button and the refresh probe never wait on the browse window. When a round is already in
// flight the request attaches to it: that round's completion is announced, so the caller still
// learns when the answer landed. It reports whether it started a round of its own.
func (s *Service) SearchAsync() bool {
	if !s.beginRound(true) {
		return false
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), searchBudget)
		defer cancel()
		s.pass(ctx)
		s.endRound()
	}()
	return true
}

// Searching reports whether a browse round is in flight right now.
func (s *Service) Searching() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.searching
}

// LastPass is the unix time of the last completed browse round, 0 before the first one.
func (s *Service) LastPass() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastPass
}

// beginRound reserves the single in-flight slot. announce marks an operator-facing search whose
// start and finish the console should hear about; a scheduled round passes false and stays silent.
// When the slot is taken an announced request still registers itself, so the running round's finish
// is announced on its behalf. The callback fires outside the lock because it may reenter List.
func (s *Service) beginRound(announce bool) bool {
	s.mu.Lock()
	if s.searching {
		if announce {
			s.searchRequested = true
		}
		s.mu.Unlock()
		return false
	}
	s.searching = true
	if announce {
		s.searchRequested = true
	}
	fn := s.onChange
	s.mu.Unlock()
	if announce && fn != nil {
		fn()
	}
	return true
}

// endRound releases the slot, records the completion time, and announces the finish when an
// operator-facing search asked for it. Inventory changes a round made have already fired their own
// notifications; this is the extra "the search you asked for is done" signal.
func (s *Service) endRound() {
	s.mu.Lock()
	s.searching = false
	s.lastPass = s.now().Unix()
	requested := s.searchRequested
	s.searchRequested = false
	fn := s.onChange
	s.mu.Unlock()
	if requested && fn != nil {
		fn()
	}
}

// merged is one device's sightings within a pass. Two service types name the same speaker
// with different instance labels, so they are joined by identity rather than by label.
type merged struct {
	raop    *advertisement
	airplay *advertisement
}

// pass runs one discovery round: browse both service types, merge them per device, and file
// what comes out.
func (s *Service) pass(ctx context.Context) {
	ads := map[string]*merged{}
	for _, serviceType := range []string{ServiceRAOP, ServiceAirPlay} {
		entries, err := s.browse(ctx, serviceType)
		if err != nil {
			// A host with no multicast route is a normal state for a server in a container.
			// Warn once and then be quiet: an empty list already says as much.
			s.warn(err)
			continue
		}
		for _, e := range entries {
			ad := parseEntry(serviceType, entryView{
				Instance: e.Instance, Host: e.Host, Addr: e.Addr, Port: e.ZATPort, Text: e.Text,
			})
			key := mergeKey(ad)
			if key == "" {
				continue
			}
			m, ok := ads[key]
			if !ok {
				m = &merged{}
				ads[key] = m
			}
			// A device seen twice in one pass keeps the record with an address: a receiver can
			// answer on one service and only be resolvable on the other.
			piece := ad
			if serviceType == ServiceRAOP {
				if m.raop == nil || m.raop.ip == nil {
					m.raop = &piece
				}
			} else if m.airplay == nil || m.airplay.ip == nil {
				m.airplay = &piece
			}
		}
	}
	now := s.now()
	for _, m := range ads {
		if ctx.Err() != nil {
			return
		}
		s.observe(now, m.raop, m.airplay)
	}
	s.prune()
}

// browse asks the DNS question with a bound the resolver itself does not set.
func (s *Service) browse(ctx context.Context, serviceType string) ([]mdns.Entry, error) {
	if s.browseType == nil {
		return nil, errors.New("airplay: no mDNS browser configured")
	}
	ctx, cancel := context.WithTimeout(ctx, browseWindow+5*time.Second)
	defer cancel()
	return s.browseType(ctx, browseWindow, serviceType)
}

func (s *Service) warn(err error) {
	s.mu.Lock()
	first := !s.warned
	s.warned = true
	s.mu.Unlock()
	if first {
		slog.Warn("airplay discovery unavailable", "err", err)
		return
	}
	slog.Debug("airplay discovery unavailable", "err", err)
}

// mergeKey groups sightings per device before their identities are built. The MAC in a RAOP
// label is the reliable half; without it the host name is what says two records describe the
// same box, because a receiver and its RAOP shim share one mDNS host.
func mergeKey(ad advertisement) string {
	if before, _, ok := strings.Cut(ad.id, "@"); ok && macPattern.MatchString(before) {
		return normalizeMAC(before)
	}
	if m := macFromAny(ad.text["deviceid"]); m != "" {
		return m
	}
	if m := macFromHost(ad.host); m != "" {
		return m
	}
	if ad.host != "" {
		return "host:" + ad.host
	}
	if ad.ip != nil {
		return "ip:" + ad.ip.String()
	}
	return ""
}

// observe files one speaker: a registered device gets its presence refreshed, a dismissed one
// stays away, and anything else joins the list the console shows.
func (s *Service) observe(now time.Time, raop, ap *advertisement) {
	sp := speaker(raop, ap)
	if sp.ID == "" {
		return
	}
	if s.store != nil && s.store.Registered(sp.ID) {
		// A registered speaker keeps its rows through every sighting, including the one that
		// finds it unable to be driven: a receiver whose password was just cleared is the same
		// device, and one that went quiet is offline rather than deleted.
		if err := s.store.Presence(sp); err != nil {
			slog.Warn("airplay presence", "id", sp.ID, "err", err)
		}
		s.mu.Lock()
		_, existed := s.pending[sp.ID]
		delete(s.pending, sp.ID)
		delete(s.ignored, sp.ID)
		s.unlockAndNotify(existed)
		return
	}

	s.mu.Lock()
	if until, ok := s.ignored[sp.ID]; ok {
		if until > now.Unix() {
			s.mu.Unlock()
			return
		}
		delete(s.ignored, sp.ID)
	}
	if prior, ok := s.pending[sp.ID]; ok {
		sp.DiscoveredAt = prior.DiscoveredAt
	} else {
		sp.DiscoveredAt = now.Unix()
	}
	s.mu.Unlock()

	// Finding a speaker that can actually be driven registers it — as a switched-off output,
	// which is what makes it safe to browse the whole LAN.
	if s.store != nil && sp.Playable() {
		if err := s.store.Register(sp); err != nil {
			slog.Warn("airplay register speaker", "id", sp.ID, "err", err)
		} else if err := s.store.Presence(sp); err != nil {
			slog.Warn("airplay presence", "id", sp.ID, "err", err)
		} else {
			s.mu.Lock()
			_, existed := s.pending[sp.ID]
			delete(s.pending, sp.ID)
			s.unlockAndNotify(existed)
			return
		}
	}

	s.mu.Lock()
	sp.ExpiresAt = now.Add(PendingTTL).Unix()
	prior, exists := s.pending[sp.ID]
	changed := !exists || !sameCandidate(*prior, sp)
	s.pending[sp.ID] = &sp
	s.unlockAndNotify(changed)
}

// sameCandidate ignores the renewal timestamps: a speaker that answers again has not changed.
func sameCandidate(a, b Speaker) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Address == b.Address && a.Port == b.Port &&
		a.Model == b.Model && a.AirPlay2 == b.AirPlay2 && a.Reason == b.Reason &&
		strings.Join(a.Text, ",") == strings.Join(b.Text, ",") && a.RAOP == b.RAOP
}

// unlockAndNotify releases the inventory lock before the callback: onChange reads the device
// list, so a callback run under the lock would deadlock on it.
func (s *Service) unlockAndNotify(changed bool) {
	fn := s.onChange
	s.mu.Unlock()
	if changed && fn != nil {
		fn()
	}
}

// List returns the candidates, oldest sighting first, so a speaker that has been waiting for
// the operator does not move under their cursor.
func (s *Service) List() []Speaker {
	s.mu.Lock()
	gone := s.pruneLocked(s.now())
	defer func() { s.unlockAndNotify(len(gone) != 0) }()
	out := make([]Speaker, 0, len(s.pending))
	for _, sp := range s.pending {
		out = append(out, *sp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DiscoveredAt == out[j].DiscoveredAt {
			return out[i].Name < out[j].Name
		}
		return out[i].DiscoveredAt < out[j].DiscoveredAt
	})
	return out
}

// Resolve returns one candidate by id. An entry that has aged out is not resolvable: a
// choice has to be about a device this host saw recently enough to reach.
func (s *Service) Resolve(id string) (Speaker, bool) {
	s.mu.Lock()
	gone := s.pruneLocked(s.now())
	defer func() { s.unlockAndNotify(len(gone) != 0) }()
	sp, ok := s.pending[id]
	if !ok {
		return Speaker{}, false
	}
	return *sp, true
}

// Forget drops a candidate, for the caller that has just made the device something else — a
// removal from a stale console page, say — so the list stops offering a speaker twice.
func (s *Service) Forget(id string) {
	s.mu.Lock()
	_, existed := s.pending[id]
	delete(s.pending, id)
	s.unlockAndNotify(existed)
}

// Ignore hides a speaker for a day and persists the dismissal, and deletes the rows a
// previous pass wrote. Being offline never reaches here: this runs on an operator's click,
// which is the only thing that removes a registered record.
func (s *Service) Ignore(id string) error {
	s.mu.Lock()
	_, existed := s.pending[id]
	delete(s.pending, id)
	s.ignored[id] = s.now().Add(ignoreTTL).Unix()
	raw, err := json.Marshal(s.ignored)
	path := s.ignorePath
	store := s.store
	s.unlockAndNotify(existed)
	if err != nil {
		return err
	}
	if store != nil {
		if err := store.Remove(id); err != nil {
			return err
		}
	}
	if path == "" {
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (s *Service) prune() {
	s.mu.Lock()
	gone := s.pruneLocked(s.now())
	s.lastPass = s.now().Unix()
	fn := s.onChange
	s.mu.Unlock()
	if len(gone) != 0 && fn != nil {
		fn()
	}
}

func (s *Service) pruneLocked(now time.Time) []string {
	stamp := now.Unix()
	var gone []string
	for id, sp := range s.pending {
		if sp.ExpiresAt <= stamp {
			delete(s.pending, id)
			gone = append(gone, id)
		}
	}
	for id, until := range s.ignored {
		if until <= stamp {
			delete(s.ignored, id)
		}
	}
	return gone
}

// SetClock is the test seam for expiry behaviour.
func (s *Service) SetClock(now func() time.Time) {
	s.mu.Lock()
	s.now = now
	s.mu.Unlock()
}
