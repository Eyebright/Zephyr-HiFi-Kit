// Package serveraddr persists the management server address learned from the
// server or from discovery so it survives agent restarts.
package serveraddr

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"hifihub/zat"
)

type State struct {
	ServerURL string `json:"server_url"`
	ZATAddr   string `json:"zat_addr"`
	// ZATTLS is the transport policy for that source: "off", "auto" or "require".
	// A file written before TLS existed has no field, which loads as the shipped
	// default (opportunistic TLS with a plaintext fallback).
	ZATTLS string `json:"zat_tls,omitempty"`
	// ZATSPKI is the leaf public key the terminal trusts, either set by the
	// operator or recorded trust-on-first-use. Empty means unpinned.
	ZATSPKI string `json:"zat_spki,omitempty"`
}

func Path(dataDir string) string { return filepath.Join(dataDir, "server-url.json") }

func Load(dataDir string) (State, bool) {
	var st State
	raw, err := os.ReadFile(Path(dataDir))
	if err != nil || json.Unmarshal(raw, &st) != nil || st.ServerURL == "" {
		return State{}, false
	}
	return st, true
}

func Save(dataDir string, st State) error {
	if dataDir == "" {
		return fmt.Errorf("empty data dir")
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	path := Path(dataDir)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// WithEndpoint rewrites the address fields while keeping what the terminal already
// decided about transport. The policy is the operator's setting and survives a
// server move; the pin belongs to the key at one address, so it is dropped when that
// address changes and the next handshake starts trust-on-first-use again.
func (st State) WithEndpoint(serverURL, zatAddr string) State {
	out := State{ServerURL: serverURL, ZATAddr: zatAddr, ZATTLS: st.ZATTLS}
	if zatAddr == st.ZATAddr {
		out.ZATSPKI = st.ZATSPKI
	}
	return out
}

// WithTransport records the endpoint together with the encryption the source
// advertised for it. The policy travels with the address because the source is the
// side that refuses plaintext; an advertisement with no policy (an older source, or a
// field a middlebox stripped) leaves the operator's setting alone.
//
// An advertised key never overwrites a pin this address already earned: a source
// presenting a different key under the same address is exactly what pinning exists to
// catch, so the next handshake has to fail rather than quietly trust it. A new address
// has no pin to protect, so the advertised key becomes the starting point and the
// absence of one leaves trust-on-first-use to fill it in.
func (st State) WithTransport(serverURL, zatAddr, tlsMode, spki string) State {
	out := st.WithEndpoint(serverURL, zatAddr)
	if mode := zat.TLSMode(tlsMode, ""); mode != "" {
		out.ZATTLS = mode
	}
	if pin := zat.CanonicalPin(spki); zatAddr != st.ZATAddr || out.ZATSPKI == "" {
		out.ZATSPKI = pin
	}
	return out
}

// SavePin records a trust-on-first-use pin for the endpoint that is already saved.
// A different address means the record describes another source, so writing the
// current key against it would pin the wrong host: the call is ignored instead.
func SavePin(dataDir, zatAddr, pin string) error {
	if pin == "" {
		return nil
	}
	st, ok := Load(dataDir)
	if !ok || st.ZATAddr != zatAddr || st.ZATSPKI == pin {
		return nil
	}
	st.ZATSPKI = pin
	return Save(dataDir, st)
}
