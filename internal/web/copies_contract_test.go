package web

import (
	"regexp"
	"strings"
	"testing"
)

// TestTimestampedCopyContractAgreesAcrossLayers pins the pieces the album page needs
// from every layer at once: the column the mark lives in, the rule that writes it, the
// query flag that asks for it back, the numbers the browse API reports, and the assets
// that read them. A layer that drifts does not throw — it shows a doubled track count
// again, or an album page that silently offers nothing to expand.
func TestTimestampedCopyContractAgreesAcrossLayers(t *testing.T) {
	store := readRepoFile(t, "../store/store.go")
	copies := readRepoFile(t, "../library/copies.go")
	browse := readRepoFile(t, "../library/browse.go")
	keyindex := readRepoFile(t, "../library/keyindex.go")
	handler := readRepoFile(t, "../api/library_browse.go")
	track := readRepoFile(t, "../library/library.go")
	app := readAsset(t, "app.js")
	// 阶段 D2c：曲库浏览屏岛化，绘制引擎从 assets/library-browser.js 迁进
	// frontend/packages/library/browse.js（随 /dist/islands.js 出屏）。
	browser := readRepoFile(t, "../../frontend/packages/library/browse.js")
	features := readAsset(t, "i18n-features.js")

	// The mark is one column, and it is empty for a counted track.
	if !strings.Contains(store, `{"tracks", "dup_of", "TEXT NOT NULL DEFAULT ''"}`) {
		t.Errorf("store.go does not add the tracks.dup_of column: %s", firstLine(store, `"dup_of"`))
	}
	if !strings.Contains(track, `DupOf string `+"`"+`json:"dup_of,omitempty"`+"`") {
		t.Errorf("the track payload no longer carries the mark: %s", firstLine(track, "DupOf string"))
	}
	if !strings.Contains(track, "album_group_kind,dup_of") {
		t.Errorf("tracks.dup_of is not part of the shared column list: %s", firstLine(track, "trackCols"))
	}

	// The rule stays the documented one: a stamp suffix, same folder, same bytes, same
	// title, same source.
	if !strings.Contains(copies, "copyStampLen = 14") {
		t.Errorf("copies.go no longer defines the download-stamp length: %s", firstLine(copies, "copyStampLen"))
	}
	for _, part := range []string{"func copySiblingPath", "func copyMarks", "func (s *Service) MarkTimestampedCopies", "func (s *Service) EnsureCopyMarks"} {
		if !strings.Contains(copies, part) {
			t.Errorf("copies.go is missing %s", part)
		}
	}
	if !strings.Contains(keyindex, "applyCopyMarks(ctx, tx, copies, marks)") {
		t.Errorf("the key rebuild no longer marks copies, so a scan forgets them: %s", firstLine(keyindex, "applyCopyMarks"))
	}

	// Browse hides marked rows unless asked, and reports what it left out.
	for _, pattern := range []string{
		`if !q.IncludeCopies {
		where = append(where, "t.dup_of=''")`,
	} {
		if !strings.Contains(browse, pattern) {
			t.Errorf("browse.go lost a copies/source contract: %s", strings.ReplaceAll(pattern, "\n", " ⏎ "))
		}
	}
	// gofmt aligns struct tags, so the two new fields are matched on their name and tag
	// rather than on their spacing.
	for _, field := range [][2]string{
		{"HiddenCopies", "hidden_copies,omitempty"},
		{"SourceCount", "source_count,omitempty"},
	} {
		matches := regexp.MustCompile(`(?m)^\t`+field[0]+`\s+\S+\s+`+"`json:\""+field[1]+"\"`$").FindAllString(browse, -1)
		if len(matches) != 1 {
			t.Errorf("browse.go declares %s %q %d times, want once", field[0], field[1], len(matches))
		}
	}
	if !strings.Contains(browse, "SELECT COUNT(*) FROM tracks t WHERE t.dup_of<>''") {
		t.Errorf("the album drill no longer counts what it left out: %s", firstLine(browse, "t.dup_of<>''"))
	}
	if !strings.Contains(browse, "COUNT(DISTINCT CASE WHEN id IS NOT NULL THEN source_id END) AS source_count") {
		t.Errorf("album cards no longer count the sources they span: %s", firstLine(browse, "source_count"))
	}
	if !strings.Contains(handler, `v.Has("include_copies")`) || !strings.Contains(handler, `ParseBool(v.Get("include_copies"))`) {
		t.Errorf("the API does not read include_copies as a boolean: %s", firstLine(handler, "include_copies"))
	}

	// The console reads exactly those names, and only asks for copies on request.
	for _, pattern := range []string{`r.hidden_copies`, `q.set("include_copies", "1")`, `t.dup_of`, `data-act="album-copies-toggle"`} {
		if !strings.Contains(app, pattern) {
			t.Errorf("app.js lost its use of %s", pattern)
		}
	}
	if !strings.Contains(browser, "item.source_count > 1") {
		t.Errorf("album cards no longer show the source badge: %s", firstLine(browser, "source_count"))
	}

	// Every phrase the two assets interpolate exists in the features catalog.
	needed := []string{
		"libAlbumSourcesCount", "libAlbumSourcesLead", "libAlbumSourceItem",
		"libCopiesHidden", "libCopiesShown", "libCopiesShow", "libCopiesHide",
		"libCopyBadge", "libCopyTitle",
	}
	mentioned := app + browser
	for _, key := range needed {
		if !strings.Contains(features, key+": [") {
			t.Errorf("i18n-features.js has no %s entry", key)
		}
		if !strings.Contains(mentioned, `"`+key+`"`) {
			t.Errorf("nothing reads the %s entry", key)
		}
	}
}
