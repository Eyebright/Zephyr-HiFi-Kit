package enrollment

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hifihub/zat"
	wire "hifihub/zat/enrollment"
	"hifihub/zat/mdns"
)

type stubAd struct{ stopped *atomic.Bool }

func (s stubAd) Stop() { s.stopped.Store(true) }

// recorder shortens every wait Run asks for, so backoff growth is observable without
// sleeping a minute. The requested durations are kept for the assertions.
type recorder struct {
	mu   sync.Mutex
	gaps []time.Duration
}

func (r *recorder) after(d time.Duration) <-chan time.Time {
	r.mu.Lock()
	r.gaps = append(r.gaps, d)
	r.mu.Unlock()
	return time.After(2 * time.Millisecond)
}

func (r *recorder) waits() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Duration(nil), r.gaps...)
}

// backoffs keeps the retry schedule out of the registration watcher's fixed poll.
func backoffs(gaps []time.Duration) []time.Duration {
	var out []time.Duration
	for _, d := range gaps {
		if d >= time.Second {
			out = append(out, d)
		}
	}
	return out
}

func TestRunServesProbeOnItsOwnPortAndStopsWhenRegistered(t *testing.T) {
	dir := t.TempDir()
	advStopped := &atomic.Bool{}
	var mu sync.Mutex
	var advertised mdns.Params
	registered := &atomic.Bool{}
	s := Settings{
		DataDir: dir, ListenAddr: "127.0.0.1:0", MachineID: "1f2e3d4c5f607182",
		Arch: "arm64", Version: "0.89", Alias: "  客厅  ",
		Registered: registered.Load,
		Claim:      func(wire.Claim) error { return nil },
		Advertise: func(_ context.Context, p mdns.Params) (Advertisement, error) {
			mu.Lock()
			advertised = p
			mu.Unlock()
			return stubAd{advStopped}, nil
		},
		After: (&recorder{}).after,
		Logf:  func(string, ...any) {},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); Run(ctx, s) }()

	var params mdns.Params
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		params = advertised
		mu.Unlock()
		if len(params.Text) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(params.Text) == 0 {
		t.Fatal("no advertisement was published")
	}
	meta, err := wire.ParseTXT(params.Text)
	if err != nil {
		t.Fatalf("advertised TXT: %v", err)
	}
	if params.ServiceType != mdns.AgentServiceType || params.Instance != "zephyr-agent-"+s.MachineID ||
		params.ZATPort != meta.Port {
		t.Fatalf("advertisement = %+v", params)
	}
	if meta.Protocol != wire.Protocol || meta.MachineID != s.MachineID || meta.Arch != "arm64" ||
		meta.Version != "0.89" || !strings.HasPrefix(meta.Fingerprint, "sha256/") ||
		meta.Port <= 0 || meta.Port > 65535 {
		t.Fatalf("metadata = %+v", meta)
	}

	// The listener answers on exactly the port the broadcast promised, and its key
	// is the one the fingerprint pins.
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(meta.Port))
	served := serveProbe(t, addr, meta.Fingerprint)
	if served.Metadata != meta || served.Alias != "客厅" {
		t.Fatalf("probe = %+v want metadata %+v", served, meta)
	}

	// Registering must close both the broadcast and the credential-bearing listener.
	registered.Store(true)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop after registration")
	}
	if !advStopped.Load() {
		t.Fatal("advertisement survived registration")
	}
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err == nil {
		conn.Close()
		t.Fatalf("listener %s still accepts connections after registration", addr)
	}
}

func TestRunBackoffSchedule(t *testing.T) {
	var advertised atomic.Int64
	r := &recorder{}
	s := Settings{
		DataDir: t.TempDir(), ListenAddr: "127.0.0.1:0", MachineID: "m", Arch: "arm64", Version: "0.89",
		Registered: func() bool { return false },
		Claim:      func(wire.Claim) error { return nil },
		Advertise: func(context.Context, mdns.Params) (Advertisement, error) {
			advertised.Add(1)
			return nil, errors.New("no multicast route")
		},
		After: r.after,
		Logf:  func(string, ...any) {},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); Run(ctx, s) }()
	deadline := time.Now().Add(5 * time.Second)
	for len(backoffs(r.waits())) < 4 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return on cancellation")
	}
	if advertised.Load() < 4 {
		t.Fatalf("broadcast retries = %d", advertised.Load())
	}
	got := backoffs(r.waits())
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("backoff %d = %v want %v (%v)", i, got[i], want[i], got)
		}
	}
}

func TestRunRetriesWithoutAdvertisingWhenTheListenerFails(t *testing.T) {
	var advertised atomic.Int64
	r := &recorder{}
	s := Settings{
		DataDir: t.TempDir(), ListenAddr: "127.0.0.1:0", MachineID: "m", Arch: "arm64", Version: "0.89",
		Registered: func() bool { return false },
		Claim:      func(wire.Claim) error { return nil },
		Listen: func(context.Context, string, string) (net.Listener, error) {
			return nil, errors.New("address not available")
		},
		Advertise: func(context.Context, mdns.Params) (Advertisement, error) {
			advertised.Add(1)
			return stubAd{&atomic.Bool{}}, nil
		},
		After: r.after,
		Logf:  func(string, ...any) {},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); Run(ctx, s) }()
	deadline := time.Now().Add(5 * time.Second)
	for len(backoffs(r.waits())) < 2 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return on cancellation")
	}
	if advertised.Load() != 0 {
		t.Fatal("a broadcast was published without a listener to answer it")
	}
	if got := backoffs(r.waits()); len(got) < 2 || got[0] != time.Second {
		t.Fatalf("listener retry schedule = %v", got)
	}
}

func TestRunLeavesNoSurfaceWhenRegisteredOrCancelled(t *testing.T) {
	for name, registered := range map[string]func() bool{
		"registered":   func() bool { return true },
		"unregistered": func() bool { return false },
	} {
		var advertised atomic.Int64
		s := Settings{
			DataDir: t.TempDir(), ListenAddr: "127.0.0.1:0", MachineID: "m", Arch: "arm64", Version: "0.89",
			Registered: registered,
			Claim:      func(wire.Claim) error { return nil },
			Advertise: func(context.Context, mdns.Params) (Advertisement, error) {
				advertised.Add(1)
				return stubAd{&atomic.Bool{}}, nil
			},
			After: func(time.Duration) <-chan time.Time { return time.After(2 * time.Millisecond) },
			Logf:  func(string, ...any) {},
		}
		ctx, cancel := context.WithCancel(context.Background())
		if name == "registered" {
			defer cancel()
		} else {
			cancel() // the caller is already gone
		}
		done := make(chan struct{})
		go func() { defer close(done); Run(ctx, s) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: Run stayed open", name)
		}
		if advertised.Load() != 0 {
			t.Fatalf("%s: an enrollment surface was opened", name)
		}
	}
}

func serveProbe(t *testing.T, addr, pin string) wire.Probe {
	t.Helper()
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) != 1 || zat.SPKIPin(cs.PeerCertificates[0].RawSubjectPublicKeyInfo) != pin {
					return errors.New("unexpected enrollment key")
				}
				return nil
			},
		},
	}}
	resp, err := client.Get("https://" + addr + wire.ProbePath)
	if err != nil {
		t.Fatalf("probe %s: %v", addr, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("probe status = %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		t.Fatal(err)
	}
	var out wire.Probe
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("probe body %q: %v", body, err)
	}
	return out
}
