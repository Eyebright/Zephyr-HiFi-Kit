// Package secretbox seals the few secrets the server has to read back in full:
// a WebDAV password is sent on every request, so it cannot be hashed the way a
// terminal secret or an administrator passphrase is.
//
// The threat model is a copied database file, not an attacker with the process
// memory: the key lives beside the database in its own file, so stealing the
// whole data directory still gets you nothing new, but a stray hifihub.db in a
// backup, a sync folder or a support archive no longer carries usable
// credentials. AES-256-GCM with a random per-nonce and a bound to the owning
// record means a sealed password cannot be moved between rows or replayed.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

const (
	keyBytes                = 32
	nonceBytes              = 12
	keyFileMode fs.FileMode = 0600
	keyDirMode  fs.FileMode = 0700
)

// ErrKeyMismatch reports a sealed value this key was never meant to open: the
// master key file was replaced, or the row was restored onto another server.
// Callers must surface "re-enter the password" rather than retrying.
var ErrKeyMismatch = errors.New("secretbox: sealed value does not belong to this key")

// ErrBadSealed reports a stored value that is not a sealed blob at all.
var ErrBadSealed = errors.New("secretbox: malformed sealed value")

// Box seals and opens short strings with one master key.
type Box struct {
	aead cipher.AEAD
}

// New builds a Box from exactly 32 raw key bytes.
func New(key []byte) (*Box, error) {
	if len(key) != keyBytes {
		return nil, fmt.Errorf("secretbox: key must be %d bytes, got %d", keyBytes, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// LoadOrCreate reads the master key from path, creating a fresh one when the
// file is absent. An existing file is never rewritten or "repaired": silently
// issuing a new key would make every stored credential unreadable, so a
// malformed or unreadable key is an error the operator has to resolve.
func LoadOrCreate(path string) (*Box, error) {
	key, err := os.ReadFile(path)
	if err == nil {
		if runtime.GOOS != "windows" {
			// Same rule internal/secure applies to its TLS key: group or world
			// readable means the file is already exposed, so refuse to use it
			// instead of lending it fresh secrets.
			info, serr := os.Lstat(path)
			if serr != nil {
				return nil, serr
			}
			if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
				return nil, fmt.Errorf("secretbox: %s permissions are too open", path)
			}
		}
		if len(key) != keyBytes {
			return nil, fmt.Errorf("secretbox: %s must hold %d bytes, got %d", path, keyBytes, len(key))
		}
		return New(key)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key = make([]byte, keyBytes)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, keyDirMode); err != nil {
		return nil, err
	}
	// Write through a temporary name so a crash cannot leave a half-length key
	// that the next start would reject as malformed.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, key, keyFileMode); err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" {
		// os.WriteFile applies the mode only when creating; be explicit anyway.
		if err := os.Chmod(tmp, keyFileMode); err != nil {
			_ = os.Remove(tmp)
			return nil, err
		}
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		// A concurrent start may have won the race and created the key; that key
		// is as good as ours, so read it back instead of failing the boot.
		if _, rerr := os.ReadFile(path); rerr != nil {
			return nil, err
		}
	}
	return New(key)
}

// Seal returns base64(nonce || ciphertext) for plain, authenticated by aad.
// The bound (a mount id) is what stops a sealed password being copied from one
// row to another and still opening.
func (b *Box) Seal(aad, plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	nonce := make([]byte, nonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := b.aead.Seal(nonce, nonce, []byte(plain), []byte(aad))
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// Open reverses Seal. An empty sealed value opens to an empty password, which is
// how an anonymous share is stored.
func (b *Box) Open(aad, sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadSealed, err)
	}
	if len(raw) < nonceBytes+1 {
		return "", ErrBadSealed
	}
	plain, err := b.aead.Open(nil, raw[:nonceBytes], raw[nonceBytes:], []byte(aad))
	if err != nil {
		return "", ErrKeyMismatch
	}
	return string(plain), nil
}

// LooksSealed reports whether a stored password is a sealed blob rather than the
// historical plaintext. Base64 alone is not proof, so the caller also stores the
// cipher name; this helper only keeps a plaintext password from being fed to
// Open as if it were ciphertext.
func LooksSealed(stored string) bool {
	if stored == "" {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(stored)
	if err != nil {
		return false
	}
	return len(raw) > nonceBytes+16
}
