package update

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// Release-manifest trust root. The channel manifest is the only document this
// server is willing to take an unattended upgrade decision from, so its
// authenticity rests on keys compiled into the binary rather than on anything the
// feed itself can say. Keys are listed by id and a publication names the id it
// signed with, which is what lets a rotation overlap: the next release can be
// signed with the new key while the previous one stays trusted for servers that
// have not been rebuilt yet.
//
// Values are base64 (std) raw 32-byte Ed25519 public keys. Add an entry when a
// key rotates; remove the old one only once no published channel still names it.
var embeddedReleaseKeys = map[string]string{
	// Zephyr HiFi Kit release-manifest key, generated 2026-12 with
	// cmd/release-keygen. The private half belongs to the release pipeline
	// secret HIFIHUB_RELEASE_ED25519_PRIVATE and to nothing else.
	"zephyr-update-2026a": "56O7J3OOmF6Zk/X/u/rTY5A0Px5zMKmJnX6XmGWp+TQ=",
}

// TrustRoot is a set of accepted release keys. Tests build their own so the
// verification path is exercised without touching the compiled-in root.
type TrustRoot struct {
	keys map[string]ed25519.PublicKey
}

// NewTrustRoot decodes a key_id -> base64 public key table.
func NewTrustRoot(pairs map[string]string) (*TrustRoot, error) {
	out := &TrustRoot{keys: map[string]ed25519.PublicKey{}}
	for id, b64 := range pairs {
		k, err := decodeKey(b64)
		if err != nil {
			return nil, fmt.Errorf("发布公钥 %s 非法：%w", id, err)
		}
		out.keys[id] = k
	}
	return out, nil
}

// EmbeddedTrustRoot is the compiled-in root plus any operator-supplied keys from
// HIFIHUB_RELEASE_KEYS. An added key may introduce a new id but cannot shadow a
// built-in one, so a stray file can widen the root but never retire it.
func EmbeddedTrustRoot() (*TrustRoot, error) {
	t, err := NewTrustRoot(embeddedReleaseKeys)
	if err != nil {
		return nil, err
	}
	return t, nil
}

// LoadKeysFile merges an operator key file into the root. The file is JSON
// ({"key_id":"base64 key", ...}) or one "key_id base64_key" pair per line; blank
// lines and #-comments are ignored.
func (t *TrustRoot) LoadKeysFile(path string) error {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取发布公钥文件失败：%w", err)
	}
	pairs := map[string]string{}
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal([]byte(trimmed), &pairs); err != nil {
			return fmt.Errorf("发布公钥文件不是合法 JSON 对象：%w", err)
		}
	} else {
		for _, line := range strings.Split(trimmed, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			parts := strings.Fields(line)
			if len(parts) != 2 {
				return fmt.Errorf("发布公钥文件行格式非法: %q", line)
			}
			pairs[parts[0]] = parts[1]
		}
	}
	for id, b64 := range pairs {
		k, err := decodeKey(b64)
		if err != nil {
			return fmt.Errorf("发布公钥 %s 非法：%w", id, err)
		}
		if _, builtIn := embeddedReleaseKeys[id]; !builtIn {
			t.keys[id] = k
		}
	}
	return nil
}

// IDs lists the trusted key ids, for the console and for operator diagnostics
// ("did my new key actually land?").
func (t *TrustRoot) IDs() []string {
	ids := make([]string, 0, len(t.keys))
	for id := range t.keys {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Empty reports whether the root trusts nothing. A build with no key can verify
// no manifest, which the poller states instead of silently taking the feed's
// word for it.
func (t *TrustRoot) Empty() bool { return len(t.keys) == 0 }

// Has reports whether the root already trusts this public key. The publishing
// tool uses it to answer, before a release is signed, whether the key it was
// handed is one that shipped in any instance — an untrusted key produces a
// document every server rejects, and the failure only surfaces as a fleet stuck
// on the previous version.
func (t *TrustRoot) Has(pub ed25519.PublicKey) bool {
	if t == nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	want := PublicKeyBase64(pub)
	for _, k := range t.keys {
		if PublicKeyBase64(k) == want {
			return true
		}
	}
	return false
}

func decodeKey(s string) (ed25519.PublicKey, error) {
	s = strings.TrimSpace(strings.Trim(s, "\""))
	if s == "" {
		return nil, fmt.Errorf("空公钥")
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(s)
	}
	if err != nil {
		return nil, fmt.Errorf("公钥不是 base64: %w", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("公钥长度 %d，应为 %d", len(raw), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(raw), nil
}

// SignatureFile is the .sig sidecar published beside a manifest. Keeping it JSON
// puts the key id next to the bytes, so rotation needs no out-of-band
// negotiation, and the payload is the raw manifest file so a detached signature
// covers exactly the bytes an operator can diff.
type SignatureFile struct {
	Schema string `json:"schema"`
	KeyID  string `json:"key_id"`
	Sig    string `json:"sig"`
}

// SignatureSchema is the sidecar document shape.
const SignatureSchema = "update-sig/v1"

// DecodeSignature accepts the JSON sidecar and, for hand-signed files, a bare
// 64-byte blob, a base64 string or a hex string. Loose forms carry no key id, so
// they only verify when the root holds exactly one key.
func DecodeSignature(body []byte) (keyID string, sig []byte, err error) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return "", nil, fmt.Errorf("签名为空")
	}
	if strings.HasPrefix(trimmed, "{") {
		var f SignatureFile
		if err := json.Unmarshal([]byte(trimmed), &f); err != nil {
			return "", nil, fmt.Errorf("签名文件不是合法 JSON: %w", err)
		}
		if f.Schema != "" && f.Schema != SignatureSchema {
			return "", nil, fmt.Errorf("签名 schema %q 不受支持", f.Schema)
		}
		if strings.TrimSpace(f.KeyID) == "" {
			return "", nil, fmt.Errorf("签名文件缺少 key_id")
		}
		raw, err := signatureBytes(f.Sig)
		if err != nil {
			return "", nil, err
		}
		return strings.TrimSpace(f.KeyID), raw, nil
	}
	raw, err := signatureBytes(trimmed)
	if err != nil {
		return "", nil, err
	}
	return "", raw, nil
}

func signatureBytes(s string) ([]byte, error) {
	s = strings.TrimSpace(strings.Trim(s, "\""))
	if raw, err := base64.StdEncoding.DecodeString(s); err == nil && len(raw) == ed25519.SignatureSize {
		return raw, nil
	}
	if raw, err := base64.RawStdEncoding.DecodeString(s); err == nil && len(raw) == ed25519.SignatureSize {
		return raw, nil
	}
	// Hex is recognised by its exact length: a 128-character hex string is equally
	// valid base64, so length is the only reliable discriminator.
	if len(s) == 2*ed25519.SignatureSize {
		if raw, err := hex.DecodeString(s); err == nil && len(raw) == ed25519.SignatureSize {
			return raw, nil
		}
	}
	if len(s) == ed25519.SignatureSize && !strings.ContainsAny(s, "\n\r\t ") {
		return []byte(s), nil
	}
	return nil, fmt.Errorf("签名不是 64 字节 Ed25519（base64 或 hex）")
}

// Verify checks a detached signature over the exact manifest bytes. Verifying
// before parsing is the whole point: every structural rule in Validate only has
// teeth because the document it judges is authentic.
func (t *TrustRoot) Verify(payload, sig []byte, keyID string) error {
	if t == nil || t.Empty() {
		return fmt.Errorf("服务端未内置发布公钥，无法验签")
	}
	if keyID == "" {
		ids := t.IDs()
		if len(ids) != 1 {
			return fmt.Errorf("签名未提供 key_id，而信任根内有 %d 个密钥", len(ids))
		}
		keyID = ids[0]
	}
	key, ok := t.keys[keyID]
	if !ok {
		return fmt.Errorf("签名密钥 %s 不在信任根内", keyID)
	}
	if len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("签名长度 %d，应为 %d", len(sig), ed25519.SignatureSize)
	}
	if !ed25519.Verify(key, payload, sig) {
		return fmt.Errorf("签名值与清单内容不符")
	}
	return nil
}

// SignManifest produces the .sig sidecar body. The publishing tool and the unit
// tests use it; the server never holds private material.
func SignManifest(payload []byte, privKey ed25519.PrivateKey, keyID string) ([]byte, error) {
	if len(privKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("私钥长度非法")
	}
	return json.MarshalIndent(SignatureFile{
		Schema: SignatureSchema,
		KeyID:  keyID,
		Sig:    base64.StdEncoding.EncodeToString(ed25519.Sign(privKey, payload)),
	}, "", "  ")
}

// PublicKeyBase64 renders a public key for the embedded table.
func PublicKeyBase64(pub ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString(pub)
}
