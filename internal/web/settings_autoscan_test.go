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
func loadCatalog(t *testing.T, file string, variants, atLeast int, keyIsSource bool) (map[string][]string, []string) {
	t.Helper()
	src := readAsset(t, file)
	// Catalogs key either by authored source text or by an API error code.
	entry := regexp.MustCompile(`^\s*(?:"([^"]+)"|([A-Za-z_][A-Za-z0-9_]*)): (\[.*\]),?$`)
	entries := map[string][]string{}
	seen := map[string]int{}
	var duplicates []string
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
	if len(entries) < atLeast {
		t.Fatalf("%s: only %d entries parsed, the dictionary shape changed", file, len(entries))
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

// The card strings of the automatic incremental scan, listed once so the catalog,
// the module and this test cannot drift apart silently. The global card is the master
// switch plus the default interval; the rest belong to the per-source override row.
var autoscanStrings = []string{
	"自动增量扫描",
	"这里是自动增量扫描的总闸与默认值：未单独设置的源按此间隔补扫增量，单个源可在上方「已配置音乐源」卡片里改为不自动扫描或按自己的间隔扫描。总闸关闭时任何源都不会自动扫描，手动更新扫描始终可用。",
	"解锁管理员后可查看并调整自动增量扫描。",
	"正在读取自动增量扫描设置…",
	"当前数值来自设置页保存。",
	"当前数值来自服务端启动配置，修改后以设置页为准。",
	"启用自动增量扫描",
	"扫描间隔（分钟）",
	"可设 1 至 43200 分钟。保存后立即生效，无需重启服务端；关闭时正在进行的定时扫描也会停止。",
	"单个音乐源若设置了自有间隔，以该源为准。",
	"保存扫描设置",
	"恢复启动配置",
	"扫描间隔须为 {min} 至 {max} 分钟的整数。",
	"自动增量扫描设置已保存，调度立即按新间隔计时。",
	"自动增量扫描已关闭，正在进行的定时扫描也会停止。",
	"已恢复服务端启动配置的扫描设置。",
	"管理员会话已失效，请重新解锁后查看自动扫描设置。",
	"无法读取自动增量扫描设置，音乐目录仍按上次生效的配置扫描，请稍后重试。",
	"跟随全局",
	"不自动扫描",
	"自动扫描",
	"间隔（分钟）",
	"留空跟随全局",
	"请选择自动扫描方式。",
	"扫描间隔须为 {min} 至 {max} 分钟的整数，或留空跟随全局间隔。",
	"该音乐源已恢复跟随全局扫描设置。",
	"该音乐源已退出自动扫描，手动更新扫描不受影响。",
	"该音乐源会按自己的间隔自动扫描，仍受全局总闸约束。",
	"自动扫描设置未返回确认，请刷新后重试。",
}

// TestSettingsAutoScanIsTranslatedAndWired pins the music-library scan card: every
// string it renders or toasts needs its zh-TW and en translations, and the module
// must stay wired to the administrative endpoints.
func TestSettingsAutoScanIsTranslatedAndWired(t *testing.T) {
	settings, settingsDuplicates := loadCatalog(t, "i18n-settings.js", 2, 100, true)
	errorEntries, _ := loadCatalog(t, "i18n-errors.js", 3, 40, false)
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
		"settings_autoscan_unavailable", "settings_autoscan_read_failed", "settings_autoscan_required",
		"settings_autoscan_invalid", "settings_autoscan_save_failed",
	} {
		if _, ok := errorEntries[errorCode]; !ok {
			t.Errorf("i18n-errors.js: missing entry for %s", errorCode)
		}
	}
	for _, wiring := range []string{
		`id="settings-autoscan-body"`,
		`id="settings-autoscan-error"`,
		`data-settings-form="settings-autoscan-save"`,
		`id="settings-autoscan-enabled"`,
		`id="settings-autoscan-interval"`,
		`data-settings-admin data-settings-task="autoscan"`,
		`api("GET", "/settings/autoscan")`,
		`api("PATCH", "/settings/autoscan", { enabled:`,
		`api("PATCH", "/settings/autoscan", { reset: true })`,
		`"settings-autoscan-save": () => settingsSaveAutoScan()`,
		`"settings-autoscan-reset": () => settingsResetAutoScan()`,
		`() => settingsRefreshAutoScan(current)`,
		`AUTO_SCAN_MIN = 1, AUTO_SCAN_MAX = 43200`,
	} {
		if !strings.Contains(code, wiring) {
			t.Errorf("settings.js lost the automatic scan wiring %q", wiring)
		}
	}
	// A locked console renders the card without ever calling the administrative
	// endpoint, and the card repaints after every state change.
	if strings.Contains(code, `settingsAdmin()`) && !strings.Contains(code,
		`if (!settingsAdmin()) { SETTINGS.autoscan = null; SETTINGS.autoscanError = ""; settingsPaintAutoScan(); return; }`) {
		t.Error("settingsRefreshAutoScan must not call the admin endpoint while locked")
	}
	if !strings.Contains(code, "settingsPaintSources();\n      settingsPaintAutoScan();") {
		t.Error("a language switch must repaint the scan card from the cached state")
	}
}

// TestSettingsSourceScanOverrideIsWired pins the per-source row: it is the only place
// a single music source's own schedule is written, it goes through the same
// administrator gate as the rest of the card, and it states both scan columns because
// the mount endpoint treats an omitted field as "leave the stored value alone".
func TestSettingsSourceScanOverrideIsWired(t *testing.T) {
	code := readAsset(t, "settings.js")
	css := readAsset(t, "settings.css")
	for _, wiring := range []string{
		// Rendered for an unlocked console only.
		`settingsAdmin() ? settingsMountScanRow(m)`,
		`data-settings-form="settings-mount-scan-save"`,
		`data-settings-admin data-settings-task="scan:${esc(id)}"`,
		`data-change="settings-mount-scan"`,
		// The three stored switch values, and the interval bounds shared with the
		// global card rather than a second set of numbers.
		`AUTO_SCAN_MODES = [[-1, "跟随全局"], [0, "不自动扫描"], [1, "自动扫描"]]`,
		`min="${AUTO_SCAN_MIN}" max="${AUTO_SCAN_MAX}"`,
		// Both columns are always submitted, and the identity fields go back
		// unchanged so a schedule edit never reads as moving the source.
		`auto_scan: read.mode, scan_interval_min: read.minutes`,
		`{ kind: "local", path: m.target, share: m.share || "", text_encoding: m.text_encoding || "auto" }`,
		`username: m.username || "", password: ""`,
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
	if !strings.Contains(css, ".settings-source-scan") {
		t.Error("settings.css has no rules for the per-source scan row")
	}
}
