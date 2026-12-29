package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"hifihub/server/internal/library"
)

func parseBrowseQuery(v url.Values) (library.BrowseQuery, error) {
	q := library.BrowseQuery{Category: v.Get("category"), Q: v.Get("q"), Field: v.Get("field"), Sort: v.Get("sort"), Direction: v.Get("direction"), ArtistMode: v.Get("artist_mode"), Initial: v.Get("initial"), SourceID: v.Get("source_id"), Directory: v.Get("directory"), Seed: v.Get("seed")}
	for key, values := range v {
		if len(values) != 1 {
			return q, invalidInput("query_duplicate", fmt.Sprintf("重复的查询参数：%s", key), map[string]any{"field": key})
		}
	}
	for key, dst := range map[string]*int{"page": &q.Page, "page_size": &q.PageSize} {
		if v.Has(key) {
			n, err := strconv.Atoi(v.Get(key))
			if err != nil || n <= 0 {
				return q, invalidInput("positive_integer_required", fmt.Sprintf("%s 必须为正整数", key), map[string]any{"field": key})
			}
			*dst = n
		}
	}
	if v.Has("offset") {
		n, err := strconv.Atoi(v.Get("offset"))
		if err != nil || n < 0 {
			return q, invalidInput("positive_integer_required", "offset 必须为非负整数", map[string]any{"field": "offset"})
		}
		q.Offset = n
	}
	for key, dst := range map[string]**string{"artist": &q.Artist, "album": &q.Album, "genre": &q.Genre, "composer": &q.Composer} {
		if v.Has(key) {
			s := v.Get(key)
			*dst = &s
		}
	}
	if v.Has("year") {
		n, err := strconv.Atoi(v.Get("year"))
		if err != nil || n < 0 || n > 9999 {
			return q, invalidInput("year_invalid", "year 必须为 0..9999（0 表示未知）")
		}
		q.Year = &n
	}
	for key, dst := range map[string]**int{"year_from": &q.YearFrom, "year_to": &q.YearTo} {
		if v.Has(key) {
			n, err := strconv.Atoi(v.Get(key))
			if err != nil || n < 1 || n > 9999 {
				return q, invalidInput("year_range_invalid", fmt.Sprintf("%s 必须为 1..9999", key), map[string]any{"field": key})
			}
			*dst = &n
		}
	}
	// Pairing, ordering and exclusivity are validated by both service methods.
	if v.Has("recursive") {
		b, err := strconv.ParseBool(v.Get("recursive"))
		if err != nil {
			return q, invalidInput("recursive_invalid", "recursive 必须为布尔值")
		}
		q.Recursive = b
	}
	// Copies are hidden from every count by default; include_copies=1 asks the
	// marked timestamped duplicates back so the caller can see what is on disk.
	if v.Has("include_copies") {
		b, err := strconv.ParseBool(v.Get("include_copies"))
		if err != nil {
			return q, invalidInput("include_copies_invalid", "include_copies 必须为布尔值")
		}
		q.IncludeCopies = b
	}
	return q, nil
}

// searchLibrary answers the top-bar global search: three ranked browse pages
// (albums, artists, tracks) in one request, so the dropdown costs a single round
// trip instead of racing per-category browse calls.
func (a *API) searchLibrary(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	v := r.URL.Query()
	for key, values := range v {
		if len(values) != 1 {
			fail(w, invalidInput("query_duplicate", fmt.Sprintf("重复的查询参数：%s", key), map[string]any{"field": key}))
			return
		}
	}
	if library.NormalizeSearchTerm(v.Get("q")) == "" {
		writeErrorCode(w, http.StatusBadRequest, "q_required", "q 不能为空")
		return
	}
	limit := 8
	if s := v.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			writeErrorCode(w, http.StatusBadRequest, "positive_integer_required", "limit 必须为正整数", map[string]any{"field": "limit"})
			return
		}
		limit = n
	}
	// Same short-lived shared cache as browse: keystroke retries land on one compute.
	a.serveCachedLibraryJSON(w, r, func() (any, error) { return a.lib.Search(v.Get("q"), limit) })
}

func (a *API) withLibraryMaintenance(next http.HandlerFunc) http.HandlerFunc {
	return a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.zat == nil {
			next(w, r)
			return
		}
		a.zat.WithLibraryMaintenance(func() { next(w, r) })
	})
}

func (a *API) browseLibrary(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	q, err := parseBrowseQuery(r.URL.Query())
	if err != nil {
		fail(w, err)
		return
	}
	// One page is one whole-library aggregation of a snapshot that rarely moves, so
	// the same URI is answered from cache rather than recomputed on the single
	// SQLite connection.
	a.serveCachedLibraryJSON(w, r, func() (any, error) { return a.lib.Browse(q) })
}

// relatedAlbums serves album suggestions scored by same artist, genre and year.
// An album parameter targets one album; without it every album of the artist is
// answered in one request (artist page strips).
func (a *API) relatedAlbums(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	v, err := favoriteQueryValues(r, "artist", "album", "limit", "pairs")
	if err != nil {
		fail(w, err)
		return
	}
	limit := 6
	if s := v.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			writeErrorCode(w, http.StatusBadRequest, "positive_integer_required", "limit 必须为正整数", map[string]any{"field": "limit"})
			return
		}
		limit = n
	}
	if raw := v.Get("pairs"); raw != "" {
		var pairs []library.AlbumPair
		if err := json.Unmarshal([]byte(raw), &pairs); err != nil || len(pairs) == 0 || len(pairs) > 40 {
			writeErrorCode(w, http.StatusBadRequest, "pairs_invalid", "pairs 必须为 1–40 个 {artist,album} 对象", map[string]any{"field": "pairs"})
			return
		}
		for _, p := range pairs {
			if p.Artist == "" || p.Album == "" || len(p.Artist) > 512 || len(p.Album) > 512 {
				writeErrorCode(w, http.StatusBadRequest, "pairs_invalid", "pairs 必须为 1–40 个 {artist,album} 对象", map[string]any{"field": "pairs"})
				return
			}
		}
		a.serveCachedLibraryJSON(w, r, func() (any, error) {
			groups, err := a.lib.RelatedAlbumsForPairs(pairs, limit)
			if err != nil {
				return nil, err
			}
			return map[string]any{"groups": groups}, nil
		})
		return
	}
	artist := v.Get("artist")
	if artist == "" {
		writeErrorCode(w, http.StatusBadRequest, "artist_required", "artist 不能为空")
		return
	}
	if album := v.Get("album"); album != "" {
		a.serveCachedLibraryJSON(w, r, func() (any, error) {
			items, err := a.lib.RelatedAlbums(artist, album, limit)
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		})
		return
	}
	a.serveCachedLibraryJSON(w, r, func() (any, error) {
		groups, err := a.lib.RelatedAlbumsByArtist(artist, limit)
		if err != nil {
			return nil, err
		}
		return map[string]any{"items": groups}, nil
	})
}

func (a *API) artistIndex(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	mode := r.URL.Query().Get("artist_mode")
	if mode == "" {
		mode = r.URL.Query().Get("mode")
	}
	a.serveCachedLibraryJSON(w, r, func() (any, error) { return a.lib.ArtistIndex(r.Context(), mode) })
}

func (a *API) selectLibraryTracks(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	q, err := parseBrowseQuery(r.URL.Query())
	if err != nil {
		fail(w, err)
		return
	}
	// "Select all" is retried after a rejected attempt more often than it is changed,
	// and a retry must not pay for the aggregation again.
	a.serveCachedLibraryJSON(w, r, func() (any, error) {
		ids, err := a.lib.SelectTracks(q)
		if err != nil {
			return nil, err
		}
		return map[string]any{"track_ids": ids, "total": len(ids)}, nil
	})
}

// libraryAlbumKeys answers the albums grid's "select every filtered album":
// the album group keys, in grid order. Only the albums category has groups to
// name, so anything else is a caller bug rather than an empty result.
func (a *API) libraryAlbumKeys(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	q, err := parseBrowseQuery(r.URL.Query())
	if err != nil {
		fail(w, err)
		return
	}
	if q.Category != "albums" {
		writeErrorCode(w, http.StatusBadRequest, "albums_category_required", "album-keys 仅支持 category=albums")
		return
	}
	a.serveCachedLibraryJSON(w, r, func() (any, error) {
		keys, err := a.lib.SelectAlbumKeys(q)
		if err != nil {
			return nil, err
		}
		return map[string]any{"albums": keys, "total": len(keys)}, nil
	})
}

// selectAlbums expands the album cards the console selected into whole-album
// track ids. It is a POST on purpose: the pair list is request data, not a
// cacheable slice of the catalog.
func (a *API) selectAlbums(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	var req struct {
		Albums     []library.AlbumGroup `json:"albums"`
		ArtistMode string               `json:"artist_mode"`
	}
	defer r.Body.Close()
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "invalid_json", "请求体须为 JSON")
		return
	}
	ids, err := a.lib.SelectAlbumTracks(req.Albums, req.ArtistMode)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"track_ids": ids, "total": len(ids)})
}

// libraryNewAlbums answers the home-page "newly added albums" grid without
// shipping the whole catalog: one aggregated row per album group, newest first.
func (a *API) libraryNewAlbums(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	limit := 200
	if s := r.URL.Query().Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			writeErrorCode(w, http.StatusBadRequest, "positive_integer_required", "limit 必须为正整数", map[string]any{"field": "limit"})
			return
		}
		limit = n
	}
	// The play middleware marks these routes no-store; a few seconds of shared
	// freshness is harmless here (no per-user data) and cheap for the 15s poll. The
	// cached payload below adds the ETag that makes the revalidation free.
	a.serveCachedLibraryJSON(w, r, func() (any, error) { return a.lib.NewAlbums(r.Context(), limit) })
}

// libraryStats serves the four home-page counters from the precomputed rows,
// written by the same rebuild that refreshes track_keys and the artist index.
func (a *API) libraryStats(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	// The folders card reads the per-source counts out of this same flat map, so the
	// settings page asks for it instead of running a folders browse for 2.5 seconds.
	a.serveCachedLibraryJSON(w, r, func() (any, error) { return a.lib.LibraryStats(r.Context()) })
}

func (a *API) patchMount(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	var req library.AddMountRequest
	if err := decode(r, &req); err != nil {
		fail(w, err)
		return
	}
	m, err := a.lib.UpdateMount(r.PathValue("id"), req)
	if err != nil {
		fail(w, err, "source_update_failed")
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (a *API) testMount(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	m, err := a.lib.TestMount(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, err, "source_test_failed")
		return
	}
	writeJSON(w, http.StatusOK, m)
}
