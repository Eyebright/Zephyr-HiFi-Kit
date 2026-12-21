package commands

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hifihub/agent/internal/serverclient"
)

type tarFile struct {
	name     string
	content  string
	typeflag byte
	linkname string
	mode     int64
}

func buildAgentTarGz(t *testing.T, files []tarFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		typ := f.typeflag
		if typ == 0 {
			typ = tar.TypeReg
		}
		mode := f.mode
		if mode == 0 {
			mode = 0o755
		}
		hdr := &tar.Header{
			Name:     f.name,
			Mode:     mode,
			Size:     int64(len(f.content)),
			Typeflag: typ,
			Linkname: f.linkname,
		}
		if typ != tar.TypeReg && typ != tar.TypeRegA {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg || typ == tar.TypeRegA {
			if _, err := tw.Write([]byte(f.content)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func tarUpgradeParams(content []byte) serverclient.CommandParams {
	return serverclient.CommandParams{
		Version: "0.4.0", Arch: "amd64",
		SHA256: sumOf(content), URL: "/dl/hifihub-agent_0.4.0_linux_amd64.tar.gz",
	}
}

func newTarExec(t *testing.T, currentVer string, archive []byte, run *fakeRunner, lookPath func(string) (string, error)) (*Executor, string, string) {
	t.Helper()
	e := newUpgradeExec(t, currentVer, "amd64", fakeDownload(archive, sumOf(archive), nil), run, false, true)
	if lookPath != nil {
		e.lookPath = lookPath
	}
	root := t.TempDir()
	bin := filepath.Join(root, "bin", "hifihub-agent")
	unit := filepath.Join(root, "systemd", "hifihub-agent.service")
	e.agentBinPath, e.agentUnitPath = bin, unit
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("OLD-BIN"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte("OLD-UNIT"), 0o644); err != nil {
		t.Fatal(err)
	}
	return e, bin, unit
}

func onlySystemctl(name string) (string, error) {
	if name == "dpkg" {
		return "", errors.New("not found")
	}
	return "/usr/bin/tool", nil
}

func hasCall(calls [][]string, want ...string) bool {
	for _, c := range calls {
		if len(c) != len(want) {
			continue
		}
		match := true
		for i := range want {
			if c[i] != want[i] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func TestUpgradeFormatDetection(t *testing.T) {
	e := New(&fakeRunner{}, "http://server", nil, nil)
	for _, tc := range []struct {
		name     string
		lookPath func(string) (string, error)
		want     string
	}{
		{"dpkg wins when both exist", func(string) (string, error) { return "/usr/bin/tool", nil }, UpgradeFormatDeb},
		{"systemd only host", onlySystemctl, UpgradeFormatTarGz},
		{"dpkg only host", func(name string) (string, error) {
			if name == "dpkg" {
				return "/usr/bin/dpkg", nil
			}
			return "", errors.New("not found")
		}, UpgradeFormatDeb},
		{"neither tool", func(string) (string, error) { return "", errors.New("not found") }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e.lookPath = tc.lookPath
			if got := e.UpgradeFormat(); got != tc.want {
				t.Fatalf("UpgradeFormat()=%q want %q", got, tc.want)
			}
		})
	}
}

func TestAgentTarGzUpgradeSuccess(t *testing.T) {
	archive := buildAgentTarGz(t, []tarFile{
		{name: "hifihub-agent", content: "NEW-BIN", mode: 0o755},
		{name: "hifihub-agent.service", content: "NEW-UNIT", mode: 0o644},
	})
	run := &fakeRunner{}
	e, bin, unit := newTarExec(t, "0.3.0", archive, run, onlySystemctl)
	res := e.Execute(context.Background(), serverclient.Command{Type: "agent-upgrade", Params: tarUpgradeParams(archive)})
	if res.Status != "ok" {
		t.Fatalf("status=%s log=%s", res.Status, res.Log)
	}
	data, ok := res.Data.(UpgradeData)
	if !ok || !data.Installed || data.Stage != StageRestart {
		t.Fatalf("data=%+v ok=%v log=%s", res.Data, ok, res.Log)
	}
	if b, err := os.ReadFile(bin); err != nil || string(b) != "NEW-BIN" {
		t.Fatalf("binary not replaced: %q %v", b, err)
	}
	if fi, err := os.Stat(bin); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("binary mode=%v err=%v", fi.Mode().Perm(), err)
	}
	if b, err := os.ReadFile(unit); err != nil || string(b) != "NEW-UNIT" {
		t.Fatalf("unit not replaced: %q %v", b, err)
	}
	if fi, err := os.Stat(unit); err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("unit mode=%v err=%v", fi.Mode().Perm(), err)
	}
	if !hasCall(run.calls, "systemctl", "daemon-reload") {
		t.Fatalf("daemon-reload not called: %v", run.calls)
	}
	if !hasCall(run.calls, "systemd-run", "--scope", "--quiet", "systemctl", "restart", "hifihub-agent.service") {
		t.Fatalf("detached restart not called: %v", run.calls)
	}
	if hasCall(run.calls, "dpkg", "--force-confdef", "--force-confold", "-i", filepath.Join(e.dataDir, "updates", "hifihub-agent_0.4.0_linux_amd64.tar.gz")) {
		t.Fatalf("tar.gz upgrade must not call dpkg: %v", run.calls)
	}
}

func TestAgentTarGzRestartWithoutSystemdRun(t *testing.T) {
	archive := buildAgentTarGz(t, []tarFile{
		{name: "hifihub-agent", content: "NEW-BIN"},
		{name: "hifihub-agent.service", content: "NEW-UNIT"},
	})
	lookPath := func(name string) (string, error) {
		if name == "systemd-run" {
			return "", errors.New("not found")
		}
		return onlySystemctl(name)
	}
	run := &fakeRunner{}
	e, _, _ := newTarExec(t, "0.3.0", archive, run, lookPath)
	res := e.Execute(context.Background(), serverclient.Command{Type: "agent-upgrade", Params: tarUpgradeParams(archive)})
	if res.Status != "ok" {
		t.Fatalf("status=%s log=%s", res.Status, res.Log)
	}
	if !hasCall(run.calls, "systemctl", "restart", "hifihub-agent.service") {
		t.Fatalf("direct restart not called: %v", run.calls)
	}
}

func TestAgentTarGzKeepsUnitWhenOmitted(t *testing.T) {
	archive := buildAgentTarGz(t, []tarFile{
		{name: "hifihub-agent", content: "NEW-BIN"},
	})
	run := &fakeRunner{}
	e, bin, unit := newTarExec(t, "0.3.0", archive, run, onlySystemctl)
	res := e.Execute(context.Background(), serverclient.Command{Type: "agent-upgrade", Params: tarUpgradeParams(archive)})
	if res.Status != "ok" {
		t.Fatalf("status=%s log=%s", res.Status, res.Log)
	}
	if b, err := os.ReadFile(bin); err != nil || string(b) != "NEW-BIN" {
		t.Fatalf("binary not replaced: %q %v", b, err)
	}
	if b, err := os.ReadFile(unit); err != nil || string(b) != "OLD-UNIT" {
		t.Fatalf("existing unit should stay untouched: %q %v", b, err)
	}
}

func TestAgentTarGzIdempotent(t *testing.T) {
	run := &fakeRunner{}
	e, bin, unit := newTarExec(t, "0.4.0", nil, run, onlySystemctl)
	called := false
	e.download = func(context.Context, string, string) (string, error) { called = true; return "", nil }
	res := e.Execute(context.Background(), serverclient.Command{Type: "agent-upgrade", Params: tarUpgradeParams([]byte("ignored"))})
	if res.Status != "ok" {
		t.Fatalf("status=%s log=%s", res.Status, res.Log)
	}
	if res.Data.(UpgradeData).Installed {
		t.Fatal("already at target version should not reinstall")
	}
	if called || len(run.calls) != 0 {
		t.Fatalf("idempotent tar.gz path touched download/run: %v", run.calls)
	}
	if b, _ := os.ReadFile(bin); string(b) != "OLD-BIN" {
		t.Fatalf("binary changed on idempotent run: %q", b)
	}
	if b, _ := os.ReadFile(unit); string(b) != "OLD-UNIT" {
		t.Fatalf("unit changed on idempotent run: %q", b)
	}
}

func TestAgentTarGzRequiresSystemctl(t *testing.T) {
	run := &fakeRunner{}
	e, bin, _ := newTarExec(t, "0.3.0", nil, run, func(name string) (string, error) {
		if name == "systemctl" {
			return "", errors.New("not found")
		}
		return "/usr/bin/tool", nil
	})
	called := false
	e.download = func(context.Context, string, string) (string, error) { called = true; return "", nil }
	res := e.Execute(context.Background(), serverclient.Command{Type: "agent-upgrade", Params: tarUpgradeParams([]byte("ignored"))})
	if res.Status != "err" || !strings.Contains(res.Log, "systemctl") {
		t.Fatalf("missing systemctl not surfaced: %+v", res)
	}
	if data := res.Data.(UpgradeData); data.Stage != "" {
		t.Fatalf("stage=%q want empty before transfer", data.Stage)
	}
	if called || len(run.calls) != 0 {
		t.Fatalf("missing systemctl must not download or run: %v", run.calls)
	}
	if b, _ := os.ReadFile(bin); string(b) != "OLD-BIN" {
		t.Fatalf("binary changed despite refusal: %q", b)
	}
}

func TestAgentTarGzRejectsBadArchives(t *testing.T) {
	cases := []struct {
		name     string
		files    []tarFile
		wantErr  string
		download []byte
	}{
		{
			name:    "missing binary",
			files:   []tarFile{{name: "hifihub-agent.service", content: "NEW-UNIT"}},
			wantErr: "缺少 hifihub-agent",
		},
		{
			name: "path traversal entry",
			files: []tarFile{
				{name: "hifihub-agent", content: "NEW-BIN"},
				{name: "../evil", content: "EVIL"},
			},
			wantErr: "不安全的安装包条目",
		},
		{
			name: "symlink entry",
			files: []tarFile{
				{name: "hifihub-agent", typeflag: tar.TypeSymlink, linkname: "/bin/sh"},
			},
			wantErr: "拒绝安装包条目类型",
		},
		{
			name:     "corrupt gzip",
			files:    nil,
			download: []byte("not a gzip archive"),
			wantErr:  "解压安装包失败",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var archive []byte
			if tc.download != nil {
				archive = tc.download
			} else {
				archive = buildAgentTarGz(t, tc.files)
			}
			run := &fakeRunner{}
			e, bin, unit := newTarExec(t, "0.3.0", archive, run, onlySystemctl)
			res := e.Execute(context.Background(), serverclient.Command{Type: "agent-upgrade", Params: tarUpgradeParams(archive)})
			if res.Status != "err" || !strings.Contains(res.Log, tc.wantErr) {
				t.Fatalf("status=%s log=%s want %q", res.Status, res.Log, tc.wantErr)
			}
			if data := res.Data.(UpgradeData); data.Stage != StageInstall {
				t.Fatalf("stage=%q want %q", data.Stage, StageInstall)
			}
			if len(run.calls) != 0 {
				t.Fatalf("bad archive ran commands: %v", run.calls)
			}
			if b, _ := os.ReadFile(bin); string(b) != "OLD-BIN" {
				t.Fatalf("binary changed: %q", b)
			}
			if b, _ := os.ReadFile(unit); string(b) != "OLD-UNIT" {
				t.Fatalf("unit changed: %q", b)
			}
		})
	}
}

func TestAgentTarGzRollbackOnDaemonReloadFailure(t *testing.T) {
	archive := buildAgentTarGz(t, []tarFile{
		{name: "hifihub-agent", content: "NEW-BIN"},
		{name: "hifihub-agent.service", content: "NEW-UNIT"},
	})
	run := &fakeRunner{fn: func(name string, args []string) error {
		if name == "systemctl" && len(args) == 1 && args[0] == "daemon-reload" {
			return errors.New("daemon-reload failed")
		}
		return nil
	}}
	e, bin, unit := newTarExec(t, "0.3.0", archive, run, onlySystemctl)
	res := e.Execute(context.Background(), serverclient.Command{Type: "agent-upgrade", Params: tarUpgradeParams(archive)})
	if res.Status != "err" || !strings.Contains(res.Log, "daemon-reload") || !strings.Contains(res.Log, "回滚") {
		t.Fatalf("daemon-reload failure not reported with rollback: %+v", res)
	}
	if data := res.Data.(UpgradeData); data.Stage != StageInstall {
		t.Fatalf("stage=%q want %q", data.Stage, StageInstall)
	}
	if b, _ := os.ReadFile(bin); string(b) != "OLD-BIN" {
		t.Fatalf("binary not rolled back: %q", b)
	}
	if b, _ := os.ReadFile(unit); string(b) != "OLD-UNIT" {
		t.Fatalf("unit not rolled back: %q", b)
	}
	if hasCall(run.calls, "systemd-run", "--scope", "--quiet", "systemctl", "restart", "hifihub-agent.service") ||
		hasCall(run.calls, "systemctl", "restart", "hifihub-agent.service") {
		t.Fatalf("restart ran despite daemon-reload failure: %v", run.calls)
	}
}

func TestAgentTarGzRollbackOnRestartFailure(t *testing.T) {
	archive := buildAgentTarGz(t, []tarFile{
		{name: "hifihub-agent", content: "NEW-BIN"},
		{name: "hifihub-agent.service", content: "NEW-UNIT"},
	})
	run := &fakeRunner{fn: func(name string, args []string) error {
		if name == "systemd-run" {
			return errors.New("restart failed")
		}
		return nil
	}}
	e, bin, unit := newTarExec(t, "0.3.0", archive, run, onlySystemctl)
	res := e.Execute(context.Background(), serverclient.Command{Type: "agent-upgrade", Params: tarUpgradeParams(archive)})
	if res.Status != "err" || !strings.Contains(res.Log, "重启服务失败") || !strings.Contains(res.Log, "已回滚到原版本") {
		t.Fatalf("restart failure not reported with rollback: %+v", res)
	}
	if data := res.Data.(UpgradeData); data.Stage != StageRestart {
		t.Fatalf("stage=%q want %q", data.Stage, StageRestart)
	}
	if b, _ := os.ReadFile(bin); string(b) != "OLD-BIN" {
		t.Fatalf("binary not rolled back: %q", b)
	}
	if b, _ := os.ReadFile(unit); string(b) != "OLD-UNIT" {
		t.Fatalf("unit not rolled back: %q", b)
	}
	reloads := 0
	for _, c := range run.calls {
		if len(c) == 2 && c[0] == "systemctl" && c[1] == "daemon-reload" {
			reloads++
		}
	}
	if reloads < 2 {
		t.Fatalf("rollback should reload systemd after restoring files: %v", run.calls)
	}
}
