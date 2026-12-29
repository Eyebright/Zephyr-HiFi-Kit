package library

import (
	"fmt"
	"strings"
	"sync"
)

// SearchBundle is the top-bar global search answer: three ranked browse pages,
// each carrying its own total so the console can label a group "Albums · 12" and
// only offer "see all" when a page cannot show everything.
type SearchBundle struct {
	Query   string     `json:"query"`
	Limit   int        `json:"limit"`
	Albums  BrowsePage `json:"albums"`
	Artists BrowsePage `json:"artists"`
	Tracks  BrowsePage `json:"tracks"`
}

// NormalizeSearchTerm trims the term and drops Navidrome-style trailing wildcards
// a user pastes from other apps, so "abbey*" searches like "abbey".
func NormalizeSearchTerm(q string) string {
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(q), "*"))
}

// Search fans the term out over albums, artists and tracks in one request. Each
// group reuses Browse (so in-flight coalescing and the single-connection discipline
// come for free) with the hit-tier ordering on: prefix beats word-start beats
// contains, alphabetical inside a tier. Tracks match any metadata field, the way
// typing an artist name should surface their songs even when no title repeats it;
// albums and artists match their own name.
func (s *Service) Search(raw string, limit int) (SearchBundle, error) {
	q := NormalizeSearchTerm(raw)
	if q == "" {
		return SearchBundle{}, fmt.Errorf("搜索词不能为空")
	}
	if limit <= 0 {
		limit = 8
	}
	if limit > 50 {
		limit = 50
	}
	queries := []BrowseQuery{
		{Category: "albums", Q: q, Sort: "name", PageSize: limit, rank: true},
		{Category: "artists", Q: q, PageSize: limit, rank: true},
		{Category: "tracks", Q: q, Field: "all", PageSize: limit, rank: true},
	}
	bundle := SearchBundle{Query: q, Limit: limit}
	pages := make([]BrowsePage, len(queries))
	errs := make([]error, len(queries))
	var wg sync.WaitGroup
	for i, query := range queries {
		wg.Add(1)
		go func(i int, query BrowseQuery) {
			defer wg.Done()
			pages[i], errs[i] = s.Browse(query)
		}(i, query)
	}
	wg.Wait()
	// One failed group fails the bundle: a half-filled dropdown reads like the
	// library lost records, and the console retries the whole term anyway.
	for _, err := range errs {
		if err != nil {
			return bundle, err
		}
	}
	bundle.Albums, bundle.Artists, bundle.Tracks = pages[0], pages[1], pages[2]
	return bundle, nil
}
