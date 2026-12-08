package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// The lyrics receipt columns arrived after the negative-cache row existed, so a server
// upgrading from that schema has to gain them without losing the lyric text it already
// collected — and because migrate() runs on every start, doing it twice must be a no-op.
func TestTrackLyricsProviderColumnsMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE track_lyrics (
			track_id TEXT PRIMARY KEY, source TEXT NOT NULL DEFAULT 'none',
			synced INTEGER NOT NULL DEFAULT 0, text TEXT NOT NULL DEFAULT '',
			lines TEXT NOT NULL DEFAULT '[]', source_mtime_ns INTEGER NOT NULL DEFAULT 0,
			source_size INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO track_lyrics(track_id,source,synced,text,lines,updated_at)
			VALUES('trk-1','sidecar',1,'[00:01.00]你好','[]',9),('trk-2','none',0,'','[]',10);
	`); err != nil {
		t.Fatal(err)
	}
	st := &Store{DB: db, Dir: filepath.Dir(path)}
	if err := st.migrate(); err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	var source, text, providerID string
	var synced int
	var updated, fetched int64
	// A cached sidecar row keeps everything it had; the new columns start empty, which is
	// what tells the library the row was never the product of an online lookup.
	if err := db.QueryRow(`SELECT source,synced,text,updated_at,provider_id,fetched_at
		FROM track_lyrics WHERE track_id='trk-1'`).
		Scan(&source, &synced, &text, &updated, &providerID, &fetched); err != nil {
		t.Fatalf("columns missing after migrate: %v", err)
	}
	if source != "sidecar" || synced != 1 || text != "[00:01.00]你好" || updated != 9 {
		t.Fatalf("existing row = %q %d %q %d", source, synced, text, updated)
	}
	if providerID != "" || fetched != 0 {
		t.Fatalf("new columns = %q %d, want the empty defaults", providerID, fetched)
	}
	// A negative row from the old build has no fetch time either, so it is not swept into
	// the retry schedule until the file behind it changes.
	if err := db.QueryRow(`SELECT fetched_at FROM track_lyrics WHERE track_id='trk-2'`).Scan(&fetched); err != nil {
		t.Fatal(err)
	}
	if fetched != 0 {
		t.Fatalf("cached miss fetched_at = %d, want 0", fetched)
	}
	if _, err := db.Exec(`UPDATE track_lyrics SET provider_id='4242',fetched_at=123 WHERE track_id='trk-2'`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := st.migrate(); err != nil {
			t.Fatalf("repeated migrate %d: %v", i, err)
		}
	}
	if err := db.QueryRow(`SELECT provider_id,fetched_at FROM track_lyrics WHERE track_id='trk-2'`).Scan(&providerID, &fetched); err != nil {
		t.Fatal(err)
	}
	if providerID != "4242" || fetched != 123 {
		t.Fatalf("receipt after repeated migration = %q %d", providerID, fetched)
	}
}
