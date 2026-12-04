package discovery

import (
	"errors"
	"net"
	"path/filepath"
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
