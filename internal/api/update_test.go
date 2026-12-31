package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/audit"
	"hifihub/server/internal/bom"
	"hifihub/server/internal/catalog"
	"hifihub/server/internal/commands"
	"hifihub/server/internal/config"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/license"
	"hifihub/server/internal/node"
	"hifihub/server/internal/signature"
	"hifihub/server/internal/store"
	"hifihub/server/internal/task"
	"hifihub/server/internal/update"
)

type offlineFeed struct{}

func (offlineFeed) Latest(context.Context) (update.Release, error) {
	return update.Release{}, errors.New("feed unreachable")
}

func setupUpdate(t *testing.T, feed update.Feed, opt update.Options) (string, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ver := signature.New("dev", "")
	nodes := node.New(st, 90*time.Second)
	cat := catalog.New(st)
	lic := license.New(st, ver)
	cmds := commands.New(st)
	tasks := task.New(st, nodes, bom.New(st, cat), cat, false, time.Minute)
	if opt.DistDir == "" {
		opt.DistDir = filepath.Join(dir, "dist")
	}
	upd := update.New(st, nodes, cmds, tasks, lic, ver, feed, opt)
	a := New(config.Config{DataDir: dir}, Deps{Nodes: nodes, Commands: cmds, Tasks: tasks, License: lic, Audit: audit.New(st), Update: upd})
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	setupTestAdmin(t, srv.URL)
	return srv.URL + "/api/v1", st
}

func insertUpdNode(t *testing.T, st *store.Store, id, arch, ver string) {
	t.Helper()
	_, err := st.DB.Exec(`INSERT INTO nodes
		(node_id,alias,arch,status,agent_version,authorized,playing,play_protect,registered_at,last_seen)
		VALUES(?,?,?,?,?,1,0,1,?,?)`, id, id, arch, domain.NodeOnline, ver, time.Now().Unix(), time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
}

func writeUpdDist(t *testing.T, dir, ver, arch string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	deb := fmt.Sprintf("hifihub-agent_%s_%s.deb", ver, arch)
	if err := os.WriteFile(filepath.Join(dir, deb), []byte("deb"), 0o644); err != nil {
		t.Fatal(err)
	}
	sums := fmt.Sprintf("%s  %s\n", "0000000000000000000000000000000000000000000000000000000000000000", deb)
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateStatusRoute(t *testing.T) {
	base, _ := setupUpdate(t, offlineFeed{}, update.Options{Current: "0.3.0"})
	s, b := doJSON(t, "GET", base+"/update/status", nil)
	if s != 200 {
		t.Fatalf("status: %d %s", s, b)
	}
	var out struct {
		Server   domain.ServerUpdateState `json:"server"`
		Policy   domain.FleetUpdatePolicy `json:"policy"`
		Manifest struct {
			Kind    string `json:"kind"`
			Channel string `json:"channel"`
			URL     string `json:"url"`
			Trust   string `json:"trust"`
		} `json:"manifest"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Server.Current != "0.3.0" {
		t.Fatalf("current=%q", out.Server.Current)
	}
	// The console renders the release source straight from this object, so it has to
	// be present and self-describing even before the first successful sync.
	if out.Manifest.Kind != "github" || out.Manifest.Trust != "none" {
		t.Fatalf("manifest=%+v", out.Manifest)
	}
}

func TestUpdateStatusReportsManifestSource(t *testing.T) {
	base, _ := setupUpdate(t, offlineFeed{}, update.Options{
		Current: "0.3.0", Channel: "beta", ManifestURL: "https://mirror.internal/update/v1/beta.json",
	})
	s, b := doJSON(t, "GET", base+"/update/status", nil)
	if s != 200 {
		t.Fatalf("status: %d %s", s, b)
	}
	var out struct {
		Manifest struct {
			Kind    string `json:"kind"`
			Channel string `json:"channel"`
			URL     string `json:"url"`
			Trust   string `json:"trust"`
		} `json:"manifest"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Manifest.Kind != "manifest" || out.Manifest.Channel != "beta" ||
		out.Manifest.URL != "https://mirror.internal/update/v1/beta.json" || out.Manifest.Trust != "none" {
		t.Fatalf("manifest=%+v", out.Manifest)
	}
}

func TestUpdateCheckOfflineRoute(t *testing.T) {
	base, _ := setupUpdate(t, offlineFeed{}, update.Options{Current: "0.3.0"})
	s, b := doJSON(t, "POST", base+"/update/check", map[string]any{})
	if s != 200 {
		t.Fatalf("check: %d %s", s, b)
	}
	var st domain.ServerUpdateState
	_ = json.Unmarshal(b, &st)
	if st.State != "offline" {
		t.Fatalf("state=%q", st.State)
	}
}

func TestUpdateAutoToggleRoute(t *testing.T) {
	base, _ := setupUpdate(t, offlineFeed{}, update.Options{Current: "0.3.0", AutoApply: true})
	s, b := doJSON(t, "POST", base+"/update/auto", map[string]any{"auto_apply": false})
	if s != 200 {
		t.Fatalf("auto: %d %s", s, b)
	}
	var st domain.ServerUpdateState
	_ = json.Unmarshal(b, &st)
	if st.AutoApply {
		t.Fatal("auto_apply not disabled")
	}
}

func TestUpdateApplyOfflineRoute(t *testing.T) {
	base, _ := setupUpdate(t, offlineFeed{}, update.Options{Current: "0.3.0"})
	s, _ := doJSON(t, "POST", base+"/update/apply", map[string]any{})
	if s != 400 {
		t.Fatalf("apply with unreachable feed should be 400, got %d", s)
	}
}

// The apply route must hand the upgrade to the background and answer before
// the bundle finishes: the console used to sit on the request until its own
// timeout aborted it, which cancelled the server-side download mid-flight.
func TestUpdateApplyAcceptedAndInFlight(t *testing.T) {
	hold := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/feed" {
			_, _ = w.Write([]byte(`{"tag_name":"v9.9.9","assets":[{"name":"Zephyr-HiFi-Kit-server-9.9.9.tar.gz",` +
				`"browser_download_url":"http://` + r.Host + `/bundle.tar.gz"}]}`))
			return
		}
		<-hold
		_, _ = w.Write([]byte("not a bundle"))
	}))
	defer srv.Close()
	defer close(hold)
	base, _ := setupUpdate(t, update.NewFeed(srv.URL+"/feed"), update.Options{
		Current: "0.3.0", FeedURL: srv.URL + "/feed", GOARCH: "amd64",
		Executable: filepath.Join(t.TempDir(), "exe"), StageDir: t.TempDir(),
	})

	s, b := doJSON(t, "POST", base+"/update/apply", map[string]any{})
	if s != http.StatusAccepted {
		t.Fatalf("apply should be 202 while the fetch is held open, got %d %s", s, b)
	}
	var st domain.ServerUpdateState
	if err := json.Unmarshal(b, &st); err != nil || st.State != "applying" {
		t.Fatalf("state=%+v err=%v body=%s", st, err, b)
	}
	s3, b3 := doJSON(t, "GET", base+"/update/status", nil)
	if s3 != http.StatusOK {
		t.Fatalf("status: %d %s", s3, b3)
	}
	s2, b2 := doJSON(t, "POST", base+"/update/apply", map[string]any{})
	if s2 != http.StatusConflict || !strings.Contains(string(b2), "update_apply_in_flight") {
		t.Fatalf("second apply: %d %s (status %d %s)", s2, b2, s3, b3)
	}
}

func TestUpdateFleetPolicyRoute(t *testing.T) {
	base, _ := setupUpdate(t, offlineFeed{}, update.Options{Current: "0.4.0"})
	s, b := doJSON(t, "POST", base+"/update/fleet/policy", map[string]any{
		"enabled": true, "max_parallel": 4, "max_attempts": 5, "ring_percent": 50,
	})
	if s != 200 {
		t.Fatalf("policy: %d %s", s, b)
	}
	var p domain.FleetUpdatePolicy
	_ = json.Unmarshal(b, &p)
	if p.MaxParallel != 4 || !p.Enabled {
		t.Fatalf("policy=%+v", p)
	}
	s, _ = doJSON(t, "POST", base+"/update/fleet/policy", map[string]any{
		"enabled": true, "max_parallel": 0, "max_attempts": 3, "ring_percent": 20,
	})
	if s != 400 {
		t.Fatalf("invalid policy should be 400, got %d", s)
	}
}

func TestUpdateFleetConvergeAndRetryRoute(t *testing.T) {
	dir := t.TempDir()
	dist := filepath.Join(dir, "dist")
	writeUpdDist(t, dist, "0.4.0", "amd64")
	base, st := setupUpdate(t, offlineFeed{}, update.Options{
		Current: "0.4.0", FleetEnabled: true, MaxParallel: 2, MaxAttempts: 3, RingPercent: 100, DistDir: dist,
	})
	insertUpdNode(t, st, "n1", "amd64", "0.3.0")
	s, b := doJSON(t, "POST", base+"/update/fleet/converge", map[string]any{})
	if s != 200 {
		t.Fatalf("converge: %d %s", s, b)
	}
	var rep update.FleetReport
	_ = json.Unmarshal(b, &rep)
	if rep.Counts["upgrading"] != 1 || rep.Target != "0.4.0" {
		t.Fatalf("report=%+v", rep)
	}
	s, b = doJSON(t, "GET", base+"/update/fleet", nil)
	if s != 200 {
		t.Fatalf("fleet: %d %s", s, b)
	}
	s, _ = doJSON(t, "POST", base+"/update/fleet/n1/retry", map[string]any{})
	if s != 200 {
		t.Fatalf("retry known node should be 200, got %d", s)
	}
	s, _ = doJSON(t, "POST", base+"/update/fleet/ghost/retry", map[string]any{})
	if s != 404 {
		t.Fatalf("retry unknown node should be 404, got %d", s)
	}
}

func TestNodeUpgradeEndpoint(t *testing.T) {
	dir := t.TempDir()
	dist := filepath.Join(dir, "dist")
	writeUpdDist(t, dist, "0.4.0", "amd64")
	base, st := setupUpdate(t, offlineFeed{}, update.Options{
		Current: "0.4.0", FleetEnabled: true, DistDir: dist,
	})
	insertUpdNode(t, st, "n1", "amd64", "0.3.0")
	insertUpdNode(t, st, "playing", "amd64", "0.3.0")
	if _, err := st.DB.Exec(`UPDATE nodes SET playing=1 WHERE node_id='playing'`); err != nil {
		t.Fatal(err)
	}
	insertUpdNode(t, st, "audio", "amd64", "0.3.0")
	if _, err := st.DB.Exec(`UPDATE nodes SET build_flavor='audio' WHERE node_id='audio'`); err != nil {
		t.Fatal(err)
	}

	s, b := doJSON(t, "POST", base+"/nodes/n1/upgrade", map[string]any{})
	if s != 200 {
		t.Fatalf("upgrade: %d %s", s, b)
	}
	var got domain.NodeUpdateState
	if err := json.Unmarshal(b, &got); err != nil || got.State != "upgrading" || got.Target != "0.4.0" {
		t.Fatalf("state=%s err=%v", b, err)
	}
	s, b = doJSON(t, "POST", base+"/nodes/n1/upgrade", map[string]any{})
	if s != 409 {
		t.Fatalf("repeat upgrade: %d %s", s, b)
	}
	s, b = doJSON(t, "POST", base+"/nodes/playing/upgrade", map[string]any{})
	if s != 409 {
		t.Fatalf("playing upgrade: %d %s", s, b)
	}
	s, b = doJSON(t, "POST", base+"/nodes/audio/upgrade", map[string]any{})
	if s != 409 || !strings.Contains(string(b), "自动下载终端包失败") {
		t.Fatalf("audio without package and offline feed: %d %s", s, b)
	}
	s, _ = doJSON(t, "POST", base+"/nodes/ghost/upgrade", map[string]any{})
	if s != 404 {
		t.Fatalf("unknown node: %d", s)
	}
}

func TestSettingsMaintenanceVersionsRoute(t *testing.T) {
	// Without the update service the card gets one honest 503, not four blank panels.
	a := adminTestAPI(t)
	cookie := adminTestSetup(t, a)
	r := adminTestRequest("GET", "")
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	a.settingsMaintenanceVersions(w, r)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "update_unavailable") {
		t.Fatalf("nil-update service answer: %d %s", w.Code, w.Body.String())
	}
	// With it, one read carries all four sections.
	base, _ := setupUpdate(t, offlineFeed{}, update.Options{Current: "0.3.0"})
	s, b := doJSON(t, "GET", base+"/settings/maintenance/versions", nil)
	if s != http.StatusOK {
		t.Fatalf("versions: %d %s", s, b)
	}
	var out struct {
		Server struct {
			Current string `json:"current"`
		} `json:"server"`
		Manifest map[string]any  `json:"manifest"`
		Fleet    struct {
			Target string `json:"target"`
		} `json:"fleet"`
		Android map[string]any `json:"android"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Server.Current != "0.3.0" || out.Fleet.Target != "0.3.0" {
		t.Fatalf("aggregate = %s", b)
	}
	if out.Manifest == nil || out.Android == nil {
		t.Fatalf("missing sections: %s", b)
	}
}

// The scrub pair: preview is a plain read, execution demands the SCRUB word plus
// a live token, and the deletion really lands on the staged residue.
func TestSettingsScrubRoute(t *testing.T) {
	a := adminTestAPI(t)
	cookie := adminTestSetup(t, a)
	r := adminTestRequest("GET", "")
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	a.settingsScrubPreview(w, r)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "update_unavailable") {
		t.Fatalf("nil-service preview: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	a.settingsScrub(w, adminTestRequest("POST", "{}"))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil-service scrub: %d", w.Code)
	}

	stage := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stage, "extracted-0.1.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	base, _ := setupUpdate(t, offlineFeed{}, update.Options{Current: "0.4.0", StageDir: stage, FeedCacheDir: t.TempDir()})

	s, b := doJSON(t, "GET", base+"/settings/maintenance/scrub-preview", nil)
	if s != http.StatusOK {
		t.Fatalf("preview: %d %s", s, b)
	}
	var pv struct {
		Items []struct {
			ID        string `json:"id"`
			Count     int    `json:"count"`
			Deletable bool   `json:"deletable"`
			Reason    string `json:"reason"`
		} `json:"items"`
		Token string `json:"preview_token"`
	}
	if err := json.Unmarshal(b, &pv); err != nil {
		t.Fatal(err)
	}
	if len(pv.Items) != 8 || pv.Token == "" {
		t.Fatalf("preview shape = %s", b)
	}
	var stageCount int
	seen := map[string]bool{}
	for _, it := range pv.Items {
		seen[it.ID] = true
		if it.ID == "stage" {
			stageCount = it.Count
		}
		if it.ID == "browse-cache" && (it.Deletable || it.Reason != "auto_prune") {
			t.Fatalf("browse-cache row = %+v", it)
		}
	}
	for _, id := range []string{"stage", "feed-cache", "dist-packages", "update-nodes", "volume-discoveries", "browse-cache", "command-history", "task-history"} {
		if !seen[id] {
			t.Fatalf("preview missing %s: %s", id, b)
		}
	}
	if stageCount != 1 {
		t.Fatalf("stage count = %s", b)
	}

	s, b = doJSON(t, "POST", base+"/settings/maintenance/scrub", map[string]any{"items": []string{"stage"}})
	if s != http.StatusBadRequest || !strings.Contains(string(b), "scrub_confirmation_required") {
		t.Fatalf("missing confirm: %d %s", s, b)
	}
	s, b = doJSON(t, "POST", base+"/settings/maintenance/scrub", map[string]any{
		"confirm": "SCRUB", "preview_token": pv.Token, "items": []string{"secrets"},
	})
	if s != http.StatusBadRequest || !strings.Contains(string(b), "scrub_item_invalid") {
		t.Fatalf("unknown item: %d %s", s, b)
	}
	s, b = doJSON(t, "POST", base+"/settings/maintenance/scrub", map[string]any{
		"confirm": "SCRUB", "preview_token": pv.Token, "items": []string{"browse-cache"},
	})
	if s != http.StatusBadRequest || !strings.Contains(string(b), "scrub_item_invalid") {
		t.Fatalf("report-only item: %d %s", s, b)
	}
	s, b = doJSON(t, "POST", base+"/settings/maintenance/scrub", map[string]any{
		"confirm": "SCRUB", "preview_token": "deadbeef", "items": []string{"stage"},
	})
	if s != http.StatusConflict || !strings.Contains(string(b), "scrub_preview_mismatch") {
		t.Fatalf("stale token: %d %s", s, b)
	}

	s, b = doJSON(t, "POST", base+"/settings/maintenance/scrub", map[string]any{
		"confirm": "SCRUB", "preview_token": pv.Token, "items": []string{"stage"},
	})
	if s != http.StatusOK {
		t.Fatalf("scrub: %d %s", s, b)
	}
	var rep struct {
		FreedBytes int64 `json:"freed_bytes"`
		Items      []struct {
			ID      string `json:"id"`
			Deleted int    `json:"deleted"`
		} `json:"items"`
	}
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Items) != 1 || rep.Items[0].ID != "stage" || rep.Items[0].Deleted != 1 {
		t.Fatalf("report = %s", b)
	}
	if _, err := os.Stat(filepath.Join(stage, "extracted-0.1.0")); !os.IsNotExist(err) {
		t.Fatal("staged residue survived the scrub")
	}
}
