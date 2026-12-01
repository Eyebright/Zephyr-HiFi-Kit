package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/api"
	"hifihub/server/internal/secure"
)

const adminTestSecret = "cli-bootstrap-password-1"

// The CLI is the only documented way in on a headless host, so it is tested against
// a real control socket and a real API stack rather than against a fake transport:
// the parts that break in production are the cookie, the Origin header and the
// local-channel mark, and a stub would supply all three by construction.
//
// withTLS mirrors what boot does: the leaf is generated into the data directory and
// handed to the API, so the certificate commands have something real to report.
func startAdminCLITest(t *testing.T, withTLS bool) string {
	t.Helper()
	dir := t.TempDir()
	sockPath := filepath.Join(dir, "admin.sock")
	cfg := configWithSocket(sockPath)
	cfg.DataDir = dir
	// The certificate is only created at boot, and the data directory must be the
	// one the CLI resolves through the environment.
	t.Setenv("HIFIHUB_DATA_DIR", dir)
	a := api.New(cfg, api.Deps{})
	if withTLS {
		cert, err := secure.LoadOrGenerate(dir, []string{"localhost"}, nil, time.Now())
		if err != nil {
			t.Fatalf("generate console leaf: %v", err)
		}
		a.SetConsoleTLS(cert)
	}
	root := http.NewServeMux()
	root.Handle("/api/v1/", a.Handler())
	sock, err := openControlSocket(cfg, api.LocalAdminChannel(root))
	if err != nil {
		t.Skipf("unix sockets unavailable here: %v", err)
	}
	go sock.serve()
	t.Cleanup(func() {
		closeSocket(t, sock)
		a.SetConsoleTLS(nil)
	})
	return dir
}

// runAdminCLI executes a CLI verb with the process streams redirected, returning
// combined output and the exit code.
func runAdminCLI(t *testing.T, stdin string, args ...string) (string, int) {
	t.Helper()
	oldOut, oldErr, oldIn := os.Stdout, os.Stderr, os.Stdin
	rOut, wOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	rIn, wIn, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr, os.Stdin = wOut, wOut, rIn
	done := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(rOut)
		done <- buf.String()
	}()
	// The write side closes as soon as the payload is in: "--password-file -" reads
	// until EOF, and a command that was never fed input must fail rather than hang.
	go func() {
		if stdin != "" {
			_, _ = wIn.Write([]byte(stdin))
		}
		wIn.Close()
	}()
	code := func() int {
		defer func() {
			os.Stdout, os.Stderr, os.Stdin = oldOut, oldErr, oldIn
			wOut.Close()
			rIn.Close()
		}()
		return adminMain(args)
	}()
	out := <-done
	rOut.Close()
	if strings.Contains(out, adminTestSecret) {
		t.Fatalf("CLI echoed the password back: %s", out)
	}
	return out, code
}

func TestAdminCLIInitializesRotatesAndReports(t *testing.T) {
	startAdminCLITest(t, true)
	out, code := runAdminCLI(t, "", "status")
	if code != 0 {
		t.Fatalf("status before init: code = %d out = %s", code, out)
	}
	if !strings.Contains(out, "尚未初始化") {
		t.Fatalf("status should report an unconfigured administrator: %s", out)
	}
	if strings.Contains(out, "HTTPS 监听: 未启用") {
		t.Fatalf("a listener exists here; status must not claim otherwise: %s", out)
	}
	if !strings.Contains(out, "admin cert show") {
		t.Fatalf("status should say how to see the console address: %s", out)
	}

	pwFile := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(pwFile, []byte(adminTestSecret+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, code = runAdminCLI(t, "", "init", "--name", "机房管理员", "--password-file", pwFile)
	if code != 0 {
		t.Fatalf("init: code = %d out = %s", code, out)
	}
	if !strings.Contains(out, "管理员已创建") || !strings.Contains(out, "证书指纹") {
		t.Fatalf("init output = %s", out)
	}
	if strings.Contains(out, "PRIVATE KEY") {
		t.Fatal("init leaked key material")
	}

	// A second init must be refused rather than silently replacing the credential.
	if out, code := runAdminCLI(t, "", "init", "--name", "x", "--password-file", pwFile); code == 0 {
		t.Fatalf("repeat init should fail: %s", out)
	}

	out, code = runAdminCLI(t, "", "status")
	if code != 0 || !strings.Contains(out, "已初始化") {
		t.Fatalf("status after init: code = %d out = %s", code, out)
	}
	if !strings.Contains(out, "本机会话: 已获得") {
		t.Fatalf("the socket should auto-authenticate: %s", out)
	}
	// The address and fingerprint are what the operator types on the phone and
	// compares against the browser warning, so status has to surface them once signed in.
	if !strings.Contains(out, "8443") || !strings.Contains(out, "指纹:") {
		t.Fatalf("status should show the HTTPS entry point: %s", out)
	}

	// The rotate path is the locked-out operator's story: no old password is asked
	// for, because the socket itself is the proof of host control.
	rotated := "cli-rotated-password-22"
	if err := os.WriteFile(pwFile, []byte(rotated), 0600); err != nil {
		t.Fatal(err)
	}
	if out, code := runAdminCLI(t, "", "passwd", "--password-file", pwFile); code != 0 {
		t.Fatalf("passwd: code = %d out = %s", code, out)
	} else if !strings.Contains(out, "密码已更新") {
		t.Fatalf("passwd output = %s", out)
	}

	// Stdin is the other accepted source, so an operator can avoid writing the
	// secret to a file at all.
	if out, code := runAdminCLI(t, "cli-piped-password-333\n", "passwd", "--password-file", "-"); code != 0 {
		t.Fatalf("piped passwd: code = %d out = %s", code, out)
	}
	// Too short to survive an offline crack, so it must fail before the request.
	if out, code := runAdminCLI(t, "short\n", "passwd", "--password-file", "-"); code == 0 {
		t.Fatalf("weak password accepted: %s", out)
	}
}

func TestAdminCLICertificateCommands(t *testing.T) {
	dir := startAdminCLITest(t, true)
	// The fingerprint is management data, so it stays behind the same gate as the
	// rest of the settings API rather than being readable by any local process.
	if out, code := runAdminCLI(t, "", "cert", "show"); code == 0 || !strings.Contains(out, "需要管理员登录") {
		t.Fatalf("cert show before init should demand a session: code = %d out = %s", code, out)
	}
	pwFile := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(pwFile, []byte(adminTestSecret), 0600); err != nil {
		t.Fatal(err)
	}
	if _, code := runAdminCLI(t, "", "init", "--name", "Cert Admin", "--password-file", pwFile); code != 0 {
		t.Fatal("init failed")
	}
	out, code := runAdminCLI(t, "", "cert", "show")
	if code != 0 || !strings.Contains(out, "证书指纹 (SHA-256):") || !strings.Contains(out, "localhost") || !strings.Contains(out, "8443") {
		t.Fatalf("cert show: code = %d out = %s", code, out)
	}
	// A phone installs the leaf from the PEM, so the command must emit exactly the
	// public certificate the browser will receive over TLS.
	out, code = runAdminCLI(t, "", "cert", "pem")
	pem, err := os.ReadFile(filepath.Join(dir, "tls", "console.pem"))
	if code != 0 || strings.TrimSpace(out) != strings.TrimSpace(string(pem)) {
		t.Fatalf("cert pem: code = %d out = %q err = %v", code, truncate([]byte(out)), err)
	}
	if !strings.Contains(out, "BEGIN CERTIFICATE") || strings.Contains(out, "PRIVATE KEY") {
		t.Fatalf("cert pem output = %s", out)
	}
	// The shipped default binds every interface, and that is a listen address, not a
	// URL an operator can copy into a browser.
	if got := httpsDisplay("0.0.0.0:8443"); got == "0.0.0.0:8443" || !strings.Contains(got, "本机IP") {
		t.Fatalf("wildcard bind printed as a URL: %q", got)
	}
	if got := httpsDisplay("192.168.0.16:8443"); got != "192.168.0.16:8443" {
		t.Fatalf("concrete bind should pass through: %q", got)
	}
}

func TestAdminCLIWithoutTLSListenerOrService(t *testing.T) {
	startAdminCLITest(t, false)
	pwFile := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(pwFile, []byte(adminTestSecret), 0600); err != nil {
		t.Fatal(err)
	}
	// A failed TLS bind must not make a completed init look like it failed: the
	// credential is already on disk and re-running init would be refused.
	out, code := runAdminCLI(t, "", "init", "--name", "No TLS", "--password-file", pwFile)
	if code != 0 || !strings.Contains(out, "管理员已创建") || !strings.Contains(out, "暂时读不到 HTTPS 证书信息") {
		t.Fatalf("init without a listener: code = %d out = %s", code, out)
	}
	if out, code := runAdminCLI(t, "", "status"); code != 0 || !strings.Contains(out, "HTTPS 监听: 未启用") {
		t.Fatalf("status without a listener: code = %d out = %s", code, out)
	}
	missing := filepath.Join(t.TempDir(), "not-running.sock")
	if out, code := runAdminCLI(t, "", "status", "--socket", missing); code == 0 {
		t.Fatalf("status against an absent socket should fail: %s", out)
	} else if !strings.Contains(out, "未运行") {
		t.Fatalf("an absent socket must name the likely cause: %s", out)
	}
}

func TestAdminCLIPairVerbs(t *testing.T) {
	dir := startAdminCLITest(t, true)
	pwFile := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(pwFile, []byte(adminTestSecret), 0600); err != nil {
		t.Fatal(err)
	}
	if _, code := runAdminCLI(t, "", "init", "--name", "Pair Admin", "--password-file", pwFile); code != 0 {
		t.Fatalf("init failed")
	}
	// A phone asks for a pairing over the plain port; the CLI is what approves it.
	code := requestPairCode(t, filepath.Join(dir, "admin.sock"))
	// The option trails the positional here on purpose: an operator typing the flag
	// at the end must still reach the socket they named.
	out, rc := runAdminCLI(t, "", "pair", "approve", code, "--socket", filepath.Join(dir, "admin.sock"))
	if rc != 0 {
		t.Fatalf("pair approve: code = %d out = %s", rc, out)
	}
	if !strings.Contains(out, "已批准") {
		t.Fatalf("pair approve output = %s", out)
	}
	if out, rc := runAdminCLI(t, "", "pair", "approve", code, "--sockets", "x"); rc == 0 {
		t.Fatalf("a misspelt option must be rejected: %s", out)
	}
	out, rc = runAdminCLI(t, "", "pair", "ls")
	if rc != 0 || !strings.Contains(out, "待配对请求:") || !strings.Contains(out, "已授权终端:") {
		t.Fatalf("pair ls must list both tiers: code = %d out = %s", rc, out)
	}
	if out, rc := runAdminCLI(t, "", "status"); rc != 0 || !strings.Contains(out, "已授权终端: 1 台") {
		t.Fatalf("status should count the approved terminal: code = %d out = %s", rc, out)
	}
	if out, rc := runAdminCLI(t, "", "pair", "approve", "000000"); rc == 0 {
		t.Fatalf("approving a code nobody asked for must fail: %s", out)
	}
	if out, rc := runAdminCLI(t, "", "pair", "approve", "12"); rc == 0 {
		t.Fatalf("a malformed code must fail: %s", out)
	}
}

func TestAdminArgsAcceptOptionsAnywhere(t *testing.T) {
	flags, args := splitAdminArgs([]string{"pair", "approve", "123456", "--socket", "/run/hifihub/admin.sock", "--name=机房"})
	if got := strings.Join(args, " "); got != "pair approve 123456" {
		t.Fatalf("positionals = %q", got)
	}
	if got := strings.Join(flags, " "); got != "--socket /run/hifihub/admin.sock --name=机房" {
		t.Fatalf("options = %q", got)
	}
	// An option at the end with no value still reaches the flag parser, which is what
	// reports "flag needs an argument" instead of silently ignoring it.
	flags, args = splitAdminArgs([]string{"status", "--socket"})
	if strings.Join(args, " ") != "status" || strings.Join(flags, " ") != "--socket" {
		t.Fatalf("dangling option: flags = %q args = %q", flags, args)
	}
}

// requestPairCode dials the same socket as a terminal's pairing request would and
// returns the six-digit code the administrator has to type.
func requestPairCode(t *testing.T, socket string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "http://localhost/api/v1/play/pair", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost")
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("pairing request: %v", err)
	}
	defer resp.Body.Close()
	var out struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Code) != 6 {
		t.Fatalf("pairing code = %q (status %d)", out.Code, resp.StatusCode)
	}
	return out.Code
}
