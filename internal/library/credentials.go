package library

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"hifihub/server/internal/secretbox"
)

// cipherPlain and cipherAESGCM are the values the mounts.cred_cipher column takes.
// 'plain' is both the migration default and the honest description of every
// credential written before this server had a key ring; 'aes-gcm' means the column
// holds base64(nonce||ciphertext) sealed with the instance key and authenticated
// against the mount id.
const (
	cipherPlain  = "plain"
	cipherAESGCM = "aes-gcm"
	// credentialKey is the instance key file, relative to cfg.SecretsDir
	// (<DataDir>/secrets by default). One key serves every source: the mount id is
	// bound in as additional authenticated data, so the rows stay separated without
	// a key per row.
	credentialKey = "master.key"
)

// ErrCredentialUnreadable means a sealed password exists but this server cannot open
// it: the key file was replaced or lost, most often after a restore of an old
// database next to a new key, or after hifihub.db was copied to another host without
// its secrets directory. The message names the fix, because a user who sees only
// "authentication failed" will change a password that is actually correct.
var ErrCredentialUnreadable = errors.New("无法读取该音乐源的凭据：服务端加密密钥与数据库不匹配，请重新填写密码后保存")

// credentialBox returns the instance key ring, creating it on first use.
//
// The key is deliberately not created at server startup: an instance that never gets
// a WebDAV source never writes a secret to disk. LoadOrCreate is idempotent and
// concurrent-safe, and it refuses to overwrite a key file it cannot parse, so a
// truncated write cannot silently invalidate every stored credential.
func (s *Service) credentialBox() (*secretbox.Box, error) {
	s.boxMu.Lock()
	defer s.boxMu.Unlock()
	if s.credBox != nil {
		return s.credBox, nil
	}
	if s.secretsDir == "" {
		return nil, nil
	}
	box, err := secretbox.LoadOrCreate(s.secretKeyPath())
	if err != nil {
		// An unwritable or unreadable secrets directory must not be mistaken for "no
		// credentials exist": it is reported when the user saves a source, where they
		// can act on it.
		return nil, fmt.Errorf("无法准备凭据加密密钥：%w", err)
	}
	s.credBox = box
	return box, nil
}

// secretKeyPath is the one place the key file's location is assembled, so the status
// page, the backup manifest and the writer cannot drift apart.
func (s *Service) secretKeyPath() string {
	if s.secretsDir == "" {
		return ""
	}
	return filepath.Join(s.secretsDir, credentialKey)
}

// sealCredential turns a password (or token) into what belongs in the database.
//
// The mount id is the additional authenticated data, so a sealed row cannot be moved
// onto another source to borrow its credentials, and a bit flip in the id column is a
// failed unlock rather than a silent downgrade. An empty password stores empty: "no
// credentials" and "an empty password" must stay readable without a key.
func (s *Service) sealCredential(id, plain string) (sealed, cipher string, err error) {
	if plain == "" {
		return "", cipherPlain, nil
	}
	box, err := s.credentialBox()
	if err != nil {
		return "", "", err
	}
	if box == nil {
		// No secrets directory configured (older or minimal installs): keep the
		// pre-existing plaintext behaviour rather than refusing to save a source.
		return plain, cipherPlain, nil
	}
	sealed, err = box.Seal(id, plain)
	if err != nil {
		return "", "", fmt.Errorf("无法加密该音乐源的凭据：%w", err)
	}
	return sealed, cipherAESGCM, nil
}

// openCredential returns the plaintext secret for a stored row. Callers must treat the
// result as sensitive: it is what goes into an Authorization header, and it must never
// be logged, put in an error message, or returned to a client.
func (s *Service) openCredential(m Mount) (string, error) {
	if m.Password == "" {
		return "", nil
	}
	if !secretbox.LooksSealed(m.Password) {
		// A row from before the credential box, or one written when no secrets
		// directory existed. It keeps working; re-saving the source upgrades it.
		return m.Password, nil
	}
	box, err := s.credentialBox()
	if err != nil {
		return "", err
	}
	if box == nil {
		return "", ErrCredentialUnreadable
	}
	plain, err := box.Open(m.ID, m.Password)
	if errors.Is(err, secretbox.ErrKeyMismatch) {
		return "", ErrCredentialUnreadable
	}
	if err != nil {
		return "", fmt.Errorf("无法解密该音乐源的凭据：%w", err)
	}
	return plain, nil
}

// credentialStorageAvailable reports whether sealing is possible, so the API can say
// "this server cannot store a password" instead of failing on save.
func (s *Service) credentialStorageAvailable() bool {
	path := s.secretKeyPath()
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}
