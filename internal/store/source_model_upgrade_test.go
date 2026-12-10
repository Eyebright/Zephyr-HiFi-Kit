package store

import (
	"path/filepath"
	"testing"
)

// TestOpenUpgradesPreSourceModelDatabase reproduces the production upgrade
// path from the mount_id era: a database whose tracks/track_identities/
// album_cover_jobs still key on mount_id (plus the legacy idx_tracks_mount
// index) must open cleanly, with the schema batch no longer indexing a column
// that only exists after migrateSourceModel has run.
func TestOpenUpgradesPreSourceModelDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pre-source.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Walk a fresh database back to the pre-rename shape and clear the marker.
	stmts := []string{
		`DELETE FROM server_state WHERE key='migration_source_model_v1'`,
		`DROP INDEX IF EXISTS idx_tracks_source`,
		`ALTER TABLE tracks RENAME COLUMN source_id TO mount_id`,
		`ALTER TABLE track_identities RENAME COLUMN source_id TO mount_id`,
		`ALTER TABLE album_cover_jobs RENAME COLUMN source_id TO mount_id`,
		`ALTER TABLE album_cover_jobs RENAME COLUMN cover_source_id TO source_id`,
		`CREATE INDEX idx_tracks_mount ON tracks(mount_id)`,
	}
	for _, q := range stmts {
		if _, err := st.DB.Exec(q); err != nil {
			t.Fatalf("downgrade %q: %v", q, err)
		}
	}
	st.Close()

	// Re-open: this used to die in the schema batch with
	// "no such column: source_id".
	st, err = Open(path)
	if err != nil {
		t.Fatalf("open pre-rename database: %v", err)
	}
	defer st.Close()
	hasColumn := func(table, column string) bool {
		var cid int
		err := st.DB.QueryRow(`SELECT cid FROM pragma_table_info(?) WHERE name=?`, table, column).Scan(&cid)
		return err == nil
	}
	for _, tc := range []struct{ table, column string }{
		{"tracks", "source_id"},
		{"track_identities", "source_id"},
		{"album_cover_jobs", "source_id"},
		{"album_cover_jobs", "cover_source_id"},
	} {
		if !hasColumn(tc.table, tc.column) {
			t.Errorf("%s.%s missing after upgrade", tc.table, tc.column)
		}
	}
	if hasColumn("tracks", "mount_id") {
		t.Error("tracks.mount_id survived the rename")
	}
	var one int
	if err := st.DB.QueryRow(`SELECT 1 FROM sqlite_master WHERE type='index' AND name='idx_tracks_source'`).Scan(&one); err != nil {
		t.Error("idx_tracks_source not created by the migration")
	}
	if err := st.DB.QueryRow(`SELECT 1 FROM sqlite_master WHERE type='index' AND name='idx_tracks_mount'`).Scan(&one); err == nil {
		t.Error("legacy idx_tracks_mount still present")
	}
	if _, err := st.DB.Exec(`SELECT 1 FROM volume_discoveries`); err != nil {
		t.Errorf("volume_discoveries not created on upgrade: %v", err)
	}
}
