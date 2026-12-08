package dlna

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// ignoreTTL is how long a dismissed renderer stays away. A device that answers every search
// would otherwise reappear in the device list every minute forever.
const ignoreTTL = 24 * time.Hour

// ErrNotFound means a renderer is neither on the candidate list nor remembered.
var ErrNotFound = errors.New("dlna: renderer is not on the candidate list")

// Store is the discovery loop's view of the database. Keeping it an interface means this
// package does not import the node service, and the loop stays testable without a SQLite
// file.
type Store interface {
	// Registered reports whether a renderer's UDN is already in the device registry.
	Registered(udn string) bool
	// Register puts one playable renderer in the registry as an output that is switched off.
	// Being found is not being chosen: the operator enables it in 播放设备管理, and nothing in
	// this package decides whether it may be driven.
	Register(r Renderer) error
	// Remove deletes a renderer's registry rows. The caller suppresses it for ignoreTTL first,
	// so a device that is merely offline is never removed by this path.
	Remove(udn string) error
	// Presence records where a registered renderer answered from just now, so a device that
	// rebooted and changed address is reachable again on the next pass.
	Presence(udn, address string, caps Capabilities)
	// Remembered returns the addresses the registered renderers were last seen at. They are what
	// a direct probe is sent to when a device stays quiet during the multicast round.
	Remembered() []string
}

// Service is the candidate list plus the search loop that keeps it honest.
type Service struct {
	interval   time.Duration
	ignorePath string
	store      Store
	client     *http.Client
	now        func() time.Time

	search func(context.Context) ([]advertisement, error)
	// searchHosts is the direct probe of the addresses a device was last seen at, separate
	// from search so a pass that found everything on multicast sends nothing else.
	searchHosts func(context.Context, []string) ([]advertisement, error)

	// searchMu serialises on-demand searches against the scheduled one.
	searchMu sync.Mutex

	mu       sync.Mutex
	onChange func()
	pending  map[string]*Renderer
	ignored  map[string]int64
	// caps keeps the last protocol-info answer per renderer. It is what stops one SOAP round
	// trip from becoming a per-pass habit, and it is how an approved device this process never
	// saw as a candidate still gets its formats filled in rather than staying blank forever.
	caps   map[string]capsEntry
	warned bool
}

// capsEntry is one protocol-info read: what the device answered, and whether it answered at all.
// Remembering the refusal is what keeps a silent renderer off the per-pass request list.
type capsEntry struct {
	caps     Capabilities
	answered bool
}

// New builds the discovery service. An empty ignorePath keeps dismissals in memory, which is
// right for tests and wrong for a server an operator expects to stay quiet about a device
// they dismissed.
func New(interval time.Duration, ignorePath string, store Store) (*Service, error) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	s := &Service{
		interval:   interval,
		ignorePath: ignorePath,
		store:      store,
		client:     newDescriptionClient(),
		now:        time.Now,
		search:     Search,
		pending:    map[string]*Renderer{},
		ignored:    map[string]int64{},
		caps:       map[string]capsEntry{},
	}
	s.searchHosts = SearchHosts
	if ignorePath == "" {
		return s, nil
	}
	raw, err := os.ReadFile(ignorePath)
	switch {
	case err == nil:
		if len(raw) > 256*1024 {
			return nil, errors.New("dlna: ignore state is too large")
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

func (s *Service) SetOnChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// Callbacks may reenter List, so release the inventory lock first.
func (s *Service) unlockAndNotify(changed bool) {
	fn := s.onChange
	s.mu.Unlock()
	if changed && fn != nil {
		fn()
	}
}

// Run searches once immediately and then on the interval until the context ends.
func (s *Service) Run(ctx context.Context) {
	s.pass(ctx)
	t := time.NewTicker(s.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.pass(ctx)
		}
	}
}

// Search runs one discovery round when asked instead of on the tick, so the console's
// "重新搜索" gives an answer in seconds rather than at the next scheduled pass. It is
// serialised: two overlapping searches would open twice the sockets for the same result.
func (s *Service) Search(ctx context.Context) {
	s.searchMu.Lock()
	defer s.searchMu.Unlock()
	s.pass(ctx)
}

// pass runs one discovery round.
func (s *Service) pass(ctx context.Context) {
	ads, err := s.search(ctx)
	if err != nil {
		// A host with no multicast route is a normal state for a server in a container, so
		// this warns once and is quiet afterwards: an empty candidate list already says as
		// much, and a log line every minute teaches nobody anything.
		s.mu.Lock()
		first := !s.warned
		s.warned = true
		s.mu.Unlock()
		if first {
			slog.Warn("dlna discovery unavailable", "err", err)
		} else {
			slog.Debug("dlna discovery unavailable", "err", err)
		}
	}
	answered := map[string]bool{}
	for _, ad := range ads {
		if ctx.Err() != nil {
			return
		}
		answered[ad.From] = true
		if host := locationHost(ad.Location); host != "" {
			answered[host] = true
		}
		s.file(ctx, ad)
	}
	// Approved devices that the broadcast did not bring back get asked directly, once, in the
	// same window. A device behind a segment that does not forward multicast is otherwise
	// forever "offline" in the console despite being exactly where the operator put it.
	if hosts := s.unanswered(answered); len(hosts) > 0 && s.searchHosts != nil {
		direct, err := s.searchHosts(ctx, hosts)
		if err != nil {
			slog.Debug("dlna direct probe", "err", err)
		}
		for _, ad := range direct {
			if ctx.Err() != nil {
				break
			}
			s.file(ctx, ad)
		}
	}
	s.prune()
}

// unanswered returns the remembered addresses that no reply named this pass.
func (s *Service) unanswered(answered map[string]bool) []string {
	if s.store == nil {
		return nil
	}
	var out []string
	for _, h := range s.store.Remembered() {
		h = hostOnly(strings.TrimSpace(h))
		if h != "" && !answered[h] {
			out = append(out, h)
		}
	}
	return out
}

// hostOnly drops the port a remembered address carries, so it lines up with the bare source
// address of an answer. Comparing "192.168.0.60:49152" against "192.168.0.60" would otherwise
// probe a device that just announced itself, on every pass, forever.
func hostOnly(v string) string {
	if h, _, err := net.SplitHostPort(v); err == nil {
		return h
	}
	return v
}

// file fetches one advertisement's description and files the renderer it describes.
func (s *Service) file(ctx context.Context, ad advertisement) {
	r, err := lookupRenderer(ctx, s.client, ad.Location)
	if err != nil {
		slog.Debug("dlna description", "err", err)
		return
	}
	s.observe(ctx, r)
}

// locationHost is the host part of a device description URL, which is the address a direct
// probe has to match against to know a device already answered.
func locationHost(location string) string {
	u, err := url.Parse(location)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// observe files one renderer: an approved device gets its presence refreshed, a dismissed
// device stays away, and anything else joins the list the console shows.
func (s *Service) observe(ctx context.Context, r Renderer) {
	now := s.now()
	if s.store != nil && s.store.Registered(r.UDN) {
		// A registered device is asked what it accepts once, then left alone. Without this the
		// row written at registration is the only capability record the server has, and a
		// renderer registered in an earlier lifetime — or after a database restore — would stream
		// forever with nothing but the description's guess about it.
		s.fetchCaps(ctx, &r)
		s.store.Presence(r.UDN, r.Address, r.Caps)
		s.mu.Lock()
		_, existed := s.pending[r.UDN]
		delete(s.pending, r.UDN)
		delete(s.ignored, r.UDN)
		s.unlockAndNotify(existed)
		return
	}

	// A candidate that keeps answering keeps the clock from its first sighting, so a device the
	// operator has been ignoring since boot does not look like it just appeared.
	s.mu.Lock()
	if until, ok := s.ignored[r.UDN]; ok {
		if until > now.Unix() {
			s.mu.Unlock()
			return
		}
		delete(s.ignored, r.UDN)
	}
	if prior, ok := s.pending[r.UDN]; ok {
		r.DiscoveredAt = prior.DiscoveredAt
	} else {
		r.DiscoveredAt = now.Unix()
	}
	s.mu.Unlock()

	s.fetchCaps(ctx, &r)

	// Finding a renderer that can actually be driven registers it. This used to stop at an
	// approval prompt because registering was the same act as enabling, and that coupling is
	// gone: the row this writes is switched off, so the discovery loop can be trusted with the
	// whole LAN and 播放设备管理 stays the only thing that makes a device pushable.
	//
	// A renderer missing one of the two services stays a candidate rather than becoming a row:
	// the console has to be able to say "found, but it cannot be driven", and a device that
	// gains the service on its next firmware update is registered by the pass after it.
	if s.store != nil && r.Playable() {
		if err := s.store.Register(r); err != nil {
			slog.Warn("dlna register renderer", "udn", r.UDN, "err", err)
		} else {
			s.store.Presence(r.UDN, r.Address, r.Caps)
			s.mu.Lock()
			_, existed := s.pending[r.UDN]
			delete(s.pending, r.UDN)
			s.unlockAndNotify(existed)
			return
		}
	}

	s.mu.Lock()
	r.ExpiresAt = now.Add(PendingTTL).Unix()
	prior, exists := s.pending[r.UDN]
	changed := !exists || !sameCandidate(*prior, r)
	s.pending[r.UDN] = &r
	s.unlockAndNotify(changed)
}

// Renewal timestamps and probe bookkeeping are not inventory changes.
func sameCandidate(a, b Renderer) bool {
	return a.UDN == b.UDN && a.Name == b.Name && a.Address == b.Address && a.BaseURL == b.BaseURL &&
		a.AVTransportURL == b.AVTransportURL && a.RenderingControlURL == b.RenderingControlURL &&
		a.ConnectionManagerURL == b.ConnectionManagerURL &&
		slices.Equal(a.Caps.Formats, b.Caps.Formats) && a.Caps.MaxRate == b.Caps.MaxRate &&
		a.Caps.Gapless == b.Caps.Gapless && a.Caps.Raw == b.Caps.Raw
}

// fetchCaps fills in the audio a renderer said it accepts. A device description names no mime
// types, so the answer only comes from a GetProtocolInfo call; this asks for it once per device
// and replays the cached answer afterwards, because a discovery loop that made a control request
// per device per minute would be indistinguishable from a monitoring system.
func (s *Service) fetchCaps(ctx context.Context, r *Renderer) {
	s.mu.Lock()
	entry, asked := s.caps[r.UDN]
	s.mu.Unlock()
	if !asked {
		caps, err := r.GetProtocolInfo(ctx, s.client)
		if err != nil {
			slog.Debug("dlna protocol info", "udn", r.UDN, "err", err)
			s.mu.Lock()
			s.caps[r.UDN] = capsEntry{}
			s.mu.Unlock()
			// Asked and refused still counts as asked. The flag says this device was not simply
			// skipped, and it is what keeps the next pass from dialing a box that will not answer.
			r.CapsFetched = true
			return
		}
		entry = capsEntry{caps: caps, answered: true}
		s.mu.Lock()
		s.caps[r.UDN] = entry
		s.mu.Unlock()
	}
	r.CapsFetched = true
	if !entry.answered {
		return
	}
	// Keep the current description's gapless bit alongside the cached protocol-info answer.
	gapless := r.Caps.Gapless
	r.Caps = entry.caps
	r.Caps.Gapless = gapless || entry.caps.Gapless
}

// List returns the candidates, oldest sighting first, so a device that has been waiting for
// approval does not move under the operator's cursor.
func (s *Service) List() []Renderer {
	s.mu.Lock()
	gone := s.pruneLocked(s.now())
	defer func() { s.unlockAndNotify(len(gone) != 0) }()
	out := make([]Renderer, 0, len(s.pending))
	for _, r := range s.pending {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DiscoveredAt == out[j].DiscoveredAt {
			return out[i].Name < out[j].Name
		}
		return out[i].DiscoveredAt < out[j].DiscoveredAt
	})
	return out
}

// Resolve returns one candidate by UDN. An entry that has aged out is not resolvable: an
// approval has to be for a device this host saw recently enough to still be able to reach.
func (s *Service) Resolve(udn string) (Renderer, bool) {
	s.mu.Lock()
	gone := s.pruneLocked(s.now())
	defer func() { s.unlockAndNotify(len(gone) != 0) }()
	r, ok := s.pending[udn]
	if !ok {
		return Renderer{}, false
	}
	return *r, true
}

// Forget drops a candidate, for the caller that has just made the device something else — an
// approval from a stale console page, say — so the list stops offering a device twice.
func (s *Service) Forget(udn string) {
	s.mu.Lock()
	_, existed := s.pending[udn]
	delete(s.pending, udn)
	s.unlockAndNotify(existed)
}

// Ignore hides a renderer for a day and persists the dismissal, for the same reason the
// terminal discovery list persists it: a device that keeps answering searches would otherwise
// reappear every minute and the operator would keep being asked about it.
//
// Because discovery now registers what it finds, dismissing also deletes the rows a previous
// pass wrote. An offline device is never touched here — this runs on an operator's click, which
// is the only thing that removes an enabled record in this design.
func (s *Service) Ignore(udn string) error {
	s.mu.Lock()
	_, existed := s.pending[udn]
	delete(s.pending, udn)
	s.ignored[udn] = s.now().Add(ignoreTTL).Unix()
	raw, err := json.Marshal(s.ignored)
	path := s.ignorePath
	store := s.store
	s.unlockAndNotify(existed)
	if err != nil {
		return err
	}
	if store != nil {
		if err := store.Remove(udn); err != nil {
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
	fn := s.onChange
	s.mu.Unlock()
	// A candidate that stopped answering loses its cached protocol answer: by the time it is
	// back its firmware may have changed, and it is a device the server has no rows for, so
	// asking again costs one round trip. A registered renderer has no candidate row to expire
	// and is left alone — that is what keeps presence from becoming a control request every
	// minute.
	for _, udn := range gone {
		if s.store != nil && s.store.Registered(udn) {
			continue
		}
		s.mu.Lock()
		delete(s.caps, udn)
		s.mu.Unlock()
	}
	if len(gone) != 0 && fn != nil {
		fn()
	}
}

func (s *Service) pruneLocked(now time.Time) []string {
	stamp := now.Unix()
	var gone []string
	for udn, r := range s.pending {
		if r.ExpiresAt <= stamp {
			delete(s.pending, udn)
			gone = append(gone, udn)
		}
	}
	for udn, until := range s.ignored {
		if until <= stamp {
			delete(s.ignored, udn)
		}
	}
	return gone
}
