package node

import (
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"hifihub/server/internal/domain"
	"hifihub/zat/enrollment"
)

func (s *Service) Enroll(probe enrollment.Probe, ip string) (domain.Node, error) {
	s.enrollmentMu.Lock()
	defer s.enrollmentMu.Unlock()
	if err := probe.Validate(); err != nil {
		return domain.Node{}, err
	}
	var id string
	err := s.db.QueryRow(`SELECT node_id FROM nodes WHERE cert_fingerprint=? AND ip=? LIMIT 1`, probe.Fingerprint, ip).Scan(&id)
	if err == nil {
		return s.Get(id)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return domain.Node{}, err
	}
	secret, err := newSecret()
	if err != nil {
		return domain.Node{}, err
	}
	n := domain.Node{
		NodeID: "n-" + uuid.NewString(), Alias: probe.Alias, Arch: probe.Arch,
		AgentVersion: probe.Version, CertFingerprint: probe.Fingerprint, IP: ip,
		Status: domain.NodeOffline, RegisteredAt: time.Now().Unix(), Secret: secret,
		PlayProtect: true, OSWindow: DefaultOSWindow, OfflineAfter: 90,
	}
	if n.Alias == "" {
		n.Alias = n.NodeID
	}
	// Persist the issued identity before delivery: a lost acknowledgement must not orphan the agent.
	if err := s.insertNode(n); err != nil {
		return domain.Node{}, err
	}
	return n, nil
}

func (s *Service) EnrollmentKnown(fingerprint, ip string) bool {
	var count int
	return s.db.QueryRow(`SELECT COUNT(*) FROM nodes WHERE cert_fingerprint=? AND ip=? AND last_seen>0`, fingerprint, ip).Scan(&count) == nil && count > 0
}
