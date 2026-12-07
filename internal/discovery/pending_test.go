package discovery

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hifihub/zat"
	"hifihub/zat/enrollment"
	"hifihub/zat/mdns"
)

func advertisement(machine, ip string) mdns.Entry {
	m := enrollment.Metadata{Protocol: enrollment.Protocol, MachineID: machine, Arch: "arm64", Version: "0.89", Fingerprint: zat.SPKIPin([]byte(machine)), Port: 44321}
	return mdns.Entry{Addr: net.ParseIP(ip), ZATPort: m.Port, Text: m.TXT()}
}

func service(t *testing.T) (*Service, *time.Time) {
	t.Helper()
	s, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(100000, 0)
	s.now = func() time.Time { return now }
	return s, &now
}

func TestDedupAndTTL(t *testing.T) {
	s, now := service(t)
	e := advertisement("a", "192.168.1.21")
	if !s.Observe(e) {
		t.Fatal("not admitted")
	}
	first := s.List()[0]
	*now = now.Add(29 * time.Minute)
	if s.Observe(e) || s.List()[0].ID != first.ID {
		t.Fatal("duplicate recreated pending")
	}
	*now = now.Add(time.Minute)
	if len(s.List()) != 0 {
		t.Fatal("pending TTL extended by broadcasts")
	}
	if !s.Observe(e) {
		t.Fatal("expired entry cannot be rediscovered")
	}
	e.Addr = net.ParseIP("192.168.1.22")
	if !s.Observe(e) || len(s.List()) != 2 {
		t.Fatal("machine+IP dedup collapsed another address")
	}
	s2, err := New("")
	if err != nil || len(s2.List()) != 0 {
		t.Fatal("pending was persisted")
	}
}

func TestPerIPSlidingRateLimit(t *testing.T) {
	s, now := service(t)
	for _, machine := range []string{"a", "b", "c"} {
		if !s.Observe(advertisement(machine, "192.168.1.21")) {
			t.Fatal("allowed hint suppressed")
		}
		if s.Observe(advertisement(machine, "192.168.1.21")) {
			t.Fatal("duplicate used a hint")
		}
	}
	if s.Observe(advertisement("d", "192.168.1.21")) {
		t.Fatal("fourth prompt admitted")
	}
	if !s.Observe(advertisement("d", "192.168.1.22")) {
		t.Fatal("another IP incorrectly limited")
	}
	*now = now.Add(10 * time.Minute)
	if !s.Observe(advertisement("d", "192.168.1.21")) {
		t.Fatal("limit did not expire")
	}
}

func TestChangedIdentityInvalidatesOldHandle(t *testing.T) {
	s, _ := service(t)
	e := advertisement("a", "192.168.1.21")
	s.Observe(e)
	old := s.List()[0]
	m, _ := enrollment.ParseTXT(e.Text)
	m.Fingerprint = zat.SPKIPin([]byte("replacement"))
	e.Text = m.TXT()
	if !s.Observe(e) {
		t.Fatal("replacement missing")
	}
	if _, err := s.Begin(old.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("stale handle still claimable")
	}
	p := s.List()[0]
	if _, err := s.Begin(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Begin(p.ID); !errors.Is(err, ErrBusy) {
		t.Fatal("parallel claim permitted")
	}
	if err := s.Ignore(p.ID); !errors.Is(err, ErrBusy) {
		t.Fatal("ignore raced a claim")
	}
	s.Finish(p, true)
	if len(s.List()) != 0 {
		t.Fatal("claimed entry retained")
	}
}

func TestIgnorePersists24HoursWithoutPending(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ignored.json")
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	s.now = func() time.Time { return now }
	e := advertisement("a", "192.168.1.21")
	s.Observe(e)
	if err := s.Ignore(s.List()[0].ID); err != nil {
		t.Fatal(err)
	}
	s, err = New(path)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return now }
	if len(s.List()) != 0 || s.Observe(e) {
		t.Fatal("ignored terminal returned after restart")
	}
	now = now.Add(24*time.Hour - time.Second)
	if s.Observe(e) {
		t.Fatal("ignore expired early")
	}
	now = now.Add(time.Second)
	if !s.Observe(e) {
		t.Fatal("ignore did not expire")
	}
}

func TestProbeMismatchAndUnsafeHints(t *testing.T) {
	s, _ := service(t)
	e := advertisement("a", "192.168.1.21")
	s.Observe(e)
	p := s.List()[0]
	if err := ValidateProbe(p, enrollment.Probe{Metadata: p.Metadata}); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*enrollment.Metadata){
		func(m *enrollment.Metadata) { m.Fingerprint = zat.SPKIPin([]byte("other")) },
		func(m *enrollment.Metadata) { m.Port++ }, func(m *enrollment.Metadata) { m.Version = "0.90" },
		func(m *enrollment.Metadata) { m.MachineID = "other" }, func(m *enrollment.Metadata) { m.Arch = "armhf" },
	} {
		got := enrollment.Probe{Metadata: p.Metadata}
		change(&got.Metadata)
		if !errors.Is(ValidateProbe(p, got), ErrMismatch) {
			t.Fatal("mismatch accepted")
		}
	}
	for _, ip := range []string{"127.0.0.1", "169.254.169.254", "8.8.8.8", "224.0.0.251", "0.0.0.0"} {
		if s.Observe(advertisement("x", ip)) {
			t.Fatalf("accepted unsafe hint %s", ip)
		}
	}
	e.ZATPort++
	if s.Observe(e) {
		t.Fatal("TXT/SRV mismatch accepted")
	}
}

// Every notification is checked with a reentrant List call and must complete before
// the mutating operation returns, without relying on an asynchronous worker.
func expectPendingChanges(t *testing.T, s *Service, want int32, action func()) {
	t.Helper()
	var calls atomic.Int32
	s.SetOnChange(func() {
		s.List()
		calls.Add(1)
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		action()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("candidate callback deadlocked")
	}
	if got := calls.Load(); got != want {
		t.Fatalf("notifications = %d, want %d", got, want)
	}
}

func TestPendingChangeNotifications(t *testing.T) {
	s, now := service(t)
	e := advertisement("a", "192.168.1.21")
	expectPendingChanges(t, s, 0, func() {
		s.List()
		s.Observe(advertisement("unsafe", "8.8.8.8"))
	})
	expectPendingChanges(t, s, 1, func() { s.Observe(e) })
	first := s.List()[0]
	*now = now.Add(time.Minute)
	expectPendingChanges(t, s, 0, func() { s.Observe(e) })
	m, _ := enrollment.ParseTXT(e.Text)
	m.Version = "0.90"
	e.Text = m.TXT()
	expectPendingChanges(t, s, 1, func() { s.Observe(e) })
	p := s.List()[0]
	if p.ID == first.ID {
		t.Fatal("identity update retained the old handle")
	}
	expectPendingChanges(t, s, 0, func() {
		if _, err := s.Begin(p.ID); err != nil {
			t.Error(err)
		}
		s.Observe(e)
		if err := s.Ignore(p.ID); !errors.Is(err, ErrBusy) {
			t.Errorf("ignore busy: %v", err)
		}
		s.Finish(p, false)
	})
	expectPendingChanges(t, s, 1, func() { s.Finish(p, true) })
	expectPendingChanges(t, s, 0, func() { s.Finish(p, true) })
	e.Addr = net.ParseIP("192.168.1.22")
	expectPendingChanges(t, s, 1, func() { s.Observe(e) })
	p = s.List()[0]
	expectPendingChanges(t, s, 1, func() {
		if err := s.Ignore(p.ID); err != nil {
			t.Error(err)
		}
	})
	expectPendingChanges(t, s, 0, func() {
		s.Observe(e)
		if err := s.Ignore(p.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("ignore missing: %v", err)
		}
	})
	*now = now.Add(IgnoreTTL)
	expectPendingChanges(t, s, 0, func() { s.prune() }) // ignore/rate expiry only
}

func TestPendingExpiryNotificationsCoalesce(t *testing.T) {
	for _, method := range []string{"list", "begin missing", "begin live", "begin busy", "ignore missing", "ignore live", "ignore busy", "observe duplicate", "observe busy", "observe ignored", "observe limited", "observe new", "prune"} {
		t.Run(method, func(t *testing.T) {
			s, now := service(t)
			s.Observe(advertisement("expired-a", "192.168.1.22"))
			s.Observe(advertisement("expired-b", "192.168.1.23"))
			*now = now.Add(PendingTTL - time.Minute)
			e := advertisement("live", "192.168.1.21")
			s.Observe(e)
			m, _ := enrollment.ParseTXT(e.Text)
			p := s.pending[key(m, e.Addr.String())]
			if method == "begin busy" || method == "ignore busy" || method == "observe busy" {
				if _, err := s.Begin(p.ID); err != nil {
					t.Fatal(err)
				}
			}
			if method == "observe ignored" {
				if err := s.Ignore(p.ID); err != nil {
					t.Fatal(err)
				}
			}
			if method == "observe limited" {
				s.rate[p.IP] = []time.Time{*now, *now, *now}
			}
			*now = now.Add(time.Minute)
			expectPendingChanges(t, s, 1, func() {
				switch method {
				case "list":
					s.List()
				case "begin missing":
					if _, err := s.Begin("missing"); !errors.Is(err, ErrNotFound) {
						t.Errorf("begin missing: %v", err)
					}
				case "begin live", "begin busy":
					s.Begin(p.ID)
				case "ignore missing":
					if err := s.Ignore("missing"); !errors.Is(err, ErrNotFound) {
						t.Errorf("ignore missing: %v", err)
					}
				case "ignore live", "ignore busy":
					s.Ignore(p.ID)
				case "observe duplicate", "observe busy", "observe ignored":
					s.Observe(e)
				case "observe limited", "observe new":
					s.Observe(advertisement("new", p.IP))
				case "prune":
					s.prune()
				}
			})
			expectPendingChanges(t, s, 0, func() { s.List() })
		})
	}
}

func TestPendingRateLimitedIdentityDeletionNotifies(t *testing.T) {
	s, _ := service(t)
	e := advertisement("a", "192.168.1.21")
	s.Observe(e)
	s.Observe(advertisement("b", e.Addr.String()))
	s.Observe(advertisement("c", e.Addr.String()))
	expectPendingChanges(t, s, 0, func() { s.Observe(advertisement("d", e.Addr.String())) })
	m, _ := enrollment.ParseTXT(e.Text)
	m.Version = "0.90"
	e.Text = m.TXT()
	expectPendingChanges(t, s, 1, func() {
		if s.Observe(e) {
			t.Error("rate-limited replacement admitted")
		}
	})
	if len(s.List()) != 2 {
		t.Fatal("old identity not removed")
	}
	expectPendingChanges(t, s, 0, func() { s.Observe(e) })
}

func TestPendingBusyExpiryDoesNotNotifyUntilRemoved(t *testing.T) {
	s, now := service(t)
	s.Observe(advertisement("a", "192.168.1.21"))
	p := s.List()[0]
	s.Begin(p.ID)
	*now = now.Add(PendingTTL)
	expectPendingChanges(t, s, 0, func() { s.prune() })
	expectPendingChanges(t, s, 1, func() { s.Finish(p, true) })
}

func TestPendingOnChangeRegistration(t *testing.T) {
	s, _ := service(t)
	var calls atomic.Int32
	fn := func() {
		s.List()
		s.SetOnChange(nil)
		calls.Add(1)
	}
	s.SetOnChange(fn)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Observe(advertisement("first", "192.168.1.21"))
		s.Observe(advertisement("second", "192.168.1.22"))
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("callback cannot replace its registration")
	}
	if calls.Load() != 1 {
		t.Fatal("nil callback did not disable notifications")
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			s.SetOnChange(fn)
			s.SetOnChange(nil)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			s.Observe(advertisement(fmt.Sprintf("node-%d", i), fmt.Sprintf("192.168.2.%d", i+1)))
		}
	}()
	wg.Wait()
}
