package library

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
)

// coversOffDBMarker guards the one-time artwork offload, following the same
// server_state convention as the listening-snapshot and playback-device migrations.
const coversOffDBMarker = "covers_offdisk_v1"

// MigrateCovers moves album art out of SQLite into the content-addressed artwork
// directory, then removes the storage that made the database large:
//
//  1. copy every covers.data blob to <artwork>/<hash[0:2]>/<hash>; a file that is
//     already the right length is skipped, so an interrupted run resumes instead
//     of re-reading 1.6 GB;
//  2. drop rows that have neither bytes nor a file — nothing can serve them, and
//     the next scan re-extracts them from the music files;
//  3. verify that every remaining cover is readable from disk; this is the only
//     guarantee the destructive step needs;
//  4. rebuild covers without the data column and drop cover_variants, a derived
//     cache that is re-rendered on demand;
//  5. VACUUM once, which is the only thing that returns the freed pages to the
//     filesystem (row deletes alone never shrink the file).
//
// The marker records that the offload ran; it never skips the copy, because rows
// written after an earlier interrupted run still need their bytes on disk. A crash
// mid-rebuild cannot lose art either: SQLite rolls the DDL back, the legacy column
// is still there, and New() falls back to mirroring blobs on every write. Callers
// should treat a failure as non-fatal — the service keeps working against the old
// layout and retries on the next start.
func MigrateCovers(ctx context.Context, db *sql.DB, coversDir string) error {
	hasBlob, err := hasCoverBlobColumn(db)
	if err != nil {
		return err
	}
	if !hasBlob {
		// Fresh database, or an earlier run already rebuilt the table.
		return markCoversOffDB(db)
	}
	before := dbBytes(db)
	slog.Warn("offloading album art from SQLite", "dir", coversDir, "db_bytes", before,
		"hint", "keep a copy of the data directory until this finishes")
	if err := copyCoversToDisk(ctx, db, coversDir); err != nil {
		return err
	}
	if err := markCoversOffDB(db); err != nil {
		return err
	}
	if err := rebuildCoversTable(ctx, db); err != nil {
		return err
	}
	bytes, files := newCoverStore(coversDir).Usage()
	slog.Info("album art offloaded", "artwork_bytes", bytes, "artwork_files", files,
		"db_bytes_before", before, "db_bytes_after", dbBytes(db))
	return nil
}

// copyCoversToDisk writes every stored blob to the artwork directory and removes
// rows that cannot be recovered either way.
func copyCoversToDisk(ctx context.Context, db *sql.DB, coversDir string) error {
	art := newCoverStore(coversDir)
	rows, err := db.QueryContext(ctx, `SELECT hash, COALESCE(length(data),0) FROM covers ORDER BY hash`)
	if err != nil {
		return fmt.Errorf("list covers: %w", err)
	}
	pending, unusable := []string{}, []string{}
	for rows.Next() {
		var hash string
		var size int64
		if err := rows.Scan(&hash, &size); err != nil {
			rows.Close()
			return fmt.Errorf("scan covers: %w", err)
		}
		if size == 0 && !art.Exists(hash) {
			unusable = append(unusable, hash)
			continue
		}
		if !art.Exists(hash) {
			pending = append(pending, hash)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("read covers: %w", err)
	}
	rows.Close()

	slog.Info("copying stored album art", "pending", len(pending), "unusable", len(unusable))
	for i, hash := range pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		var data []byte
		if err := db.QueryRowContext(ctx, `SELECT data FROM covers WHERE hash=?`, hash).Scan(&data); err != nil {
			return fmt.Errorf("read cover %s: %w", hash, err)
		}
		if err := art.PutOriginal(hash, data); err != nil {
			return fmt.Errorf("store cover %s: %w", hash, err)
		}
		if (i+1)%250 == 0 {
			slog.Info("copying stored album art", "done", i+1, "total", len(pending))
		}
	}

	if len(unusable) > 0 {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin unusable cover cleanup: %w", err)
		}
		defer tx.Rollback()
		for _, hash := range unusable {
			if _, err := tx.ExecContext(ctx, `DELETE FROM covers WHERE hash=?`, hash); err != nil {
				return fmt.Errorf("drop unusable cover %s: %w", hash, err)
			}
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit unusable cover cleanup: %w", err)
		}
	}

	// Never rebuild the table on an unproven copy.
	rows, err = db.QueryContext(ctx, `SELECT hash FROM covers`)
	if err != nil {
		return fmt.Errorf("list covers for verification: %w", err)
	}
	verify := []string{}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			rows.Close()
			return fmt.Errorf("scan covers for verification: %w", err)
		}
		verify = append(verify, hash)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("read covers for verification: %w", err)
	}
	rows.Close()
	if missing := art.Missing(verify); missing > 0 {
		return fmt.Errorf("%d of %d covers are not readable from %s", missing, len(verify), coversDir)
	}
	return nil
}

// rebuildCoversTable converts covers to metadata-only storage and drops the
// variant cache. Everything up to the commit is transactional, so a crash leaves
// the old table intact.
func rebuildCoversTable(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin cover rebuild: %w", err)
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		`CREATE TABLE covers_offdb (
		   hash       TEXT PRIMARY KEY,
		   mime       TEXT NOT NULL,
		   created_at INTEGER NOT NULL
		 )`,
		`INSERT INTO covers_offdb(hash,mime,created_at) SELECT hash,mime,created_at FROM covers`,
		`DROP TABLE covers`,
		`ALTER TABLE covers_offdb RENAME TO covers`,
		`DROP TABLE IF EXISTS cover_variants`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("rebuild covers: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit cover rebuild: %w", err)
	}
	// VACUUM cannot run inside a transaction. Failing here only leaves free pages
	// behind: the offload itself already succeeded.
	if _, err := db.ExecContext(ctx, `VACUUM`); err != nil {
		slog.Warn("vacuum after album art offload failed", "err", err)
	}
	return nil
}

func markCoversOffDB(db *sql.DB) error {
	_, err := db.Exec(`INSERT INTO server_state(key,value) VALUES(?, '1') ON CONFLICT(key) DO NOTHING`, coversOffDBMarker)
	return err
}

// dbBytes reports the on-disk database size, used to show what the offload won.
func dbBytes(db *sql.DB) int64 {
	var pages, pageSize int64
	if err := db.QueryRow(`PRAGMA page_count`).Scan(&pages); err != nil {
		return 0
	}
	if err := db.QueryRow(`PRAGMA page_size`).Scan(&pageSize); err != nil {
		return 0
	}
	return pages * pageSize
}
