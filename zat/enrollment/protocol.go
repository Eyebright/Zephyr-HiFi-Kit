package enrollment

import (
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"unicode"
)

const (
	Protocol  = "1"
	ProbePath = "/discovery/probe"
	ClaimPath = "/discovery/claim"
)

type Metadata struct {
	Protocol    string `json:"protocol"`
	MachineID   string `json:"machine_id"`
	Arch        string `json:"arch"`
	Version     string `json:"version"`
	Fingerprint string `json:"fingerprint"`
	Port        int    `json:"port"`
}

type Probe struct {
	Metadata
	Alias string `json:"alias"`
}

type Claim struct {
	Metadata
	NodeID    string `json:"node_id"`
	Secret    string `json:"secret"`
	ServerURL string `json:"server_url"`
	ZATAddr   string `json:"zat_addr"`
	ZATTLS    string `json:"zat_tls"`
	ZATSPKI   string `json:"zat_spki"`
}

func (m Metadata) Validate() error {
	if m.Protocol != Protocol || m.Port < 1 || m.Port > 65535 {
		return errors.New("invalid enrollment protocol or port")
	}
	for _, value := range []string{m.MachineID, m.Arch, m.Version} {
		if value == "" || len(value) > 128 || strings.TrimSpace(value) != value || strings.ContainsAny(value, "=\x00") || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return errors.New("invalid enrollment identity")
		}
	}
	if !strings.HasPrefix(m.Fingerprint, "sha256/") {
		return errors.New("invalid enrollment fingerprint")
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(m.Fingerprint, "sha256/"))
	if err != nil || len(b) != 32 || base64.StdEncoding.EncodeToString(b) != strings.TrimPrefix(m.Fingerprint, "sha256/") {
		return errors.New("invalid enrollment fingerprint")
	}
	return nil
}

func (m Metadata) TXT() []string {
	return []string{"protocol=" + m.Protocol, "machine_id=" + m.MachineID, "arch=" + m.Arch,
		"version=" + m.Version, "fingerprint=" + m.Fingerprint, "port=" + strconv.Itoa(m.Port)}
}

// ParseTXT reads the enrollment TXT records. Unknown keys are ignored on
// purpose: platform mDNS stacks (Android's NsdManager in particular) can add
// their own fields to the record we registered, and a Roon-Ready-style endpoint
// must still be claimable when that happens. The six core fields are required.
func ParseTXT(text []string) (Metadata, error) {
	var m Metadata
	seen := make(map[string]bool, 6)
	for _, item := range text {
		key, value, ok := strings.Cut(item, "=")
		if !ok || len(item) > 255 || seen[key] {
			continue
		}
		seen[key] = true
		switch key {
		case "protocol":
			m.Protocol = value
		case "machine_id":
			m.MachineID = value
		case "arch":
			m.Arch = value
		case "version":
			m.Version = value
		case "fingerprint":
			m.Fingerprint = value
		case "port":
			m.Port, _ = strconv.Atoi(value)
		}
	}
	for _, need := range []string{"protocol", "machine_id", "arch", "version", "fingerprint", "port"} {
		if !seen[need] {
			return Metadata{}, errors.New("missing enrollment TXT field " + need)
		}
	}
	return m, m.Validate()
}
