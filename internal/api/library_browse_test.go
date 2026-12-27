package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"

	"hifihub/server/internal/store"
)

func TestParseBrowseQueryUnknownAndValidation(t *testing.T) {
	q, err := parseBrowseQuery(url.Values{"category": {"artists"}, "artist": {""}, "year": {"0"}, "page_size": {"48"}, "offset": {"96"}})
	if err != nil || q.Artist == nil || *q.Artist != "" || q.Year == nil || *q.Year != 0 || q.PageSize != 48 || q.Offset != 96 {
		t.Fatalf("unknown filter: %+v %v", q, err)
	}
	q, err = parseBrowseQuery(url.Values{"category": {"albums"}, "artist": {"Band"}, "album": {"Shared"}, "year_from": {"1980"}, "year_to": {"1989"}})
	if err != nil || q.Year != nil || q.YearFrom == nil || *q.YearFrom != 1980 || q.YearTo == nil || *q.YearTo != 1989 || q.Artist == nil || *q.Artist != "Band" || q.Album == nil || *q.Album != "Shared" || q.IncludeCopies {
		t.Fatalf("range filter: %+v %v", q, err)
	}
	q, err = parseBrowseQuery(url.Values{"category": {"albums"}, "include_copies": {"1"}})
	if err != nil || !q.IncludeCopies {
		t.Fatalf("copies filter: %+v %v", q, err)
	}
	for _, v := range []url.Values{
		{"page": {"-1"}}, {"page": {"1", "2"}}, {"page_size": {"x"}}, {"offset": {"-1"}}, {"year": {"oops"}}, {"recursive": {"maybe"}},
		{"include_copies": {"maybe"}}, {"include_copies": {"1", "0"}},
		{"year_from": {""}}, {"year_to": {""}}, {"year_from": {"oops"}}, {"year_to": {"1989.5"}},
		{"year_from": {"0"}}, {"year_to": {"0"}}, {"year_from": {"-1"}}, {"year_to": {"-1"}},
		{"year_from": {"10000"}}, {"year_to": {"10000"}}, {"year_from": {"9999999999999999999999999999"}},
		{"year_from": {"1980", "1990"}}, {"year_to": {"1989", "1999"}},
	} {
		if _, err := parseBrowseQuery(v); err == nil {
			t.Fatalf("invalid accepted: %v", v)
		}
	}
}

func TestLibraryBrowseYearRangeValidation(t *testing.T) {
	base := setup(t, "dev")
	for _, endpoint := range []string{"browse", "select"} {
		for _, query := range []string{
			"year_from=1980", "year_to=1989", "year_from=&year_to=1989", "year_from=1980&year_to=",
			"year_from=bad&year_to=1989", "year_from=1980&year_to=1989.5",
			"year_from=0&year_to=9", "year_from=-1&year_to=9", "year_from=1&year_to=0", "year_from=1&year_to=-1",
			"year_from=9990&year_to=10000", "year_from=10000&year_to=10000", "year_from=1990&year_to=1989",
			"year_from=1980&year_to=1989&year=1985", "year_from=1&year_to=9&year=0",
			"year_from=1980&year_from=1990&year_to=1989", "year_from=1980&year_to=1989&year_to=1999",
			"year_from=1&year_to=9999999999999999999999999999",
		} {
			status, body := doJSON(t, "GET", base+"/library/"+endpoint+"?category=albums&"+query, nil)
			if status != http.StatusBadRequest {
				t.Fatalf("%s accepted invalid %s: %d %s", endpoint, query, status, body)
			}
		}
		for _, query := range []string{"year_from=1&year_to=9", "year_from=9999&year_to=9999", "year_from=1&year_to=9999", "year=0", "year=1989"} {
			status, body := doJSON(t, "GET", base+"/library/"+endpoint+"?category=albums&"+query, nil)
			if status != http.StatusOK {
				t.Fatalf("%s rejected valid %s: %d %s", endpoint, query, status, body)
			}
		}
	}
}

func TestLibraryBrowseDecadeRangeContract(t *testing.T) {
	base, _, dir := setupFull(t, "dev")
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB.Exec(`INSERT INTO mounts(id,host,share,target,created_at,kind) VALUES('decades','localhost','Decades','/decades',1,'local')`); err != nil {
		t.Fatal(err)
	}
	years := []int{0, 1, 9, 1979, 1990, 9999}
	for i := 0; i < 27; i++ {
		years = append(years, 1989) // No 1980 or 1985 tracks: searches still find the decade.
	}
	for i, year := range years {
		id := fmt.Sprintf("t%02d", i)
		if _, err := st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,artist,album,year,scanned_at,decodable)
			VALUES(?,'decades',?,?,?,?,?,?,1,1)`, id, "/decades/"+id+".wav", id+".wav", id, "Band", "Album "+id, year); err != nil {
			t.Fatal(err)
		}
	}
	status, body := doJSON(t, "GET", base+"/library/browse?category=years", nil)
	if status != http.StatusOK {
		t.Fatalf("browse decades: %d %s", status, body)
	}
	page := mustJSON(t, body)
	if page["total"] != float64(6) || page["total_tracks"] != float64(33) {
		t.Fatalf("decade totals: %s", body)
	}
	items := page["items"].([]any)
	unknown := items[0].(map[string]any)
	if unknown["kind"] != "year" || unknown["name"] != "未知年份" || unknown["value"] != "0" || unknown["year"] != float64(0) || unknown["year_from"] != nil || unknown["year_to"] != nil {
		t.Fatalf("unknown contract: %+v", unknown)
	}
	decade := items[3].(map[string]any)
	if decade["kind"] != "year" || decade["name"] != "1980–1989" || decade["value"] != "1980–1989" || decade["year_from"] != float64(1980) || decade["year_to"] != float64(1989) || decade["album_count"] != float64(27) {
		t.Fatalf("decade contract: %+v", decade)
	}
	for _, term := range []string{"1980", "1985", "1980-1989", "1980–1989"} {
		query := url.Values{"category": {"years"}, "field": {"year"}, "q": {term}}
		status, body := doJSON(t, "GET", base+"/library/browse?"+query.Encode(), nil)
		if status != http.StatusOK || mustJSON(t, body)["total"] != float64(1) || mustJSON(t, body)["total_tracks"] != float64(27) {
			t.Fatalf("decade search %q: %d %s", term, status, body)
		}
		query.Set("page", "2")
		status, body = doJSON(t, "GET", base+"/library/select?"+query.Encode(), nil)
		if status != http.StatusOK || mustJSON(t, body)["total"] != float64(27) {
			t.Fatalf("decade search selection %q: %d %s", term, status, body)
		}
	}
	query := "category=albums&artist=Band&year_from=1980&year_to=1989&page=2&page_size=24"
	status, body = doJSON(t, "GET", base+"/library/browse?"+query, nil)
	if status != http.StatusOK {
		t.Fatalf("range drilldown: %d %s", status, body)
	}
	page = mustJSON(t, body)
	if page["total"] != float64(27) || page["total_tracks"] != float64(27) || len(page["items"].([]any)) != 3 {
		t.Fatalf("range drilldown pagination: %s", body)
	}
	status, body = doJSON(t, "GET", base+"/library/select?"+query, nil)
	if status != http.StatusOK || mustJSON(t, body)["total"] != float64(27) || len(mustJSON(t, body)["track_ids"].([]any)) != 27 {
		t.Fatalf("range selection across pages: %d %s", status, body)
	}
	for _, filter := range []string{"year=0", "year=1990", "year_from=9999&year_to=9999", "year_from=1980&year_to=1989&artist=Band&album=Album+t06"} {
		status, body := doJSON(t, "GET", base+"/library/select?category=albums&"+filter, nil)
		if status != http.StatusOK || mustJSON(t, body)["total"] != float64(1) {
			t.Fatalf("exact/range filters %s: %d %s", filter, status, body)
		}
	}
}

func TestLocalSourceSettingsContract(t *testing.T) {
	base := setup(t, "dev")
	status, body := doJSON(t, "POST", base+"/mounts", map[string]any{"kind": "local", "path": t.TempDir()})
	if status != 201 {
		t.Fatalf("add local source: %d %s", status, body)
	}
	id := mustJSON(t, body)["id"].(string)
	status, body = doJSON(t, "POST", base+"/mounts/"+id+"/test", nil)
	if status != 200 || mustJSON(t, body)["id"] != id {
		t.Fatalf("test source contract: %d %s", status, body)
	}
	status, body = doJSON(t, "PATCH", base+"/mounts/"+id, map[string]any{"kind": "local", "share": "音乐"})
	if status != 200 || mustJSON(t, body)["share"] != "音乐" {
		t.Fatalf("update source: %d %s", status, body)
	}
}

func TestLibraryBrowseRoutesAndManagementBoundary(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	for _, category := range []string{"artists", "albums", "tracks", "genres", "years", "composers", "folders"} {
		status, body := doJSON(t, "GET", base+"/library/browse?category="+category+"&page_size=24", nil)
		if status != 200 {
			t.Fatalf("%s: %d %s", category, status, body)
		}
		p := mustJSON(t, body)
		if p["items"] == nil || p["total"].(float64) != 0 {
			t.Fatalf("empty page: %s", body)
		}
	}
	for _, path := range []string{"/mounts", "/mounts/test/scan", "/settings/backup", "/settings/restore", "/settings/cleanup", "/license/activate", "/apps", "/nodes/test/commands", "/nodes/restore"} {
		if code := remoteGateCall(t, a, "POST", path, "{}"); code != http.StatusUnauthorized {
			t.Fatalf("unguarded %s: %d", path, code)
		}
	}
	status, body := doJSON(t, "GET", base+"/library/select?category=tracks", nil)
	if status != 200 || mustJSON(t, body)["total"].(float64) != 0 {
		t.Fatalf("select: %d %s", status, body)
	}
}

func TestMountScanOverrideAPIContract(t *testing.T) {
	base := setup(t, "dev")
	status, body := doJSON(t, "POST", base+"/mounts", map[string]any{"kind": "local", "path": t.TempDir(), "auto_scan": 1, "scan_interval_min": 15})
	if status != http.StatusCreated {
		t.Fatalf("add source with a schedule: %d %s", status, body)
	}
	created := mustJSON(t, body)
	id := created["id"].(string)
	if created["auto_scan"] != float64(1) || created["scan_interval_min"] != float64(15) {
		t.Fatalf("schedule not stored on add: %s", body)
	}
	// Both fields are readable on the detail view and the list, including the
	// follow values, because a missing key is not distinguishable from "off".
	status, body = doJSON(t, "GET", base+"/mounts/"+id, nil)
	if status != http.StatusOK {
		t.Fatalf("get source: %d %s", status, body)
	}
	if one := mustJSON(t, body); one["auto_scan"] != float64(1) || one["scan_interval_min"] != float64(15) {
		t.Fatalf("schedule not returned: %s", body)
	}
	status, body = doJSON(t, "GET", base+"/mounts", nil)
	if status != http.StatusOK {
		t.Fatalf("list sources: %d %s", status, body)
	}
	var listed []any
	if err := json.Unmarshal(body, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 {
		t.Fatalf("expected one source: %s", body)
	}
	if first := listed[0].(map[string]any); first["auto_scan"] != float64(1) || first["scan_interval_min"] != float64(15) {
		t.Fatalf("schedule missing from the list: %s", body)
	}
	// PATCH keeps the whole-object contract for every other field while leaving an
	// omitted schedule untouched: renaming the source must not re-enable it.
	status, body = doJSON(t, "PATCH", base+"/mounts/"+id, map[string]any{"kind": "local", "share": "renamed"})
	if status != http.StatusOK {
		t.Fatalf("rename source: %d %s", status, body)
	}
	if one := mustJSON(t, body); one["share"] != "renamed" || one["auto_scan"] != float64(1) || one["scan_interval_min"] != float64(15) {
		t.Fatalf("omitted schedule was reset: %s", body)
	}
	// A source added without saying anything about scanning is scheduled on the default
	// interval: the per-source row is the only entry point, and a new folder that never
	// indexes itself would look like a broken server.
	status, body = doJSON(t, "POST", base+"/mounts", map[string]any{"kind": "local", "path": t.TempDir()})
	if status != http.StatusCreated {
		t.Fatalf("add source without a schedule: %d %s", status, body)
	}
	if fresh := mustJSON(t, body); fresh["auto_scan"] != float64(1) || fresh["scan_interval_min"] != float64(0) {
		t.Fatalf("new source does not default to auto scan on the default interval: %s", body)
	}
	// -1 is still readable and writable for a client that has not caught up, so an old
	// script does not start failing; the boot migration converts such rows.
	status, body = doJSON(t, "PATCH", base+"/mounts/"+id, map[string]any{"kind": "local", "auto_scan": -1, "scan_interval_min": 0})
	if status != http.StatusOK {
		t.Fatalf("store the legacy follow value: %d %s", status, body)
	}
	if one := mustJSON(t, body); one["auto_scan"] != float64(-1) || one["scan_interval_min"] != float64(0) {
		t.Fatalf("legacy value not stored: %s", body)
	}
	// Rejected values reuse the settings dictionary entry, and they must not be written
	// on the way out.
	for _, bad := range []map[string]any{
		{"kind": "local", "auto_scan": 2},
		{"kind": "local", "auto_scan": -2},
		{"kind": "local", "scan_interval_min": -1},
		{"kind": "local", "scan_interval_min": 43201},
	} {
		status, body = doJSON(t, "PATCH", base+"/mounts/"+id, bad)
		one := mustJSON(t, body)
		if status != http.StatusBadRequest || one["code"] != "bad_request" || one["message_code"] != "errors.settings_autoscan_invalid" {
			t.Fatalf("rejected %v with %d %s", bad, status, body)
		}
	}
	status, body = doJSON(t, "POST", base+"/mounts", map[string]any{"kind": "local", "path": t.TempDir(), "auto_scan": 7})
	if status != http.StatusBadRequest || mustJSON(t, body)["message_code"] != "errors.settings_autoscan_invalid" {
		t.Fatalf("add rejected with %d %s", status, body)
	}
	status, body = doJSON(t, "GET", base+"/mounts/"+id, nil)
	if status != http.StatusOK {
		t.Fatalf("get after rejections: %d %s", status, body)
	}
	if one := mustJSON(t, body); one["auto_scan"] != float64(-1) || one["scan_interval_min"] != float64(0) {
		t.Fatalf("rejected request changed the stored schedule: %s", body)
	}
}

func TestLibraryAlbumBulkSelectionContract(t *testing.T) {
	base, _, dir := setupFull(t, "dev")
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB.Exec(`INSERT INTO mounts(id,host,share,target,created_at,kind) VALUES('bulk','localhost','Bulk','/bulk',1,'local')`); err != nil {
		t.Fatal(err)
	}
	seed := func(id, artist, album string, disc, no int, decodable int, dupOf string) {
		if _, err := st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,artist,album,year,scanned_at,decodable,dup_of,disc_number,track_number)
			VALUES(?,'bulk',?,?,?,?,?,2001,1,?,?,?,?)`,
			id, "/bulk/"+id+".flac", id+".flac", "Song "+id, artist, album, decodable, dupOf, disc, no); err != nil {
			t.Fatal(err)
		}
	}
	seed("p1", "Band", "Paris", 1, 1, 1, "")
	seed("p2", "Band", "Paris", 1, 2, 1, "")
	seed("p3", "Band", "Paris", 2, 1, 1, "")
	seed("p4", "Band", "Paris", 1, 4, 0, "") // not decodable
	seed("p5", "Band", "Paris", 1, 5, 1, "p1") // redundant copy
	seed("r1", "Band", "Rome", 1, 1, 1, "")
	seed("r2", "Band", "Rome", 1, 2, 1, "")
	seed("o1", "Other", "Oslo", 1, 1, 1, "")
	// Album keys follow the current filter, not the mounted page.
	status, body := doJSON(t, "GET", base+"/library/album-keys?category=albums&artist=Band", nil)
	if status != http.StatusOK {
		t.Fatalf("album keys: %d %s", status, body)
	}
	page := mustJSON(t, body)
	keys := page["albums"].([]any)
	if page["total"] != float64(2) || len(keys) != 2 {
		t.Fatalf("album keys contract: %s", body)
	}
	if keys[0].(map[string]any)["album"] != "Paris" || keys[1].(map[string]any)["album"] != "Rome" {
		t.Fatalf("album keys order: %s", body)
	}
	if status, body := doJSON(t, "GET", base+"/library/album-keys?category=tracks", nil); status != http.StatusBadRequest {
		t.Fatalf("album keys accepted non-albums category: %d %s", status, body)
	}
	// Expansion returns the whole album: every decodable copy-free track, in disc
	// and track order, not the one representative track the grid tile shows.
	status, body = doJSON(t, "POST", base+"/library/select-albums", map[string]any{"albums": []map[string]any{{"artist": "Band", "album": "Paris"}}})
	if status != http.StatusOK {
		t.Fatalf("select albums: %d %s", status, body)
	}
	replied := mustJSON(t, body)
	if got := fmt.Sprint(replied["track_ids"]); got != "[p1 p2 p3]" {
		t.Fatalf("whole-album expansion: %s", body)
	}
	// Multiple groups merge, unknown groups contribute nothing, and the empty
	// selection answers with an empty list instead of an error.
	status, body = doJSON(t, "POST", base+"/library/select-albums", map[string]any{"albums": []map[string]any{
		{"artist": "Band", "album": "Rome"}, {"artist": "Nobody", "album": "Nowhere"},
	}})
	if status != http.StatusOK {
		t.Fatalf("mixed expansion: %d %s", status, body)
	}
	if got := fmt.Sprint(mustJSON(t, body)["track_ids"]); got != "[r1 r2]" {
		t.Fatalf("mixed expansion ids: %s", body)
	}
	if status, body = doJSON(t, "POST", base+"/library/select-albums", map[string]any{"albums": []map[string]any{}}); status != http.StatusOK || mustJSON(t, body)["total"] != float64(0) {
		t.Fatalf("empty expansion: %d %s", status, body)
	}
	if status, _ := doJSON(t, "POST", base+"/library/select-albums", "not-json-is-a-bare-string"); status != http.StatusBadRequest {
		t.Fatalf("malformed body accepted: %d", status)
	}
}
