package library

import (
	"context"
	"database/sql"
	"log/slog"
	"strings"
)

// A timestamped duplicate is one file stored twice in the same folder under a
// name that only differs by the stamp a downloader or copier appends on a name
// collision: 8 date digits plus 6 time digits behind one underscore
// ("01 - Chun Fung Qiu Yu.dsf" beside "01 - Chun Fung Qiu Yu_20161128175653.dsf").
// Both rows used to count as tracks, so an album with 12 files on disk reported
// 24. tracks.dup_of marks the stamped row with the id of its un-stamped twin, and
// every library count hides marked rows. The file on disk is never touched.
const copyStampLen = 14

// copyRow is everything the copy rule reads per track row.
type copyRow struct {
	id, sourceID, relPath, title, dupOf string
	size                                int64
}

// copySiblingPath returns the path the un-stamped twin of rel would occupy, or ""
// when rel carries no trailing _YYYYMMDDHHMMSS stamp. The directory and the
// extension are reused verbatim, which is what makes the rule "same folder, same
// container, only a stamp apart" instead of a fuzzy name match.
func copySiblingPath(rel string) string {
	dir, base := "", rel
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		dir, base = rel[:i+1], rel[i+1:]
	}
	dot := strings.LastIndexByte(base, '.')
	// A dot-file or an extension-less name has no safe thing to strip.
	if dot <= 0 {
		return ""
	}
	stem, ext := base[:dot], base[dot:]
	if len(stem) <= copyStampLen+1 || stem[len(stem)-copyStampLen-1] != '_' {
		return ""
	}
	digits := stem[len(stem)-copyStampLen:]
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return ""
		}
	}
	head := stem[:len(stem)-copyStampLen-1]
	if head == "" {
		// "_20161128175653.dsf" is not a stamped copy of an empty name.
		return ""
	}
	return dir + head + ext
}

// copyMarks maps each row that is a stamped duplicate to its twin's id. Only the
// name shape is not enough evidence: the two rows must also agree on byte size
// and title, so a genuine second take of the same performance stays a track. A
// row whose twin is missing (the original was deleted, only the stamped copy
// survived) stays unmarked and keeps counting. Pure function of the row set —
// the twin lookup crosses source boundaries never, since a directory belongs to
// exactly one source — so the rule is testable without a database.
func copyMarks(rows []copyRow) map[string]string {
	byPath := make(map[string]copyRow, len(rows))
	for _, r := range rows {
		key := r.sourceID + "\x00" + r.relPath
		if _, ok := byPath[key]; !ok {
			byPath[key] = r
		}
	}
	out := map[string]string{}
	for _, r := range rows {
		sibling := copySiblingPath(r.relPath)
		if sibling == "" {
			continue
		}
		twin, ok := byPath[r.sourceID+"\x00"+sibling]
		if !ok || twin.id == r.id || twin.size != r.size || twin.title != r.title {
			continue
		}
		out[r.id] = twin.id
	}
	return out
}

// copyExecutor is the statement surface applyCopyMarks writes through, so the
// rebuild path can hand it its own transaction.
type copyExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// applyCopyMarks writes the marks the rule produced and clears rows the rule no
// longer reaches (the twin came back, the file was re-tagged). It returns how
// many rows moved, which is 0 for the overwhelming majority of passes.
func applyCopyMarks(ctx context.Context, exec copyExecutor, rows []copyRow, marks map[string]string) (int, error) {
	changed := 0
	for _, r := range rows {
		want := marks[r.id]
		if want == r.dupOf {
			continue
		}
		if _, err := exec.ExecContext(ctx, `UPDATE tracks SET dup_of=? WHERE id=?`, want, r.id); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

// MarkTimestampedCopies recomputes the marks for one source (all sources when
// id is empty) and reports how many rows moved. Rows are read completely before
// anything is written: the store is a single SQLite connection, so an open
// cursor and interleaved UPDATEs would wait on each other forever.
func (s *Service) MarkTimestampedCopies(ctx context.Context, sourceID string) (int, error) {
	query := `SELECT id,source_id,rel_path,title,size,dup_of FROM tracks`
	args := []any{}
	if sourceID != "" {
		query += ` WHERE source_id=?`
		args = append(args, sourceID)
	}
	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	all := []copyRow{}
	for rows.Next() {
		var r copyRow
		if err := rows.Scan(&r.id, &r.sourceID, &r.relPath, &r.title, &r.size, &r.dupOf); err != nil {
			rows.Close()
			return 0, err
		}
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	return applyCopyMarks(ctx, s.db, all, copyMarks(all))
}

// EnsureCopyMarks runs the pass once at startup, which is what makes an upgraded
// database answer with the new numbers before the next scan. A pass that moved
// rows also refreshes the materialized counters, because library_stats is the
// fast path every unfiltered browse total reads.
func (s *Service) EnsureCopyMarks(ctx context.Context) error {
	changed, err := s.MarkTimestampedCopies(ctx, "")
	if err != nil {
		return err
	}
	if changed == 0 {
		return nil
	}
	slog.Info("时间戳重复副本已重新标记", "rows", changed)
	return s.RebuildTrackKeys(ctx)
}
