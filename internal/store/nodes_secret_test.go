package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
)

func TestNodeSecretHashMigration(t *testing.T) {
	for _, withHash := range []bool{false, true} {
		name := "legacy-schema"
		if withHash {
			name = "existing-hash-column"
		}
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "legacy.db")
			db, err := sql.Open("sqlite", "file:"+path)
			if err != nil {
				t.Fatal(err)
			}
			db.SetMaxOpenConns(1)
			t.Cleanup(func() { db.Close() })
			if _, err := db.Exec(`CREATE TABLE nodes (
				node_id TEXT PRIMARY KEY, registered_at INTEGER NOT NULL,
				secret TEXT NOT NULL DEFAULT ''
			)`); err != nil {
				t.Fatal(err)
			}
			type credentials struct{ raw, hash string }
			want := map[string]credentials{
				"legacy": {raw: "0123456789abcdef"},
				"bytes":  {raw: "  秘密\x00secret\n"},
				"blank":  {},
			}
			for id, c := range want {
				if _, err := db.Exec(`INSERT INTO nodes(node_id,registered_at,secret) VALUES(?,7,?)`, id, c.raw); err != nil {
					t.Fatal(err)
				}
				if c.raw != "" {
					digest := sha256.Sum256([]byte(c.raw))
					c.hash = hex.EncodeToString(digest[:])
					want[id] = c
				}
			}
			if withHash {
				if _, err := db.Exec(`ALTER TABLE nodes ADD COLUMN secret_hash TEXT NOT NULL DEFAULT ''`); err != nil {
					t.Fatal(err)
				}
				// Existing hashes are authoritative, even if they differ from raw secrets.
				digest := sha256.Sum256([]byte("original-secret"))
				for _, id := range []string{"saved", "saved-blank"} {
					c := credentials{hash: hex.EncodeToString(digest[:])}
					if id == "saved" {
						c.raw = "different-raw-secret"
					}
					if _, err := db.Exec(`INSERT INTO nodes(node_id,registered_at,secret,secret_hash) VALUES(?,7,?,?)`, id, c.raw, c.hash); err != nil {
						t.Fatal(err)
					}
					want[id] = c
				}
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			check := func(st *Store) {
				t.Helper()
				for id, c := range want {
					var raw, hash string
					if err := st.DB.QueryRow(`SELECT secret,secret_hash FROM nodes WHERE node_id=?`, id).Scan(&raw, &hash); err != nil {
						t.Fatal(err)
					}
					if raw != c.raw || hash != c.hash {
						t.Fatalf("%s: raw=%q hash=%q; want raw=%q hash=%q", id, raw, hash, c.raw, c.hash)
					}
				}
			}
			for pass := 0; pass < 3; pass++ {
				st, err := Open(path)
				if err != nil {
					t.Fatalf("open %d: %v", pass, err)
				}
				t.Cleanup(func() { st.Close() })
				check(st)
				if pass == 0 {
					// Legacy inserts need backfilling, but existing hashes remain authoritative.
					if _, err := st.DB.Exec(`UPDATE nodes SET secret='changed-raw' WHERE node_id='legacy';
						INSERT INTO nodes(node_id,registered_at,secret) VALUES('late',8,'late-secret'),('late-blank',8,'')`); err != nil {
						t.Fatal(err)
					}
					c := want["legacy"]
					c.raw = "changed-raw"
					want["legacy"] = c
					digest := sha256.Sum256([]byte("late-secret"))
					want["late"] = credentials{raw: "late-secret", hash: hex.EncodeToString(digest[:])}
					want["late-blank"] = credentials{}
				}
				if err := st.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestNodeSecretHashBackfillRollback(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "rollback.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB.Exec(`
		INSERT INTO nodes(node_id,registered_at,secret) VALUES('first',1,'first-secret'),('second',2,'second-secret');
		CREATE TRIGGER reject_second_hash BEFORE UPDATE OF secret_hash ON nodes
		WHEN EXISTS(SELECT 1 FROM nodes WHERE secret_hash<>'')
		BEGIN SELECT RAISE(ABORT, 'secret hash failure'); END
	`); err != nil {
		t.Fatal(err)
	}
	if err := st.migrate(); err == nil || !strings.Contains(err.Error(), "secret hash failure") {
		t.Fatalf("expected backfill failure, got %v", err)
	}
	for _, id := range []string{"first", "second"} {
		var raw, hash string
		if err := st.DB.QueryRow(`SELECT secret,secret_hash FROM nodes WHERE node_id=?`, id).Scan(&raw, &hash); err != nil {
			t.Fatal(err)
		}
		if raw != id+"-secret" || hash != "" {
			t.Fatalf("failed backfill changed %s: raw=%q hash=%q", id, raw, hash)
		}
	}
	if _, err := st.DB.Exec(`DROP TRIGGER reject_second_hash`); err != nil {
		t.Fatal(err)
	}
	if err := st.migrate(); err != nil {
		t.Fatalf("retry backfill: %v", err)
	}
	for _, id := range []string{"first", "second"} {
		var raw, hash string
		if err := st.DB.QueryRow(`SELECT secret,secret_hash FROM nodes WHERE node_id=?`, id).Scan(&raw, &hash); err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256([]byte(id + "-secret"))
		if raw != id+"-secret" || hash != hex.EncodeToString(digest[:]) {
			t.Fatalf("retry backfill failed for %s: raw=%q hash=%q", id, raw, hash)
		}
	}
}
