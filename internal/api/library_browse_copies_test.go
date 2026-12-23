package api

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"hifihub/server/internal/store"
)

// TestLibraryBrowseCopiesAndSources pins the wire contract behind the console's
// album view: a stamped duplicate stays out of every count and page by default,
// include_copies asks it back with its mark, an album card names how many music
// sources its group spans, and the album drill reports what it left out.
func TestLibraryBrowseCopiesAndSources(t *testing.T) {
	base, _, dir, api := setupFullAPI(t, "dev")
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, m := range []struct{ id, share, target string }{
		{"nas", "Music", "/nas"}, {"cloud", "Cloud", "/cloud"},
	} {
		if _, err := st.DB.Exec(`INSERT INTO mounts(id,host,share,target,created_at,kind) VALUES(?,?,?,?,1,'local')`,
			m.id, "localhost", m.share, m.target); err != nil {
			t.Fatal(err)
		}
	}
	// One album, two sources, and a stamped copy of the NAS track. The cloud row
	// shares title and bytes with the NAS original but lives on another source, so
	// it is a second listing of the same release rather than a duplicate file.
	rows := []struct {
		id, source, rel, title string
		size                   int64
	}{
		{"t1", "nas", "Trio/Paris/01 One.dsf", "One", 100},
		{"k1", "nas", "Trio/Paris/01 One_20161128175653.dsf", "One", 100},
		{"c1", "cloud", "Paris/01 One.dsf", "One", 100},
	}
	for _, r := range rows {
		if _, err := st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,artist,album,size,scanned_at,decodable)
			VALUES(?,?,?,?,?,'Sebastian Sternal Trio','Paris',?,1,1)`,
			r.id, r.source, r.source+r.rel, r.rel, r.title, r.size); err != nil {
			t.Fatal(err)
		}
	}
	if changed, err := api.lib.MarkTimestampedCopies(context.Background(), ""); err != nil || changed != 1 {
		t.Fatalf("mark copies = %d (%v), want 1", changed, err)
	}

	status, body := doJSON(t, "GET", base+"/library/browse?category=albums", nil)
	if status != http.StatusOK {
		t.Fatalf("albums: %d %s", status, body)
	}
	card := mustJSON(t, body)["items"].([]any)[0].(map[string]any)
	if card["track_count"] != float64(2) || card["source_count"] != float64(2) {
		t.Fatalf("album card: %v", card)
	}

	drill := base + "/library/browse?category=tracks&artist=Sebastian+Sternal+Trio&album=Paris"
	status, body = doJSON(t, "GET", drill, nil)
	if status != http.StatusOK {
		t.Fatalf("album drill: %d %s", status, body)
	}
	page := mustJSON(t, body)
	if page["total"] != float64(2) || page["total_tracks"] != float64(2) || page["hidden_copies"] != float64(1) {
		t.Fatalf("album drill page: %s", body)
	}
	if len(page["items"].([]any)) != 2 {
		t.Fatalf("album drill rows: %s", body)
	}

	status, body = doJSON(t, "GET", drill+"&include_copies=1", nil)
	if status != http.StatusOK {
		t.Fatalf("include_copies: %d %s", status, body)
	}
	page = mustJSON(t, body)
	if page["total"] != float64(3) || page["hidden_copies"] != nil {
		t.Fatalf("include_copies page: %s", body)
	}
	marked := map[string]bool{}
	for _, raw := range page["items"].([]any) {
		item := raw.(map[string]any)
		if track, ok := item["track"].(map[string]any); ok {
			if dup, ok := track["dup_of"].(string); ok && dup != "" {
				marked[track["id"].(string)] = true
			}
		}
	}
	if len(marked) != 1 || !marked["k1"] {
		t.Fatalf("rows carrying dup_of: %v", marked)
	}

	// Selection follows the same rule, and asks for copies only when told to.
	for _, query := range []struct {
		suffix string
		want   float64
	}{
		{"", 2}, {"&include_copies=1", 3},
	} {
		status, body = doJSON(t, "GET", base+"/library/select?category=tracks&artist=Sebastian+Sternal+Trio&album=Paris"+query.suffix, nil)
		if status != http.StatusOK || mustJSON(t, body)["total"] != query.want {
			t.Fatalf("select %q: %d %s", query.suffix, status, body)
		}
	}
	status, body = doJSON(t, "GET", base+"/library/browse?category=albums&include_copies=maybe", nil)
	if status != http.StatusBadRequest {
		t.Fatalf("invalid include_copies accepted: %d %s", status, body)
	}
}
