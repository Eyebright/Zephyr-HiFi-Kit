package api

// One browse page costs the server roughly 640 ms of whole-library aggregation, and
// the console asks for it on every interaction: switch category, turn the page,
// change the sort, go back. Because the store is a single SQLite connection, each of
// those also makes every other request wait behind it. This cache keeps the
// marshalled JSON for a short time, keyed by the request URI plus the library
// generation, so a repeated read costs a map lookup and an ETag comparison instead of
// a query.
//
// Two freshness layers guard it: the generation moves with every write that changes
// what a page shows (scan/metadata rebuilds, favorites, cover fill), and the TTL
// bounds what a hook that was missed can do to an operator's screen. Payloads are
// capped as well, so a client hammering unique queries cannot grow the process.
//
// The HTTP side is the same shape the home page already uses: private freshness with
// a revalidating ETag, never a shared cache.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// libraryCacheTTL is how long a page may be answered from memory when no write
	// bumped the generation.
	libraryCacheTTL = 30 * time.Second
	// libraryCacheMaxBytes caps the payloads kept around; a grid page is a few KB, the
	// largest legal selection is a few hundred.
	libraryCacheMaxBytes = 4 << 20
	// libraryCacheControl is handed to the browser: long enough that paging one step
	// back and forward needs no round trip, short enough that a scan shows up on the
	// next interaction even if the client never revalidated.
	libraryCacheControl = "private, max-age=10"
)

type cachedPage struct {
	body   []byte
	etag   string
	expiry time.Time
}

// pageCache is a TTL map with a byte budget and FIFO eviction. It is deliberately
// dumb: correctness comes from the generation in the key, not from invalidation.
type pageCache struct {
	mu      sync.Mutex
	ttl     time.Duration
	max     int
	entries map[string]cachedPage
	order   []string
	bytes   int
}

func newPageCache(ttl time.Duration, maxBytes int) *pageCache {
	return &pageCache{ttl: ttl, max: maxBytes, entries: map[string]cachedPage{}}
}

func (c *pageCache) lookup(key string) (cachedPage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	page, ok := c.entries[key]
	if !ok {
		return cachedPage{}, false
	}
	if time.Now().After(page.expiry) {
		c.remove(key)
		return cachedPage{}, false
	}
	return page, true
}

func (c *pageCache) store(key string, page cachedPage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(page.body) > c.max {
		return
	}
	if old, ok := c.entries[key]; ok {
		c.bytes -= len(old.body)
		delete(c.entries, key)
		c.reorder(key)
	}
	c.entries[key] = page
	c.order = append(c.order, key)
	c.bytes += len(page.body)
	for c.bytes > c.max && len(c.order) > 0 {
		c.remove(c.order[0])
	}
}

// remove drops one entry from the map and the eviction queue; mu is held.
func (c *pageCache) remove(key string) {
	page, ok := c.entries[key]
	if !ok {
		return
	}
	c.bytes -= len(page.body)
	delete(c.entries, key)
	c.reorder(key)
}

func (c *pageCache) reorder(key string) {
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			return
		}
	}
}

// libraryKey binds a URI to the two generations its payload was read from: the
// content one, so a catalog write makes every cached page unreachable in one step,
// and the play-stats one, so a recorded play surfaces in badges and the history
// list on the next request even though it deliberately left the durable folder
// snapshots and live windows alone.
func (a *API) libraryKey(r *http.Request) string {
	return r.URL.RequestURI() + "|" + strconv.FormatInt(a.lib.LibraryGeneration(), 10) +
		"|" + strconv.FormatInt(a.lib.StatsGeneration(), 10)
}

// serveCachedLibraryJSON runs build() under the page cache: a hit is written straight
// out, an If-None-Match that matches the stored ETag answers 304 without touching
// SQLite at all. Errors are never cached — the builder's failure goes to fail().
func (a *API) serveCachedLibraryJSON(w http.ResponseWriter, r *http.Request, build func() (any, error)) {
	if r.Method != http.MethodGet || a.lib == nil || a.pages == nil {
		v, err := build()
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
		return
	}
	key := a.libraryKey(r)
	if page, ok := a.pages.lookup(key); ok {
		writeCachedPage(w, r, page)
		return
	}
	v, err := build()
	if err != nil {
		fail(w, err)
		return
	}
	body, err := json.Marshal(v)
	if err != nil {
		fail(w, err)
		return
	}
	now := time.Now()
	page := cachedPage{body: body, etag: weakETag(body), expiry: now.Add(a.pages.ttl)}
	a.pages.store(key, page)
	writeCachedPage(w, r, page)
}

func writeCachedPage(w http.ResponseWriter, r *http.Request, page cachedPage) {
	h := w.Header()
	h.Set("Cache-Control", libraryCacheControl)
	h.Set("ETag", page.etag)
	if etagSatisfied(r.Header.Get("If-None-Match"), page.etag) {
		// A conditional repeat is the common case after max-age expires: the browser
		// already has the bytes, and the library never sees the query.
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(page.body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(page.body)
}

// weakETag labels a representation, not a document: the same JSON may leave the
// server gzipped or raw, and the gzip middleware already varies the cache on that.
func weakETag(body []byte) string {
	sum := sha256.Sum256(body)
	return `W/"` + hex.EncodeToString(sum[:8]) + `"`
}

// etagSatisfied reads the conditional header the same way a client writes it: "*" or
// a comma-separated list, weak markers preserved.
func etagSatisfied(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" {
		return false
	}
	if strings.TrimSpace(ifNoneMatch) == "*" {
		return true
	}
	want := strings.TrimPrefix(etag, "W/")
	for _, candidate := range strings.Split(ifNoneMatch, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if strings.TrimPrefix(candidate, "W/") == want {
			return true
		}
	}
	return false
}
