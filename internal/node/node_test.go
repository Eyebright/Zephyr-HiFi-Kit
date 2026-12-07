package node

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hifihub/server/internal/domain"
	"hifihub/server/internal/store"
)

func newSvc(t *testing.T) *Service {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return New(st, 45*time.Second)
}

func checkChange(t *testing.T, s *Service, want bool, write func() error) {
	t.Helper()
	before, ch := s.Changes()
	if err := write(); err != nil {
		t.Fatal(err)
	}
	after, next := s.Changes()
	delta := uint64(0)
	if want {
		delta = 1
	}
	if after != before+delta {
		t.Fatalf("revision %d -> %d, want delta %d", before, after, delta)
	}
	select {
	case <-ch:
		if !want {
			t.Fatal("unchanged state woke a subscriber")
		}
	default:
		if want {
			t.Fatal("changed state did not wake a subscriber")
		}
	}
	if (ch != next) != want {
		t.Fatal("channel replacement does not match the revision")
	}
	select {
	case <-next:
		t.Fatal("new subscription is already closed")
	default:
	}
}

func TestChangesZeroValueAndCoalescing(t *testing.T) {
	var s Service
	rev, ch := s.Changes()
	if rev != 0 || ch == nil {
		t.Fatalf("zero-value snapshot = %d, %v", rev, ch)
	}
	_, other := s.Changes()
	if ch != other {
		t.Fatal("subscribers do not share a revision")
	}
	for i := 0; i < 100; i++ {
		s.NotifyChanges()
	}
	latest, next := s.Changes()
	if latest != 100 || next == ch {
		t.Fatalf("coalesced snapshot = %d", latest)
	}
	select {
	case <-ch:
	default:
		t.Fatal("old subscription was not closed")
	}
	select {
	case <-next:
		t.Fatal("new subscription retained an old event")
	default:
	}
	var unobserved Service
	unobserved.NotifyChanges()
	if rev, ch := unobserved.Changes(); rev != 1 || ch == nil {
		t.Fatal("notification before first subscription was lost")
	}
}

func TestChangesConcurrentSubscribers(t *testing.T) {
	var s Service
	const writers, writes, readers = 8, 100, 24
	const target = writers * writes
	ready := make(chan struct{}, readers)
	var subscribers sync.WaitGroup
	for i := 0; i < readers; i++ {
		subscribers.Add(1)
		go func() {
			defer subscribers.Done()
			rev, ch := s.Changes()
			ready <- struct{}{}
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			for rev < target {
				select {
				case <-ch:
					newRev, next := s.Changes()
					if newRev <= rev {
						t.Error("closed subscription did not advance the revision")
						return
					}
					rev, ch = newRev, next
				case <-timer.C:
					t.Error("subscriber missed a notification")
					return
				}
			}
		}()
	}
	for i := 0; i < readers; i++ {
		<-ready
	}
	var publishers sync.WaitGroup
	for i := 0; i < writers; i++ {
		publishers.Add(1)
		go func() {
			defer publishers.Done()
			for j := 0; j < writes; j++ {
				s.NotifyChanges()
			}
		}()
	}
	publishers.Wait()
	subscribers.Wait()
	if rev, _ := s.Changes(); rev != target {
		t.Fatalf("revision = %d, want %d", rev, target)
	}
}

func TestNodeLifecycleChanges(t *testing.T) {
	s := newSvc(t)
	var token string
	checkChange(t, s, false, func() error {
		var err error
		token, _, err = s.IssueToken(time.Minute)
		return err
	})
	var n domain.Node
	checkChange(t, s, true, func() error {
		var err error
		n, _, err = s.Register(RegisterRequest{Token: token, Alias: "original"}, "192.168.1.10")
		return err
	})
	checkChange(t, s, false, func() error {
		if _, _, err := s.Register(RegisterRequest{Token: token}, ""); err == nil {
			t.Fatal("used token accepted")
		}
		return nil
	})
	for _, p := range []Patch{{Alias: strPtr("renamed")}, {Group: strPtr("room")}, {Note: strPtr("note")}, {DacDevice: strPtr("hw:1")}} {
		apply := func() error { _, err := s.Patch(n.NodeID, p); return err }
		checkChange(t, s, true, apply)
		checkChange(t, s, false, apply)
	}
	checkChange(t, s, false, func() error { _, err := s.Patch(n.NodeID, Patch{}); return err })
	checkChange(t, s, true, func() error { return s.SetPlaying(n.NodeID, true, "zat", 42) })
	checkChange(t, s, false, func() error {
		if _, err := s.Delete(n.NodeID); err != ErrPlaying {
			t.Fatalf("delete playing node = %v", err)
		}
		return nil
	})
	checkChange(t, s, true, func() error { return s.SetPlaying(n.NodeID, false, "", 0) })
	checkChange(t, s, true, func() error { var err error; n, err = s.Delete(n.NodeID); return err })
	checkChange(t, s, true, func() error { var err error; n, err = s.Restore(n); return err })
	checkChange(t, s, false, func() error {
		if _, err := s.Restore(n); err == nil {
			t.Fatal("duplicate restore accepted")
		}
		return nil
	})
	checkChange(t, s, true, func() error { _, err := s.Enroll(enrolledProbe(), "192.168.1.20"); return err })
	checkChange(t, s, false, func() error { _, err := s.Enroll(enrolledProbe(), "192.168.1.20"); return err })
}

func TestNodeLifecycleRollbackDoesNotNotify(t *testing.T) {
	s := newSvc(t)
	token, _, err := s.IssueToken(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER reject_token BEFORE UPDATE ON registration_tokens
		BEGIN SELECT RAISE(ABORT,'rejected'); END`); err != nil {
		t.Fatal(err)
	}
	checkChange(t, s, false, func() error {
		if _, _, err := s.Register(RegisterRequest{Token: token}, "192.168.1.10"); err == nil {
			t.Fatal("registration succeeded despite rejected token consumption")
		}
		return nil
	})
	if nodes, err := s.List(); err != nil || len(nodes) != 0 {
		t.Fatalf("failed registration left nodes: %+v, %v", nodes, err)
	}
	if _, err := s.db.Exec(`DROP TRIGGER reject_token`); err != nil {
		t.Fatal(err)
	}
	n, _ := registeredNode(t, s, "192.168.1.10")
	if err := s.Snapshot(n.NodeID, Snapshot{Apps: []domain.InstalledApp{{AppID: "app"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER reject_delete BEFORE DELETE ON installed_apps
		BEGIN SELECT RAISE(ABORT,'rejected'); END`); err != nil {
		t.Fatal(err)
	}
	checkChange(t, s, false, func() error {
		if _, err := s.Delete(n.NodeID); err == nil {
			t.Fatal("delete succeeded despite rejected cleanup")
		}
		return nil
	})
	if _, err := s.Get(n.NodeID); err != nil {
		t.Fatalf("failed cleanup deleted node: %v", err)
	}
}

func TestSnapshotChangesAndRollback(t *testing.T) {
	s := newSvc(t)
	n, _ := registeredNode(t, s, "192.168.1.10")
	snap := Snapshot{Alias: "agent name", Arch: n.Arch, Apps: []domain.InstalledApp{{AppID: "b"}, {AppID: "a", Version: "1"}}}
	apply := func() error { return s.Snapshot(n.NodeID, snap) }
	checkChange(t, s, true, apply)
	if _, err := s.db.Exec(`UPDATE nodes SET last_seen=1 WHERE node_id=?`, n.NodeID); err != nil {
		t.Fatal(err)
	}
	checkChange(t, s, false, apply)
	if _, err := s.db.Exec(`UPDATE nodes SET status='offline' WHERE node_id=?`, n.NodeID); err != nil {
		t.Fatal(err)
	}
	checkChange(t, s, true, apply)
	checkChange(t, s, false, apply)
	snap.Apps[0], snap.Apps[1] = snap.Apps[1], snap.Apps[0]
	snap.Apps[0].NodeID = "ignored-report-id"
	snap.Apps[0].BuildFlags = []string{}
	snap.Tags = []string{}
	checkChange(t, s, false, apply)
	for _, change := range []func(){
		func() { snap.Group = "room" },
		func() { snap.Tags = []string{"tag"} },
		func() { snap.Kernel = "new-kernel" },
		func() { snap.Apps[0].Version = "2" },
		func() { snap.Apps[0].Enabled = true },
		func() { snap.Apps = nil },
	} {
		change()
		checkChange(t, s, true, apply)
		checkChange(t, s, false, apply)
	}
	before, err := s.Get(n.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	snap.Group = "must roll back"
	snap.Apps = []domain.InstalledApp{{AppID: "duplicate"}, {AppID: "duplicate"}}
	checkChange(t, s, false, func() error {
		if err := apply(); err == nil {
			t.Fatal("duplicate app snapshot succeeded")
		}
		return nil
	})
	after, err := s.Get(n.NodeID)
	if err != nil || !sameNodeState(before, after) {
		t.Fatalf("failed snapshot changed node: %+v, %v", after, err)
	}
	if apps, err := s.InstalledApps(n.NodeID); err != nil || len(apps) != 0 {
		t.Fatalf("failed snapshot changed inventory: %+v, %v", apps, err)
	}
}

func TestIssueNumericTokenDigitsAndUniqueness(t *testing.T) {
	s := newSvc(t)
	seen := map[string]bool{}
	for _, digits := range []int{6, 7, 8} {
		tok, exp, err := s.IssueNumericToken(time.Minute, digits)
		if err != nil {
			t.Fatal(err)
		}
		if len(tok) != digits || !IsNumericCode(tok) {
			t.Fatalf("digits=%d token=%q not numeric of requested length", digits, tok)
		}
		if exp <= time.Now().Unix() {
			t.Fatalf("expiry not in future")
		}
		if seen[tok] {
			t.Fatalf("duplicate token %q", tok)
		}
		seen[tok] = true
	}
	// Out-of-range requests clamp into 6..8.
	for _, digits := range []int{0, 2, 99} {
		tok, _, err := s.IssueNumericToken(time.Minute, digits)
		if err != nil || !IsNumericCode(tok) {
			t.Fatalf("clamp digits=%d tok=%q err=%v", digits, tok, err)
		}
	}
}

func TestIsNumericCode(t *testing.T) {
	for _, ok := range []string{"123456", "1234567", "12345678"} {
		if !IsNumericCode(ok) {
			t.Fatalf("%q should be valid", ok)
		}
	}
	for _, bad := range []string{"", "12345", "123456789", "12345a", "abcdef", "12 456"} {
		if IsNumericCode(bad) {
			t.Fatalf("%q should be invalid", bad)
		}
	}
}

func TestRegisterAndroidRequiresNumericCode(t *testing.T) {
	s := newSvc(t)
	hexTok, _, err := s.IssueToken(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Register(RegisterRequest{Token: hexTok, Alias: "a", Arch: "android"}, "127.0.0.1"); err == nil {
		t.Fatal("android register accepted hex token")
	}
	numTok, _, err := s.IssueNumericToken(time.Minute, 8)
	if err != nil {
		t.Fatal(err)
	}
	n, secret, err := s.Register(RegisterRequest{Token: numTok, Alias: "phone", Arch: "android", Distro: "android"}, "127.0.0.1")
	if err != nil {
		t.Fatalf("android numeric register: %v", err)
	}
	if n.NodeID == "" || secret == "" {
		t.Fatalf("register returned empty identity")
	}
	// Linux keeps hex tokens.
	linuxTok, _, err := s.IssueToken(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Register(RegisterRequest{Token: linuxTok, Alias: "pi", Arch: "arm64"}, "127.0.0.1"); err != nil {
		t.Fatalf("linux hex register: %v", err)
	}
}

func assertNodeSecretHash(t *testing.T, s *Service, nodeID, secret string) {
	t.Helper()
	if secret == "" {
		t.Fatal("empty node secret")
	}
	var raw, hash string
	if err := s.db.QueryRow(`SELECT secret,secret_hash FROM nodes WHERE node_id=?`, nodeID).Scan(&raw, &hash); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(secret))
	if raw != secret || hash != hex.EncodeToString(digest[:]) {
		t.Fatalf("stored raw secret or SHA-256 hash does not match for %s", nodeID)
	}
	if n, err := s.Get(nodeID); err != nil || n.Secret != secret {
		t.Fatalf("raw secret unavailable for outbound signing: %v", err)
	}
	if ok, err := s.Authenticate(nodeID, secret); err != nil || !ok {
		t.Fatalf("Authenticate(%s) = %v, %v; want true, nil", nodeID, ok, err)
	}
}

func TestRegisterPersistsSecretHash(t *testing.T) {
	s := newSvc(t)
	token, _, err := s.IssueToken(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	n, secret, err := s.Register(RegisterRequest{Token: token, Arch: "amd64"}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if n.Secret != secret {
		t.Fatal("registration returned inconsistent secrets")
	}
	assertNodeSecretHash(t, s, n.NodeID, secret)
	deleted, err := s.Delete(n.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := s.Restore(deleted)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Secret != secret {
		t.Fatal("undo changed the raw secret")
	}
	assertNodeSecretHash(t, s, restored.NodeID, secret)
}

func TestRestorePersistsSecretHash(t *testing.T) {
	for _, tc := range []struct{ name, secret string }{
		{"existing", "  restored-秘密\x00secret\n"},
		{"generated", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSvc(t)
			n, err := s.Restore(domain.Node{NodeID: "restored", Secret: tc.secret})
			if err != nil {
				t.Fatal(err)
			}
			if tc.secret != "" && n.Secret != tc.secret {
				t.Fatal("restore changed the raw secret")
			}
			assertNodeSecretHash(t, s, n.NodeID, n.Secret)
		})
	}
}

func TestAuthenticate(t *testing.T) {
	s := newSvc(t)
	for _, n := range []domain.Node{
		{NodeID: "first", Secret: "first-secret"},
		{NodeID: "second", Secret: "second-secret"},
	} {
		if _, err := s.Restore(n); err != nil {
			t.Fatal(err)
		}
	}
	// Even a persisted local row with a matching hash must not authenticate.
	if _, err := s.db.Exec(`INSERT INTO nodes(node_id,registered_at,secret,secret_hash)
		SELECT ?,registered_at,secret,secret_hash FROM nodes WHERE node_id='first'`, LocalNodeID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, nodeID, secret string
		want                 bool
	}{
		{"matching", "first", "first-secret", true},
		{"other-matching", "second", "second-secret", true},
		{"wrong", "first", "wrong-secret", false},
		{"empty", "first", "", false},
		{"cross-node", "first", "second-secret", false},
		{"reverse-cross-node", "second", "first-secret", false},
		{"missing", "missing", "first-secret", false},
		{"empty-node-id", "", "first-secret", false},
		{"local", LocalNodeID, "first-secret", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ok, err := s.Authenticate(tc.nodeID, tc.secret); err != nil || ok != tc.want {
				t.Fatalf("Authenticate = %v, %v; want %v, nil", ok, err, tc.want)
			}
		})
	}
}

func TestAuthenticateUsesOnlyHash(t *testing.T) {
	s := newSvc(t)
	n, err := s.Restore(domain.Node{NodeID: "hash-only", Secret: "original-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE nodes SET secret=? WHERE node_id=?`, "changed-raw-secret", n.NodeID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		secret string
		want   bool
	}{
		{n.Secret, true},
		{"changed-raw-secret", false},
	} {
		if ok, err := s.Authenticate(n.NodeID, tc.secret); err != nil || ok != tc.want {
			t.Fatalf("authentication consulted raw secret: got %v, %v; want %v, nil", ok, err, tc.want)
		}
	}
	// Invalid or absent hashes must fail closed, never fall back to the raw secret.
	for _, hash := range []string{"", strings.Repeat("z", 64), "0", "00", strings.Repeat("00", sha256.Size+1)} {
		if _, err := s.db.Exec(`UPDATE nodes SET secret_hash=? WHERE node_id=?`, hash, n.NodeID); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Authenticate(n.NodeID, "changed-raw-secret"); err != nil || ok {
			t.Fatalf("invalid hash %q: got %v, %v; want false, nil", hash, ok, err)
		}
	}
	emptyDigest := sha256.Sum256(nil)
	if _, err := s.db.Exec(`UPDATE nodes SET secret_hash=? WHERE node_id=?`, hex.EncodeToString(emptyDigest[:]), n.NodeID); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Authenticate(n.NodeID, ""); err != nil || ok {
		t.Fatalf("empty secret with matching hash: got %v, %v; want false, nil", ok, err)
	}
}

func TestAuthenticatePropagatesDatabaseErrors(t *testing.T) {
	s := newSvc(t)
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Authenticate("remote", "secret"); err == nil || ok {
		t.Fatalf("closed database: got %v, %v; want false, error", ok, err)
	}
}

func TestSnapshotKeepsAdminRename(t *testing.T) {
	s := newSvc(t)
	register := func(alias string) domain.Node {
		t.Helper()
		tok, _, err := s.IssueToken(time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		n, _, err := s.Register(RegisterRequest{Token: tok, Alias: alias, Arch: "amd64"}, "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	snap := func(nodeID, alias string) {
		t.Helper()
		if err := s.Snapshot(nodeID, Snapshot{Alias: alias, Arch: "amd64"}); err != nil {
			t.Fatal(err)
		}
	}

	// A rename made in the console survives the terminal's own name report.
	n := register("iMusic3040")
	newName := "Armbian-61"
	if _, err := s.Patch(n.NodeID, Patch{Alias: &newName}); err != nil {
		t.Fatal(err)
	}
	snap(n.NodeID, "iMusic3040")
	if got, err := s.Get(n.NodeID); err != nil || got.Alias != "Armbian-61" {
		t.Fatalf("admin rename reverted by snapshot: alias=%q err=%v", got.Alias, err)
	}

	// A node registered without a name adopts the first name the terminal reports.
	blank := register("")
	snap(blank.NodeID, "iMusic3040")
	if got, err := s.Get(blank.NodeID); err != nil || got.Alias != "iMusic3040" {
		t.Fatalf("placeholder alias not replaced: alias=%q err=%v", got.Alias, err)
	}
}
