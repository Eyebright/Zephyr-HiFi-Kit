package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"
)

// doCachedGet issues a GET that can carry a conditional header, and hands back the
// response so the caching headers themselves are under test.
func doCachedGet(t *testing.T, url string, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := testClient(url).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, body
}

// TestLibraryBrowseCachingAndConditionalReuse is the Q3 contract: a repeated browse
// answers from the cached payload, a conditional repeat costs no library work at all,
// and a catalog write retires the entry instead of serving the old grid.
func TestLibraryBrowseCachingAndConditionalReuse(t *testing.T) {
	base := setup(t, "dev")
	url := base + "/library/browse?category=albums&page_size=24"
	first, firstBody := doCachedGet(t, url, nil)
	if first.StatusCode != http.StatusOK {
		t.Fatalf("browse: %d %s", first.StatusCode, firstBody)
	}
	if got := first.Header.Get("Cache-Control"); got != libraryCacheControl {
		t.Fatalf("cache-control %q, want %q", got, libraryCacheControl)
	}
	etag := first.Header.Get("ETag")
	if etag == "" {
		t.Fatal("browse response carries no ETag")
	}
	second, secondBody := doCachedGet(t, url, nil)
	if second.StatusCode != http.StatusOK || string(secondBody) != string(firstBody) {
		t.Fatalf("cached repeat: %d %s vs %s", second.StatusCode, secondBody, firstBody)
	}
	if second.Header.Get("ETag") != etag {
		t.Fatalf("cached repeat changed the ETag: %q != %q", second.Header.Get("ETag"), etag)
	}
	notModified, empty := doCachedGet(t, url, map[string]string{"If-None-Match": etag})
	if notModified.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional repeat: %d %s", notModified.StatusCode, empty)
	}
	if len(empty) != 0 {
		t.Fatalf("304 carried a body: %s", empty)
	}
	if got := notModified.Header.Get("ETag"); got != etag {
		t.Fatalf("304 changed the ETag: %q != %q", got, etag)
	}
	if got := notModified.Header.Get("Cache-Control"); got != libraryCacheControl {
		t.Fatalf("304 cache-control %q, want %q", got, libraryCacheControl)
	}
	// A page of the same category is a different payload, never the first page.
	other, otherBody := doCachedGet(t, base+"/library/browse?category=albums&page_size=24&page=2", nil)
	if other.StatusCode != http.StatusOK {
		t.Fatalf("second page: %d %s", other.StatusCode, otherBody)
	}
	var page map[string]any
	if err := json.Unmarshal(otherBody, &page); err != nil {
		t.Fatal(err)
	}
	if v, ok := page["offset"].(float64); !ok || v != 24 {
		t.Fatalf("second page echoed %+v", page)
	}
	// The generation is the invalidation: a write that changes what the library holds
	// makes the next read miss, even inside the TTL. The folders page is the one that
	// visibly grows, so the new source has to appear in the body rather than only in a
	// different ETag.
	folders := base + "/library/browse?category=folders&page_size=96"
	stale, _ := doCachedGet(t, folders, nil)
	if stale.StatusCode != http.StatusOK {
		t.Fatalf("folders page: %d", stale.StatusCode)
	}
	foldersETag := stale.Header.Get("ETag")
	if foldersETag == "" {
		t.Fatal("folders response carries no ETag")
	}
	status, body := doJSON(t, "POST", base+"/mounts", map[string]any{"kind": "local", "path": t.TempDir()})
	if status != http.StatusCreated {
		t.Fatalf("add source: %d %s", status, body)
	}
	newID := mustJSON(t, body)["id"].(string)
	after, afterBody := doCachedGet(t, folders, map[string]string{"If-None-Match": foldersETag})
	if after.StatusCode == http.StatusNotModified {
		t.Fatalf("a catalog write left the cached page reusable: %s", afterBody)
	}
	if after.StatusCode != http.StatusOK || after.Header.Get("ETag") == foldersETag {
		t.Fatalf("after write: %d etag %q", after.StatusCode, after.Header.Get("ETag"))
	}
	if !bytes.Contains(afterBody, []byte(newID)) {
		t.Fatalf("the new source is missing from the refreshed folders page: %s", afterBody)
	}
}

// TestLibraryStatsCarriesSourceCounts pins the shape the folders card reads: the flat
// stats map holds one source_tracks:<id> row per music source.
func TestLibraryStatsCarriesSourceCounts(t *testing.T) {
	base := setup(t, "dev")
	dir := t.TempDir()
	status, body := doJSON(t, "POST", base+"/mounts", map[string]any{"kind": "local", "path": dir})
	if status != http.StatusCreated {
		t.Fatalf("add source: %d %s", status, body)
	}
	id := mustJSON(t, body)["id"].(string)
	resp, statsBody := doCachedGet(t, base+"/library/stats", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stats: %d %s", resp.StatusCode, statsBody)
	}
	var stats map[string]float64
	if err := json.Unmarshal(statsBody, &stats); err != nil {
		t.Fatal(err)
	}
	if _, ok := stats["source_tracks:"+id]; !ok {
		t.Fatalf("stats has no per-source row: %s", statsBody)
	}
	if resp.Header.Get("ETag") == "" {
		t.Fatal("stats response carries no ETag")
	}
	// Removing the source drops its row with the next snapshot rebuild.
	if status, body = doJSON(t, "DELETE", base+"/mounts/"+id, nil); status != http.StatusOK {
		t.Fatalf("remove source: %d %s", status, body)
	}
	_, after := doCachedGet(t, base+"/library/stats", nil)
	var remaining map[string]float64
	if err := json.Unmarshal(after, &remaining); err != nil {
		t.Fatal(err)
	}
	if _, ok := remaining["source_tracks:"+id]; ok {
		t.Fatalf("removed source kept its count: %s", after)
	}
}

func TestPageCacheExpiryAndBudget(t *testing.T) {
	// Three 10-byte payloads against a 20-byte budget: the third write has to push the
	// first one out, and the budget must be measured on the stored bytes.
	c := newPageCache(20*time.Minute, 20)
	c.store("a", cachedPage{body: []byte("1234567890"), etag: `"a"`, expiry: time.Now().Add(time.Hour)})
	if _, ok := c.lookup("a"); !ok {
		t.Fatal("stored entry missed")
	}
	// The byte budget evicts the oldest entry, not the one being written.
	c.store("b", cachedPage{body: []byte("1234567890"), etag: `"b"`, expiry: time.Now().Add(time.Hour)})
	c.store("c", cachedPage{body: []byte("1234567890"), etag: `"c"`, expiry: time.Now().Add(time.Hour)})
	if _, ok := c.lookup("a"); ok {
		t.Fatal("oldest entry survived the budget")
	}
	if _, ok := c.lookup("c"); !ok {
		t.Fatal("newest entry was evicted")
	}
	if c.bytes > 20 {
		t.Fatalf("budget overflow: %d bytes retained", c.bytes)
	}
	// Rewriting a key with a smaller payload releases the difference, otherwise the
	// accounting drifts upward and the budget evicts live pages.
	c.store("c", cachedPage{body: []byte("x"), expiry: time.Now().Add(time.Hour)})
	if c.bytes != 11 {
		t.Fatalf("replacing an entry left %d bytes charged, want 11", c.bytes)
	}
	// A payload bigger than the whole budget is simply not kept.
	c.store("big", cachedPage{body: make([]byte, 80), expiry: time.Now().Add(time.Hour)})
	if _, ok := c.lookup("big"); ok {
		t.Fatal("oversized payload was cached")
	}
	// Expiry is checked on read, so a stale entry never answers.
	expiring := newPageCache(time.Millisecond, 1<<20)
	expiring.store("k", cachedPage{body: []byte("x"), expiry: time.Now().Add(-time.Second)})
	if _, ok := expiring.lookup("k"); ok {
		t.Fatal("expired entry was served")
	}
	if expiring.bytes != 0 {
		t.Fatalf("expired entry left %d bytes charged", expiring.bytes)
	}
}

func TestWeakETagComparison(t *testing.T) {
	etag := weakETag([]byte(`{"a":1}`))
	if etag != weakETag([]byte(`{"a":1}`)) {
		t.Fatal("equal payloads hashed differently")
	}
	if etag == weakETag([]byte(`{"a":2}`)) {
		t.Fatal("different payloads share an ETag")
	}
	for _, header := range []string{etag, "W/" + etag[2:], etag + `, "other"`, "*", "  " + etag} {
		if !etagSatisfied(header, etag) {
			t.Fatalf("If-None-Match %q did not match %q", header, etag)
		}
	}
	for _, header := range []string{"", `"nope"`, etag[:len(etag)-2] + `x"`} {
		if etagSatisfied(header, etag) {
			t.Fatalf("If-None-Match %q matched %q", header, etag)
		}
	}
}
