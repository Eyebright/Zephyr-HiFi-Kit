package library

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"path"
	"strconv"
	"strings"

	"modernc.org/sqlite"

	"hifihub/server/internal/textnorm"
)

// BrowseQuery uses pointers to distinguish no filter from an unknown (empty/0)
// entity. Directory is a slash-separated path relative to SourceID, never an OS
// path. YearFrom/YearTo form an inclusive range and cannot be combined with Year.
// Page is one-based (0 defaults to 1); PageSize defaults to 20 and accepts
// 1..200. Offset, when >0, overrides Page so callers can preserve a position
// while the adaptive page size changes. Seed makes sort=random stable across
// pages: the same seed always replays the same order.
type BrowseQuery struct {
	Category, Q, Field, Sort, Direction, ArtistMode, Initial, SourceID, Directory, Seed string
	Artist, Album, Genre, Composer                                                      *string
	Year, YearFrom, YearTo                                                              *int
	Page, PageSize, Offset                                                              int
	Recursive                                                                           bool
	// IncludeCopies asks back the timestamped duplicates tracks.dup_of marks. Every
	// library count hides them by default, which is the point; the album page opts
	// in when the operator expands "N copies hidden" and wants to see what is there.
	IncludeCopies bool
	// rank prepends the search-hit tiers (prefix > word-start > contains) to the
	// ORDER BY when Q is set. Only Search opts in; library-tab browse keeps the
	// plain column order its tests and views were built on.
	rank bool
}

type BrowsePage struct {
	Category    string `json:"category"`
	Page        int    `json:"page"`
	PageSize    int    `json:"page_size"`
	Offset      int    `json:"offset"`
	Total       int    `json:"total"`
	TotalTracks int    `json:"total_tracks"`
	// HiddenCopies counts the timestamped duplicates this page left out. It rides
	// only on an album drill (artist and album both pinned, copies not requested),
	// so the album page can say where its own number came from instead of letting
	// the operator compare it with the folder by hand.
	HiddenCopies int          `json:"hidden_copies,omitempty"`
	Items        []BrowseItem `json:"items"`
}

// Album identity is (Artist, Value); folder identity is (SourceID, Directory).
// Other entity values may be empty; year 0 is represented by Value "0".
type BrowseItem struct {
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Value      string `json:"value"`
	Artist     string `json:"artist"`
	Album      string `json:"album"`
	Year       int    `json:"year"`
	YearFrom   int    `json:"year_from,omitempty"`
	YearTo     int    `json:"year_to,omitempty"`
	CoverHash  string `json:"cover_hash"`
	Genre      string `json:"genre,omitempty"`
	Favorite   bool   `json:"favorite"`
	TrackCount int    `json:"track_count"`
	AlbumCount int    `json:"album_count"`
	// SourceCount is how many music sources an album group draws from. Two is the
	// short answer to "why does this card list 24 tracks when the folder holds 12":
	// the NAS copy and the cloud copy are one group, and so are two releases that
	// happen to share a title. Zero on rows where the question does not apply.
	SourceCount int    `json:"source_count,omitempty"`
	DurationMS  int64  `json:"duration_ms"`
	PlayCount   int64  `json:"play_count,omitempty"`
	SourceID    string `json:"source_id"`
	Directory   string `json:"directory"`
	Initial     string `json:"initial"`
	Track       *Track `json:"track,omitempty"`
	// SourceKind labels a source row with its protocol (baidu, webdav, smb, ...)
	// so the console can switch cloud sources to live folder browsing.
	SourceKind string `json:"source_kind,omitempty"`
	// Size and MTime (unix seconds) ride only on live-listing rows: an unindexed
	// file has no metadata row, so bytes and timestamps come straight off the
	// directory entry.
	Size  int64 `json:"size,omitempty"`
	MTime int64 `json:"mtime,omitempty"`
}

// Register before any store connection opens. Deterministic SQL functions keep
// old rows sortable without a rescan, materialized keys or client-side paging.
func init() {
	functions := map[string]func(string) string{
		"library_sort":    pinyinKey,
		"library_initial": browseInitial,
		// Same Go functions the track_keys rebuild materializes, so the UDF
		// fallback and the stored column can never disagree.
		"library_values": libraryValues,
		// The normalized genre list. Same rule as above: a row the rebuild has not
		// reached yet must group exactly like its stored genre_logical_json.
		"library_genre_values": logicalGenreValues,
		"library_dir":    libraryDir,
		// Fixed-width hex keeps ORDER BY on the key both stable and total, so a
		// reshuffled page can still be paged without a client-side full sort.
		"library_shuffle": func(s string) string {
			h := uint64(14695981039346656037)
			for i := 0; i < len(s); i++ {
				h ^= uint64(s[i])
				h *= 1099511628211
			}
			// Without this avalanche step the ordering is dominated by the bits the early
			// bytes wrote: ids that share a prefix (path-derived, sequential) sort as a
			// block, so a LIMIT over the lowest keys returns neighbours rather than a
			// spread. The murmur3 finalizer mixes the trailing bytes into the high bits.
			h ^= h >> 33
			h *= 0xff51afd7ed558ccd
			h ^= h >> 33
			h *= 0xc4ceb9fe1a85ec53
			h ^= h >> 33
			return fmt.Sprintf("%016x", h)
		},
	}
	for name, fn := range functions {
		sqlite.MustRegisterDeterministicScalarFunction(name, 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			s, _ := args[0].(string)
			return fn(s), nil
		})
	}
}

// pinyinKey is the sort key the browse views order and initial-group by. The rules
// live in internal/textnorm so the cover filler can use the same romanisation to
// decide whether two Chinese album names are the same record.
func pinyinKey(s string) string { return textnorm.PinyinKey(s) }

func browseInitial(s string) string {
	key := pinyinKey(s)
	if key != "" {
		if key[0] >= 'a' && key[0] <= 'z' {
			return strings.ToUpper(key[:1])
		}
		if key[0] >= '0' && key[0] <= '9' {
			return "0-9"
		}
	}
	return "#"
}

func normalizeBrowse(q BrowseQuery) (BrowseQuery, error) {
	if q.Category == "" {
		q.Category = "tracks"
	}
	switch q.Category {
	case "artists", "albums", "tracks", "genres", "years", "composers", "folders":
	default:
		return q, fmt.Errorf("无效分类")
	}
	if q.ArtistMode == "" {
		q.ArtistMode = "album"
	}
	if q.ArtistMode != "album" && q.ArtistMode != "track" {
		return q, fmt.Errorf("无效艺术家模式")
	}
	if q.Field == "" || q.Field == "name" {
		q.Field = map[string]string{"artists": "artist", "albums": "album", "tracks": "title", "genres": "genre", "years": "year", "composers": "composer", "folders": "path"}[q.Category]
	}
	switch q.Field {
	case "all", "title", "artist", "album", "genre", "composer", "year", "path":
	default:
		return q, fmt.Errorf("无效搜索字段")
	}
	if q.Sort == "" {
		q.Sort = "name"
		if q.Category == "albums" {
			// The album wall is a "what is new" view before it is an index.
			q.Sort = "added"
		}
	}
	switch q.Sort {
	case "name", "year", "added", "duration", "artist", "plays", "random":
	default:
		return q, fmt.Errorf("无效排序字段")
	}
	if q.Direction == "" {
		q.Direction = "asc"
		switch {
		case q.Sort == "plays":
			// Most played first, the only useful reading of a play ranking.
			q.Direction = "desc"
		case q.Category == "albums" && q.Sort == "added":
			q.Direction = "desc"
		}
	}
	if q.Direction != "asc" && q.Direction != "desc" {
		return q, fmt.Errorf("无效排序方向")
	}
	if q.Seed == "" {
		q.Seed = "0"
	}
	if len(q.Seed) > 40 {
		return q, fmt.Errorf("随机种子过长")
	}
	for i := 0; i < len(q.Seed); i++ {
		c := q.Seed[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return q, fmt.Errorf("无效随机种子")
		}
	}
	q.Initial = strings.ToUpper(q.Initial)
	if q.Initial != "" && q.Initial != "#" && q.Initial != "0-9" && !(len(q.Initial) == 1 && q.Initial[0] >= 'A' && q.Initial[0] <= 'Z') {
		return q, fmt.Errorf("无效首字母")
	}
	if q.Page < 0 {
		return q, fmt.Errorf("页码不能为负数")
	}
	if q.Page == 0 {
		q.Page = 1
	}
	if q.PageSize == 0 {
		q.PageSize = 20
	}
	if q.PageSize < 1 || q.PageSize > 200 {
		return q, fmt.Errorf("每页数量必须在 1..200 之间")
	}
	if q.Offset < 0 {
		return q, fmt.Errorf("偏移量不能为负数")
	}
	if q.Offset > 0 {
		q.Page = q.Offset/q.PageSize + 1
	} else {
		if q.Page-1 > int(^uint(0)>>1)/q.PageSize {
			return q, fmt.Errorf("页码过大")
		}
		q.Offset = (q.Page - 1) * q.PageSize
	}
	if q.Year != nil && *q.Year < 0 {
		return q, fmt.Errorf("年份不能为负数")
	}
	if q.YearFrom != nil || q.YearTo != nil {
		if q.YearFrom == nil || q.YearTo == nil {
			return q, fmt.Errorf("year_from 和 year_to 必须同时提供")
		}
		if q.Year != nil {
			return q, fmt.Errorf("年份范围不能与 year 同时使用")
		}
		if *q.YearFrom < 1 || *q.YearTo > 9999 || *q.YearFrom > *q.YearTo {
			return q, fmt.Errorf("年份范围必须为 1..9999，且 year_from 不大于 year_to")
		}
	}
	q.Directory = strings.ReplaceAll(q.Directory, "\\", "/")
	if strings.HasPrefix(q.Directory, "/") || strings.ContainsAny(q.Directory, ":\x00") {
		return q, fmt.Errorf("目录必须为相对路径")
	}
	for _, part := range strings.Split(q.Directory, "/") {
		if part == ".." {
			return q, fmt.Errorf("目录不能越界")
		}
	}
	if q.Directory != "" {
		q.Directory = path.Clean(q.Directory)
		if q.Directory == "." {
			q.Directory = ""
		}
	}
	if q.Directory != "" && q.SourceID == "" {
		return q, fmt.Errorf("目录筛选需要音乐源")
	}
	return q, nil
}

// escapeLike makes s a LIKE wildcard-free literal for patterns built with ESCAPE '\'.
func escapeLike(s string) string {
	return strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(s)
}

func likeLiteral(s string) string {
	return "%" + escapeLike(s) + "%"
}

// albumArtistSQL is the artist an album card groups under. The per-release value
// derived at scan time wins; the fallbacks keep rows grouped before the column
// existed (and backups restored from an older schema) browsing as they did.
const albumArtistSQL = `COALESCE(NULLIF(t.album_group_artist,''),COALESCE(NULLIF(t.album_artist,''),t.artist))`

// browseSQL builds a membership relation (one track per entity), then aggregates
// entirely in SQLite. The same relation drives counts, paging and selection.
func browseSQL(q BrowseQuery, selecting bool) (string, []any) {
	artist := albumArtistSQL
	if q.ArtistMode == "track" {
		artist = "t.artist"
	}
	where := []string{"1=1"}
	args := []any{}
	add := func(expr string, val any) { where = append(where, expr); args = append(args, val) }
	// Filtering copies at the base relation is what makes one number hold everywhere
	// at once: the album grid tile, the album page, the artist and genre counters,
	// the folder listing and a play-all selection all aggregate this relation.
	if !q.IncludeCopies {
		where = append(where, "t.dup_of=''")
	}
	if q.SourceID != "" {
		add("t.source_id=?", q.SourceID)
	}
	if q.Artist != nil {
		add(artist+"=?", *q.Artist)
	}
	if q.Album != nil {
		add("t.album=?", *q.Album)
	}
	if q.Year != nil {
		add("t.year=?", *q.Year)
	}
	if q.YearFrom != nil && q.YearTo != nil {
		add("t.year>=?", *q.YearFrom)
		add("t.year<=?", *q.YearTo)
	}
	// Genre narrows through the normalized list because that is the list the facet
	// page took the value from; composers keep the plain ";" split.
	for _, f := range []struct {
		list  string
		value *string
	}{
		{`COALESCE(k.genre_logical_json,library_genre_values(t.genre))`, q.Genre},
		{`COALESCE(k.composer_json,library_values(t.composer))`, q.Composer},
	} {
		if f.value != nil {
			add(`EXISTS(SELECT 1 FROM json_each(`+f.list+`) WHERE value=?)`, *f.value)
		}
	}
	prefix := q.Directory
	if prefix != "" {
		prefix += "/"
	}
	if q.Directory != "" || (q.Category == "folders" && q.SourceID != "") {
		if q.Recursive || (q.Category == "folders" && !selecting) {
			if prefix != "" {
				where = append(where, `substr(t.rel_path,1,?)=?`)
				args = append(args, len([]rune(prefix)), prefix)
			}
		} else {
			add(`COALESCE(k.rel_dir,library_dir(t.rel_path))=?`, q.Directory)
		}
	}
	sources := q.Category == "folders" && q.SourceID == ""
	// Named categories search whole entities rather than a subset of their tracks.
	// Other fields retain their track-level search semantics.
	entitySearch := (q.Category == "genres" && q.Field == "genre") || (q.Category == "composers" && q.Field == "composer")
	yearSearch := q.Category == "years" && q.Field == "year"
	sourceSearch := sources && (q.Field == "path" || q.Field == "all")
	if q.Q != "" && !entitySearch && !yearSearch && !sourceSearch {
		fields := map[string]string{"title": "t.title", "artist": artist, "album": "t.album", "genre": "t.genre", "composer": "t.composer", "year": "CAST(t.year AS TEXT)", "path": "t.rel_path"}
		cols := []string{fields[q.Field]}
		if q.Field == "all" {
			cols = []string{"t.title", "t.artist", "t.album_artist", "t.album", "t.genre", "t.composer", "CAST(t.year AS TEXT)", "t.rel_path"}
		}
		search := []string{}
		for _, col := range cols {
			search = append(search, col+` LIKE ? ESCAPE '\'`)
			args = append(args, likeLiteral(q.Q))
		}
		where = append(where, "("+strings.Join(search, " OR ")+")")
	}
	// The base relation materializes every UDF site against track_keys: rows the
	// last rebuild never reached keep their exact browse behaviour through the
	// function fallback, they just pay the Go callback for those rows. The
	// group-artist aliases follow the artist mode, matching browse_artist.
	groupSort, groupInit := "k.sort_group,library_sort("+albumArtistSQL+")", "k.initial_group,library_initial("+albumArtistSQL+")"
	if q.ArtistMode == "track" {
		groupSort, groupInit = "k.sort_artist,library_sort(t.artist)", "k.initial_artist,library_initial(t.artist)"
	}
	base := `WITH base AS (SELECT t.*, ` + artist + ` AS browse_artist,` +
		`COALESCE(k.sort_title,library_sort(t.title)) AS sort_title,` +
		`COALESCE(k.initial_title,library_initial(t.title)) AS initial_title,` +
		`COALESCE(k.sort_album,library_sort(t.album)) AS sort_album,` +
		`COALESCE(k.initial_album,library_initial(t.album)) AS initial_album,` +
		`COALESCE(k.sort_artist,library_sort(t.artist)) AS sort_artist,` +
		`COALESCE(k.initial_artist,library_initial(t.artist)) AS initial_artist,` +
		`COALESCE(` + groupSort + `) AS sort_group,` +
		`COALESCE(` + groupInit + `) AS initial_group,` +
		`COALESCE(k.rel_dir,library_dir(t.rel_path)) AS rel_dir,` +
		`COALESCE(k.genre_logical_json,library_genre_values(t.genre)) AS genre_logical_json,` +
		`COALESCE(k.composer_json,library_values(t.composer)) AS composer_json ` +
		`FROM tracks t LEFT JOIN track_keys k ON k.id=t.id WHERE ` + strings.Join(where, " AND ") + `), `
	// kind/name/value/artist/album/mount/directory/track identity are separate from
	// metadata used for aggregation, so unknown and duplicate names remain safe.
	identity := ""
	from := "base b"
	switch q.Category {
	case "artists":
		identity = `'artist',b.browse_artist,b.browse_artist,b.browse_artist,'','','',''`
	case "albums":
		identity = `'album',b.album,b.album,b.browse_artist,b.album,'','',''`
	case "genres", "composers":
		kind, list := "genre", "genre_logical_json"
		if q.Category == "composers" {
			kind, list = "composer", "composer_json"
		}
		identity = `'` + kind + `',v.value,v.value,'','','','',''`
		from += ` JOIN json_each(b.` + list + `) v`
	case "years":
		// Unknown years must remain separate from the 1–9 interval.
		decade := `CAST(MAX(1,b.year/10*10) AS TEXT)||'–'||CAST(b.year/10*10+9 AS TEXT)`
		identity = `'year',CASE WHEN b.year=0 THEN '' ELSE ` + decade + ` END,CASE WHEN b.year=0 THEN '0' ELSE ` + decade + ` END,'','','','',''`
	case "tracks":
		identity = `'track',b.title,b.id,b.artist,b.album,b.source_id,b.rel_dir,b.id`
	case "folders":
		if sources {
			identity = `'source',m.share,m.id,'','',m.id,'',''`
			from = `mounts m LEFT JOIN base b ON b.source_id=m.id`
		} else {
			// substr is character-based, not byte-based (Chinese directories).
			rest := fmt.Sprintf("substr(b.rel_path,%d)", len([]rune(prefix))+1)
			child := `substr(` + rest + `,1,instr(` + rest + `,'/')-1)`
			// Prefix originates in a bound parameter, never interpolated SQL.
			identity = `'folder',` + child + `,?||` + child + `,'','',b.source_id,?||` + child + `,''`
			args = append(args, prefix, prefix)
			from += ` WHERE instr(` + rest + `,'/')>0`
		}
	}
	columns := `kind,name,value,entity_artist,entity_album,entity_mount,entity_dir,track_id`
	// Common metadata columns allow source rows without tracks (zero aggregates).
	// mtime_ns travels along because added_at is a scan stamp, not a per-file one.
	// The key columns ride through raw so members/entities order and group without
	// calling a UDF. source_id rides through for the same reason: the album tile
	// needs to know how many sources its group spans.
	metadata := `b.id,b.cover_hash,b.duration_ms,b.added_at,b.mtime_ns,b.year,b.browse_artist,b.album,b.genre,` +
		`b.sort_title,b.initial_title,b.sort_album,b.initial_album,b.sort_artist,b.initial_artist,b.sort_group,b.initial_group,b.rel_dir,b.genre_logical_json,b.composer_json,b.play_count,b.source_id`
	// SQLite column aliases are declared once on the raw CTE.
	base += `raw(id,cover_hash,duration_ms,added_at,mtime_ns,year,browse_artist,album,genre,` +
		`sort_title,initial_title,sort_album,initial_album,sort_artist,initial_artist,sort_group,initial_group,rel_dir,genre_logical_json,composer_json,play_count,source_id,` + columns + `) AS (`
	raw := `SELECT ` + metadata + `,` + identity + ` FROM ` + from
	if q.Category == "folders" && !sources {
		raw += ` UNION ALL SELECT ` + metadata + `,'track',b.title,b.id,b.artist,b.album,b.source_id,b.rel_dir,b.id FROM base b`
		if !q.Recursive {
			raw += ` WHERE b.rel_dir=?`
			args = append(args, q.Directory)
		}
	}
	memberWhere := []string{"1=1"}
	if q.Q != "" && entitySearch {
		memberWhere = append(memberWhere, `name LIKE ? ESCAPE '\'`)
		args = append(args, likeLiteral(q.Q))
	}
	if q.Q != "" && yearSearch {
		term := strings.TrimSpace(strings.ReplaceAll(q.Q, "-", "–"))
		if parts := strings.Split(term, "–"); len(parts) == 2 {
			term = strings.TrimSpace(parts[0]) + "–" + strings.TrimSpace(parts[1])
		}
		search := `value LIKE ? ESCAPE '\'`
		args = append(args, likeLiteral(term))
		if year, err := strconv.Atoi(term); err == nil && year >= 1 && year <= 9999 {
			// Match every member of the containing decade, not just this year.
			search = `(` + search + ` OR (year>0 AND year/10=?))`
			args = append(args, year/10)
		}
		memberWhere = append(memberWhere, search)
	}
	if q.Q != "" && sourceSearch {
		// Source path/name searches include empty registered sources.
		search := `(name LIKE ? ESCAPE '\' OR value IN (SELECT id FROM mounts WHERE target LIKE ? ESCAPE '\'))`
		args = append(args, likeLiteral(q.Q), likeLiteral(q.Q))
		if q.Field == "all" {
			search = `(` + search + ` OR id IN (SELECT id FROM base WHERE title LIKE ? ESCAPE '\' OR artist LIKE ? ESCAPE '\' OR album_artist LIKE ? ESCAPE '\' OR album LIKE ? ESCAPE '\' OR genre LIKE ? ESCAPE '\' OR composer LIKE ? ESCAPE '\' OR CAST(year AS TEXT) LIKE ? ESCAPE '\' OR rel_path LIKE ? ESCAPE '\'))`
			for i := 0; i < 8; i++ {
				args = append(args, likeLiteral(q.Q))
			}
		}
		memberWhere = append(memberWhere, search)
	}
	if sources && (q.Artist != nil || q.Album != nil || q.Genre != nil || q.Composer != nil || q.Year != nil || q.YearFrom != nil || q.YearTo != nil || (q.Q != "" && !sourceSearch)) {
		memberWhere = append(memberWhere, "id IS NOT NULL")
	}
	if q.Initial != "" {
		// Categories whose entity name is a stored column answer the initial
		// filter from the materialized key; derived names (genres, composers,
		// decades, folder tails) are per-entity and keep the UDF.
		initCol := map[string]string{"tracks": "initial_title", "albums": "initial_album", "artists": "initial_group"}[q.Category]
		if initCol != "" {
			memberWhere = append(memberWhere, initCol+`=?`)
		} else {
			memberWhere = append(memberWhere, `library_initial(name)=?`)
		}
		args = append(args, q.Initial)
	}
	cte := base + raw + `), members AS (SELECT * FROM raw WHERE ` + strings.Join(memberWhere, " AND ") +
		// play_count rides the maintained tracks column into raw, so no history
		// grouping happens per request any more.
		`), entities AS (`
	if q.Category == "tracks" {
		// One track is one entity: grouping would be an identity, so the page
		// orders plain member rows instead of aggregating 30k single-row groups,
		// and sort/initial come straight off the materialized columns.
		cte += `SELECT kind,name,value,entity_artist,entity_album,entity_mount,entity_dir,track_id,
			year,cover_hash,genre,1 AS track_count,1 AS album_count,0 AS source_count,duration_ms,added_at,mtime_ns AS mtime,
			play_count,
			sort_title AS sort_key,initial_title AS initial,sort_artist AS artist_sort
			FROM members)`
	} else {
		sortExpr, initExpr, asortExpr := "library_sort(name)", "library_initial(name)", "library_sort(entity_artist)"
		switch q.Category {
		case "albums":
			sortExpr, initExpr, asortExpr = "COALESCE(MAX(sort_album),library_sort(name))", "COALESCE(MAX(initial_album),library_initial(name))", "COALESCE(MAX(sort_group),library_sort(entity_artist))"
		case "artists":
			sortExpr, initExpr, asortExpr = "COALESCE(MAX(sort_group),library_sort(name))", "COALESCE(MAX(initial_group),library_initial(name))", "COALESCE(MAX(sort_group),library_sort(entity_artist))"
		}
		// source_count is the distinct music sources behind one group: 2 on an album
		// whose NAS and cloud files are listed together, and on a title two different
		// releases share. Rows without a track (an empty source) count as none.
		cte += `SELECT ` + sortExpr + ` AS sort_key,` + initExpr + ` AS initial,` + asortExpr + ` AS artist_sort,
			kind,name,value,entity_artist,entity_album,entity_mount,entity_dir,track_id,
			COALESCE(MAX(year),0) AS year,COALESCE(MAX(NULLIF(cover_hash,'')),'') AS cover_hash,
			COALESCE(MAX(NULLIF(genre,'')),'') AS genre,
			COUNT(id) AS track_count,
			COUNT(DISTINCT CASE WHEN id IS NOT NULL THEN source_id END) AS source_count,
			COUNT(DISTINCT CASE WHEN id IS NOT NULL THEN json_array(browse_artist,album) END) AS album_count,
			COALESCE(SUM(duration_ms),0) AS duration_ms,COALESCE(MAX(added_at),0) AS added_at,
			COALESCE(MAX(mtime_ns),0) AS mtime,
			COALESCE(SUM(play_count),0) AS play_count
			FROM members
			GROUP BY kind,name,value,entity_artist,entity_album,entity_mount,entity_dir,track_id)`
	}
	return cte, args
}

func entityOrder(q BrowseQuery) (string, []any) {
	// The entities CTE carries the resolved pinyin sort key (materialized column
	// where one exists, UDF otherwise), so paging a big grid no longer converts
	// every row's name on each request.
	tiebreak := `sort_key,name,entity_artist,entity_album,entity_mount,entity_dir,kind,value`
	if q.Sort == "added" {
		// A whole scan batch shares one added_at, so the newest file modification
		// time inside the group keeps "newest first" meaningful rather than alphabetical.
		tiebreak = "mtime " + q.Direction + "," + tiebreak
	}
	if q.Sort == "random" {
		// Seeded hash instead of RANDOM(): pages stay disjoint while paging.
		return `library_shuffle(?||'/'||kind||'/'||value||'/'||entity_artist||'/'||entity_album||'/'||entity_mount||'/'||entity_dir),` + tiebreak, []any{q.Seed}
	}
	key := map[string]string{"name": "sort_key", "year": "year", "added": "added_at", "duration": "duration_ms",
		"artist": "artist_sort", "plays": "play_count"}[q.Sort]
	if q.Category == "years" && (q.Sort == "name" || q.Sort == "year") {
		// MAX(year) orders disjoint decades numerically, including short years.
		key = "year"
	}
	order := key + " " + q.Direction + `,` + tiebreak
	if q.rank && q.Q != "" {
		// Search tiering (Navidrome's ordering idea without FTS5): a name that
		// starts with the term answers first, then one where the term opens a word
		// (space or hyphen), then any containing hit; inside a tier the column
		// order above stands. SQLite LIKE folds ASCII case, so the tier matches the
		// same rows the WHERE clause selected.
		esc := escapeLike(q.Q)
		return `CASE WHEN name LIKE ? ESCAPE '\' THEN 0 WHEN name LIKE ? ESCAPE '\' OR name LIKE ? ESCAPE '\' THEN 1 ELSE 2 END,` + order,
			[]any{esc + "%", "% " + esc + "%", "%-" + esc + "%"}
	}
	return order, nil
}

// browseCompute answers one page from the live CTE. Browse is the public entry:
// it coalesces concurrent identical requests and serves the durable folder-page
// snapshots, then delegates here (see browse_cache.go). Only the requested page's
// Track objects are loaded; no full-catalog sort occurs in Go.
func (s *Service) browseCompute(q BrowseQuery) (BrowsePage, error) {
	page := BrowsePage{Category: q.Category, Page: q.Page, PageSize: q.PageSize, Offset: q.Offset, Items: []BrowseItem{}}
	cte, args := browseSQL(q, false)
	tx, err := s.reader().BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	// A whole-library query's entity counts are exactly the precomputed stats;
	// reading them here skips one full aggregation pass over every track. Any
	// filter at all, or a stats snapshot the migration has not filled yet,
	// falls back to counting the live CTE like always.
	counted := false
	if bareBrowse(q) {
		if t, tr, ok, err := statsTotals(tx, q); err != nil {
			return page, err
		} else if ok {
			page.Total, page.TotalTracks, counted = t, tr, true
		}
	}
	if !counted {
		if err := tx.QueryRow(cte+` SELECT (SELECT COUNT(*) FROM entities),(SELECT COUNT(DISTINCT id) FROM members)`, args...).Scan(&page.Total, &page.TotalTracks); err != nil {
			return page, err
		}
	}
	order, orderArgs := entityOrder(q)
	pageArgs := append(append([]any{}, args...), append(orderArgs, q.PageSize, q.Offset)...)
	rows, err := tx.Query(cte+` SELECT kind,name,value,entity_artist,entity_album,year,cover_hash,genre,track_count,album_count,source_count,duration_ms,play_count,entity_mount,entity_dir,initial,track_id,
		CASE
			WHEN kind='album' THEN EXISTS(SELECT 1 FROM favorites f WHERE f.kind='album' AND f.artist=entity_artist AND f.album=entity_album)
			WHEN kind='track' THEN EXISTS(SELECT 1 FROM favorites f WHERE f.kind='track' AND f.track_id=entities.track_id)
			ELSE 0
		END
		FROM entities ORDER BY `+order+` LIMIT ? OFFSET ?`, pageArgs...)
	if err != nil {
		return page, err
	}
	trackIDs := []any{}
	for rows.Next() {
		var item BrowseItem
		var trackID string
		if err := rows.Scan(&item.Kind, &item.Name, &item.Value, &item.Artist, &item.Album, &item.Year, &item.CoverHash, &item.Genre, &item.TrackCount, &item.AlbumCount, &item.SourceCount, &item.DurationMS, &item.PlayCount, &item.SourceID, &item.Directory, &item.Initial, &trackID, &item.Favorite); err != nil {
			rows.Close()
			return page, err
		}
		if item.Kind == "year" && item.Year > 0 {
			item.YearFrom = max(1, item.Year/10*10)
			item.YearTo = item.Year/10*10 + 9
		}
		if item.Name == "" {
			item.Name = map[string]string{"artist": "未知艺术家", "album": "未知专辑", "genre": "未知风格", "composer": "未知作曲家", "year": "未知年份", "track": "未知曲目"}[item.Kind]
		}
		if trackID != "" {
			trackIDs = append(trackIDs, trackID)
		}
		page.Items = append(page.Items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return page, err
	}
	// Source rows carry their protocol kind so the console can enable live folder
	// browsing for cloud sources. Mounts are a handful of rows; one tiny query
	// beats threading a column through every browse category's CTE.
	if q.Category == "folders" && q.SourceID == "" {
		kinds := map[string]string{}
		krows, err := tx.Query(`SELECT id,kind FROM mounts`)
		if err == nil {
			for krows.Next() {
				var id, kind string
				if err := krows.Scan(&id, &kind); err == nil {
					kinds[id] = kind
				}
			}
			krows.Close()
			for i := range page.Items {
				if page.Items[i].Kind == "source" {
					page.Items[i].SourceKind = kinds[page.Items[i].Value]
				}
			}
		}
	}
	if len(trackIDs) > 0 {
		marks := strings.TrimSuffix(strings.Repeat("?,", len(trackIDs)), ",")
		rows, err = tx.Query(`SELECT `+trackCols+` FROM tracks WHERE id IN (`+marks+`)`, trackIDs...)
		if err != nil {
			return page, err
		}
		byID := map[string]*Track{}
		for rows.Next() {
			t, err := scanTrack(rows)
			if err != nil {
				rows.Close()
				return page, err
			}
			byID[t.ID] = &t
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return page, err
		}
		for i := range page.Items {
			if page.Items[i].Kind == "track" {
				page.Items[i].Track = byID[page.Items[i].Value]
			}
		}
	}
	// The album page is where "24 tracks but the folder has 12" gets asked, so it
	// answers it on the wire: source_count rides the cards, and the copies the
	// numbers left out are counted here. Bounded by artist plus album, and only on
	// the drill that shows them, never on a cached folder page.
	if q.Category == "tracks" && q.Artist != nil && q.Album != nil && !q.IncludeCopies {
		artistExpr := albumArtistSQL
		if q.ArtistMode == "track" {
			artistExpr = "t.artist"
		}
		hidden := `SELECT COUNT(*) FROM tracks t WHERE t.dup_of<>'' AND ` + artistExpr + `=? AND t.album=?`
		hiddenArgs := []any{*q.Artist, *q.Album}
		if q.SourceID != "" {
			hidden += ` AND t.source_id=?`
			hiddenArgs = append(hiddenArgs, q.SourceID)
		}
		if err := tx.QueryRow(hidden, hiddenArgs...).Scan(&page.HiddenCopies); err != nil {
			return page, err
		}
	}
	return page, tx.Commit()
}

// trackOrder mirrors entityOrder for the raw track rows a selection plays, so
// "random"/"plays" reorder the queue the same way the grid is ordered.
func trackOrder(q BrowseQuery) (string, []any) {
	tiebreak := `COALESCE(k.sort_title,library_sort(t.title)),t.title,t.artist,t.album,t.source_id,COALESCE(k.rel_dir,library_dir(t.rel_path)),t.id`
	if q.Sort == "added" {
		tiebreak = "t.mtime_ns " + q.Direction + "," + tiebreak
	}
	if q.Sort == "random" {
		return `library_shuffle(?||'/'||t.id),` + tiebreak, []any{q.Seed}
	}
	groupSort := "COALESCE(k.sort_group,library_sort(" + albumArtistSQL + "))"
	if q.ArtistMode == "track" {
		groupSort = "COALESCE(k.sort_artist,library_sort(t.artist))"
	}
	key := map[string]string{"name": "COALESCE(k.sort_title,library_sort(t.title))", "year": "t.year", "added": "t.added_at", "duration": "t.duration_ms",
		"artist": groupSort,
		"plays":  "t.play_count"}[q.Sort]
	return key + " " + q.Direction + "," + tiebreak, nil
}

// selectTrackLimit caps one bulk selection. Past it the console has to narrow the
// filter, and the operator should learn that in milliseconds, not after a full
// aggregation pass.
const selectTrackLimit = 10000

// SelectTracks returns all matching decodable IDs, independent of Page. Category
// controls search/initial semantics, not playability. More than 10000 is an error.
// Folder selection is direct-only unless Recursive is true.
func (s *Service) SelectTracks(query BrowseQuery) ([]string, error) {
	q, err := normalizeBrowse(query)
	if err != nil {
		return nil, err
	}
	// An unfiltered selection is exactly the decodable library, so the overflow can be
	// answered from one indexed count instead of sorting 30k rows to discover it.
	if bareBrowse(q) {
		var n int
		if err := s.reader().QueryRow(`SELECT COUNT(*) FROM tracks WHERE decodable=1 AND dup_of=''`).Scan(&n); err != nil {
			return nil, err
		}
		if n > selectTrackLimit {
			return nil, fmt.Errorf("选择超过10000首曲目，请缩小筛选范围")
		}
	}
	cte, args := browseSQL(q, true)
	order, orderArgs := trackOrder(q)
	rows, err := s.reader().Query(cte+` SELECT t.id FROM tracks t LEFT JOIN track_keys k ON k.id=t.id WHERE t.decodable=1 AND t.id IN (SELECT id FROM members)
		ORDER BY `+order+` LIMIT `+strconv.Itoa(selectTrackLimit+1), append(append([]any{}, args...), orderArgs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
		if len(ids) > selectTrackLimit {
			return nil, fmt.Errorf("选择超过10000首曲目，请缩小筛选范围")
		}
	}
	return ids, rows.Err()
}
