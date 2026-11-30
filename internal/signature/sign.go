package signature

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// LocalSignerUID is the identity used for the instance-local signing key that
// the server generates on demand. It is deliberately distinct from the project
// release key so an auto-signed artifact is never mistaken for a vendor one.
const LocalSignerUID = "Zephyr Local Signing <local@zephyr.hk>"

// Signer produces armored detached signatures for artifacts the server ingests
// itself, so enforce mode keeps its "every stored artifact verifies" invariant
// without asking the operator to run gpg by hand. Private material never leaves
// the keyring the server signs with.
type Signer interface {
	// Sign returns an armored detached signature for the file at path,
	// generating the instance-local key on first use.
	Sign(path string) ([]byte, error)
}

// NewSigner builds a GPG-backed signer. mode other than "enforce" returns nil
// because dev mode relaxes NFR-S2 and must not create keys. home is the
// GNUPGHOME used for signing; when keyID is empty the signer generates and
// reuses LocalSignerUID inside home. A nil return means "no signing capability
// configured", which keeps the strict unsigned-rejection path.
func NewSigner(mode, home, keyID string) Signer {
	if mode != "enforce" {
		return nil
	}
	if home == "" && keyID == "" {
		return nil
	}
	return &gpgSigner{home: home, key: keyID}
}

type gpgSigner struct {
	home string
	key  string

	mu       sync.Mutex
	resolved string
}

func (s *gpgSigner) run(args ...string) ([]byte, error) {
	cmd := exec.Command("gpg", args...)
	if s.home != "" {
		cmd.Env = append(os.Environ(), "GNUPGHOME="+gpgHome(s.home))
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("gpg %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// signerKey resolves the signing key once and caches it for the process.
func (s *gpgSigner) signerKey() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.resolved != "" {
		return s.resolved, nil
	}
	fpr, err := s.resolve()
	if err != nil {
		return "", err
	}
	s.resolved = fpr
	return fpr, nil
}

func (s *gpgSigner) resolve() (string, error) {
	if s.key != "" {
		if _, err := s.run("--batch", "--with-colons", "--list-secret-keys", s.key); err != nil {
			return "", fmt.Errorf("签发密钥不可用（%s）：%w", s.key, err)
		}
		return s.key, nil
	}
	if fpr := s.findLocalKey(); fpr != "" {
		return fpr, nil
	}
	if s.home == "" {
		return "", fmt.Errorf("未配置签发密钥且密钥环位置未知，无法自动签发")
	}
	if err := os.MkdirAll(s.home, 0o700); err != nil {
		return "", fmt.Errorf("create signing keyring: %w", err)
	}
	if _, err := s.run("--batch", "--yes", "--pinentry-mode", "loopback", "--passphrase", "",
		"--quick-generate-key", LocalSignerUID, "ed25519", "sign", "never"); err != nil {
		return "", fmt.Errorf("生成本机签发密钥失败：%w", err)
	}
	fpr := s.findLocalKey()
	if fpr == "" {
		return "", fmt.Errorf("本机签发密钥已生成但未能定位指纹")
	}
	return fpr, nil
}

// findLocalKey returns the fingerprint of the secret key whose primary UID
// matches LocalSignerUID, or "" when it is absent.
func (s *gpgSigner) findLocalKey() string {
	out, err := s.run("--batch", "--with-colons", "--list-secret-keys")
	if err != nil {
		return ""
	}
	var fpr string
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Split(line, ":")
		switch f[0] {
		case "sec":
			fpr = ""
		case "fpr":
			if fpr == "" && len(f) > 9 {
				fpr = f[9]
			}
		case "uid":
			if len(f) > 9 && strings.EqualFold(strings.TrimSpace(f[9]), LocalSignerUID) {
				return fpr
			}
		}
	}
	return ""
}

func (s *gpgSigner) Sign(path string) ([]byte, error) {
	fpr, err := s.signerKey()
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp("", "hifihub-sign-*.asc")
	if err != nil {
		return nil, fmt.Errorf("create signature temp: %w", err)
	}
	name := tmp.Name()
	tmp.Close()
	defer os.Remove(name)
	if _, err := s.run("--batch", "--yes", "--pinentry-mode", "loopback", "--passphrase", "",
		"--armor", "--detach-sign", "--local-user", fpr, "--output", name, path); err != nil {
		return nil, fmt.Errorf("gpg 签名失败：%w", err)
	}
	armor, err := os.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("read signature: %w", err)
	}
	if len(armor) == 0 {
		return nil, fmt.Errorf("gpg 未生成签名内容")
	}
	return armor, nil
}
