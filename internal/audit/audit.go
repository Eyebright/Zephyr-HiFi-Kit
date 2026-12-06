// Package audit records an append-only change log for every mutation (FR-7.2).
package audit

import (
	"database/sql"
	"time"

	"github.com/google/uuid"

	"hifihub/server/internal/domain"
	"hifihub/server/internal/store"
)

// Service writes and reads audit rows.
type Service struct{ db *sql.DB }

// New creates an audit service.
func New(s *store.Store) *Service { return &Service{db: s.DB} }

// Write appends one audit record. Secret material must never be placed in Detail.
func (s *Service) Write(e domain.Audit) error {
	if e.ID == "" {
		e.ID = "aud-" + uuid.NewString()
	}
	if e.At == 0 {
		e.At = time.Now().Unix()
	}
	_, err := s.db.Exec(`INSERT INTO audit
		(id,actor,ip,action,target,params,detail,result,reason,duration_ms,at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		e.ID, e.Actor, e.IP, e.Action, e.Target, "", e.Detail, e.Result, "", e.DurationMS, e.At)
	return err
}

const auditCols = `id,COALESCE(actor,''),COALESCE(ip,''),action,COALESCE(target,''),
	COALESCE(detail,''),COALESCE(result,''),COALESCE(duration_ms,0),at`

func scanAudit(row interface{ Scan(...any) error }) (domain.Audit, error) {
	var e domain.Audit
	err := row.Scan(&e.ID, &e.Actor, &e.IP, &e.Action, &e.Target, &e.Detail, &e.Result, &e.DurationMS, &e.At)
	return e, err
}

// Terminal telemetry is the chatter a machine makes about itself: a heartbeat
// every few seconds and a snapshot after every state change. It carried 94% of
// this table without describing one operation, so the console asks for it apart.
// Heartbeats and snapshots are no longer written at all (see api.withAudit); the
// predicate still folds away the rows a database accumulated before that.
const telemetryWhere = `(action IN ('heartbeat','snapshot') OR detail LIKE '%/heartbeat' OR detail LIKE '%/snapshot')`

// PageQuery selects one page of the log. Scope "" or "all" keeps every row.
type PageQuery struct {
	Limit      int
	Offset     int
	Scope      string // "ops" drops telemetry, "telemetry" keeps only it
	WithTotals bool
}

// Page is one page plus, when asked for, the row counts behind the filter.
type Page struct {
	Rows      []domain.Audit `json:"rows"`
	Total     int            `json:"total"`
	Telemetry int            `json:"telemetry"`
}

func scopeWhere(scope string) string {
	switch scope {
	case "telemetry":
		return telemetryWhere
	case "ops":
		return "NOT " + telemetryWhere
	}
	return ""
}

func (s *Service) query(where string, limit, offset int) ([]domain.Audit, error) {
	q := `SELECT ` + auditCols + ` FROM audit`
	args := []any{}
	if where != "" {
		q += ` WHERE ` + where
	}
	q += ` ORDER BY at DESC, rowid DESC`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	if offset > 0 {
		if limit <= 0 {
			q += ` LIMIT -1`
		}
		q += ` OFFSET ?`
		args = append(args, offset)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Audit{}
	for rows.Next() {
		e, err := scanAudit(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// List returns the newest audit records (default 200 when limit <= 0).
func (s *Service) List(limit int) ([]domain.Audit, error) {
	if limit <= 0 {
		limit = 200
	}
	return s.query("", limit, 0)
}

// All returns every audit record, newest first (for export).
func (s *Service) All() ([]domain.Audit, error) { return s.query("", 0, 0) }

// Page serves the console drawer. The totals are optional because they cost a
// scan: a view that folds noise away has to be able to say how much it folded.
func (s *Service) Page(q PageQuery) (Page, error) {
	if q.Limit <= 0 {
		q.Limit = 200
	}
	out := Page{}
	rows, err := s.query(scopeWhere(q.Scope), q.Limit, q.Offset)
	if err != nil {
		return out, err
	}
	out.Rows = rows
	if !q.WithTotals {
		return out, nil
	}
	var all, tel int
	err = s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN `+telemetryWhere+` THEN 1 ELSE 0 END),0) FROM audit`).Scan(&all, &tel)
	if err != nil {
		return out, err
	}
	out.Telemetry = tel
	switch q.Scope {
	case "telemetry":
		out.Total = tel
	case "ops":
		out.Total = all - tel
	default:
		out.Total = all
	}
	return out, nil
}
