package discovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"hifihub/zat/enrollment"
	"hifihub/zat/mdns"
)

const (
	PendingTTL = 30 * time.Minute
	IgnoreTTL  = 24 * time.Hour
	rateWindow = 10 * time.Minute
	maxEntries = 1024
)

var (
	ErrNotFound = errors.New("discovered terminal expired or unavailable")
	ErrBusy     = errors.New("terminal claim is already in progress")
	ErrMismatch = errors.New("terminal probe does not match the advertisement")
)

type Pending struct {
	enrollment.Metadata
	ID           string `json:"id"`
	IP           string `json:"ip"`
	DiscoveredAt int64  `json:"discovered_at"`
	ExpiresAt    int64  `json:"expires_at"`
}

type Service struct {
	mu         sync.Mutex
	pending    map[string]Pending
	ignored    map[string]int64
	rate       map[string][]time.Time
	busy       map[string]bool
	now        func() time.Time
	ignorePath string
	onChange   func()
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

func New(ignorePath string) (*Service, error) {
	s := &Service{pending: map[string]Pending{}, ignored: map[string]int64{}, rate: map[string][]time.Time{}, busy: map[string]bool{}, now: time.Now, ignorePath: ignorePath}
	if ignorePath != "" {
		b, err := os.ReadFile(ignorePath)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if err == nil {
			if len(b) > 256*1024 {
				return nil, errors.New("discovery ignore state too large")
			}
			if err := json.Unmarshal(b, &s.ignored); err != nil {
				return nil, err
			}
			if s.ignored == nil {
				s.ignored = map[string]int64{}
			}
		}
	}
	s.prune()
	return s, nil
}

func key(m enrollment.Metadata, ip string) string {
	sum := sha256.Sum256([]byte(m.MachineID + "\x00" + ip))
	return hex.EncodeToString(sum[:])
}

func (s *Service) prune() {
	s.mu.Lock()
	s.unlockAndNotify(s.pruneLocked())
}

func (s *Service) pruneLocked() bool {
	changed := false
	now := s.now()
	for k, p := range s.pending {
		if now.Unix() >= p.ExpiresAt && !s.busy[k] {
			delete(s.pending, k)
			changed = true
		}
	}
	for k, until := range s.ignored {
		if now.Unix() >= until {
			delete(s.ignored, k)
		}
	}
	for ip, times := range s.rate {
		i := 0
		for i < len(times) && !times[i].After(now.Add(-rateWindow)) {
			i++
		}
		if i == len(times) {
			delete(s.rate, ip)
		} else {
			s.rate[ip] = times[i:]
		}
	}
	return changed
}

func (s *Service) Observe(e mdns.Entry) bool {
	m, err := enrollment.ParseTXT(e.Text)
	if err != nil || e.Addr.To4() == nil || !e.Addr.IsPrivate() || e.ZATPort != m.Port {
		return false
	}
	ip := e.Addr.String()
	k := key(m, ip)
	s.mu.Lock()
	changed := s.pruneLocked()
	defer func() { s.unlockAndNotify(changed) }()
	if s.ignored[k] > s.now().Unix() || s.busy[k] {
		return false
	}
	if p, ok := s.pending[k]; ok && p.Metadata == m {
		return false
	}
	// A changed identity invalidates the old approval handle even when rate-limited.
	if _, ok := s.pending[k]; ok {
		delete(s.pending, k)
		changed = true
	}
	if len(s.rate[ip]) >= 3 || len(s.pending) >= maxEntries || (s.rate[ip] == nil && len(s.rate) >= maxEntries) {
		return false
	}
	now := s.now()
	s.rate[ip] = append(s.rate[ip], now)
	s.pending[k] = Pending{Metadata: m, ID: uuid.NewString(), IP: ip, DiscoveredAt: now.Unix(), ExpiresAt: now.Add(PendingTTL).Unix()}
	changed = true
	return true
}

func (s *Service) List() []Pending {
	s.mu.Lock()
	changed := s.pruneLocked()
	defer func() { s.unlockAndNotify(changed) }()
	out := make([]Pending, 0, len(s.pending))
	for _, p := range s.pending {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DiscoveredAt == out[j].DiscoveredAt {
			return out[i].ID < out[j].ID
		}
		return out[i].DiscoveredAt < out[j].DiscoveredAt
	})
	return out
}

func (s *Service) Begin(id string) (Pending, error) {
	s.mu.Lock()
	changed := s.pruneLocked()
	defer func() { s.unlockAndNotify(changed) }()
	for k, p := range s.pending {
		if p.ID != id {
			continue
		}
		if s.busy[k] {
			return Pending{}, ErrBusy
		}
		if p.ExpiresAt <= s.now().Unix() {
			return Pending{}, ErrNotFound
		}
		s.busy[k] = true
		return p, nil
	}
	return Pending{}, ErrNotFound
}

func (s *Service) Finish(p Pending, remove bool) {
	s.mu.Lock()
	k := key(p.Metadata, p.IP)
	delete(s.busy, k)
	_, exists := s.pending[k]
	if remove {
		delete(s.pending, k)
	}
	s.unlockAndNotify(remove && exists)
}

func (s *Service) Ignore(id string) error {
	s.mu.Lock()
	changed := s.pruneLocked()
	defer func() { s.unlockAndNotify(changed) }()
	for k, p := range s.pending {
		if p.ID != id {
			continue
		}
		if s.busy[k] {
			return ErrBusy
		}
		if len(s.ignored) >= maxEntries {
			return errors.New("discovery ignore capacity reached")
		}
		s.ignored[k] = s.now().Add(IgnoreTTL).Unix()
		if s.ignorePath != "" {
			b, err := json.Marshal(s.ignored)
			if err == nil {
				err = os.WriteFile(s.ignorePath+".tmp", b, 0o600)
			}
			if err == nil {
				err = os.Rename(s.ignorePath+".tmp", s.ignorePath)
			}
			if err != nil {
				delete(s.ignored, k)
				return err
			}
		}
		delete(s.pending, k)
		changed = true
		return nil
	}
	return ErrNotFound
}

func (s *Service) Run(ctx context.Context, known func(Pending) bool) {
	delay := 5 * time.Second
	for ctx.Err() == nil {
		entries, err := mdns.BrowseService(ctx, mdns.BrowseWindow, mdns.AgentServiceType)
		if err != nil {
			slog.Warn("agent discovery browse failed", "err", err)
			delay = min(delay*2, time.Minute)
		} else {
			delay = 5 * time.Second
			for _, e := range entries {
				m, err := enrollment.ParseTXT(e.Text)
				if err != nil || !onLink(e.Addr) {
					continue
				}
				if known != nil && known(Pending{Metadata: m, IP: e.Addr.String()}) {
					continue
				}
				s.Observe(e)
			}
		}
		s.prune()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func onLink(ip net.IP) bool {
	if ip.To4() == nil || !ip.IsPrivate() {
		return false
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.Contains(ip) && !n.IP.Equal(ip) {
			return true
		}
	}
	return false
}

func ValidateProbe(p Pending, got enrollment.Probe) error {
	if got.Metadata != p.Metadata || got.Validate() != nil || len(got.Alias) > 128 {
		return fmt.Errorf("%w", ErrMismatch)
	}
	return nil
}
