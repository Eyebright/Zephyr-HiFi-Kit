package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A hardened install (ProtectSystem=strict, unprivileged service account,
// root-owned /usr/bin/hifihub-server) cannot swap its own binary at all. These
// tests cover the handoff that replaced the doomed write: the request file, the
// three outcomes from the root helper, and the message when there is no helper.

// hardenedFeed serves a fake release feed with a valid bundle for ver/arch.
func hardenedFeed(t *testing.T, ver, arch string) string {
	t.Helper()
	tarBytes, _ := buildBundle(t, ver, arch)
	tarName := "Zephyr-HiFi-Kit-server-" + ver + ".tar.gz"
	mux := http.NewServeMux()
	mux.HandleFunc("/feed", func(w http.ResponseWriter, r *http.Request) {
		jsonFeedHandler("v"+ver, tarName, "http://"+r.Host+"/asset/"+tarName, "sha256:"+sha(tarBytes), int64(len(tarBytes)))(w, r)
	})
	mux.HandleFunc("/asset/", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(tarBytes) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL + "/feed"
}

// readOnlyTarget stands in for /usr/bin under ProtectSystem=strict: the sibling
// file the copy-then-rename swap needs cannot be created because that exact path
// is a directory, which fails the writability probe the same way on every OS.
func readOnlyTarget(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "hifihub-server")
	if err := os.WriteFile(exe, []byte("OLDBINARY"), 0o755); err != nil {
		t.Fatal(err)
	}
	blocked := exe + ".wtest"
	if err := os.RemoveAll(blocked); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

// handoffScratch is the temp root for the hardened suite. t.TempDir() lives under
// /tmp, and the PrivateTmp guard refuses a stage dir there because a root helper
// cannot see a sandboxed /tmp — which is the whole point of TestApplyPrivateTmp
// StageDirIsRejected. So the handoff tests work from a scratch dir beside the
// package instead (covered by .tmp-*/ in .gitignore).
func handoffScratch(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join(".tmp-hardened", t.Name()))
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"/tmp", "/var/tmp"} {
		if abs == private || strings.HasPrefix(abs, private+"/") {
			t.Fatalf("scratch dir %s is still inside the private /tmp", abs)
		}
	}
	if err := os.RemoveAll(abs); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(".tmp-hardened", t.Name())) })
	return abs
}

func hardenedOptions(t *testing.T, ver, arch string) (Options, string) {
	t.Helper()
	tmp := handoffScratch(t)
	unit := filepath.Join(tmp, "hifihub-apply-update.path")
	if err := os.WriteFile(unit, []byte("[Path]\nPathExists=/var/lib/zephyr-music-server/update/pending.upgrade\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opt := Options{
		Current:     "0.3.0",
		FeedURL:     hardenedFeed(t, ver, arch),
		SelfEnabled: true,
		GOARCH:      arch,
		DistDir:     filepath.Join(tmp, "dist"),
		StageDir:    filepath.Join(tmp, "stage"),
		Executable:  readOnlyTarget(t, filepath.Join(tmp, "bin")),
		HelperUnit:  unit,
		HandoffWait: 3 * time.Second,
		Restart:     func() error { t.Error("root helper owns the restart; opt.Restart must not run"); return nil },
	}
	if err := os.MkdirAll(opt.StageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return opt, tmp
}

// pendingFields parses the request file the way the shell helper does.
func pendingFields(t *testing.T, stage string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(stage, pendingMarker))
	if err != nil {
		t.Fatalf("pending request not written: %v", err)
	}
	fields := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf("unparseable pending line %q", line)
		}
		fields[k] = v
	}
	return fields
}

func TestApplyHandsOffToRootHelper(t *testing.T) {
	ver, arch := "0.60", "amd64"
	opt, _ := hardenedOptions(t, ver, arch)
	stage := opt.StageDir

	written := make(chan string, 1)
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if raw, err := os.ReadFile(filepath.Join(stage, pendingMarker)); err == nil && len(raw) > 0 {
				// The helper acknowledges, consumes the request and restarts the
				// unit itself.
				if err := os.WriteFile(filepath.Join(stage, appliedMarker), []byte("ok "+ver+"\n"), 0o644); err != nil {
					written <- "ack: " + err.Error()
					return
				}
				_ = os.Remove(filepath.Join(stage, pendingMarker))
				written <- string(raw)
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		written <- ""
	}()

	h := newHarness(t, NewFeed(opt.FeedURL), opt)
	st, err := h.sv.Apply(context.Background())
	if err != nil {
		t.Fatalf("handoff apply: %v (state=%+v)", err, st)
	}
	pending := <-written
	if pending == "" {
		t.Fatal("root helper never saw a request")
	}
	if st.State != "restarting" || !st.RestartReq {
		t.Fatalf("state after accepted handoff = %+v", st)
	}
	// A read-only install means the running process provably did not swap itself.
	if b, _ := os.ReadFile(opt.Executable); string(b) != "OLDBINARY" {
		t.Fatalf("service swapped a binary it cannot write: %q", b)
	}
	if _, err := os.Stat(filepath.Join(stage, pendingMarker)); !os.IsNotExist(err) {
		t.Fatalf("stale pending request left behind: %v", err)
	}
}

func TestApplyHandoffRequestFields(t *testing.T) {
	ver, arch := "0.61", "arm64"
	opt, _ := hardenedOptions(t, ver, arch)
	opt.HandoffWait = 100 * time.Millisecond
	h := newHarness(t, NewFeed(opt.FeedURL), opt)
	if _, err := h.sv.Apply(context.Background()); err != nil {
		t.Fatalf("apply: %v", err)
	}
	f := pendingFields(t, opt.StageDir)
	if f["version"] != ver || f["arch"] != arch {
		t.Fatalf("version/arch in request: %q/%q", f["version"], f["arch"])
	}
	if f["binary"] != "server/hifihub-server-linux-"+arch {
		t.Fatalf("binary path in request: %q", f["binary"])
	}
	if f["exe"] != opt.Executable {
		t.Fatalf("exe in request: %q want %q", f["exe"], opt.Executable)
	}
	if !strings.HasPrefix(f["tarball"], opt.StageDir) || !strings.HasSuffix(f["tarball"], ".tar.gz") {
		t.Fatalf("tarball must be staged inside the handoff dir: %q", f["tarball"])
	}
	for _, key := range []string{"tar_sha256", "bin_sha256"} {
		if len(f[key]) != 64 || strings.ContainsAny(f[key], "ghijklmnopqrstuvwxyz") {
			t.Fatalf("%s is not a lowercase sha256: %q", key, f[key])
		}
	}
	if _, err := os.Stat(f["tarball"]); err != nil {
		t.Fatalf("request points at a tarball that is not there: %v", err)
	}
}

func TestApplyHandoffSurfacesRejection(t *testing.T) {
	ver, arch := "0.62", "amd64"
	opt, _ := hardenedOptions(t, ver, arch)
	stage := opt.StageDir
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(filepath.Join(stage, pendingMarker)); err == nil {
				_ = os.WriteFile(filepath.Join(stage, rejectedMarker),
					[]byte("Zephyr-HiFi-Kit-server-0.62.tar.gz 与更新源不一致\n"), 0o644)
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	h := newHarness(t, NewFeed(opt.FeedURL), opt)
	st, err := h.sv.Apply(context.Background())
	if err == nil {
		t.Fatal("expected the helper's rejection to reach the caller")
	}
	if !strings.Contains(err.Error(), "与更新源不一致") {
		t.Fatalf("rejection reason not surfaced: %v", err)
	}
	if st.State != "failed" {
		t.Fatalf("state after rejection = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(stage, pendingMarker)); !os.IsNotExist(err) {
		t.Fatal("rejected request must be consumed, not retried forever")
	}
}

func TestApplyReadOnlyWithoutHelperExplainsItself(t *testing.T) {
	ver, arch := "0.63", "amd64"
	opt, tmp := hardenedOptions(t, ver, arch)
	opt.HelperUnit = filepath.Join(tmp, "not-installed.path")
	h := newHarness(t, NewFeed(opt.FeedURL), opt)
	st, err := h.sv.Apply(context.Background())
	if err == nil {
		t.Fatal("expected a failure that says what root has to do")
	}
	msg := err.Error()
	for _, want := range []string{"只读", "root 置换助手", "install -m 0755", "systemctl restart"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message missing %q: %s", want, msg)
		}
	}
	if st.State != "failed" {
		t.Fatalf("state = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(opt.StageDir, pendingMarker)); !os.IsNotExist(err) {
		t.Fatal("no request may be left for a helper that is not installed")
	}
}

func TestApplyHandoffTimesOutAsStaged(t *testing.T) {
	ver, arch := "0.64", "amd64"
	opt, _ := hardenedOptions(t, ver, arch)
	h := newHarness(t, NewFeed(opt.FeedURL), opt)
	st, err := h.sv.Apply(context.Background())
	if err != nil {
		t.Fatalf("an idle helper is not an error: %v", err)
	}
	if st.State != "staged" {
		t.Fatalf("state after timeout = %+v", st)
	}
	if !strings.Contains(st.Detail, "hifihub-apply-update.path") {
		t.Fatalf("detail should name the unit to check: %q", st.Detail)
	}
	if _, err := os.Stat(filepath.Join(opt.StageDir, pendingMarker)); err != nil {
		t.Fatalf("the request must survive for the helper to pick up later: %v", err)
	}
}

func TestApplyPrivateTmpStageDirIsRejected(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the PrivateTmp guard is about the Linux systemd sandbox")
	}
	ver, arch := "0.65", "amd64"
	opt, _ := hardenedOptions(t, ver, arch)
	stage := filepath.Join(os.TempDir(), "zhk-private-stage")
	if err := os.MkdirAll(stage, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stage) })
	opt.StageDir = stage
	h := newHarness(t, NewFeed(opt.FeedURL), opt)
	_, err := h.sv.Apply(context.Background())
	if err == nil || !strings.Contains(err.Error(), "私有 /tmp") {
		t.Fatalf("expected the private /tmp explanation, got %v", err)
	}
}

// TestRootHelperMarkerNamesAgreeWithGo pins the handoff protocol against the shell
// helper that reads it: the marker file names and the request keys are restated in
// two languages, and a drift on either side strands every upgrade on a hardened
// install with no error anywhere.
func TestRootHelperMarkerNamesAgreeWithGo(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "packaging", "server", "hifihub-apply-update"))
	if err != nil {
		t.Fatalf("root helper missing: %v", err)
	}
	helper := strings.ReplaceAll(string(raw), "\r\n", "\n")
	for _, marker := range []string{pendingMarker, appliedMarker, rejectedMarker} {
		if !strings.Contains(helper, marker) {
			t.Errorf("helper does not handle the %q marker", marker)
		}
	}
	for _, key := range []string{"version", "arch", "tarball", "tar_sha256", "binary", "bin_sha256", "exe"} {
		if !strings.Contains(helper, key+")") {
			t.Errorf("helper does not parse the %q request key", key)
		}
	}
	if !strings.Contains(helper, "systemctl restart") {
		t.Error("helper is expected to restart the unit itself")
	}
	// Two-part tags are this project's full-release form (v1.09); a regex that
	// only accepts three parts rejects every real upgrade.
	if !strings.Contains(helper, `^[0-9]+\.[0-9]+(\.[0-9]+)?$`) {
		t.Error("helper does not accept the two-part release version form")
	}
	unit, err := os.ReadFile(filepath.Join("..", "..", "packaging", "server", "hifihub-apply-update.path"))
	if err != nil {
		t.Fatalf("path unit missing: %v", err)
	}
	if !strings.Contains(strings.ReplaceAll(string(unit), "\r\n", "\n"), pendingMarker) {
		t.Error("path unit does not watch the pending request marker")
	}
	goDefault, err := os.ReadFile("update.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(goDefault), defaultHelperUnit) {
		t.Errorf("the Go default helper unit path must be the installed unit: %s", defaultHelperUnit)
	}
}
