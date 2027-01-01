package library

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// Radio candidate reads for the "随意听" queue filler. The picker runs on every
// top-up, so this stays a narrow-column read: play_count and last_radio_pick_at
// come straight off tracks, and the listening aggregate is one grouped subquery
// bounded to a window rather than a per-request GROUP BY over the whole history
// table (the same reason tracks.play_count was materialised).

const (
	// radioHistoryWindow bounds the play_history aggregate. A play older than this
	// still counts toward play_count, but it no longer holds a track back from being
	// picked.
	radioHistoryWindow = 90 * 24 * time.Hour
	// radioRecentWindow is the burst window: two plays inside it mean the listener
	// is currently on this track, which is what the cooldown strength keys on.
	radioRecentWindow = 48 * time.Hour
	// RadioPoolMax caps how many candidates one top-up reads. The pool is a random
	// slice of the scope, not a ranked list, so the cap bounds the read cost on a
	// large library while still leaving the picker room to expand past its initial
	// window when an artist hits its quota.
	RadioPoolMax = 1200
)

// RadioCandidate is one candidate row with only the fields the scorer reads.
type RadioCandidate struct {
	ID     string `json:"id"`
	Artist string `json:"artist"`
	Album  string `json:"album"`
	Genre  string `json:"genre"`
	// SourceID is carried so the console can offer "only this music source" even when the
	// session adopted a candidate as its seed rather than being handed a track to start from.
	SourceID   string `json:"source_id"`
	DurationMS int    `json:"duration_ms"`
	PlayCount  int    `json:"play_count"`
	Favorited  bool   `json:"favorited"`
	AddedAt    int64  `json:"added_at"`
	// LastPlayed is the newest play inside radioHistoryWindow, 0 when the row has
	// none in the window. It says nothing about older plays, which is the point: an
	// ancient single play should not keep a track unplayable forever.
	LastPlayed int64 `json:"last_played"`
	// LastPicked is when radio last queued this row, which can be newer than any
	// play: a five-track batch stays invisible to play_history until it is heard.
	LastPicked  int64 `json:"last_picked"`
	PlaysRecent int   `json:"plays_recent"`
	PlaysWindow int   `json:"plays_window"`
	Measured    int   `json:"measured"`
	// Hints are the derived labels for a row the library never tagged (see GenreHint). Empty
	// for every row that has a real genre, and for rows the neighbors cannot speak for. A
	// scorer may use them; a disclosure has to name their source, never the genre.
	Hints []GenreHint `json:"hints,omitempty"`
	// Campaigns are the 企划 labels the row's own folder path carries (see campaignRules). Unlike
	// Hints they say nothing about genre and they mark tagged rows too, so a scorer credits them
	// on their own axis and the disclosure says 同企划 rather than naming a style.
	Campaigns []string `json:"campaigns,omitempty"`
}

// RadioScope narrows the pool. Empty fields are unrestricted; the fields that are
// set combine with AND, mirroring how the browse filters behave.
type RadioScope struct {
	SourceID string
	Artist   string
	Album    string
	Genre    string
	// AllowHints widens the genre predicate to derived labels (P2 charter §14.5 mode B): a row
	// whose neighbours are labelled decisively joins a face the listener narrowed by genre.
	// Off by default, because "only this genre" otherwise starts meaning "whatever sits next to
	// this genre" — a widening the disclosure has to say out loud.
	AllowHints bool
}

// RadioCandidates reads a bounded candidate slice ordered by the same
// deterministic shuffle key the browse pages use, so a given seed reproduces the
// same pool. Rows the library hides (timestamped duplicates) and rows that cannot
// be decoded are never offered; play_history is read in full including rows the
// listener hid, because tidying the history surface has never changed the taste
// numbers.
func (s *Service) RadioCandidates(seed string, scope RadioScope, limit int) ([]RadioCandidate, error) {
	if seed == "" {
		seed = "radio"
	}
	if limit <= 0 || limit > RadioPoolMax {
		limit = RadioPoolMax
	}
	now := time.Now().Unix()
	recent := strconv.FormatInt(now-int64(radioRecentWindow.Seconds()), 10)
	window := strconv.FormatInt(now-int64(radioHistoryWindow.Seconds()), 10)
	var sb strings.Builder
	sb.WriteString(`SELECT t.id,` + albumArtistSQL + `,t.album,t.genre,t.duration_ms,t.play_count,t.added_at,
		CASE WHEN EXISTS (SELECT 1 FROM favorites f WHERE f.kind='track' AND f.track_id=t.id) THEN 1 ELSE 0 END,
		COALESCE(p.last_at,0),COALESCE(p.cnt_recent,0),COALESCE(p.cnt_window,0),COALESCE(p.measured,0),
		COALESCE(t.last_radio_pick_at,0),t.source_id,
		(SELECT COALESCE(json_group_array(json_object('genre',genre,'weight',weight,'source',source)),'[]')
			FROM (SELECT genre,weight,source FROM track_genre_hint WHERE track_id=t.id ORDER BY weight DESC,genre)),
		(SELECT COALESCE(json_group_array(campaign),'[]')
			FROM (SELECT campaign FROM track_campaign WHERE track_id=t.id ORDER BY campaign))
	FROM tracks t
	LEFT JOIN (
		SELECT track_id,MAX(started_at) AS last_at,
			SUM(CASE WHEN started_at>=` + recent + ` THEN 1 ELSE 0 END) AS cnt_recent,
			COUNT(*) AS cnt_window,
			SUM(CASE WHEN measured=1 THEN 1 ELSE 0 END) AS measured
		FROM play_history WHERE started_at>=` + window + ` GROUP BY track_id) p ON p.track_id=t.id
	LEFT JOIN track_keys k ON k.id=t.id
	WHERE t.decodable=1 AND t.dup_of='' AND t.duration_ms>0
		AND COALESCE((SELECT m.status FROM mounts m WHERE m.id=t.source_id),'')<>'unmounted'`)
	args := []any{}
	if scope.SourceID != "" {
		sb.WriteString(` AND t.source_id=?`)
		args = append(args, scope.SourceID)
	}
	if scope.Artist != "" {
		sb.WriteString(` AND ` + albumArtistSQL + `=?`)
		args = append(args, scope.Artist)
	}
	if scope.Album != "" {
		sb.WriteString(` AND t.album=?`)
		args = append(args, scope.Album)
	}
	if scope.Genre != "" {
		lower := strings.ToLower(strings.TrimSpace(scope.Genre))
		if scope.AllowHints {
			// Mode B. The hint side admits a row with no label of its own that sits in a group
			// whose dominant genre is this one, decisively enough to rank (§14.1: 7,605
			// routeable rows plus 1,872 ranking-only). The genre arrives twice on purpose: one
			// bound for the name, one for the weight floor.
			sb.WriteString(` AND (EXISTS(SELECT 1 FROM json_each(COALESCE(k.genre_logical_json,library_genre_values(t.genre))) WHERE LOWER(value)=?)
				OR EXISTS(SELECT 1 FROM track_genre_hint h WHERE h.track_id=t.id AND h.weight>=? AND LOWER(h.genre)=?))`)
			args = append(args, lower, GenreHintFloor, lower)
		} else {
			// Membership in the normalized genre values, which is what the browse genre filter
			// does too (same materialized column, same UDF fallback). A substring match reads
			// "Rock" inside "Progressive Rock" as the same genre, so the tier served rows the
			// library files under a different one and the panel's reason disagreed with the pool.
			sb.WriteString(` AND EXISTS(SELECT 1 FROM json_each(COALESCE(k.genre_logical_json,library_genre_values(t.genre))) WHERE LOWER(value)=?)`)
			args = append(args, lower)
		}
	}
	// SQLite's LOWER only folds ASCII, so a non-ASCII genre filter matches on the
	// stored case; the scope is a convenience narrowing, not a correctness gate.
	sb.WriteString(` ORDER BY library_shuffle(?||'/'||t.id),t.id LIMIT ?`)
	args = append(args, seed, limit)

	rows, err := s.reader().Query(sb.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RadioCandidate{}
	for rows.Next() {
		var c RadioCandidate
		var fav, dur int
		var hintJSON, campaignJSON string
		if err := rows.Scan(&c.ID, &c.Artist, &c.Album, &c.Genre, &dur, &c.PlayCount, &c.AddedAt,
			&fav, &c.LastPlayed, &c.PlaysRecent, &c.PlaysWindow, &c.Measured, &c.LastPicked, &c.SourceID,
			&hintJSON, &campaignJSON); err != nil {
			return nil, err
		}
		c.DurationMS, c.Favorited = dur, fav == 1
		if hintJSON != "" && hintJSON != "[]" {
			if err := json.Unmarshal([]byte(hintJSON), &c.Hints); err != nil {
				return nil, err
			}
			for i := range c.Hints {
				c.Hints[i].TrackID = c.ID
			}
		}
		if campaignJSON != "" && campaignJSON != "[]" {
			if err := json.Unmarshal([]byte(campaignJSON), &c.Campaigns); err != nil {
				return nil, err
			}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MarkRadioPicks records that radio queued these rows, so the next top-up sees
// them as recently served even though nothing has been played yet. One batched
// write on the writer connection, issued after the queue row is saved: a failure
// here costs at most one repeated pick, so callers treat it as advisory.
func (s *Service) MarkRadioPicks(ids []string, at int64) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, at)
	for _, id := range ids {
		args = append(args, id)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	_, err := s.db.Exec(`UPDATE tracks SET last_radio_pick_at=? WHERE id IN (`+placeholders+`)`, args...)
	return err
}

// RadioAlbumTrack is one member row of a whole-album expansion: the id the queue
// would take, the length the card sums into its total, and the cover the first
// tagged row carries.
type RadioAlbumTrack struct {
	ID         string `json:"id"`
	DurationMS int    `json:"duration_ms"`
	CoverHash  string `json:"cover_hash,omitempty"`
}

// RadioAlbumBatch is one album expanded for the album-granular radio draft: the
// same decodable, copy-free membership and ordering the album drill shows, so a
// whole-album push queues exactly what the card claims to hold.
type RadioAlbumBatch struct {
	Artist string            `json:"artist"`
	Album  string            `json:"album"`
	Tracks []RadioAlbumTrack `json:"tracks"`
}

// radioAlbumTrackLimit caps one expansion. No real release exceeds it; the number
// only exists so a corrupt album tag cannot stream the whole table into a draft.
const radioAlbumTrackLimit = 400

func (s *Service) RadioAlbumBatch(artist, album string) (RadioAlbumBatch, error) {
	rows, err := s.reader().Query(`SELECT t.id,t.duration_ms,t.cover_hash FROM tracks t
		LEFT JOIN track_keys k ON k.id=t.id
		WHERE t.decodable=1 AND t.dup_of='' AND t.album=? AND `+albumArtistSQL+`=?
		ORDER BY COALESCE(t.disc_number,0),COALESCE(t.track_number,0),COALESCE(k.sort_title,library_sort(t.title)),t.title,t.id
		LIMIT `+strconv.Itoa(radioAlbumTrackLimit), album, artist)
	if err != nil {
		return RadioAlbumBatch{}, err
	}
	defer rows.Close()
	b := RadioAlbumBatch{Artist: artist, Album: album, Tracks: []RadioAlbumTrack{}}
	for rows.Next() {
		var t RadioAlbumTrack
		if err := rows.Scan(&t.ID, &t.DurationMS, &t.CoverHash); err != nil {
			return RadioAlbumBatch{}, err
		}
		b.Tracks = append(b.Tracks, t)
	}
	return b, rows.Err()
}

// RadioGenres normalizes a multi-valued genre string with the same rules the browse
// keys use, so the radio overlap score agrees with what the library shows: two rows
// tagged "POP" and "Pop" share a genre credit, and a row tagged with a QQ group
// number shares none.
func RadioGenres(s string) []string { return logicalGenres(s) }
