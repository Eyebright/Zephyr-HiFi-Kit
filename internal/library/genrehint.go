package library

import (
	"context"
	"database/sql"
	"sort"
	"strings"
	"time"
)

// Genre hints are the derived labels that let a row the library never tagged enter a radio
// candidate pool at all (P2 charter §14). They are never a fact about the file: they say what
// the rows around it are tagged with, so they live beside the library rather than inside it —
// tracks.genre and genre_logical_json stay untouched, and every reader that shows a hint has
// to name its source instead of the genre.
//
// The tiers are measurements, not tunables. §14.1 counted them on the production library:
// artist dominance ≥0.8 covers 7,605 rows, 0.6–0.8 covers 1,872, and below 0.6 the "artist"
// is really a crossover act whose label says nothing about this row (3,375 rows).

const (
	// GenreHintRouteable is the weight at or above which a hint may be named in a "why this
	// track" disclosure. Below it the hint still moves the ranking but must stay silent.
	GenreHintRouteable = 80
	// GenreHintFloor is the weight below which a hint is not emitted at all.
	GenreHintFloor = 60
	// genreHintSingleWeight caps a hint whose group has exactly one tagged sibling. A single
	// tagged file next to an untagged one is a coincidence waiting for a second opinion:
	// dominance is 1.0 by construction, so the cap is the only thing separating it from a
	// pattern. §14.1 counts 753 such rows.
	genreHintSingleWeight = 70
	// GenreHintMax bounds how many hints one row carries. The scorer caps its genre credit at
	// two overlaps already, so a third would move nothing while making the disclosure a list.
	GenreHintMax = 2
)

// Hint sources. The console translates these into "same artist" / "same folder" style
// wording; none of them may be rendered as a genre name.
const (
	HintArtist = "artist"
	HintFolder = "folder"
	HintAlbum  = "album"
	HintCover  = "cover"
)

// HintRow is one library row as the hint pass sees it. Dir is the folder key
// (libraryDir of rel_path) and Cover the artwork content hash, both empty when unknown.
// Counted is false for rows marked as duplicate copies: they feed no entity counter and
// receive no hint either, because nothing in the UI can reach them.
type HintRow struct {
	ID      string
	Artist  string
	Album   string
	Dir     string
	Cover   string
	Genre   string
	Counted bool
}

// GenreHint is one derived label for one row. Weight is the group's dominance in hundredths
// (0–100), already discounted for thin groups, so a reader compares it against
// GenreHintRouteable and GenreHintFloor without recomputing anything.
type GenreHint struct {
	TrackID string `json:"-"`
	Genre   string `json:"genre"`
	Weight  int    `json:"weight"`
	Source  string `json:"source"`
}

// hintValue is one group's genre before it is attached to a row.
type hintValue struct {
	genre  string
	weight int
}

// hintGroup is the tagged population under one key: how many rows carry which genre.
type hintGroup struct {
	tagged int
	counts map[string]int
	names  map[string]string
}

// add records one genre on the current row. Keys fold case so "Pop" and "POP" cannot split a
// group's dominance; the display name keeps the first spelling seen.
func (g *hintGroup) add(canonical string) {
	k := hintKey(canonical)
	g.counts[k]++
	if _, ok := g.names[k]; !ok {
		g.names[k] = canonical
	}
}

// hintGroups keys tagged rows by one grouping rule. One row adds one to the denominator no
// matter how many genres it carries, so dominance reads "how many of this group's files say
// Jazz" and a row tagged "Jazz;Blues" supports both at full strength instead of halving each.
type hintGroups map[string]*hintGroup

func (h hintGroups) add(key string, canonical []string) {
	if key == "" || len(canonical) == 0 {
		return
	}
	g := h[key]
	if g == nil {
		g = &hintGroup{counts: map[string]int{}, names: map[string]string{}}
		h[key] = g
	}
	g.tagged++
	for _, c := range canonical {
		g.add(c)
	}
}

// top returns this group's genres clearing floor, strongest first. A group built on a single
// tagged sibling is capped below the routeable tier whatever its raw dominance says.
func (h hintGroups) top(key string, floor int) []hintValue {
	g := h[key]
	if g == nil || g.tagged == 0 {
		return nil
	}
	listed := make([]hintValue, 0, len(g.counts))
	for k, n := range g.counts {
		w := n * 100 / g.tagged
		if g.tagged == 1 && w > genreHintSingleWeight {
			w = genreHintSingleWeight
		}
		if w < floor {
			continue
		}
		listed = append(listed, hintValue{genre: g.names[k], weight: w})
	}
	// Weight first, name second: two genres tied at one dominance must not order themselves by
	// Go's randomized map iteration.
	sort.Slice(listed, func(i, j int) bool {
		if listed[i].weight != listed[j].weight {
			return listed[i].weight > listed[j].weight
		}
		return listed[i].genre < listed[j].genre
	})
	if len(listed) > GenreHintMax {
		listed = listed[:GenreHintMax]
	}
	return listed
}

// genreHints derives hints for every row the library cannot label. A row is a receiver when
// logicalGenres leaves nothing — that covers both the empty genre and the values that are all
// noise: a QQ group number parses to no genre, and §14.1 counts 5,081 such rows that a
// genre-only narrowing never reaches either.
//
// The first grouping that clears the floor wins on its own. Mixing an artist hint with a
// folder hint on one row would make the disclosure a sentence no reader can check against a
// single fact, and the priority order is the ordering §14.1 measured: artist 12,852 rows,
// folder words 4,046, then folder/album/cover for just 348 more.
func genreHints(rows []HintRow) []GenreHint {
	byArtist := hintGroups{}
	byDir := hintGroups{}
	byAlbum := hintGroups{}
	byCover := hintGroups{}
	receivers := make([]HintRow, 0, len(rows)/2)
	for _, r := range rows {
		if !r.Counted {
			continue
		}
		values := logicalGenres(r.Genre)
		if len(values) == 1 && values[0] == "" {
			receivers = append(receivers, r)
			continue
		}
		byArtist.add(hintKey(r.Artist), values)
		byDir.add(hintKey(r.Dir), values)
		byAlbum.add(hintKey(r.Album), values)
		byCover.add(r.Cover, values)
	}
	out := []GenreHint{}
	for _, r := range receivers {
		for _, kind := range []struct {
			name  string
			key   string
			group hintGroups
		}{
			{HintArtist, hintKey(r.Artist), byArtist},
			{HintFolder, hintKey(r.Dir), byDir},
			{HintAlbum, hintKey(r.Album), byAlbum},
			{HintCover, r.Cover, byCover},
		} {
			if kind.key == "" {
				continue
			}
			hits := kind.group.top(kind.key, GenreHintFloor)
			if len(hits) == 0 {
				continue
			}
			for _, h := range hits {
				out = append(out, GenreHint{TrackID: r.ID, Genre: h.genre, Weight: h.weight, Source: kind.name})
			}
			break
		}
	}
	return out
}

// hintKey normalizes a grouping key. It folds Unicode case, which is wider than SQLite's
// LOWER; the §14.1 sizing was ASCII-only, so a pair of artist spellings differing only in a
// non-ASCII case fold groups together here and the measured counts are the conservative side.
func hintKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// writeGenreHints refreshes the whole hint table from the rows the keys rebuild already holds
// in memory. It rides that pass rather than running as its own job because a hint is a
// statement about a row's *neighbours*: rescoping one artist's tags moves every untagged file
// beside it, so a per-track update would leave the table describing the library as it was
// before the edit. Emptying and refilling in the same transaction is what keeps the disclosure
// honest — a reader either sees the old complete set or the new one.
//
// The table is deliberately not the track row: tracks.genre and track_keys.genre_logical_json
// stay exactly what the tagger wrote, so a scan can rewrite them without fighting a derivation,
// and a reader that wants to show a hint has to say where it came from.
func (s *Service) writeGenreHints(ctx context.Context, tx *sql.Tx, rows []trackKeyRow, marks map[string]string) error {
	hintRows := make([]HintRow, 0, len(rows))
	for _, r := range rows {
		dir := libraryDir(r.relPath)
		if dir != "" {
			// A folder is only the same folder inside one music source; §14.1 grouped by
			// (source_id, rel_dir) for exactly that reason.
			dir = r.sourceID + "\x00" + dir
		}
		hintRows = append(hintRows, HintRow{
			ID: r.id, Artist: r.groupArtist, Album: r.album, Dir: dir, Cover: r.cover,
			Genre: r.genre, Counted: marks[r.id] == "",
		})
	}
	hints := genreHints(hintRows)
	if _, err := tx.ExecContext(ctx, `DELETE FROM track_genre_hint`); err != nil {
		return err
	}
	if len(hints) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO track_genre_hint(track_id,genre,weight,source,derived_at) VALUES(?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := time.Now().Unix()
	for _, h := range hints {
		if _, err := stmt.ExecContext(ctx, h.TrackID, h.Genre, h.Weight, h.Source, now); err != nil {
			return err
		}
	}
	return nil
}
