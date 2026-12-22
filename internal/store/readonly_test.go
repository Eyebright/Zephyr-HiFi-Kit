package store

import (
	"path/filepath"
	"testing"
	"time"
)

// The read-only handle exists so hot reads (browse pages, the play path's queue
// and track lookups) answer beside whatever statement holds the single writer.
// These are the three properties the decoupling relies on: reads work, writes
// are refused, and an open write transaction never parks a reader.
func TestReadOnlyHandle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hifihub.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	if st.RDB == nil {
		t.Fatal("RDB is nil")
	}
	if _, err := st.DB.Exec(`INSERT INTO server_state(key,value) VALUES('ro_probe','first')`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	var v string
	if err := st.RDB.QueryRow(`SELECT value FROM server_state WHERE key='ro_probe'`).Scan(&v); err != nil {
		t.Fatalf("read through RDB: %v", err)
	}
	if v != "first" {
		t.Fatalf("RDB read = %q, want first", v)
	}
	if _, err := st.RDB.Exec(`UPDATE server_state SET value='hacked' WHERE key='ro_probe'`); err == nil {
		t.Fatal("RDB accepted a write")
	}
	// The decoupling itself: with an open transaction holding the single writer
	// connection, a reader used to wait the whole transaction out. Now it answers
	// the last committed row immediately, and sees the new row once committed.
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := tx.Exec(`UPDATE server_state SET value='second' WHERE key='ro_probe'`); err != nil {
		tx.Rollback()
		t.Fatalf("tx write: %v", err)
	}
	seen := make(chan string, 1)
	go func() {
		var v string
		err := st.RDB.QueryRow(`SELECT value FROM server_state WHERE key='ro_probe'`).Scan(&v)
		if err != nil {
			v = "err:" + err.Error()
		}
		seen <- v
	}()
	select {
	case got := <-seen:
		if got != "first" {
			t.Fatalf("reader inside open tx saw %q, want the committed first", got)
		}
	case <-time.After(2 * time.Second):
		tx.Rollback()
		t.Fatal("RDB read blocked behind the open write transaction")
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		var v string
		if err := st.RDB.QueryRow(`SELECT value FROM server_state WHERE key='ro_probe'`).Scan(&v); err != nil {
			t.Fatalf("post-commit read: %v", err)
		}
		if v == "second" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("RDB never saw the committed row (last %q)", v)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
