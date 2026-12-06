package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"hifihub/server/internal/domain"
)

// installables is the install wizard's single catalog read. Tests unpack it as
// records so the app/version pairing stays visible.
func installables(t *testing.T, base string) []map[string]any {
	t.Helper()
	s, b := doJSON(t, "GET", base+"/installables", nil)
	if s != http.StatusOK {
		t.Fatalf("installables: %d %s", s, b)
	}
	var out []map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("installables json: %s (%v)", b, err)
	}
	return out
}

func field(obj any, name string) string {
	m, _ := obj.(map[string]any)
	s, _ := m[name].(string)
	return s
}

func installableKeys(items []map[string]any) []string {
	keys := []string{}
	for _, it := range items {
		keys = append(keys, strings.Join([]string{field(it["app"], "app_id"), field(it["version"], "version"),
			field(it["version"], "format")}, "/"))
	}
	return keys
}

func sortedKeys(keys []string) string {
	out := append([]string{}, keys...)
	slices.Sort(out)
	return strings.Join(out, " ")
}

func mustVersionID(t *testing.T, a *API, appID, version string) string {
	t.Helper()
	vs, err := a.cat.ListVersions(appID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		if v.Version == version {
			return v.ID
		}
	}
	t.Fatalf("version %s %s is not registered", appID, version)
	return ""
}

// TestInstallablesListsBothChannels proves the picker reads the catalog the way
// the component library shows it: apt candidates and delivered artifacts, with
// the app origin attached, and banned or revoked builds dropped.
func TestInstallablesListsBothChannels(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	for _, id := range []string{"roonbridge", "mpd"} {
		if s, b := doJSON(t, "POST", base+"/apps", map[string]any{"app_id": id, "name": id, "category": "renderer"}); s != 201 {
			t.Fatalf("create app %s: %d %s", id, s, b)
		}
	}
	if _, err := a.cat.SetAppOrigin("mpd", domain.OriginDistro); err != nil {
		t.Fatal(err)
	}
	if s, b := upload(t, base, "roonbridge", map[string]any{
		"version": "1.0", "arch": "arm64", "format": "deb", "units": []string{"roonbridge.service"},
	}, []byte("pkg"), []byte("sig")); s != 201 {
		t.Fatalf("upload component: %d %s", s, b)
	}
	apt, err := a.cat.AddVersion(domain.AppVersion{AppID: "mpd", Version: "apt", Arch: "all", Format: "apt", AptPackage: "mpd"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cat.AddVersion(domain.AppVersion{AppID: "roonbridge", Version: "0.9", Arch: "arm64", Format: "deb"}); err != nil {
		t.Fatal(err)
	}
	if err := a.cat.SetBanned(mustVersionID(t, a, "roonbridge", "0.9"), true); err != nil {
		t.Fatal(err)
	}

	got := installableKeys(installables(t, base))
	if want := "mpd/apt/apt roonbridge/1.0/deb"; sortedKeys(got) != want {
		t.Fatalf("installables = %v, want %q", got, want)
	}
	for _, it := range installables(t, base) {
		want := "self"
		if field(it["app"], "app_id") == "mpd" {
			want = "distro"
		}
		if field(it["app"], "origin") != want {
			t.Fatalf("installable %v/%v origin = %q, want %q", it["app"], it["version"], it["app"].(map[string]any)["origin"], want)
		}
	}
	// The narrower APT channel keeps its old contract: apt rows only.
	s, b := doJSON(t, "GET", base+"/apt-apps", nil)
	if s != http.StatusOK || !strings.Contains(string(b), `"format":"apt"`) || strings.Contains(string(b), `"format":"deb"`) {
		t.Fatalf("apt-apps must stay apt-only: %d %s", s, b)
	}
	// A revoked build drops out of the index, so a retired pin cannot be chosen.
	if err := a.cat.SetLifecycle(apt.ID, domain.LifecycleRevoked); err != nil {
		t.Fatal(err)
	}
	if got := installableKeys(installables(t, base)); len(got) != 1 || got[0] != "roonbridge/1.0/deb" {
		t.Fatalf("revoked row is still listed: %v", got)
	}
	// Tier check behind the read-only preview: the component index is public like
	// /apps, while the deployment templates stay administrative.
	if code := remoteGateCall(t, a, http.MethodGet, "/installables", ""); code != http.StatusOK {
		t.Fatalf("installables must stay a public read: %d", code)
	}
	if code := remoteGateCall(t, a, http.MethodGet, "/boms", ""); code != http.StatusUnauthorized {
		t.Fatalf("the template list must stay administrative: %d", code)
	}
}

// TestJobFromCatalogComponent covers the synthesized single-component install:
// one catalog pin becomes a job without an operator-authored template, the
// terminal still reads a published BOM, and the template list stays clean.
func TestJobFromCatalogComponent(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if s, b := doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"}); s != 201 {
		t.Fatalf("create app: %d %s", s, b)
	}
	if s, b := upload(t, base, "roonbridge", map[string]any{
		"version": "1.0", "arch": "arm64", "format": "deb", "units": []string{"roonbridge.service"},
		"deps_pkgs": []string{"libasound2"},
	}, []byte("pkg"), []byte("sig")); s != 201 {
		t.Fatalf("upload component: %d %s", s, b)
	}
	if _, err := a.cat.AddVersion(domain.AppVersion{AppID: "roonbridge", Version: "2.0", Arch: "amd64", Format: "deb"}); err != nil {
		t.Fatal(err)
	}
	activateDevLicense(t, base, 10)
	nid := registerNode(t, base, "living-pi")
	if s, b := doJSON(t, "POST", base+"/nodes/"+nid+"/authorize", nil); s != 200 {
		t.Fatalf("authorize: %d %s", s, b)
	}

	s, b := doJSON(t, "POST", base+"/jobs", map[string]any{"node_id": nid, "app_id": "roonbridge", "version": "1.0", "kind": "provision"})
	if s != 201 {
		t.Fatalf("component job: %d %s", s, b)
	}
	job := mustJSON(t, b)
	if job["bom_id"] != "component:roonbridge@1.0" {
		t.Fatalf("synthesized manifest id = %v", job["bom_id"])
	}
	jid, _ := job["id"].(string)

	// The terminal's own manifest read resolves the same one-app BOM, published.
	s, b = doJSON(t, "GET", base+"/boms/component:roonbridge@1.0", nil)
	if s != 200 {
		t.Fatalf("synthesized manifest read: %d %s", s, b)
	}
	m := mustJSON(t, b)
	if m["status"] != "published" {
		t.Fatalf("synthesized manifest status = %v (%s)", m["status"], b)
	}
	apps, _ := m["apps"].([]any)
	if len(apps) != 1 {
		t.Fatalf("synthesized manifest apps = %v", m["apps"])
	}
	if field(apps[0], "app_id") != "roonbridge" || field(apps[0], "version") != "1.0" {
		t.Fatalf("synthesized pin = %v", apps[0])
	}

	// The server-driven phases run their normal gates against it, including the
	// architecture-specific artifact lookup for this node (arm64).
	s, b = doJSON(t, "POST", base+"/jobs/"+jid+"/advance", nil)
	if s != 200 {
		t.Fatalf("advance: %d %s", s, b)
	}
	advanced := mustJSON(t, b)
	if advanced["state"] != "downloading" {
		t.Fatalf("state after precheck/resolve = %v (%s)", advanced["state"], b)
	}
	if reason, _ := advanced["reason"].(string); reason != "" {
		t.Fatalf("advanced job carries a failure reason: %s", b)
	}

	// No template was created, so the operator's BOM list is untouched.
	for _, path := range []string{"/boms", "/boms?status=published"} {
		if s, b = doJSON(t, "GET", base+path, nil); s != 200 {
			t.Fatalf("%s: %d %s", path, s, b)
		}
		if strings.TrimSpace(string(b)) != "[]" {
			t.Fatalf("synthesized manifests must not appear as templates: %s %s", path, b)
		}
	}
	// History stays empty for the same reason: nothing was ever stored.
	if s, b = doJSON(t, "GET", base+"/boms/component:roonbridge@1.0/versions", nil); s == 200 && strings.TrimSpace(string(b)) != "[]" {
		t.Fatalf("synthesized manifest has no stored history: %d %s", s, b)
	}
}

// TestComponentJobRefusals pins the refusals that keep a bad pick from reaching
// a terminal: an apt row has no artifact to push, half a pin is not a target,
// and unknown ids do not resolve. The reserved id prefix also stays out of the
// template namespace.
func TestComponentJobRefusals(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if s, b := doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "mpd", "name": "MPD", "category": "renderer"}); s != 201 {
		t.Fatalf("create app: %d %s", s, b)
	}
	apt, err := a.cat.AddVersion(domain.AppVersion{AppID: "mpd", Version: "apt", Arch: "all", Format: "apt", AptPackage: "mpd"})
	if err != nil {
		t.Fatal(err)
	}
	activateDevLicense(t, base, 10)
	nid := registerNode(t, base, "kitchen-pi")
	if s, b := doJSON(t, "POST", base+"/nodes/"+nid+"/authorize", nil); s != 200 {
		t.Fatalf("authorize: %d %s", s, b)
	}

	for _, tc := range []struct {
		name        string
		body        map[string]any
		status      int
		messageCode string
	}{
		{"apt format", map[string]any{"node_id": nid, "app_id": "mpd", "version": "apt"}, http.StatusBadRequest, "errors.component_artifact_required"},
		{"missing version", map[string]any{"node_id": nid, "app_id": "mpd"}, http.StatusBadRequest, "errors.job_target_invalid"},
		{"missing app", map[string]any{"node_id": nid, "version": "apt"}, http.StatusBadRequest, "errors.job_target_invalid"},
		{"unknown app", map[string]any{"node_id": nid, "app_id": "nope", "version": "1.0"}, http.StatusNotFound, "errors.not_found"},
		{"unknown version", map[string]any{"node_id": nid, "app_id": "mpd", "version": "9.9"}, http.StatusNotFound, "errors.not_found"},
		// A pin holding the id separator could never be read back by the terminal.
		{"separator in pin", map[string]any{"node_id": nid, "app_id": "mpd", "version": "1.0@2"}, http.StatusBadRequest, "errors.job_target_invalid"},
		{"separator in app", map[string]any{"node_id": nid, "app_id": "mpd@apt", "version": "1.0"}, http.StatusBadRequest, "errors.job_target_invalid"},
	} {
		s, b := doJSON(t, "POST", base+"/jobs", tc.body)
		if s != tc.status {
			t.Fatalf("%s: status = %d want %d (%s)", tc.name, s, tc.status, b)
		}
		if mc := mustJSON(t, b)["message_code"]; mc != tc.messageCode {
			t.Fatalf("%s: message_code = %v want %s", tc.name, mc, tc.messageCode)
		}
	}
	if _, err := a.cat.AddVersion(domain.AppVersion{AppID: "mpd", Version: "arm-only", Arch: "armhf", Format: "deb", Signed: true}); err != nil {
		t.Fatal(err)
	}
	// The node is arm64, so an armhf-only build must not resolve.
	if s, b := doJSON(t, "POST", base+"/jobs", map[string]any{"node_id": nid, "app_id": "mpd", "version": "arm-only"}); s != http.StatusNotFound {
		t.Fatalf("arch mismatch: %d %s", s, b)
	}
	// A revoked build is refused even though it is still registered, and the
	// retirement is reported before the format rule.
	if err := a.cat.SetLifecycle(apt.ID, domain.LifecycleRevoked); err != nil {
		t.Fatal(err)
	}
	s, b := doJSON(t, "POST", base+"/jobs", map[string]any{"node_id": nid, "app_id": "mpd", "version": "apt"})
	if s != http.StatusBadRequest || mustJSON(t, b)["message_code"] != "errors.component_version_retired" {
		t.Fatalf("revoked apt row: %d %s", s, b)
	}

	// The synthesized namespace belongs to the server: an operator cannot create
	// a template under a reserved id and shadow a component install.
	if s, b := doJSON(t, "POST", base+"/boms", map[string]any{
		"bom_id": "component:mpd@apt", "role": "full",
		"apps": []map[string]any{{"app_id": "mpd", "version": "apt"}},
	}); s != http.StatusBadRequest || !strings.Contains(string(b), "bom_id_reserved") {
		t.Fatalf("reserved bom_id: %d %s", s, b)
	}
	if s, b := doJSON(t, "GET", base+"/boms/component:mpd@apt", nil); s != http.StatusOK {
		t.Fatalf("the reserved id must still resolve for the terminal: %d %s", s, b)
	}
	// An unknown non-reserved id keeps answering 404, not an empty synthesis.
	if s, b := doJSON(t, "GET", base+"/boms/nope", nil); s != http.StatusNotFound {
		t.Fatalf("unknown template: %d %s", s, b)
	}
}
