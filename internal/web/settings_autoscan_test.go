package web

import (
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The settings console translates authored Chinese literals by using the literal
// itself as the dictionary key, so a missing entry silently ships simplified
// Chinese text to every locale. CI runs the fuller catalog test with node; these
// checks keep the contract verifiable from go test as well.
// The settings catalog is split across the boot file and the lazy admin remainder
// (阶段 D2b-2b), so catalog checks read both files as one merged dictionary.
func loadCatalog(t *testing.T, files []string, variants, atLeast int, keyIsSource bool) (map[string][]string, []string) {
	t.Helper()
	// Catalogs key either by authored source text or by an API error code.
	entry := regexp.MustCompile(`^\s*(?:"([^"]+)"|([A-Za-z_][A-Za-z0-9_]*)): (\[.*\]),?$`)
	entries := map[string][]string{}
	seen := map[string]int{}
	var duplicates []string
	for _, file := range files {
		src := readAsset(t, file)
		for _, line := range strings.Split(src, "\n") {
			parts := entry.FindStringSubmatch(line)
			if parts == nil {
				continue
			}
			key := parts[1]
			if key == "" {
				key = parts[2]
			}
			var texts []string
			if err := json.Unmarshal([]byte(parts[3]), &texts); err != nil {
				t.Fatalf("%s: unparsable entry %s: %v", file, key, err)
			}
			if len(texts) != variants {
				t.Fatalf("%s: %s must carry %d translations", file, key, variants)
			}
			for _, text := range texts {
				if strings.TrimSpace(text) == "" {
					t.Fatalf("%s: empty translation for %s", file, key)
				}
				// Only the settings catalog uses the source sentence as its key, so only
				// there can interpolation parameters be compared against the key.
				if keyIsSource {
					if got, want := placeholders(text), placeholders(key); strings.Join(got, ",") != strings.Join(want, ",") {
						t.Fatalf("%s: placeholders %v != %v for %s", file, got, want, key)
					}
				}
			}
			seen[key]++
			if seen[key] == 2 {
				duplicates = append(duplicates, key)
			}
			// JavaScript keeps the last literal, so the map does too.
			entries[key] = texts
		}
	}
	if len(entries) < atLeast {
		t.Fatalf("%v: only %d entries parsed, the dictionary shape changed", files, len(entries))
	}
	return entries, duplicates
}

// readAsset loads an embedded front-end file and normalizes CRLF checkouts so the
// assertions do not depend on the git line-ending policy of the build machine.
func readAsset(t *testing.T, file string) string {
	t.Helper()
	src, err := os.ReadFile("assets/" + file)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(src), "\r\n", "\n")
}

func placeholders(text string) []string {
	found := regexp.MustCompile(`\{(\w+)\}`).FindAllStringSubmatch(text, -1)
	out := make([]string, 0, len(found))
	for _, match := range found {
		out = append(out, match[1])
	}
	sort.Strings(out)
	return out
}

// The strings the automatic incremental scan renders, listed once so the catalog, the
// module and this test cannot drift apart silently. Every one of them belongs to the
// per-source row: the music folder page has no global scan card any more, so a source's
// own row is the only entry point and carries the whole explanation.
var autoscanStrings = []string{
	"保存扫描设置",
	"自动扫描",
	"间隔（分钟）",
	"关闭后该源只在手动更新扫描时补索引；间隔可设 {min} 至 {max} 分钟，默认为 {default} 分钟。",
	"扫描间隔须为 {min} 至 {max} 分钟的整数。",
	"该音乐源已退出自动扫描，手动更新扫描不受影响。",
	"该音乐源已启用自动扫描，会按这里的间隔补扫增量。",
	"自动扫描设置未返回确认，请刷新后重试。",
}

// autoscanRetired lists what the removed global card used to render or call. Leaving any
// of it behind means an orphan key, a dead request, or a second place that appears to
// configure something the sources actually decide.
var autoscanRetired = []string{
	`id="settings-autoscan-body"`,
	`id="settings-autoscan-error"`,
	`data-settings-form="settings-autoscan-save"`,
	`id="settings-autoscan-enabled"`,
	`id="settings-autoscan-interval"`,
	`data-settings-task="autoscan"`,
	`api("GET", "/settings/autoscan")`,
	`api("PATCH", "/settings/autoscan"`,
	"settingsPaintAutoScan",
	"settingsRefreshAutoScan",
	"settingsSaveAutoScan",
	"settingsResetAutoScan",
	"settingsAutoScanState",
	"AUTO_SCAN_MODES",
	"跟随全局",
	"留空跟随全局",
	"启用自动增量扫描",
	"恢复启动配置",
	"不自动扫描",
	"自动增量扫描",
}

// TestSettingsAutoScanHasNoGlobalCard pins the removal: the music folder page renders no
// global switch, no global interval field and no request to the global settings endpoint,
// and the catalog keeps no orphan entries for them.
func TestSettingsAutoScanHasNoGlobalCard(t *testing.T) {
	code := readAsset(t, "settings.js")
	settings, _ := loadCatalog(t, []string{"i18n-settings.js", "i18n-settings-admin.js"}, 2, 100, true)
	for _, retired := range autoscanRetired {
		if strings.Contains(code, retired) {
			t.Errorf("settings.js still references the global scan card through %q", retired)
		}
	}
	for _, retired := range autoscanRetired {
		if _, ok := settings[retired]; ok {
			t.Errorf("i18n-settings.js keeps an orphan entry for the removed card: %q", retired)
		}
	}
}

// TestSettingsAutoScanIsTranslatedAndWired keeps the surviving catalog contract: the codes
// the server can still answer, and the compatibility read that has no page entry point.
func TestSettingsAutoScanIsTranslatedAndWired(t *testing.T) {
	settings, settingsDuplicates := loadCatalog(t, []string{"i18n-settings.js", "i18n-settings-admin.js"}, 2, 100, true)
	errorEntries, _ := loadCatalog(t, []string{"i18n-errors.js"}, 3, 40, false)
	code := readAsset(t, "settings.js")
	for _, duplicate := range settingsDuplicates {
		for _, literal := range autoscanStrings {
			if duplicate == literal {
				t.Errorf("i18n-settings.js declares %q more than once", duplicate)
			}
		}
	}
	for _, literal := range autoscanStrings {
		if !strings.Contains(code, literal) {
			t.Errorf("settings.js no longer renders %q; update this test and the catalog together", literal)
		}
		if _, ok := settings[literal]; !ok {
			t.Errorf("i18n-settings.js: missing entry for %q", literal)
		}
	}
	for _, errorCode := range []string{
		"settings_autoscan_unavailable", "settings_autoscan_read_failed", "settings_autoscan_invalid",
	} {
		if _, ok := errorEntries[errorCode]; !ok {
			t.Errorf("i18n-errors.js: missing entry for %s", errorCode)
		}
	}
	// The global save and reset endpoints are gone, so their codes must not linger as
	// translations nothing can ever emit.
	for _, retired := range []string{"settings_autoscan_required", "settings_autoscan_save_failed"} {
		if _, ok := errorEntries[retired]; ok {
			t.Errorf("i18n-errors.js keeps %s for an endpoint that no longer exists", retired)
		}
	}
	// One set of bounds for the whole page, and the default interval the stored 0 stands
	// for, so the row never shows an empty field. The folder loader is pinned in the shape
	// SETTINGS_SECTION_LOADERS now calls it with (run(guard)), i.e. the freshness guard
	// arrives as a parameter rather than being closed over, so a rewrite that quietly
	// drops the guard still fails here.
	for _, wiring := range []string{
		`AUTO_SCAN_MIN = 1, AUTO_SCAN_MAX = 43200, AUTO_SCAN_DEFAULT_MINUTES = 120`,
		`current => settingsRefreshFolders(current)`,
	} {
		if !strings.Contains(code, wiring) {
			t.Errorf("settings.js lost the automatic scan wiring %q", wiring)
		}
	}
}

// TestSettingsSourceScanRowIsWired pins the per-source row as the only scan control: it
// renders a two-state switch with a required interval, goes through the same administrator
// gate as the rest of the page, and states both scan columns because the mount endpoint
// treats an omitted field as "leave the stored value alone".
func TestSettingsSourceScanRowIsWired(t *testing.T) {
	code := readAsset(t, "settings.js")
	css := readAsset(t, "settings.css")
	for _, wiring := range []string{
		// Rendered for an unlocked console only.
		`settingsAdmin() ? settingsMountScanRow(m)`,
		`data-settings-form="settings-mount-scan-save"`,
		`data-settings-admin data-settings-task="scan:${esc(id)}"`,
		`data-change="settings-mount-scan"`,
		// Two states on a checkbox rather than a tri-state select, and the interval
		// field shares the bounds with the validation below instead of a second set.
		`id="settings-scan-${esc(id)}-enabled"`,
		`value="${esc(String(stored.minutes))}"`,
		`min="${AUTO_SCAN_MIN}" max="${AUTO_SCAN_MAX}"`,
		// A legacy -1 row, or a value the console could not have stored, reads as on.
		`enabled: Number(m.auto_scan) !== 0`,
		// Both columns are always submitted, and the identity fields go back
		// unchanged so a schedule edit never reads as moving the source.
		`auto_scan: read.enabled ? 1 : 0, scan_interval_min: read.enabled ? read.minutes : stored.minutes`,
		`{ kind: "local", path: m.target, share: m.share || "", text_encoding: m.text_encoding || "auto" }`,
		`username: m.username || "", password: ""`,
		// The switch owns the interval field: off hides it, on requires it.
		`field.classList.toggle("hidden", !read.enabled)`,
		`interval.disabled = !read.enabled`,
	} {
		if !strings.Contains(code, wiring) {
			t.Errorf("settings.js lost the per-source scan wiring %q", wiring)
		}
	}
	// Both refusals happen before any request: a locked console cannot write a
	// schedule, and an out-of-range interval never reaches the server.
	for _, guard := range []string{
		`if (!m || SETTINGS.busy.has(task) || !settingsRequireAdmin()) return;`,
		`if (!read.intervalValid) {`,
	} {
		if !strings.Contains(code, guard) {
			t.Errorf("settings.js lost the per-source scan guard %q", guard)
		}
	}
	for _, handler := range []string{
		`"settings-mount-scan-save": ds => settingsSaveMountScan(ds.id)`,
		`"settings-mount-scan": el => settingsScanSync(el.dataset.id)`,
	} {
		if !strings.Contains(code, handler) {
			t.Errorf("settings.js lost the per-source scan handler %q", handler)
		}
	}
	for _, rule := range []string{".settings-source-scan", ".settings-source-scan .f-hint"} {
		if !strings.Contains(css, rule) {
			t.Errorf("settings.css has no rule for the per-source scan row: %s", rule)
		}
	}
}

// TestAutoScanDefaultIntervalAgreesAcrossLayers pins the shipped fallback of two
// hours everywhere it is restated: the library scheduler constant, the environment
// default in config, the number the settings row interpolates into the "默认为
// {default} 分钟" hint in all three languages, and the two places INSTALL.md states
// it. A copy that drifts silently reschedules every source that left its interval
// unset, which is exactly the case no per-source row can reveal.
func TestAutoScanDefaultIntervalAgreesAcrossLayers(t *testing.T) {
	library := readRepoFile(t, "../library/autoscan.go")
	config := readRepoFile(t, "../config/config.go")
	settings := readAsset(t, "settings.js")
	install := readRepoFile(t, "../../INSTALL.md")
	if !strings.Contains(library, "defaultAutoScanInterval = 120 * time.Minute") {
		t.Errorf("library default scan interval is no longer two hours: %s", firstLine(library, "defaultAutoScanInterval ="))
	}
	if !strings.Contains(config, `envDuration("HIFIHUB_AUTO_SCAN_INTERVAL", 120*time.Minute)`) {
		t.Errorf("config default for HIFIHUB_AUTO_SCAN_INTERVAL is no longer two hours: %s", firstLine(config, "HIFIHUB_AUTO_SCAN_INTERVAL"))
	}
	if !strings.Contains(settings, "AUTO_SCAN_DEFAULT_MINUTES = 120") {
		t.Errorf("settings.js shows a default other than 120 minutes: %s", firstLine(settings, "AUTO_SCAN_DEFAULT_MINUTES"))
	}
	if !strings.Contains(install, "| `HIFIHUB_AUTO_SCAN_INTERVAL` | `120m` |") {
		t.Errorf("INSTALL.md still documents a different environment default: %s", firstLine(install, "HIFIHUB_AUTO_SCAN_INTERVAL"))
	}
	for _, stale := range []string{"默认的 30 分钟", "`30m`"} {
		if strings.Contains(install, stale) {
			t.Errorf("INSTALL.md still says %q", stale)
		}
	}
}

// readRepoFile loads a file outside the assets directory, normalising the CRLF
// checkout the Windows worktrees carry so the same pattern works everywhere.
func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	src, err := os.ReadFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(src), "\r\n", "\n")
}

// firstLine reports the line a pattern was expected on, so a failure names the copy
// that drifted instead of only saying a substring is missing.
func firstLine(src, needle string) string {
	for _, line := range strings.Split(src, "\n") {
		if strings.Contains(line, needle) {
			return strings.TrimSpace(line)
		}
	}
	return "no line containing " + needle
}
