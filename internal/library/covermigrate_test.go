package library

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hifihub/server/internal/store"
)

// legacyCoverDB reshapes a fresh database into the pre-offload layout: the covers
// table carries the picture bytes and cover_variants caches rendered sizes.
func legacyCoverDB(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`ALTER TABLE covers ADD COLUMN data BLOB`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE cover_variants (hash TEXT NOT NULL, size INTEGER NOT NULL, data BLOB NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(hash,size))`); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateCoversOffloadsAndRebuilds(t *testing.T) {
	s, st := newService(t, &fakeRunner{}, "/mnt/zephyr")
	legacyCoverDB(t, st.DB)
	coversDir := s.art.root

	first := maintenancePNG(t, 40)
	second := maintenancePNG(t, 80)
	firstHash := seedLegacyCover(t, st.DB, first)
	secondHash := seedLegacyCover(t, st.DB, second)
	// Cached thumbnails die with their table: variants are re-rendered on demand.
	if _, err := st.DB.Exec(`INSERT INTO cover_variants(hash,size,data,created_at) VALUES(?,96,?,1)`, firstHash, maintenancePNG(t, 90)); err != nil {
		t.Fatal(err)
	}
	// An indexed cover with neither bytes nor a file is servable by nothing.
	ghost := strings.Repeat("a", 64)
	if _, err := st.DB.Exec(`INSERT INTO covers(hash,mime,data,created_at) VALUES(?,?,NULL,1)`, ghost, "image/png"); err != nil {
		t.Fatal(err)
	}

	if err := MigrateCovers(context.Background(), st.DB, coversDir); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if hasBlob, err := hasCoverBlobColumn(st.DB); err != nil || hasBlob {
		t.Fatalf("data column survived: %v %v", hasBlob, err)
	}
	var variantTable int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='cover_variants'`).Scan(&variantTable); err != nil || variantTable != 0 {
		t.Fatalf("cover_variants survived: %d %v", variantTable, err)
	}
	var rows int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM covers`).Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("cover rows: %d %v", rows, err)
	}
	if s.art.Exists(ghost) {
		t.Fatal("unusable cover left a file behind")
	}
	for hash, want := range map[string][]byte{firstHash: first, secondHash: second} {
		if !s.art.Exists(hash) {
			t.Fatalf("cover %s was not offloaded", hash)
		}
		mime, got, err := s.GetCover(hash)
		if err != nil || mime != "image/png" || !bytes.Equal(got, want) {
			t.Fatalf("served cover %s: %q %d bytes, want %d, %v", hash, mime, len(got), len(want), err)
		}
	}
	var marker string
	if err := st.DB.QueryRow(`SELECT value FROM server_state WHERE key=?`, coversOffDBMarker).Scan(&marker); err != nil {
		t.Fatalf("marker: %v", err)
	}
	// Restarts must be free: without a blob column there is nothing to move.
	if err := MigrateCovers(context.Background(), st.DB, coversDir); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
}

func TestMigrateCoversFailureKeepsLegacyLayoutUsable(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "resume.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	legacyCoverDB(t, st.DB)
	// New() sees the data column, so this service still mirrors blobs on write.
	s := New(st, nil, "", "")
	hash := seedLegacyCover(t, st.DB, maintenancePNG(t, 60))

	// MkdirAll cannot create a directory underneath a plain file, so the copy
	// fails before any destructive statement runs.
	blocker := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(blocker, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := MigrateCovers(context.Background(), st.DB, filepath.Join(blocker, "artwork")); err == nil {
		t.Fatal("migration with an unusable artwork dir succeeded")
	}
	if hasBlob, err := hasCoverBlobColumn(st.DB); err != nil || !hasBlob {
		t.Fatalf("a failed migration dropped the legacy column: %v %v", hasBlob, err)
	}
	if mime, data, err := s.GetCover(hash); err != nil || mime != "image/png" || len(data) == 0 {
		t.Fatalf("legacy blob must still serve after a failed migration: %q %d %v", mime, len(data), err)
	}
	query, args := s.coverInsert(hash, "image/png", []byte("new art"), 1)
	if !strings.Contains(query, "data") || len(args) != 4 {
		t.Fatalf("a legacy database must keep mirroring blobs: %s", query)
	}

	if err := MigrateCovers(context.Background(), st.DB, s.art.root); err != nil {
		t.Fatalf("retried migrate: %v", err)
	}
	if _, data, err := s.GetCover(hash); err != nil || len(data) == 0 {
		t.Fatalf("cover lost after the retry: %v", err)
	}
}

func seedLegacyCover(t *testing.T, db *sql.DB, data []byte) string {
	t.Helper()
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	if _, err := db.Exec(`INSERT INTO covers(hash,mime,data,created_at) VALUES(?,'image/png',?,1)`, hash, data); err != nil {
		t.Fatal(err)
	}
	return hash
}
