package web

import (
	"regexp"
	"strings"
	"testing"
)

// The phrases the duplicate-folder review authors: the card, its badges and counts, the two
// confirmations and their toasts. Same contract as the exclusion list — the settings console
// keys its dictionary on the authored Chinese literal, so a literal that drifts from the
// catalog entry silently ships simplified Chinese to every locale.
var dupDirStrings = []string{
	"重复目录复核",
	"同一张专辑既在 NAS 上、又被打进网盘归档时，曲库里会出现两份甚至四份同样的曲目。扫描后这里列出这些目录，由你确认忽略哪一个：忽略只是把目录写进该音乐源的「忽略目录」并在下次扫描时清理索引行，网盘与 NAS 上的文件不会被改动、删除或移动。",
	"正在读取重复目录清单…",
	"解锁管理员后读取重复目录清单。",
	"没有发现重复索引的目录：每份曲目目前只从一个位置进入索引。",
	"正在读取…",
	"{groups} 组重复 · 已选 {picked} 个目录",
	"NAS / SMB",
	"已移除的源",
	"建议保留",
	"已忽略",
	"已标记不重复",
	"完全重复",
	"部分重复",
	"{files} 首 · {size} · 与保留副本重合 {pct}%",
	"可清理 {files} 首 · {size}",
	"未复核清单按可清理的体积排序，这里只显示前 {count} 组；已复核的组全部显示。",
	"清单来自 {time} 的索引重建。",
	"重新读取",
	"忽略所选目录…",
	"所选标记为不重复",
	"恢复 {count} 个已标记目录",
	"本组全选",
	"全选待确认",
	"清空勾选",
	"未复核 {count} 组",
	"已复核 {count} 组",
	"批量处理本页",
	"第 {page} / {pages} 页",
	"上一页",
	"下一页",
	"撤销标记",
	"没有未复核的组：全部都已处理完毕。切到「已复核」可以查看或撤销。",
	"还没有已复核的组：处理完成后会自动归到这里。",
	"请先重新读取清单。",
	"请先勾选要忽略的目录。",
	"请先勾选要标记的目录。",
	"没有已标记的目录。",
	"忽略这 {count} 个目录？",
	"只把它们追加到对应音乐源的「忽略目录」，下次更新扫描时清理这些目录的索引行；网盘和 NAS 上的文件、收藏与播放记录都不受影响。撤销请到该源的忽略目录里删除这些行。",
	"确认忽略并更新扫描",
	"{count} 组重复目录待确认。",
	"没有发现重复索引的目录。",
	"已把 {count} 个目录加入忽略清单。",
	"正在更新 {count} 个音乐源的扫描，完成后这些目录即从曲库消失。",
	"忽略目录已写入；对应音乐源暂时无法扫描，下次自动扫描会应用。",
	"把这些目录当作不同的版本保留？",
	"它们会继续留在曲库里，只是不再出现在这份清单中；下次扫描重建清单后仍可恢复提示。",
	"确认保留",
	"已把 {count} 个目录标记为不重复。",
	"已恢复 {count} 个目录的提示。",
	"服务端未返回排除结果，请先刷新清单核实。",
	"服务端未返回处理结果，请刷新清单核实。",
	"重复目录清单响应格式不正确",
	"「{source}」的忽略目录会超过 {max} 条上限，请先精简或改填上层目录。",
	"「{source}」的忽略目录会超过 {max} 字节上限，请先精简或改填上层目录。",
	"「{source}」有 {count} 个目录的路径长过单条上限，可能被拒绝。",
}

// TestDupDirsContractAgreesAcrossLayers pins the duplicate-folder review end to end: the
// derived table, the rebuild hooks every write path owes it, the three settings-admin routes,
// their error codes and translations, and the console card that renders and acts on them.
// The feature's promise is narrow — excluding a folder only appends to mounts.ignore_dirs —
// so the test spends as much effort proving nothing else is touched as proving the list works.
func TestDupDirsContractAgreesAcrossLayers(t *testing.T) {
	store := readRepoFile(t, "../store/store.go")
	dup := readRepoFile(t, "../library/dupdirs.go")
	library := readRepoFile(t, "../library/library.go")
	remote := readRepoFile(t, "../library/scan_remote.go")
	maint := readRepoFile(t, "../library/maintenance.go")
	metadata := readRepoFile(t, "../library/metadata_organization.go")
	bootstrap := readRepoFile(t, "../../cmd/hifihub-server/main.go")
	api := readRepoFile(t, "../api/api.go")
	handlers := readRepoFile(t, "../api/settings_maintenance.go")
	code := readAsset(t, "settings.js")
	css := readAsset(t, "settings.css")
	settings, settingsDuplicates := loadCatalog(t, []string{"i18n-settings.js", "i18n-settings-admin.js"}, 2, 100, true)
	errorEntries, _ := loadCatalog(t, []string{"i18n-errors.js"}, 3, 40, false)

	// The table is derived state, so it is created in the schema literal (which every open
	// runs) rather than through the additive column migration list.
	for _, part := range []string{
		"CREATE TABLE IF NOT EXISTS dup_dirs (",
		"source_id  TEXT NOT NULL REFERENCES mounts(id) ON DELETE CASCADE",
		"verdict    TEXT NOT NULL DEFAULT 'full'",
		"keep_flag  INTEGER NOT NULL DEFAULT 0",
		"status     TEXT NOT NULL DEFAULT 'pending'",
		"PRIMARY KEY (source_id, dir)",
		"CREATE INDEX IF NOT EXISTS dup_dirs_group ON dup_dirs(grp, status);",
	} {
		if !strings.Contains(store, part) {
			t.Errorf("store.go lost the dup_dirs schema part %q", part)
		}
	}
	if strings.Contains(store, `{"dup_dirs", `) {
		t.Errorf("store.go migrates a derived table as if it held user data")
	}
	// A backup must not carry it: an import rebuilds the list from the restored rows.
	if strings.Contains(maint, `"dup_dirs"`) || strings.Contains(maint, "FROM dup_dirs") {
		t.Errorf("maintenance.go exports or restores dup_dirs, which is derived state")
	}

	// The rebuild is the only place rows are written, and every write that moves index rows
	// owes it a call — a scan that forgot it leaves the panel showing last week's folders.
	for _, part := range []string{
		"func (s *Service) RefreshDupDirs(ctx context.Context) (int, error)",
		"func (s *Service) EnsureDupDirs(ctx context.Context) error",
		"func (s *Service) refreshDupDirsAfter(ctx context.Context, what string)",
		"func (s *Service) ListDupDirs(ctx context.Context, limit int) (DupDirReview, error)",
		"func (s *Service) ExcludeDupDirs(ctx context.Context, previewToken string, items []DupDirSelection) (DupDirExcludeResult, error)",
		"func (s *Service) DismissDupDirs(ctx context.Context, previewToken string, items []DupDirSelection, undo bool) (int, error)",
		"func matchDupDirs(view DupDirReview, items []DupDirSelection) (map[string][]DupDirMember, error)",
		"ErrDupDirsPreviewMismatch",
		"ErrDupDirsSelection",
		"parseIgnoreDirs(raw)",
	} {
		if !strings.Contains(dup, part) {
			t.Errorf("dupdirs.go is missing %s", part)
		}
	}
	for _, hook := range []struct{ name, src, want string }{
		{"local scan", library, "if _, err := s.RefreshDupDirs(ctx); err != nil {"},
		{"remote scan", remote, "if _, err := s.RefreshDupDirs(ctx); err != nil {"},
		{"source removal", library, `s.refreshDupDirsAfter(ctx, "移除音乐源")`},
		{"catalog swap", maint, "s.refreshDupDirsAfter(ctx, what)"},
		{"tag organisation", metadata, `s.refreshDupDirsAfter(ctx, "音乐分类整理")`},
		{"album regrouping", metadata, `s.refreshDupDirsAfter(ctx, "专辑重新分组")`},
		{"first boot", bootstrap, "lib.EnsureDupDirs(context.Background())"},
	} {
		if !strings.Contains(hook.src, hook.want) {
			t.Errorf("%s no longer rebuilds the duplicate-folder list: %s", hook.name, hook.want)
		}
	}
	// The scan hooks run only when rows moved, so an unchanged nightly pass costs no rebuild.
	for _, src := range []string{library, remote} {
		if !regexp.MustCompile(`result\.Added > 0 \|\| result\.Removed > 0 \|\| result\.Ignored > 0`).MatchString(src) {
			t.Errorf("a scan path rebuilds the duplicate-folder list without checking whether rows moved")
		}
	}

	// Excluding a folder is the one write, and it is the ignore_dirs column. Anything else in
	// this file's reach — a DELETE against another table, an os import — would turn a review
	// panel into a deletion tool.
	if strings.Count(dup, "UPDATE mounts SET ignore_dirs=?") != 1 {
		t.Errorf("dupdirs.go no longer writes exactly one thing: %d ignore_dirs updates", strings.Count(dup, "UPDATE mounts SET ignore_dirs=?"))
	}
	for _, forbidden := range []string{"DELETE FROM tracks", "DELETE FROM favorites", "DELETE FROM play_history", "DELETE FROM playlists", "DELETE FROM covers", `"os"`} {
		if strings.Contains(dup, forbidden) {
			t.Errorf("dupdirs.go reaches past the review with %s", forbidden)
		}
	}
	// dup_dirs rows are rebuilt in place, so the only DELETE allowed is the whole-table one.
	for _, statement := range regexp.MustCompile(`DELETE FROM \w+`).FindAllString(dup, -1) {
		if statement != "DELETE FROM dup_dirs" {
			t.Errorf("dupdirs.go deletes %s", statement)
		}
	}
	// Every read of the index happens before any write: the store is one SQLite connection.
	if before, after := strings.Index(dup, "func (s *Service) dupDirTracks"), strings.Index(dup, "func (s *Service) RefreshDupDirs"); before < 0 || after < 0 || before > after {
		t.Errorf("dupdirs.go no longer reads the index before it rebuilds")
	}

	// Three routes, all settings-admin: the preview is a read, the two writes each need the
	// literal confirmation word and a preview token that still matches the stored list.
	for _, route := range []string{
		`a.adminScope("GET /api/v1/settings/maintenance/dup-dirs", a.settingsDupDirsPreview)`,
		`a.adminScope("POST /api/v1/settings/maintenance/dup-dirs/exclude", a.settingsDupDirsExclude)`,
		`a.adminScope("POST /api/v1/settings/maintenance/dup-dirs/dismiss", a.settingsDupDirsDismiss)`,
	} {
		if !strings.Contains(api, route) {
			t.Errorf("api.go lost the route %s", route)
		}
	}
	for _, part := range []string{
		`req.Confirm != "EXCLUDE"`,
		`req.Confirm != "DISMISS"`,
		"ExcludeDupDirs(r.Context(), req.PreviewToken, req.Items)",
		"DismissDupDirs(r.Context(), req.PreviewToken, req.Items, req.Undo)",
		"func dupDirsFailureStatus(err error) int",
		`writeDupDirsFailure(w, err, "maintenance_failed")`,
		`writeErrorCode(w, http.StatusBadRequest, "dup_dirs_confirmation_required"`,
	} {
		if !strings.Contains(handlers, part) {
			t.Errorf("settings_maintenance.go lost the duplicate-folder contract %q", part)
		}
	}
	if n := strings.Count(handlers, `writeDupDirsFailure(w, err, "maintenance_failed")`); n != 2 {
		t.Errorf("the two duplicate-folder writes should answer failures through the detail-carrying helper, found %d", n)
	}
	// A refused list must answer through the error dictionary, not a bare fallback string.
	for _, pair := range [][2]string{
		{"library.ErrDupDirsPreviewMismatch", "dup_dirs_stale"},
		{"library.ErrDupDirsSelection", "dup_dirs_selection_invalid"},
	} {
		if !strings.Contains(api, "errors.Is(err, "+pair[0]+")") || !strings.Contains(api, `return "`+pair[1]+`"`) {
			t.Errorf("api.go does not map %s to %s", pair[0], pair[1])
		}
		if _, ok := errorEntries[pair[1]]; !ok {
			t.Errorf("i18n-errors.js has no entry for %s", pair[1])
		}
	}
	if _, ok := errorEntries["dup_dirs_confirmation_required"]; !ok {
		t.Errorf("i18n-errors.js has no entry for dup_dirs_confirmation_required")
	}

	// The card renders inside the source-management section and is loaded with it.
	for _, wiring := range []string{
		`<section id="settings-dup-dirs" class="card">`,
		`id="settings-dup-dirs-list"`,
		`id="settings-dup-count"`,
		`id="settings-dup-error"`,
		`await api("GET", "/settings/maintenance/dup-dirs")`,
		`"/settings/maintenance/dup-dirs/exclude", { confirm: "EXCLUDE"`,
		`"/settings/maintenance/dup-dirs/dismiss", { confirm: "DISMISS"`,
		`"settings-dup-read": () => settingsDupRead()`,
		`"settings-dup-exclude": () => settingsDupExclude()`,
		`"settings-dup-dismiss": () => settingsDupDismiss(false)`,
		`"settings-dup-restore": () => settingsDupDismiss(true)`,
		`"settings-dup-pick": el => settingsDupToggle(el.dataset.idx)`,
		`"settings-dup-all": () => settingsDupPickAll(true)`,
		`"settings-dup-none": () => settingsDupPickAll(false)`,
		`"settings-dup-group": ds => settingsDupGroupToggle(ds.id)`,
		`"settings-dup-tab": ds => { SETTINGS.dupTab = ds.zone === "done" ? "done" : "pending"; settingsPaintDupDirs(); }`,
		`"settings-dup-page": ds => {`,
		`"settings-dup-pageapply": () => settingsDupApplyPage()`,
		// The exclusion only takes effect on a walk, so the confirmation scans what it changed.
		"`/mounts/${enc(row.source_id)}/scan`",
	} {
		if !strings.Contains(code, wiring) {
			t.Errorf("settings.js lost the duplicate-folder wiring %q", wiring)
		}
	}
	if !strings.Contains(sectionBlock(t, code, "folders: ["), "settingsDupRead()") {
		t.Errorf("settings.js no longer loads the review list with the source-management section")
	}
	for _, literal := range dupDirStrings {
		if !strings.Contains(code, literal) {
			t.Errorf("settings.js no longer renders %q; update this test and the catalog together", literal)
		}
		if _, ok := settings[literal]; !ok {
			t.Errorf("i18n-settings.js: missing entry for %q", literal)
		}
	}
	for _, duplicate := range settingsDuplicates {
		for _, literal := range dupDirStrings {
			if duplicate == literal {
				t.Errorf("i18n-settings.js declares %q more than once", duplicate)
			}
		}
	}
	// The panel is a list of folder rows, so it needs its own layout rules; a missing class
	// name here means the console paints the members as unstyled inline text.
	for _, selector := range []string{
		".settings-dup-group",
		".settings-dup-head",
		".settings-dup-members",
		".settings-dup-member",
		".settings-dup-pick",
		".settings-dup-body",
		".settings-dup-path",
		".settings-dup-actions",
		".settings-dup-tabs",
		".settings-dup-pager",
		".settings-dup-batch",
		"#settings-dup-error",
	} {
		if !strings.Contains(css, selector) {
			t.Errorf("settings.css has no rule for %s", selector)
		}
	}
}

// sectionBlock returns the text of the bracketed block that starts at the given marker, so a
// wiring assertion can speak about one section loader instead of the whole console.
func sectionBlock(t *testing.T, code, marker string) string {
	t.Helper()
	lines := strings.Split(code, "\n")
	start := -1
	for i, line := range lines {
		if strings.Contains(line, marker) {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("settings.js has no %q block", marker)
	}
	depth := 0
	for i := start; i < len(lines); i++ {
		depth += strings.Count(lines[i], "[") - strings.Count(lines[i], "]")
		if i > start && depth <= 0 {
			return strings.Join(lines[start:i+1], "\n")
		}
	}
	t.Fatalf("unbalanced %q block in settings.js", marker)
	return ""
}
