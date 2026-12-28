package web

import (
	"regexp"
	"strings"
	"testing"
)

// The phrases the exclusion feature authors: the editor in the per-source scan row, its
// confirmation, and the count the source card adds to its last-scan summary. Same contract as
// the scan row itself — the settings console keys its dictionary on the authored Chinese
// literal, so a literal that drifts from the catalog entry silently ships simplified Chinese
// to every locale.
var ignoreDirsStrings = []string{
	"忽略目录（每行一个）",
	"路径相对于该音乐源的根目录；只填文件夹名则在任意层级生效。被忽略的目录不建立索引，已有索引行会在下次更新扫描时清理，盘上文件与收藏、播放记录不受影响。",
	"忽略目录已保存：下次更新扫描时清理这些目录的索引行，盘上文件与收藏、播放记录不受影响。",
	" · 排除 {ignored}",
}

// TestIgnoreDirsContractAgreesAcrossLayers pins the directory exclusion list end to end: the
// column, the matcher, the read/write path, both walks' treatment of an excluded folder, the
// error code and its translation, and the settings row that edits it. Each layer fails
// quietly on its own — a missing column makes PATCH answer 400, a walk that forgets the list
// re-indexes the archive every scan, an unregistered error code shows the user a bare
// fallback — so the contract is checked in one place instead of per layer.
func TestIgnoreDirsContractAgreesAcrossLayers(t *testing.T) {
	store := readRepoFile(t, "../store/store.go")
	ignore := readRepoFile(t, "../library/ignore.go")
	library := readRepoFile(t, "../library/library.go")
	remote := readRepoFile(t, "../library/scan_remote.go")
	sources := readRepoFile(t, "../library/sources.go")
	maintenance := readRepoFile(t, "../library/maintenance.go")
	api := readRepoFile(t, "../api/api.go")
	settings, settingsDuplicates := loadCatalog(t, []string{"i18n-settings.js", "i18n-settings-admin.js"}, 2, 100, true)
	errorEntries, _ := loadCatalog(t, []string{"i18n-errors.js"}, 3, 40, false)
	code := readAsset(t, "settings.js")
	css := readAsset(t, "settings.css")

	// One column, added to the same additive migration list as the scan columns, with a
	// default that means "index everything" for every source written before this existed.
	if !strings.Contains(store, `{"mounts", "ignore_dirs", "TEXT NOT NULL DEFAULT ''"}`) {
		t.Errorf("store.go does not add the mounts.ignore_dirs column: %s", firstLine(store, `"ignore_dirs"`))
	}
	for _, shared := range []string{
		// The list is carried by the single column list every source read uses, and by
		// both statements that write a source, so no path can store it and forget it.
		"scan_interval_min,ignore_dirs,base_url",
		"scan_interval_min=?,ignore_dirs=?,base_url=?",
		// An omitted field stays distinguishable from an empty list through the pointer,
		// because "stop ignoring anything" is a real request and "rename the source" is not.
		`IgnoreDirs *string ` + "`json:\"ignore_dirs,omitempty\"`",
		// The read and the write both place the column between the same two neighbours,
		// so a reordered scan target cannot silently feed the interval into the list.
		"&m.ScanIntervalMin, &m.IgnoreDirs, &m.BaseURL",
		"m.AutoScan, m.ScanIntervalMin, m.IgnoreDirs,",
		// The exclusion count is reported apart from Removed on purpose, and omitted when
		// zero so the stored scan_result JSON of every untouched source is unchanged.
		"Ignored int `json:\"ignored,omitempty\"`",
	} {
		if !strings.Contains(library, shared) {
			t.Errorf("library.go lost the exclusion list contract %q", shared)
		}
	}
	// Every source read decodes the column into the struct, and re-adding an existing
	// source says nothing about exclusions, so the stored list survives.
	if !regexp.MustCompile(`(?m)^\tIgnoreDirs\s+string\s+` + "`json:\"ignore_dirs\"`$").MatchString(library) {
		t.Errorf("Source no longer exposes the list as a plain string: %s", firstLine(library, "IgnoreDirs string"))
	}
	if !regexp.MustCompile(`(?s)if req\.IgnoreDirs == nil \{\s*m\.IgnoreDirs = old\.IgnoreDirs`).MatchString(library) {
		t.Errorf("library.go no longer keeps the stored list when a source is re-added: %s", firstLine(library, "req.IgnoreDirs == nil"))
	}

	// The matcher is the only place the list is interpreted, and its rules are the ones the
	// hint text promises: relative paths, a bare name at any depth, case-insensitive.
	for _, part := range []string{
		"var ErrIgnoreDirs = errors.New(",
		"func NormalizeIgnoreDirs(raw string) (string, error)",
		"func parseIgnoreDirs(raw string) ignoreDirs",
		"func (g ignoreDirs) empty() bool",
		"func (g ignoreDirs) dir(rel string) bool",
		"func (g ignoreDirs) file(rel string) bool",
		"MaxIgnoreEntries",
	} {
		if !strings.Contains(ignore, part) {
			t.Errorf("ignore.go is missing %s", part)
		}
	}
	if !strings.Contains(sources, "list, err := NormalizeIgnoreDirs(*req.IgnoreDirs)") {
		t.Errorf("sources.go writes the list without normalizing it: %s", firstLine(sources, "NormalizeIgnoreDirs"))
	}
	if !regexp.MustCompile(`(?s)if req\.IgnoreDirs == nil \{\s*req\.IgnoreDirs = strRef\(old\.IgnoreDirs\)`).MatchString(sources) {
		t.Errorf("UpdateMount no longer keeps the stored list when the field is omitted: %s", firstLine(sources, "req.IgnoreDirs == nil"))
	}
	for _, carry := range []string{"remote.IgnoreDirs = m.IgnoreDirs", "bm.IgnoreDirs = m.IgnoreDirs"} {
		if !strings.Contains(sources, carry) {
			t.Errorf("sources.go does not hand the list to the scanner: %s", carry)
		}
	}

	// Both walks skip, count and prune the same way. The local walk also refuses to descend.
	for _, walk := range []struct{ name, src string }{{"local", library}, {"remote", remote}} {
		for _, step := range []string{
			"ign := parseIgnoreDirs(m.IgnoreDirs)",
			"excluded := map[string]Track{}",
			"result.Ignored = len(excluded)",
			"if !ign.empty()",
		} {
			if !strings.Contains(walk.src, step) {
				t.Errorf("%s walk lost the exclusion step %q", walk.name, step)
			}
		}
		// Rows leave by exactly the statement that drops a file that vanished, and the
		// identity memory runs before any of them: that pairing is what keeps favourites
		// and play history pointing at the same trk- id when the list is emptied again.
		loop := regexp.MustCompile(`(?s)for _, t := range excluded \{(.{0,200}?)\n\t\}`).FindStringSubmatch(walk.src)
		if loop == nil {
			t.Fatalf("%s walk has no loop that prunes excluded rows", walk.name)
		}
		if strings.Count(loop[1], "DELETE FROM tracks WHERE id=?") != 1 {
			t.Errorf("%s walk does not drop an excluded row with the vanished-file statement: %s", walk.name, strings.TrimSpace(loop[1]))
		}
		if strings.Contains(loop[1], "DELETE") && !strings.Contains(loop[1], "DELETE FROM tracks WHERE id=?") {
			t.Errorf("%s walk deletes something other than the tracks row: %s", walk.name, strings.TrimSpace(loop[1]))
		}
		if before, after := strings.Index(walk.src, "rememberTrackIdentities(ctx, tx, id)"), strings.Index(walk.src, "for _, t := range excluded"); before < 0 || after < 0 || before > after {
			t.Errorf("%s walk prunes excluded rows before remembering their identities", walk.name)
		}
		// Excluding a folder is not deleting the music, so nothing else may be touched.
		for _, untouched := range []string{"DELETE FROM favorites", "DELETE FROM play_history", "DELETE FROM playlist_items", "DELETE FROM track_identities", "DELETE FROM recent_pins"} {
			if strings.Contains(walk.src, untouched) {
				t.Errorf("%s walk reaches past the index with %s", walk.name, untouched)
			}
		}
		// The key tables are rebuilt when only exclusions changed, or the album view keeps
		// counting the pruned files until the next real change.
		if !regexp.MustCompile(`len\(excluded\) > 0|result\.Ignored > 0`).MatchString(walk.src) {
			t.Errorf("%s walk does not rebuild the indexes after pruning exclusions", walk.name)
		}
	}
	if !strings.Contains(library, "return filepath.SkipDir") {
		t.Errorf("the local walk still descends into an ignored directory")
	}

	// A refused list answers through the error dictionary rather than a bare fallback.
	if !strings.Contains(api, "errors.Is(err, library.ErrIgnoreDirs)") || !strings.Contains(api, `return "ignore_dirs_invalid"`) {
		t.Errorf("api.go does not map a refused exclusion list: %s", firstLine(api, "ErrIgnoreDirs"))
	}
	if _, ok := errorEntries["ignore_dirs_invalid"]; !ok {
		t.Errorf("i18n-errors.js has no entry for ignore_dirs_invalid")
	}

	// The row is the only place the list is edited, so its control, its payload key and its
	// three phrases all have to be wired.
	for _, wiring := range []string{
		`id="settings-scan-${esc(id)}-ignore"`,
		`data-change="settings-mount-scan"`,
		"ignore: settingsIgnoreLines(m.ignore_dirs).join(\"\\n\")",
		"ignore_dirs: read.ignore",
	} {
		if !strings.Contains(code, wiring) {
			t.Errorf("settings.js lost the exclusion editor wiring %q", wiring)
		}
	}
	for _, literal := range ignoreDirsStrings {
		if !strings.Contains(code, literal) {
			t.Errorf("settings.js no longer renders %q; update this test and the catalog together", literal)
		}
		if _, ok := settings[literal]; !ok {
			t.Errorf("i18n-settings.js: missing entry for %q", literal)
		}
	}
	for _, duplicate := range settingsDuplicates {
		for _, literal := range ignoreDirsStrings {
			if duplicate == literal {
				t.Errorf("i18n-settings.js declares %q more than once", duplicate)
			}
		}
	}
	if !strings.Contains(css, ".settings-source-scan .settings-scan-ignore") {
		t.Errorf("settings.css has no rule for the exclusion textarea")
	}

	// A backup that silently loses the list re-indexes the excluded archive on restore, so
	// the export reads the column, tolerates an old database, and refuses a bad value.
	for _, part := range []string{
		`IgnoreDirs *string ` + "`json:\"ignore_dirs,omitempty\"`",
		`maintenanceOptional(mountCols, "ignore_dirs", "NULL")`,
		`mountCols["ignore_dirs"] && v.IgnoreDirs != nil`,
		"cols += `,ignore_dirs`",
	} {
		if !strings.Contains(maintenance, part) {
			t.Errorf("maintenance.go lost the exclusion backup contract %q", part)
		}
	}
}
