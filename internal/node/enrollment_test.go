package node

import (
	"testing"
	"time"

	"hifihub/server/internal/domain"
	"hifihub/zat"
	"hifihub/zat/enrollment"
)

func enrolledProbe() enrollment.Probe {
	return enrollment.Probe{Metadata: enrollment.Metadata{Protocol: enrollment.Protocol,
		MachineID: "1f2e3d4c5f607182", Arch: "arm64", Version: "0.89",
		Fingerprint: zat.SPKIPin([]byte("enrollment-key")), Port: 44321}, Alias: "客厅"}
}

// A claimed terminal must stay offline until its own first heartbeat: an accepted
// claim only proves the secret was delivered, not that the terminal is reachable.
func TestEnrollStaysOfflineUntilFirstHeartbeat(t *testing.T) {
	s := newSvc(t)
	n, err := s.Enroll(enrolledProbe(), "192.168.1.31")
	if err != nil {
		t.Fatal(err)
	}
	if n.Status != domain.NodeOffline || n.LastSeen != 0 || n.Secret == "" || n.Authorized {
		t.Fatalf("enrolled node = %+v", n)
	}
	if err := s.Snapshot(n.NodeID, Snapshot{Arch: "arm64", Distro: "debian13"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlaying(n.NodeID, true, "airplay", 0); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(n.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.NodeOffline || got.LastSeen != 0 {
		t.Fatalf("node went online without a heartbeat: %+v", got)
	}
	if s.EnrollmentKnown(n.CertFingerprint, n.IP) {
		t.Fatal("an unverified terminal counted as known")
	}
	if _, err := s.Heartbeat(n.NodeID, Heartbeat{AgentVersion: "0.89"}, ""); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(n.NodeID)
	if got.Status != domain.NodeOnline || got.LastSeen == 0 {
		t.Fatalf("first heartbeat did not bring the terminal online: %+v", got)
	}
	if !s.EnrollmentKnown(got.CertFingerprint, got.IP) || s.EnrollmentKnown(got.CertFingerprint, "192.168.1.99") {
		t.Fatal("known terminal lookup is wrong")
	}
	if ok, err := s.Authenticate(got.NodeID, n.Secret); err != nil || !ok {
		t.Fatalf("issued secret does not authenticate: %v %v", ok, err)
	}
}

// A claim whose acknowledgement was lost must reuse the identity it already issued.
func TestEnrollRetriesReuseTheIssuedIdentity(t *testing.T) {
	s := newSvc(t)
	first, err := s.Enroll(enrolledProbe(), "192.168.1.31")
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.Enroll(enrolledProbe(), "192.168.1.31")
	if err != nil {
		t.Fatal(err)
	}
	if again.NodeID != first.NodeID || again.Secret != first.Secret {
		t.Fatalf("retry re-issued the node: %+v then %+v", first, again)
	}
	nodes, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 {
		t.Fatalf("nodes after retry = %d", len(nodes))
	}
	// Another address is another admission, not the same row.
	if other, err := s.Enroll(enrolledProbe(), "192.168.1.32"); err != nil || other.NodeID == first.NodeID {
		t.Fatalf("moved terminal = %+v err = %v", other, err)
	}
}

func TestEnrollRejectsInvalidIdentity(t *testing.T) {
	s := newSvc(t)
	for _, change := range []func(*enrollment.Metadata){
		func(m *enrollment.Metadata) { m.Protocol = "2" },
		func(m *enrollment.Metadata) { m.Fingerprint = "sha256/nope" },
		func(m *enrollment.Metadata) { m.MachineID = "" },
		func(m *enrollment.Metadata) { m.Port = 0 },
	} {
		p := enrolledProbe()
		change(&p.Metadata)
		if n, err := s.Enroll(p, "192.168.1.31"); err == nil {
			t.Fatalf("invalid identity accepted: %+v", n)
		}
	}
	nodes, err := s.List()
	if err != nil || len(nodes) != 0 {
		t.Fatalf("rejected claims left rows: %d %v", len(nodes), err)
	}
}

// The retained one-time-token path must still report online immediately, so the
// new gate cannot silently change how ordinary registrations behave.
func TestTokenRegisterStillMarksOnline(t *testing.T) {
	s := newSvc(t)
	tok, _, err := s.IssueToken(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	n, _, err := s.Register(RegisterRequest{Token: tok, Alias: "living-pi", Arch: "arm64", MachineID: "mid-1"}, "192.168.1.40")
	if err != nil {
		t.Fatal(err)
	}
	if n.Status != domain.NodeOnline || n.LastSeen == 0 {
		t.Fatalf("token registration changed: %+v", n)
	}
}
