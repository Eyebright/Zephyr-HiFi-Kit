package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// The ZAT transport column arrived after the first released schema, so an upgraded
// server has to gain it without disturbing the nodes it already holds — and re-running
// the migration on a database that has it must be a no-op, since migrate() runs on
// every start.
func TestNodesZATTLSModeMigrationIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE nodes (
			node_id TEXT PRIMARY KEY, alias TEXT, status TEXT NOT NULL DEFAULT 'unknown',
			last_seen INTEGER, agent_version TEXT, playing INTEGER NOT NULL DEFAULT 0,
			active_proto TEXT, cert_fingerprint TEXT, registered_at INTEGER NOT NULL
		);
		INSERT INTO nodes(node_id,alias,status,registered_at) VALUES('n-1','old','online',7),('n-2','other','offline',8);
	`); err != nil {
		t.Fatal(err)
	}
	st := &Store{DB: db, Dir: filepath.Dir(path)}
	if err := st.migrate(); err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	var mode string
	var alias string
	if err := db.QueryRow(`SELECT zat_tls_mode, alias FROM nodes WHERE node_id='n-1'`).Scan(&mode, &alias); err != nil {
		t.Fatalf("column missing after migrate: %v", err)
	}
	if mode != "" || alias != "old" {
		t.Fatalf("fresh column = %q, existing row = %q", mode, alias)
	}
	if _, err := db.Exec(`UPDATE nodes SET zat_tls_mode='tls' WHERE node_id='n-1'`); err != nil {
		t.Fatal(err)
	}
	// A second server start on the migrated database: same result, no error, and the
	// recorded transport survives.
	for i := 0; i < 2; i++ {
		if err := st.migrate(); err != nil {
			t.Fatalf("repeated migrate %d: %v", i, err)
		}
	}
	rows, err := db.Query(`SELECT node_id, zat_tls_mode FROM nodes ORDER BY node_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]string{}
	for rows.Next() {
		var id, m string
		if err := rows.Scan(&id, &m); err != nil {
			t.Fatal(err)
		}
		got[id] = m
	}
	if len(got) != 2 || got["n-1"] != "tls" || got["n-2"] != "" {
		t.Fatalf("transport column after repeated migration = %v", got)
	}
}
