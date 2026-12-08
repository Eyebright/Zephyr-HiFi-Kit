package coverart

import (
	"context"
	"net/url"
	"strconv"
	"strings"
)

// SearchLimit is how many releases one query asks for. MusicBrainz scores its own
// matches, but the score ignores the library's year and track count, so the filler
// re-ranks a handful locally; five is enough to do that without paying for a page.
const SearchLimit = 5

// MusicBrainz answers the question "which release is this album". Its search index is
// free text, so a hit is only a candidate: the caller compares names and counts again
// before it believes it.
type MusicBrainz struct {
	*client
}

// NewMusicBrainz builds a client that never sends two queries inside 1050ms, whatever
// the environment asks for. MusicBrainz rate-limits an application that exceeds one
// request per second by answering 503, and it asks callers to spread scheduled work
// instead of waking on the hour.
func NewMusicBrainz(o Options) *MusicBrainz {
	return &MusicBrainz{client: newClient(o, MusicBrainzBase, MusicBrainzMinGap, DefaultMBTimeout, MBBodyLimit)}
}

// AlbumQuery is one "find this album" request. Empty fields are simply left out of the
// Lucene query; an album tag with no artist tag is still worth one search.
type AlbumQuery struct {
	Album  string
	Artist string
}

// Release is the release metadata the cover filler scores against the library. Field
// names follow MusicBrainz's own vocabulary: a "release" is what a listener calls an
// album, and a "release group" is the set of pressings of that album.
type Release struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Score          int    `json:"score"`
	Status         string `json:"status"`
	Date           string `json:"date"`
	Disambiguation string `json:"disambiguation"`
	ArtistCredit   []struct {
		Name   string `json:"name"`
		Artist struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"artist"`
	} `json:"artist-credit"`
	ReleaseGroup *struct {
		ID             string   `json:"id"`
		Title          string   `json:"title"`
		PrimaryType    string   `json:"primary-type"`
		SecondaryTypes []string `json:"secondary-types"`
	} `json:"release-group"`
	TrackCount int `json:"track-count"`
	Media      []struct {
		Position   int `json:"position"`
		TrackCount int `json:"track-count"`
	} `json:"media"`
}

// Artist flattens the artist-credit list into the one string a library tag holds.
func (r Release) Artist() string {
	parts := make([]string, 0, len(r.ArtistCredit))
	for _, c := range r.ArtistCredit {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			name = strings.TrimSpace(c.Artist.Name)
		}
		if name != "" {
			parts = append(parts, name)
		}
	}
	return strings.Join(parts, ", ")
}

// Year is the release year, or 0 when the release carries no usable date. A partial
// date ("1975") and a full one ("1975-11-21") both read.
func (r Release) Year() int {
	if len(r.Date) < 4 {
		return 0
	}
	y, err := strconv.Atoi(r.Date[:4])
	if err != nil || y < 1000 {
		return 0
	}
	return y
}

// TotalTracks is the release's track count. MusicBrainz reports it at the release level
// for a search hit; a lookup only lists the media, so the sum is the fallback.
func (r Release) TotalTracks() int {
	if r.TrackCount > 0 {
		return r.TrackCount
	}
	total := 0
	for _, m := range r.Media {
		total += m.TrackCount
	}
	return total
}

// PrimaryType is the release group's type ("Album", "Single"), empty when the group was
// not requested.
func (r Release) PrimaryType() string {
	if r.ReleaseGroup == nil {
		return ""
	}
	return r.ReleaseGroup.PrimaryType
}

// ReleaseGroupID is the identifier the Cover Art Archive's release-group endpoints need.
// It is never derivable from the release ID, which is why the search asks for it.
func (r Release) ReleaseGroupID() string {
	if r.ReleaseGroup == nil {
		return ""
	}
	return r.ReleaseGroup.ID
}

// SearchReleases is GET /ws/2/release?query=… — the name search the filler falls back to
// when the tags carry no identifier.
func (c *MusicBrainz) SearchReleases(ctx context.Context, q AlbumQuery) ([]Release, error) {
	query := releaseQuery(q)
	if query == "" {
		return nil, ErrNotFound
	}
	params := url.Values{
		"query": {query},
		"limit": {strconv.Itoa(SearchLimit)},
		"inc":   {"release-groups"},
		"fmt":   {"json"},
	}
	var out struct {
		Releases []Release `json:"releases"`
	}
	if err := c.getJSON(ctx, "/ws/2/release", params, &out); err != nil {
		return nil, err
	}
	if len(out.Releases) == 0 {
		return nil, ErrNotFound
	}
	return out.Releases, nil
}

// ReleasesForRecording is the browse form of the same endpoint: releases that physically
// contain one recording. A library tagged by Picard usually carries the recording ID in
// ID3's UFID frame and no album ID at all, and this turns that into an exact list rather
// than a name guess.
func (c *MusicBrainz) ReleasesForRecording(ctx context.Context, recordingID string) ([]Release, error) {
	if !ValidMBID(recordingID) {
		return nil, ErrNotFound
	}
	params := url.Values{
		"recording": {recordingID},
		"limit":     {strconv.Itoa(SearchLimit)},
		"inc":       {"release-groups"},
		"fmt":       {"json"},
	}
	var out struct {
		Releases []Release `json:"releases"`
	}
	if err := c.getJSON(ctx, "/ws/2/release", params, &out); err != nil {
		return nil, err
	}
	if len(out.Releases) == 0 {
		return nil, ErrNotFound
	}
	return out.Releases, nil
}

// GetRelease is one lookup by identifier, used when the tags carry a release ID but no
// release-group ID and the archive has nothing for the release itself.
func (c *MusicBrainz) GetRelease(ctx context.Context, mbid string) (Release, error) {
	if !ValidMBID(mbid) {
		return Release{}, ErrNotFound
	}
	var r Release
	path := "/ws/2/release/" + mbid
	if err := c.getJSON(ctx, path, url.Values{"inc": {"release-groups"}, "fmt": {"json"}}, &r); err != nil {
		return Release{}, err
	}
	if !ValidMBID(r.ID) {
		return Release{}, ErrNotFound
	}
	return r, nil
}

// releaseQuery builds the Lucene string. Quoting each value keeps a title with AND,
// brackets or a colon in it from being parsed as syntax; the quoting rules are the
// service's own, so a backslash or a quote in a tag is escaped rather than dropped.
func releaseQuery(q AlbumQuery) string {
	parts := make([]string, 0, 2)
	if v := strings.TrimSpace(q.Album); v != "" {
		parts = append(parts, "release:"+quoteLucene(v))
	}
	if v := strings.TrimSpace(q.Artist); v != "" {
		parts = append(parts, "artist:"+quoteLucene(v))
	}
	return strings.Join(parts, " AND ")
}

func quoteLucene(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// ValidMBID reports whether s is a canonical MusicBrainz identifier. The service answers
// a malformed one with a 400 that looks like a server fault, so the check keeps a bad tag
// from being read as an outage.
func ValidMBID(s string) bool {
	v := strings.ToLower(strings.Trim(strings.TrimSpace(s), "{}"))
	if len(v) != 36 {
		return false
	}
	for i, r := range v {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if r != '-' {
				return false
			}
		case (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f'):
		default:
			return false
		}
	}
	return true
}
