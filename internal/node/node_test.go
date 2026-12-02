package node

import (
	"path/filepath"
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
