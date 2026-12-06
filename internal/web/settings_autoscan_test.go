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
// the module and this test cannot drift apart silently.
var autoscanStrings = []string{
	"自动增量扫描",
	"服务端按固定间隔为已启用的音乐目录补扫增量，新拷入的曲目无需再手动更新扫描。",
	"解锁管理员后可查看并调整自动增量扫描。",
	"正在读取自动增量扫描设置…",
	"当前数值来自设置页保存。",
	"当前数值来自服务端启动配置，修改后以设置页为准。",
	"启用自动增量扫描",
	"扫描间隔（分钟）",
	"可设 1 至 43200 分钟。保存后立即生效，无需重启服务端；关闭时正在进行的定时扫描也会停止。",
	"保存扫描设置",
	"恢复启动配置",
	"扫描间隔须为 {min} 至 {max} 分钟的整数。",
	"自动增量扫描设置已保存，调度立即按新间隔计时。",
	"自动增量扫描已关闭，正在进行的定时扫描也会停止。",
	"已恢复服务端启动配置的扫描设置。",
	"管理员会话已失效，请重新解锁后查看自动扫描设置。",
	"无法读取自动增量扫描设置，音乐目录仍按上次生效的配置扫描，请稍后重试。",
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
