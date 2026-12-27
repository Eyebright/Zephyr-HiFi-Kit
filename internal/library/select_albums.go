package library

import (
	"fmt"
	"strconv"
	"strings"
)

// AlbumGroup identifies one album card in the albums grid: the group artist plus
// the album title, the same pair the album drill queries with.
type AlbumGroup struct {
	Artist string `json:"artist"`
	Album  string `json:"album"`
}

// albumKeyLimit caps the group keys one "select every filtered album" may
// gather, and albumGroupLimit caps the pairs one bulk expansion accepts. Both
// sit far above any real grid page so the operator only meets them after
// narrowing a filter is unavoidable.
const (
	albumKeyLimit   = 5000
	albumGroupLimit = 2000
)

// SelectAlbumKeys answers the albums grid's whole-filter selection: every album
// group matching the query, in grid order, independent of paging. Category is
// forced to albums because the entity grouping is what defines a group.
func (s *Service) SelectAlbumKeys(query BrowseQuery) ([]AlbumGroup, error) {
	q, err := normalizeBrowse(query)
	if err != nil {
		return nil, err
	}
	q.Category = "albums"
	cte, args := browseSQL(q, true)
	order, orderArgs := entityOrder(q)
	rows, err := s.reader().Query(cte+` SELECT entity_artist, entity_album FROM entities ORDER BY `+order+` LIMIT `+strconv.Itoa(albumKeyLimit),
		append(append([]any{}, args...), orderArgs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []AlbumGroup{}
	for rows.Next() {
		var g AlbumGroup
		if err := rows.Scan(&g.Artist, &g.Album); err != nil {
			return nil, err
		}
		keys = append(keys, g)
	}
	return keys, rows.Err()
}

// SelectAlbumTracks expands whole albums into their decodable, copy-free track
// ids. The pair matching uses the same group-artist expression the grid grouped
// on, so a card always expands to the tracks its drill page shows.
func (s *Service) SelectAlbumTracks(groups []AlbumGroup, artistMode string) ([]string, error) {
	if len(groups) == 0 {
		return []string{}, nil
	}
	if len(groups) > albumGroupLimit {
		return nil, fmt.Errorf("一次最多选择 %d 张专辑，请缩小筛选范围", albumGroupLimit)
	}
	artist := albumArtistSQL
	if artistMode == "track" {
		artist = "t.artist"
	}
	conds := make([]string, 0, len(groups))
	args := make([]any, 0, len(groups)*2)
	for _, g := range groups {
		conds = append(conds, `(`+artist+`=? AND t.album=?)`)
		args = append(args, g.Artist, g.Album)
	}
	order := artist + `,t.album,COALESCE(t.disc_number,0),COALESCE(t.track_number,0),COALESCE(k.sort_title,library_sort(t.title)),t.title,t.id`
	rows, err := s.reader().Query(`SELECT t.id FROM tracks t LEFT JOIN track_keys k ON k.id=t.id
		WHERE t.decodable=1 AND t.dup_of='' AND (`+strings.Join(conds, " OR ")+`)
		ORDER BY `+order+` LIMIT `+strconv.Itoa(selectTrackLimit+1), args...)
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
