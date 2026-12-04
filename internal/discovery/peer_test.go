package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"hifihub/zat"
	"hifihub/zat/enrollment"
)

// agent is the terminal side of enrollment, served over real TLS so the public-key
// pin - not a test double - decides whether a claim may proceed.
type agent struct {
	srv   *httptest.Server
	probe enrollment.Probe

	mu           sync.Mutex
	claims       []enrollment.Claim
	sawProbe     bool
	origins      []string
	probeStatus  int
	claimStatus  int
	probeRaw     string
	claimAck     string
	redirectTo   string
	claimHandler func(http.ResponseWriter, enrollment.Claim)
}

func newAgent(t *testing.T) *agent {
	t.Helper()
	a := &agent{probeStatus: http.StatusOK, claimStatus: http.StatusOK, claimAck: `{"ok":true}`}
	a.probe = enrollment.Probe{Metadata: enrollment.Metadata{Protocol: enrollment.Protocol,
		MachineID: "1f2e3d4c5f607182", Arch: "arm64", Version: "0.89"}, Alias: "客厅"}
	mux := http.NewServeMux()
	mux.HandleFunc(enrollment.ProbePath, func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.sawProbe = true
		a.origins = append(a.origins, r.Header.Get("Origin"))
		status, raw, redirect := a.probeStatus, a.probeRaw, a.redirectTo
		a.mu.Unlock()
		if redirect != "" {
			w.Header().Set("Location", redirect)
			w.WriteHeader(http.StatusFound)
			return
		}
		if status != http.StatusOK {
			http.Error(w, "agent already registered", status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if raw != "" {
			_, _ = w.Write([]byte(raw))
			return
		}
		_ = json.NewEncoder(w).Encode(a.probe)
	})
	mux.HandleFunc(enrollment.ClaimPath, func(w http.ResponseWriter, r *http.Request) {
		var claim enrollment.Claim
		_ = json.NewDecoder(r.Body).Decode(&claim)
		a.mu.Lock()
		a.claims = append(a.claims, claim)
		a.origins = append(a.origins, r.Header.Get("Origin"))
		status, ack, handler := a.claimStatus, a.claimAck, a.claimHandler
		a.mu.Unlock()
		if handler != nil {
			handler(w, claim)
			return
		}
		if status != http.StatusOK {
			http.Error(w, "no", status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(ack))
	})
	a.srv = httptest.NewUnstartedServer(mux)
	a.srv.StartTLS()
	_, port, _ := net.SplitHostPort(a.srv.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	a.probe.Fingerprint = zat.SPKIPin(a.srv.Certificate().RawSubjectPublicKeyInfo)
	a.probe.Port = n
	t.Cleanup(a.srv.Close)
	return a
}

func (a *agent) pending(changes ...func(*enrollment.Metadata)) Pending {
	m := a.probe.Metadata
	for _, change := range changes {
		change(&m)
	}
	return Pending{Metadata: m, ID: "p-1", IP: "127.0.0.1"}
}

func (a *agent) seen() (bool, []enrollment.Claim, []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sawProbe, append([]enrollment.Claim(nil), a.claims...), append([]string(nil), a.origins...)
}

func TestPeerProbeAndClaimOverPinnedTLS(t *testing.T) {
	a := newAgent(t)
	p := a.pending()
	peer, err := Connect(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if got := peer.Probe(); got.Metadata != p.Metadata || got.Alias != "客厅" {
		t.Fatalf("probe = %+v want %+v", got, p.Metadata)
	}
	if peer.LocalIP() == "" {
		t.Fatal("no local route recorded for the claim endpoint")
	}
	if err := peer.Claim(context.Background(), enrollment.Claim{Metadata: p.Metadata, NodeID: "n-1",
		Secret: strings.Repeat("s", 32), ServerURL: "http://192.168.1.5:8080", ZATAddr: "192.168.1.5:7800"}); err != nil {
		t.Fatal(err)
	}
	_, claims, origins := a.seen()
	if len(claims) != 1 || claims[0].NodeID != "n-1" || claims[0].Secret != strings.Repeat("s", 32) || claims[0].Metadata != p.Metadata {
		t.Fatalf("claims = %+v", claims)
	}
	for _, origin := range origins {
		if origin != "" {
			t.Fatalf("the server sent an Origin header: %q", origin)
		}
	}
}

func TestPeerRejectsADifferentKey(t *testing.T) {
	a := newAgent(t)
	// The advertisement names another terminal's key: the handshake must fail
	// before any probe request is served.
	peer, err := Connect(context.Background(), a.pending(func(m *enrollment.Metadata) {
		m.Fingerprint = zat.SPKIPin([]byte("another terminal"))
	}))
	if err == nil {
		peer.Close()
		t.Fatal("a different key was accepted")
	}
	if sawProbe, claims, _ := a.seen(); sawProbe || len(claims) != 0 {
		t.Fatal("requests reached the terminal without a pinned handshake")
	}
}

func TestPeerRejectsProbeMetadataMismatch(t *testing.T) {
	for _, field := range []string{"arch", "version", "machine_id", "fingerprint", "port"} {
		a := newAgent(t)
		p := a.pending()
		switch field {
		case "arch":
			a.probe.Arch = "armhf"
		case "version":
			a.probe.Version = "0.90"
		case "machine_id":
			a.probe.MachineID = "other-machine"
		case "fingerprint":
			a.probe.Fingerprint = zat.SPKIPin([]byte("reissued key"))
		case "port":
			a.probe.Port = 1
		}
		if _, err := Connect(context.Background(), p); !errors.Is(err, ErrMismatch) {
			t.Fatalf("changed %s: err = %v", field, err)
		}
		if _, claims, _ := a.seen(); len(claims) != 0 {
			t.Fatalf("changed %s reached the claim endpoint", field)
		}
	}
}

func TestPeerRejectsMalformedProbe(t *testing.T) {
	body, _ := json.Marshal(enrollment.Probe{Metadata: enrollment.Metadata{Protocol: enrollment.Protocol,
		MachineID: "m", Arch: "arm64", Version: "0.89", Fingerprint: zat.SPKIPin([]byte("k")), Port: 1}})
	cases := map[string]func(*agent, Pending) Pending{
		"trailing document": func(a *agent, _ Pending) Pending {
			a.probeRaw = string(body) + "\n{}"
			return a.pending()
		},
		"oversized body": func(a *agent, _ Pending) Pending {
			a.probeRaw = `{"protocol":"1","machine_id":"m","arch":"arm64","version":"0.89","fingerprint":"` +
				a.probe.Fingerprint + `","port":1,"alias":"` + strings.Repeat("a", 9000) + `"}`
			return a.pending()
		},
		"already registered": func(a *agent, p Pending) Pending {
			a.probeStatus = http.StatusConflict
			return p
		},
		"redirecting": func(a *agent, p Pending) Pending {
			a.redirectTo = "https://198.51.100.7/probe"
			return p
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			a := newAgent(t)
			p := setup(a, a.pending())
			if peer, err := Connect(context.Background(), p); err == nil {
				peer.Close()
				t.Fatal("malformed probe accepted")
			} else if _, claims, _ := a.seen(); len(claims) != 0 {
				t.Fatal("a claim was sent after a rejected probe")
			}
		})
	}
}

func TestPeerClaimFailureIsReported(t *testing.T) {
	a := newAgent(t)
	p := a.pending()
	peer, err := Connect(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	a.claimAck = `{"ok":false}`
	if err := peer.Claim(context.Background(), enrollment.Claim{Metadata: p.Metadata,
		NodeID: "n-1", Secret: strings.Repeat("s", 32)}); err == nil {
		t.Fatal("an unacknowledged claim was reported as success")
	}
	a.claimStatus = http.StatusConflict
	if err := peer.Claim(context.Background(), enrollment.Claim{Metadata: p.Metadata,
		NodeID: "n-1", Secret: strings.Repeat("s", 32)}); err == nil {
		t.Fatal("an HTTP failure was reported as success")
	}
}

func TestPeerRefusesAnUnvalidatedPending(t *testing.T) {
	a := newAgent(t)
	for _, change := range []func(*Pending){
		func(p *Pending) { p.Fingerprint = "not-a-pin" },
		func(p *Pending) { p.IP = "" },
		func(p *Pending) { p.Port = 0 },
	} {
		p := a.pending()
		change(&p)
		if _, err := Connect(context.Background(), p); !errors.Is(err, ErrMismatch) {
			t.Fatalf("err = %v", err)
		}
	}
	if sawProbe, _, _ := a.seen(); sawProbe {
		t.Fatal("a dial was attempted for an invalid pending entry")
	}
}
