package api

import (
	"net/http"
	"path/filepath"
	"testing"

	"hifihub/server/internal/store"
)

func TestLibrarySearchEndpointContract(t *testing.T) {
	base, _, dir := setupFull(t, "dev")
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB.Exec(`INSERT INTO mounts(id,host,share,target,created_at,kind) VALUES('src','localhost','Music','/music',1,'local')`); err != nil {
		t.Fatal(err)
	}
	seed := []struct{ id, title, artist, album string }{
		{"t1", "Abbey Road", "The Beatles", "Abbey Road"},
		{"t2", "Come Together", "The Beatles", "Abbey Road"},
		{"t3", "My Abbey", "Zeta", "My Abbey"},
		{"t4", "Zabbeya", "Theta", "Subabbey Sound"},
	}
	for _, tr := range seed {
		if _, err := st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,artist,album,year,scanned_at,decodable)
			VALUES(?,'src',?,?,?,?,?,2000,1,1)`, tr.id, "/music/"+tr.id+".wav", tr.id+".wav", tr.title, tr.artist, tr.album); err != nil {
			t.Fatal(err)
		}
	}
	status, body := doJSON(t, "GET", base+"/library/search?q=abbey&limit=2", nil)
	if status != http.StatusOK {
		t.Fatalf("search: %d %s", status, body)
	}
	out := mustJSON(t, body)
	if out["query"] != "abbey" || out["limit"] != float64(2) {
		t.Fatalf("search meta: %s", body)
	}
	albums := out["albums"].(map[string]any)
	if albums["total"] != float64(3) || len(albums["items"].([]any)) != 2 || albums["items"].([]any)[0].(map[string]any)["name"] != "Abbey Road" {
		t.Fatalf("album group: %+v", albums)
	}
	// field=all on tracks: "beatles" surfaces songs through the artist column.
	status, body = doJSON(t, "GET", base+"/library/search?q=beatles", nil)
	if status != http.StatusOK {
		t.Fatalf("artist search: %d %s", status, body)
	}
	out = mustJSON(t, body)
	tracks := out["tracks"].(map[string]any)
	if tracks["total"] != float64(2) {
		t.Fatalf("track artist hits: %+v", tracks)
	}
	if got := tracks["items"].([]any)[0].(map[string]any)["value"]; got != "t1" {
		t.Fatalf("track row shape: %+v", tracks["items"].([]any)[0])
	}
	// Validation mirrors the browse conventions.
	for _, query := range []string{"", "q=*", "q=%20*", "q=abbey&limit=0", "q=abbey&limit=x", "q=abbey&q=two"} {
		status, _ = doJSON(t, "GET", base+"/library/search?"+query, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("search accepted %q: %d", query, status)
		}
	}
}
