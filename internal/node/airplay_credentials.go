package node

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"hifihub/server/internal/airplay"
	"hifihub/server/internal/secretbox"
)

// The two AirPlay secrets are the only credentials this package stores, and they are stored the way a
// WebDAV password is: sealed with the instance key, authenticated against the row that owns them. Both
// have to come back out in full — the pairing blob goes on a command line and the passcode goes into a
// digest — so hashing is not an option.
//
// cred_cipher covers both sealed columns with one vocabulary, 'plain' or 'aes-gcm', exactly like
// mounts.cred_cipher covers that table's password and token: the values are written by the same key at
// the same moment, so a per-column cipher would be two answers to one question. An instance with no
// secrets directory stores plaintext and says so, rather than refusing to save.
const (
	airPlayCipherPlain  = "plain"
	airPlayCipherAESGCM = "aes-gcm"
	// airPlayKeyFile is the instance key, relative to the secrets directory (<DataDir>/secrets by
	// default). One key serves the whole server; the device id is bound in as additional
	// authenticated data, so rows stay separated without a key per row.
	airPlayKeyFile = "master.key"
)

// ErrAirPlaySecretUnreadable means a sealed value exists but this server cannot open it: the key file
// was replaced or lost, most often after an old database was restored beside a new key, or after
// hifihub.db was copied to another host without its secrets directory. The message names the fix,
// because someone who is only told "pairing failed" will re-pair a device that is fine.
var ErrAirPlaySecretUnreadable = errors.New("无法读取该音箱保存的凭据：服务端加密密钥与数据库不匹配，请重新配对或重新输入密码")

// airPlayHex bounds the material the sidecar prints: an AirPlay 2 credential is 192 hex characters and a
// legacy secret is shorter, and both are accepted across the width the pairing output patterns allow
// rather than at one hard length, because a receiver firmware update is allowed to change the size.
var airPlayHex = regexp.MustCompile(`^[0-9a-fA-F]{16,512}$`)

// SetAirPlaySecretsDir points the node service at the directory holding master.key. An empty directory
// leaves credentials in plaintext, which is what a minimal install without a secrets directory has always
// done; it is not an error.
func (s *Service) SetAirPlaySecretsDir(dir string) *Service {
	s.secretsDir = strings.TrimSpace(dir)
	return s
}

// AirPlaySecretsEnabled reports whether sealing is possible, so the API can say "this server cannot store
// a pairing result" before a user goes through a pairing ceremony that cannot be saved.
func (s *Service) AirPlaySecretsEnabled() bool {
	return s.airPlaySecretKeyPath() != ""
}

// airPlaySecretKeyPath is the one place the key file's location is assembled.
func (s *Service) airPlaySecretKeyPath() string {
	if s.secretsDir == "" {
		return ""
	}
	return filepath.Join(s.secretsDir, airPlayKeyFile)
}

// airPlayCredentialBox returns the instance key ring, creating it on first use rather than at startup: an
// install that never gets an AirPlay speaker never writes a secret to disk. LoadOrCreate is idempotent and
// refuses to overwrite a key file it cannot parse, so a truncated write cannot silently invalidate every
// stored credential.
func (s *Service) airPlayCredentialBox() (*secretbox.Box, error) {
	s.boxMu.Lock()
	defer s.boxMu.Unlock()
	if s.credBox != nil {
		return s.credBox, nil
	}
	path := s.airPlaySecretKeyPath()
	if path == "" {
		return nil, nil
	}
	box, err := secretbox.LoadOrCreate(path)
	if err != nil {
		// An unwritable secrets directory is not "no credentials exist"; it is reported where the
		// operator can act on it — on the save that tried to use it.
		return nil, fmt.Errorf("无法准备音箱凭据的加密密钥：%w", err)
	}
	s.credBox = box
	return box, nil
}

// sealAirPlaySecret turns one speaker's secret into what belongs in the database. The device id is the
// additional authenticated data, so a sealed credential cannot be copied onto another speaker to borrow a
// pairing. An empty value stores empty rather than sealed: "never paired" and "paired with an empty
// credential" must stay distinguishable without a key.
func (s *Service) sealAirPlaySecret(hw, plain string) (sealed, cipher string, err error) {
	if plain == "" {
		return "", airPlayCipherPlain, nil
	}
	box, err := s.airPlayCredentialBox()
	if err != nil {
		return "", "", err
	}
	if box == nil {
		return plain, airPlayCipherPlain, nil
	}
	sealed, err = box.Seal(hw, plain)
	if err != nil {
		return "", "", fmt.Errorf("无法加密该音箱的凭据：%w", err)
	}
	return sealed, airPlayCipherAESGCM, nil
}

// openAirPlaySecret returns the plaintext, or ErrAirPlaySecretUnreadable. Callers must treat the result as
// sensitive: it goes into a command line, and never into a log or an error message.
func (s *Service) openAirPlaySecret(hw, sealed, cipher string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	if cipher != airPlayCipherAESGCM && (!secretbox.LooksSealed(sealed) || airPlayHex.MatchString(sealed)) {
		// A row written when no secrets directory existed. It keeps working; re-saving upgrades it.
		//
		// The hex test is here because a sealed blob is base64, and a credential is hex — a subset
		// of the base64 alphabet — so shape alone would read a 192-character plaintext pairing blob
		// as ciphertext and report it as unreadable on an install that later grew a key.
		return sealed, nil
	}
	box, err := s.airPlayCredentialBox()
	if err != nil {
		return "", err
	}
	if box == nil {
		return "", ErrAirPlaySecretUnreadable
	}
	plain, err := box.Open(hw, sealed)
	if errors.Is(err, secretbox.ErrKeyMismatch) {
		return "", ErrAirPlaySecretUnreadable
	}
	if err != nil {
		return "", fmt.Errorf("无法解密该音箱的凭据：%w", err)
	}
	return plain, nil
}

// AirPlaySecrets returns the pairing result and the passcode for one speaker, in the shape the
// command-line builder takes them. It is the only reader of the sealed columns, and it is deliberately
// not reachable from a listing: airplaySelect keeps the values out of its column list so no console
// response can carry one.
//
// An empty credential is a normal answer — a speaker that has never been paired — and comes back with an
// empty Kind so the builder falls through to the password. ErrNotAirPlay means the speaker was removed
// while a session was being prepared; ErrAirPlaySecretUnreadable means the value exists but this
// server's key cannot open it.
func (s *Service) AirPlaySecrets(hw string) (airplay.Credential, string, error) {
	if hw == "" {
		return airplay.Credential{}, "", ErrNotAirPlay
	}
	var (
		credential string
		kind       string
		cipher     string
		password   string
	)
	err := s.db.QueryRow(`SELECT COALESCE(credential,''),COALESCE(cred_kind,''),COALESCE(cred_cipher,'plain'),
		COALESCE(password,'') FROM airplay_speakers WHERE hw=?`, hw).
		Scan(&credential, &kind, &cipher, &password)
	if errors.Is(err, sql.ErrNoRows) {
		return airplay.Credential{}, "", ErrNotAirPlay
	}
	if err != nil {
		return airplay.Credential{}, "", err
	}
	cred := airplay.Credential{Kind: kind}
	cred.Value, err = s.openAirPlaySecret(hw, credential, cipher)
	if err != nil {
		return airplay.Credential{}, "", err
	}
	if cred.Value == "" {
		// A row whose credential is empty cannot carry a kind either, and an empty value with a kind set
		// would make the builder take the credential branch and hand the sidecar nothing.
		cred = airplay.Credential{}
	}
	pass, err := s.openAirPlaySecret(hw, password, cipher)
	if err != nil {
		return airplay.Credential{}, "", err
	}
	return cred, pass, nil
}

// SetAirPlayCredential stores the result of a pairing run for one speaker, or clears it with an empty
// value. kind is airplay.CredentialAuth or airplay.CredentialSecret: the sidecar takes them on different
// flags and a receiver refuses the wrong one, so storing the kind is what lets a later session build the
// same command line the pairing produced.
//
// Only a registered speaker can hold a credential. Pairing writes back onto the row discovery created, and
// a row that is not there means the speaker was removed mid-ceremony — inventing one would offer an output
// nobody switched on.
func (s *Service) SetAirPlayCredential(hw, kind, value string) error {
	if hw == "" {
		return ErrNotAirPlay
	}
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return s.setAirPlayCredential(hw, "", "", airPlayCipherPlain)
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != airplay.CredentialAuth && kind != airplay.CredentialSecret {
		return fmt.Errorf("node: unknown airplay credential kind %q", kind)
	}
	if !airPlayHex.MatchString(value) {
		return errors.New("node: airplay credential is not hex material of an accepted length")
	}
	sealed, cipher, err := s.sealAirPlaySecret(hw, value)
	if err != nil {
		return err
	}
	return s.setAirPlayCredential(hw, sealed, kind, cipher)
}

// ClearAirPlayCredential drops a stored pairing result, which is what "pair again" means: the next ceremony
// starts from no material, and a receiver that still holds the old pairing will simply refuse it and say
// so.
func (s *Service) ClearAirPlayCredential(hw string) error {
	return s.SetAirPlayCredential(hw, "", "")
}

// SetAirPlayPassword stores the passcode a secured receiver asks for, or clears it with an empty value.
//
// The character rules are the ones a command line and a database row both need: control characters are
// refused because the value is handed to a child process, and the length is capped because an AirPlay
// passcode is short by convention while anyone who can post here can type anything.
func (s *Service) SetAirPlayPassword(hw, plain string) error {
	if hw == "" {
		return ErrNotAirPlay
	}
	plain = strings.TrimSpace(plain)
	// The cap is in bytes because that is the unit the sidecar's command line is built in: a
	// longer value would be stored here and truncated on the way out, so the passcode the
	// operator typed would not be the one the receiver saw.
	if len(plain) > 128 {
		return errors.New("node: airplay password is too long")
	}
	for _, r := range plain {
		if unicode.IsControl(r) {
			return errors.New("node: airplay password must not contain control characters")
		}
	}
	sealed, cipher, err := s.sealAirPlaySecret(hw, plain)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE airplay_speakers SET password=?,cred_cipher=? WHERE hw=?`, sealed, cipher, hw)
	if err != nil {
		return err
	}
	return s.touchedAirPlaySecret(res, err)
}

// setAirPlayCredential puts the pairing result and its kind on the speaker's row. An empty sealed value
// clears both, which is what "pair again" and the credential half of a removal look like from here.
func (s *Service) setAirPlayCredential(hw, sealed, kind, cipher string) error {
	res, err := s.db.Exec(`UPDATE airplay_speakers SET credential=?,cred_kind=?,cred_cipher=? WHERE hw=?`,
		sealed, kind, cipher, hw)
	if err != nil {
		return err
	}
	return s.touchedAirPlaySecret(res, err)
}

// touchedAirPlaySecret reports the one way a secret write can fail quietly — no such speaker, because it
// was removed while the pairing was running — and notifies the console on the writes that landed, which is
// what turns the "已配对" badge on without a reload.
func (s *Service) touchedAirPlaySecret(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrNotAirPlay
	}
	s.NotifyChanges()
	return nil
}
