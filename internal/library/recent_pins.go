package library

import (
	"errors"
	"strings"
	"time"
)

// ErrEmptyPin guards the shortlist key: a pin without a track id is a caller
// bug, and the API answers it with a 400 before ever reaching the store.
var ErrEmptyPin = errors.New("置顶缺少曲目 id")

// SetTrackPin shortlists a track in the recent-listening drill (P1-3 tail). The
// row lives in the generic recent_pins table with kind='track' and key=<track
// id>; the kind column lets album/artist shortlists join without a migration.
// Pinning is idempotent: re-pinning keeps the original pinned_at, unpinning an
// unpinned track affects no rows and never errors. The drill's ListHistory
// renders the shortlist pinned-first, and the soft history clear deliberately
// leaves recent_pins alone, so a favourite survives tidying the list.
func (s *Service) SetTrackPin(trackID string, on bool) error {
	trackID = strings.TrimSpace(trackID)
	if trackID == "" {
		return ErrEmptyPin
	}
	if on {
		_, err := s.db.Exec(`INSERT INTO recent_pins(kind,key,pinned_at) VALUES('track',?,?)
			ON CONFLICT(kind,key) DO NOTHING`, trackID, time.Now().Unix())
		return err
	}
	_, err := s.db.Exec(`DELETE FROM recent_pins WHERE kind='track' AND key=?`, trackID)
	return err
}

// PinnedTracks lists the pinned track ids, newest pin first. The console learns
// the flag through ListHistory; this stays for maintenance and tests that need
// the raw shortlist without playback rows (e.g. proving a history clear keeps
// the pins).
func (s *Service) PinnedTracks() ([]string, error) {
	rows, err := s.db.Query(`SELECT key FROM recent_pins WHERE kind='track' ORDER BY pinned_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
