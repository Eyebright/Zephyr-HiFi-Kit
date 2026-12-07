package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

const settingsAccessKey = "settings.access.v1"

// AccessFlags are the three per-request gates the console shows on the
// 服务端访问方式 card. They arrive here as the stored override only; the process
// environment stays the fallback until a row exists.
type AccessFlags struct {
	PlayPairing bool `json:"play_pairing"`
	AdminHTTP   bool `json:"admin_http"`
	Redirect    bool `json:"redirect_https"`
}

// readSettingsAccess reports the stored triple. A missing row is not an error:
// the caller keeps whatever the environment said.
func readSettingsAccess(q interface{ QueryRow(string, ...any) *sql.Row }) (AccessFlags, bool, error) {
	var value string
	var flags AccessFlags
	err := q.QueryRow(`SELECT value FROM server_state WHERE key=?`, settingsAccessKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return flags, false, nil
	}
	if err != nil {
		return flags, false, err
	}
	if err := json.Unmarshal([]byte(value), &flags); err != nil {
		return AccessFlags{}, false, ErrSettingsAccessCorrupt
	}
	return flags, true, nil
}

var ErrSettingsAccessCorrupt = errors.New("stored access settings are invalid")

// GetAccessFlags returns the stored triple and whether a stored row exists at all.
func (s *Service) GetAccessFlags() (AccessFlags, bool, error) {
	return readSettingsAccess(s.db)
}

// UpdateAccessFlags writes the whole triple: the console always sends the state it
// displays, so a partial record could silently re-enable a gate the operator closed.
func (s *Service) UpdateAccessFlags(next AccessFlags) (AccessFlags, error) {
	value, err := json.Marshal(next)
	if err != nil {
		return AccessFlags{}, err
	}
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return AccessFlags{}, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE server_state SET value=value WHERE key=?`, settingsAccessKey); err != nil {
		return AccessFlags{}, err
	}
	if _, err = tx.Exec(`INSERT INTO server_state(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, settingsAccessKey, string(value)); err != nil {
		return AccessFlags{}, err
	}
	if err = tx.Commit(); err != nil {
		return AccessFlags{}, err
	}
	return next, nil
}
