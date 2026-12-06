package secretbox

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newBox builds a deterministic box. The fill keeps every test box on its own
// key, which is what the "another key cannot open this" cases depend on.
func newBox(t *testing.T, fill byte) *Box {
	t.Helper()
	key := make([]byte, keyBytes)
	for i := range key {
		key[i] = fill
	}
	box, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

// The credential is read back on every WebDAV request, so a sealed password has
// to open exactly. The bound is the mount id: copying a row's ciphertext to
// another source must fail rather than hand that source someone else's login.
func TestSealOpenRoundTrip(t *testing.T) {
	box := newBox(t, 0x11)
	sealed, err := box.Seal("mnt-1", "hunter2 ✓")
	if err != nil {
		t.Fatal(err)
	}
	if sealed == "hunter2 ✓" {
		t.Fatal("Seal returned the plaintext")
	}
	if strings.Contains(sealed, "hunter2") {
		t.Fatalf("sealed value leaks the password: %q", sealed)
	}
	got, err := box.Open("mnt-1", sealed)
	if err != nil {
		t.Fatal(err)
	}
	if got != "hunter2 ✓" {
		t.Fatalf("opened %q", got)
	}
	// A fresh nonce per call: two seals of the same password are not comparable.
	other, err := box.Seal("mnt-1", "hunter2 ✓")
	if err != nil {
		t.Fatal(err)
	}
	if other == sealed {
		t.Error("Seal reused a nonce")
	}
	if _, err := box.Open("mnt-2", sealed); !errors.Is(err, ErrKeyMismatch) {
		t.Errorf("open under another mount: %v, want ErrKeyMismatch", err)
	}
}

// An anonymous share stores no password, and an empty column must not be
// mistaken for a sealed value during migration.
func TestEmptyPasswordStaysEmpty(t *testing.T) {
	box := newBox(t, 0x11)
	sealed, err := box.Seal("mnt-1", "")
	if err != nil || sealed != "" {
		t.Fatalf("seal empty: %q %v", sealed, err)
	}
	if plain, err := box.Open("mnt-1", ""); err != nil || plain != "" {
		t.Fatalf("open empty: %q %v", plain, err)
	}
	if LooksSealed("") {
		t.Error("empty value looks sealed")
	}
}

// Rows written before the credential box exist hold plaintext. LooksSealed keeps
// the reader from feeding that plaintext to Open, which would report a key
// mismatch and force the administrator to retype a password that is fine.
func TestLooksSealedDistinguishesPlaintext(t *testing.T) {
	box := newBox(t, 0x11)
	sealed, err := box.Seal("mnt-1", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !LooksSealed(sealed) {
		t.Errorf("sealed value not recognised: %q", sealed)
	}
	for _, plain := range []string{"password", "p@ss/word", "口令", base64.StdEncoding.EncodeToString([]byte("short"))} {
		if LooksSealed(plain) {
			t.Errorf("plaintext %q mistaken for a sealed value", plain)
		}
	}
}

func TestOpenRejectsGarbage(t *testing.T) {
	box := newBox(t, 0x11)
	for _, bad := range []string{"!!!not base64!!!", base64.StdEncoding.EncodeToString([]byte("tiny")), base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 40)))} {
		if _, err := box.Open("mnt-1", bad); err == nil {
			t.Errorf("opened malformed value %q", bad)
		} else if !errors.Is(err, ErrBadSealed) && !errors.Is(err, ErrKeyMismatch) {
			t.Errorf("open %q: %v", bad, err)
		}
	}
}

// The key file is created once and reused forever: a new key on every start
// would make every stored credential unreadable after a reboot.
func TestLoadOrCreatePersistsKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys", "master.key")
	box, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.Seal("mnt-1", "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != keyBytes {
		t.Fatalf("key file holds %d bytes", len(raw))
	}
	if strings.Contains(string(raw), "s3cret") {
		t.Fatal("key file contains the password")
	}
	reloaded, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := reloaded.Open("mnt-1", sealed); err != nil || plain != "s3cret" {
		t.Fatalf("reloaded key opened %q, %v", plain, err)
	}
}

// A truncated or corrupt key file must be an error, never an opportunity to
// issue a replacement: that would silently orphan every sealed credential.
func TestLoadOrCreateRefusesBadKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "master.key")
	if err := os.WriteFile(path, []byte("too short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(path); err == nil {
		t.Fatal("accepted a malformed key file")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "too short" {
		t.Fatal("LoadOrCreate rewrote the key it refused to use")
	}
}

// Losing the key must not turn into a silent wrong password: the caller needs
// ErrKeyMismatch to report "re-enter the credential" while leaving the index and
// every other source alone.
func TestReplacedKeyReportsMismatch(t *testing.T) {
	first, second := newBox(t, 0x22), newBox(t, 0x33)
	sealed, err := first.Seal("mnt-1", "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.Open("mnt-1", sealed); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("other key opened: %v", err)
	}
}
