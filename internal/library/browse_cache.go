package library

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
)

// browseFlight is one in-flight compute shared by every concurrent request with the
// same key. Waiters read the result fields only after wg.Wait(), which the doer
// orders after the assignment, so no additional synchronisation is needed on them.
type browseFlight struct {
	wg   sync.WaitGroup
	page BrowsePage
	err  error
}

// browseComputeFn is the seam the tests use to count and gate real computations,
// the same way remoteClientFor gates the cloud walk. Production computes directly.
var browseComputeFn = func(s *Service, q BrowseQuery) (BrowsePage, error) { return s.browseCompute(q) }

// Browse returns one server-side page and snapshot-consistent counts. Two layers
// sit in front of the live CTE:
//
//   - In-flight coalescing: concurrent identical requests (the folder page clicked
//     through repeatedly, an album wall hammered by two consoles) share a single
//     computation instead of stacking whole-library aggregation passes onto the
//     one SQLite connection.
//   - A durable snapshot for the unfiltered folder pages: the tree listing is a
//     pure function of the catalog content, and every write that changes it bumps
//     the library generation. The snapshot carries that generation, so it is served
//     only while still current — and because the counter itself is mirrored into
//     server_state, the snapshot is still trusted after a restart, which is what
//     removes the 2-second cold scan the in-memory response cache cannot cover.
//
// Filtered and searched folder queries deliberately stay live: their result set is
// bounded by the search and rarely repeated cold.
func (s *Service) Browse(query BrowseQuery) (BrowsePage, error) {
	q, err := normalizeBrowse(query)
	page := BrowsePage{Category: q.Category, Page: q.Page, PageSize: q.PageSize, Offset: q.Offset, Items: []BrowseItem{}}
	if err != nil {
		return page, err
	}
	gen := s.LibraryGeneration()
	key := browseKey(q)
	if folderCacheable(q) {
		if cached, ok := s.loadBrowseSnapshot(key, gen); ok {
			return cached, nil
		}
	}
	flightKey := key + "\x00g" + strconv.FormatInt(gen, 10)
	s.browseMu.Lock()
	if s.browseFlights == nil {
		s.browseFlights = map[string]*browseFlight{}
	}
	if f, ok := s.browseFlights[flightKey]; ok {
		s.browseMu.Unlock()
		f.wg.Wait()
		return f.page, f.err
	}
	f := &browseFlight{}
	f.wg.Add(1)
	s.browseFlights[flightKey] = f
	s.browseMu.Unlock()

	f.page, f.err = browseComputeFn(s, q)

	s.browseMu.Lock()
	delete(s.browseFlights, flightKey)
	s.browseMu.Unlock()
	f.wg.Done()

	if f.err == nil && folderCacheable(q) {
		s.storeBrowseSnapshot(key, gen, f.page)
	}
	return f.page, f.err
}

// folderCacheable scopes the durable snapshot to exactly the tree-browsing queries:
// category folders with no search term, no initial letter and no metadata filter.
// Sort, direction, paging, recursion depth and source all ride in the key, so every
// folder view that gets computed is persisted for its own shape.
func folderCacheable(q BrowseQuery) bool {
	return q.Category == "folders" && q.Q == "" && q.Initial == "" &&
		q.Artist == nil && q.Album == nil && q.Genre == nil && q.Composer == nil &&
		q.Year == nil && q.YearFrom == nil && q.YearTo == nil &&
		q.Sort != "random"
}

// browseKey is the normalized query in one string. Every field that changes the
// answer participates; the separator cannot appear in normalized values because
// the browse validators reject control characters in path-like inputs.
func browseKey(q BrowseQuery) string {
	ptr := func(v *string) string {
		if v == nil {
			return "\x01n"
		}
		return "\x01v" + *v
	}
	num := func(v *int) string {
		if v == nil {
			return "\x01n"
		}
		return "\x01v" + strconv.Itoa(*v)
	}
	return strings.Join([]string{
		q.Category, q.Field, q.Sort, q.Direction, q.ArtistMode, q.SourceID, q.Directory, q.Seed,
		ptr(q.Artist), ptr(q.Album), ptr(q.Genre), ptr(q.Composer), num(q.Year), num(q.YearFrom), num(q.YearTo),
		strconv.Itoa(q.Page), strconv.Itoa(q.PageSize), strconv.Itoa(q.Offset), strconv.FormatBool(q.Recursive),
	}, "\x00")
}

// loadBrowseSnapshot reads a persisted folder page, and only trusts it while it was
// computed under the generation the caller is serving: any library write since
// then moved the counter, and a row from another boot carries another number.
func (s *Service) loadBrowseSnapshot(key string, gen int64) (BrowsePage, bool) {
	var storedGen int64
	var body string
	err := s.reader().QueryRow(`SELECT gen,body FROM browse_cache WHERE key=?`, key).Scan(&storedGen, &body)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) && !strings.Contains(err.Error(), "no such table") {
			slog.Debug("browse snapshot read failed", "err", err)
		}
		return BrowsePage{}, false
	}
	if storedGen != gen {
		return BrowsePage{}, false
	}
	var page BrowsePage
	// Items nil after unmarshal means a body written by a shape this build cannot
	// read; recomputing is cheaper than reasoning about the difference.
	if err := json.Unmarshal([]byte(body), &page); err != nil || page.Items == nil || page.Category != "folders" {
		return BrowsePage{}, false
	}
	return page, true
}

// storeBrowseSnapshot persists one folder page. The write is best effort: a
// database busy beyond the timeout costs the next cold visit its shortcut, not the
// request. Every write also retires the rows no future read can match — snapshots
// of earlier generations and anything beyond the small working set of views a user
// actually navigates — so the table stays bounded without a janitor.
func (s *Service) storeBrowseSnapshot(key string, gen int64, page BrowsePage) {
	body, err := json.Marshal(page)
	if err != nil {
		return
	}
	if _, err := s.db.Exec(`INSERT INTO browse_cache(key,gen,body,created_at) VALUES(?,?,?,?)
		ON CONFLICT(key) DO UPDATE SET gen=excluded.gen, body=excluded.body, created_at=excluded.created_at`,
		key, gen, string(body), time.Now().Unix()); err != nil {
		slog.Debug("browse snapshot write failed", "err", err)
		return
	}
	if _, err := s.db.Exec(`DELETE FROM browse_cache WHERE gen<>?`, gen); err != nil {
		return
	}
	const browseCacheKeep = 512
	s.db.Exec(`DELETE FROM browse_cache WHERE key NOT IN (SELECT key FROM browse_cache
		ORDER BY created_at DESC, key LIMIT ?)`, browseCacheKeep)
}
