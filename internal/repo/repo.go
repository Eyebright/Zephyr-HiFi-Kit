// Package repo stores artifact files, computes integrity hashes and enforces
// signature verification (FR-3.3 / FR-3.11.8 / NFR-S2). Downloads are served
// with HTTP Range support for resumable transfer (FR-3.5.1).
package repo

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"

	"hifihub/server/internal/signature"
)

// Result describes a stored artifact.
type Result struct {
	SHA256  string
	Size    int64
	RelPath string
	SigPath string
	Signed  bool
}

// Service manages the on-disk artifact store.
type Service struct {
	dir      string
	verifier signature.Verifier
	signer   signature.Signer
}

// Option customizes a Service.
type Option func(*Service)

// WithSigner enables server-side signing of ingested artifacts that arrive
// without a detached signature, so enforce mode does not require the operator
// to run gpg manually. A nil signer keeps the strict NFR-S2 rejection.
func WithSigner(s signature.Signer) Option {
	return func(sv *Service) {
		if s != nil {
			sv.signer = s
		}
	}
}

// New creates a repository rooted at dir with the given signature verifier.
func New(dir string, v signature.Verifier, opts ...Option) *Service {
	s := &Service{dir: dir, verifier: v}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Put streams an artifact to disk, hashing as it writes, then verifies the
// detached signature before committing the file. Existing artifacts and
// signatures are never overwritten. In enforce mode an unsigned artifact is
// rejected and never left on disk, unless a signer is configured, in which case
// the server signs it with its own key and verifies that signature.
func (s *Service) Put(appID, version, arch, filename string, r io.Reader, sig []byte) (Result, error) {
	var res Result
	if filename == "" {
		filename = fmt.Sprintf("%s_%s_%s.deb", appID, version, arch)
	}
	// rel uses forward slashes so the stored path is portable across OSes;
	// AbsPath converts to the native separator at read time.
	rel := path.Join(appID, version, arch, filename)
	dir := filepath.Join(s.dir, appID, version, arch)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return res, fmt.Errorf("mkdir artifact: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return res, fmt.Errorf("create temp: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, h), r)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return res, fmt.Errorf("write artifact: %w", err)
	}
	res.SHA256 = hex.EncodeToString(h.Sum(nil))
	res.Size = size

	final := filepath.Join(s.dir, rel)
	sigFinal := final + ".asc"
	if _, err := os.Lstat(final); err == nil {
		return res, fmt.Errorf("artifact already exists: %s", rel)
	} else if !os.IsNotExist(err) {
		return res, fmt.Errorf("check artifact: %w", err)
	}

	enforce := s.verifier.Mode() == "enforce"
	if len(sig) == 0 && enforce && s.signer != nil {
		// No operator-supplied signature: sign with the server's own key so the
		// store keeps its invariant that every enforce artifact is verifiable.
		if sig, err = s.signer.Sign(tmpName); err != nil {
			return res, fmt.Errorf("artifact auto-sign failed: %w", err)
		}
	}
	sigTmpName := ""
	if len(sig) > 0 {
		if _, err := os.Lstat(sigFinal); err == nil {
			return res, fmt.Errorf("artifact signature already exists: %s", rel+".asc")
		} else if !os.IsNotExist(err) {
			return res, fmt.Errorf("check signature: %w", err)
		}
		sigTmp, err := os.CreateTemp(dir, ".signature-*")
		if err != nil {
			return res, fmt.Errorf("create signature temp: %w", err)
		}
		sigTmpName = sigTmp.Name()
		defer os.Remove(sigTmpName)
		if _, err := sigTmp.Write(sig); err != nil {
			sigTmp.Close()
			return res, fmt.Errorf("write signature: %w", err)
		}
		if err := sigTmp.Close(); err != nil {
			return res, fmt.Errorf("write signature: %w", err)
		}
		if err := s.verifier.Verify(tmpName, sigTmpName); err != nil {
			return res, fmt.Errorf("signature verification failed: %w", err)
		}
		res.SigPath = rel + ".asc"
		res.Signed = true
	} else if enforce {
		return res, fmt.Errorf("unsigned artifact rejected (NFR-S2)：未提供 detached .asc 签名，且服务端未配置自动代签（设置 HIFIHUB_SIGNING_GPG_HOME 或 HIFIHUB_SIGNING_KEY 后由服务端本机密钥签名）")
	} else {
		// Dev mode relaxes NFR-S2: unsigned artifacts are accepted and treated
		// as verified under the dev signature policy.
		res.Signed = true
	}

	if err := os.Link(tmpName, final); err != nil {
		return res, fmt.Errorf("commit artifact: %w", err)
	}
	res.RelPath = rel
	if len(sig) > 0 {
		if err := os.Link(sigTmpName, sigFinal); err != nil {
			_ = os.Remove(final)
			return res, fmt.Errorf("commit signature: %w", err)
		}
	}
	return res, nil
}

// AutoSign reports whether ingested artifacts without a signature are signed by
// the server itself, so callers can promise it only when it is configured.
func (s *Service) AutoSign() bool { return s.signer != nil }

// AbsPath resolves a stored relative path to an absolute filesystem path.
func (s *Service) AbsPath(rel string) string {
	return filepath.Join(s.dir, filepath.FromSlash(rel))
}

// Delete removes an artifact file (used only for cleanup, never for banned
// versions which must be retained for rollback per FR-3.11.12).
func (s *Service) Delete(rel string) error {
	return os.Remove(s.AbsPath(rel))
}
