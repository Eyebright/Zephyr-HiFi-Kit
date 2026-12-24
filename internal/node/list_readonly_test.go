package node

import (
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/store"
)

// The SMB incident: while a scan commit transaction held the single writer
// connection, /api/v1/nodes timed out after 5s because Service.List read
// through that connection. List (and the other polled read paths) must answer
// on the WAL read-only pool beside an open writer transaction.
func TestListReadsBesideOpenWriterTransaction(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if st.RDB == st.DB {
		t.Skip("read-only pool unavailable on this platform")
	}
	svc := New(st, 45*time.Second)
	if svc.rdb != st.RDB {
		t.Fatal("New must wire the store's read-only pool into the service")
	}
	if svc.reader() != st.RDB {
		t.Fatal("reader() must answer with the read-only pool")
	}
	if _, err := svc.EnsureLocalHost(LocalHostInfo{Alias: "host"}); err != nil {
		t.Fatal(err)
	}
	// Hold the single writer connection in an open write transaction: exactly
	// the state the server is in while a scan commit is in flight.
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE nodes SET alias=alias WHERE node_id=?`, LocalNodeID); err != nil {
		t.Fatal(err)
	}
	type listResult struct {
		nodes []string
		err   error
	}
	done := make(chan listResult, 1)
	go func() {
		nodes, lerr := svc.List()
		aliases := make([]string, 0, len(nodes))
		for _, n := range nodes {
			aliases = append(aliases, n.Alias)
		}
		done <- listResult{aliases, lerr}
	}()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("List beside the writer: %v", got.err)
		}
		if len(got.nodes) != 1 || got.nodes[0] != "host" {
			t.Fatalf("List beside the writer: %+v", got.nodes)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("List queued behind the writer transaction; the polled fleet API would time out")
	}
	// Release the writer before exercising write paths again.
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	// The write paths keep read-your-own-writes on db: a patch commits and is
	// immediately visible to Get, which still reads through the writer.
	if _, err := svc.Patch(LocalNodeID, Patch{Note: strPtr("n")}); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.Get(LocalNodeID); err != nil || n.Note != "n" {
		t.Fatalf("write not visible after commit: %+v %v", n, err)
	}
}
