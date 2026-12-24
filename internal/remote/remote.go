// Package remote drives one-off SSH sessions used by the add-terminal wizard.
// Credentials live only in the caller's memory; nothing here persists or logs
// them. Every command that embeds user input is POSIX-quoted, and output shown
// to users is redacted for the registration token.
package remote

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Target describes how to reach a terminal over SSH.
type Target struct {
	Host         string
	Port         int
	User         string
	Password     string
	PrivateKey   string
	Passphrase   string
	SudoPassword string
}

// Info is what a probe learned about the remote host.
type Info struct {
	Fingerprint string `json:"fingerprint"`
	HostKey     string `json:"host_key"`
	Hostname    string `json:"hostname"`
	Arch        string `json:"arch"`
	OSRelease   string `json:"os_release"`
	Sudo        string `json:"sudo"` // root | passwordless | password | none
	HasCurl     bool   `json:"has_curl"`
	HasAgent    bool   `json:"has_agent"`
	User        string `json:"user"`
}

var ErrSudoRequired = errors.New("远程用户需要 sudo 密码，请填写密码或改用有免密 sudo 的账号")

// ErrSudoMissing covers minimal audio images that ship no sudo at all; without
// it a non-root session cannot escalate, so the wizard must say so instead of
// surfacing the remote shell's "sudo: command not found".
var ErrSudoMissing = errors.New("目标机没有 sudo 命令，无法提权；请改用 root 账号登录，或先在目标机安装 sudo 后重试")

// sudoMode decides how a remote command obtains root privileges. A root session
// runs it directly, a host without sudo cannot escalate at all, and the two
// remaining cases differ only in whether a password has to be fed to sudo.
func sudoMode(root, hasSudo, passwordless bool) (string, error) {
	switch {
	case root:
		return "root", nil
	case !hasSudo:
		return "", ErrSudoMissing
	case passwordless:
		return "sudo", nil
	default:
		return "sudo-password", nil
	}
}

// probeCommand is one informational field Probe collects after the host key
// and connectivity are established.
type probeCommand struct {
	field string
	cmd   string
}

// probeCommands returns the informational commands used by Probe. They favour
// POSIX shell builtins and guarded fallbacks over external utilities because
// minimal audio images (for example Arch without inetutils' hostname) omit
// tools a full desktop install takes for granted. Every command ends in a
// builtin that succeeds, so a missing optional utility never produces a
// non-zero exit status on its own.
func probeCommands() []probeCommand {
	return []probeCommand{
		// Prefer the kernel's hostname file through the read builtin; fall back
		// to uname -n only when /proc is unavailable.
		{"hostname", `h=; { read -r h < /proc/sys/kernel/hostname; } 2>/dev/null || h=; [ -n "$h" ] || h=$(uname -n 2>/dev/null || true); printf '%s' "$h"`},
		{"arch", `uname -m 2>/dev/null || true`},
		// os-release may live in /etc or /usr/lib; sourcing is optional and the
		// final printf keeps the command successful even when neither exists.
		{"os_release", `if [ -r /etc/os-release ]; then . /etc/os-release 2>/dev/null || true; elif [ -r /usr/lib/os-release ]; then . /usr/lib/os-release 2>/dev/null || true; fi; printf '%s' "${PRETTY_NAME:-${NAME:-}}"`},
		{"sudo", `u=$(id -u 2>/dev/null || true); if [ "$u" = 0 ]; then printf '%s' root; elif command -v sudo >/dev/null 2>&1; then if sudo -n true 2>/dev/null; then printf '%s' passwordless; else printf '%s' password; fi; else printf '%s' none; fi`},
	}
}

// Probe connects once, captures the host key for user confirmation and
// gathers the facts needed to choose an agent package.
func Probe(ctx context.Context, t Target) (Info, error) {
	var key ssh.PublicKey
	cl, err := dial(ctx, t, func(_ string, _ net.Addr, k ssh.PublicKey) error {
		key = k
		return nil
	})
	if err != nil {
		return Info{}, err
	}
	defer cl.Close()
	if key == nil {
		return Info{}, errors.New("未获取到主机密钥")
	}
	info := Info{
		Fingerprint: ssh.FingerprintSHA256(key),
		HostKey:     base64.StdEncoding.EncodeToString(key.Marshal()),
		User:        t.User,
	}
	for _, c := range probeCommands() {
		out, err := run(ctx, cl, c.cmd, nil, 15*time.Second)
		if err != nil {
			// A missing utility or a remote login shell that cannot parse the
			// snippet says nothing about reachability: the SSH session itself
			// worked. Keep probing so one absent tool (historically hostname on
			// minimal Arch) cannot fail the whole wizard. Transport failures
			// (timeout, dropped session) still abort.
			var exitErr *ssh.ExitError
			if errors.As(err, &exitErr) {
				continue
			}
			return Info{}, fmt.Errorf("远程命令失败（%s）：%w", c.field, err)
		}
		v := strings.TrimSpace(out)
		switch c.field {
		case "hostname":
			info.Hostname = v
		case "arch":
			info.Arch = v
		case "os_release":
			info.OSRelease = v
		case "sudo":
			info.Sudo = v
		}
	}
	if out, err := run(ctx, cl, "command -v curl >/dev/null && echo yes || echo no", nil, 15*time.Second); err == nil {
		info.HasCurl = strings.TrimSpace(out) == "yes"
	}
	if out, err := run(ctx, cl, "(command -v hifihub-agent >/dev/null 2>&1 || [ -x /usr/local/bin/hifihub-agent ]) && echo yes || echo no", nil, 15*time.Second); err == nil {
		info.HasAgent = strings.TrimSpace(out) == "yes"
	}
	return info, nil
}

// Install pins the host key confirmed by the user, downloads the install
// script from the first terminal-reachable serverURL and runs it with the
// one-time registration token. Candidates are tried in order so an mDNS-only
// console origin can fall back to a LAN IP literal without discarding it.
// progress receives coarse stage names (connect, download, install, verify).
func Install(ctx context.Context, t Target, fingerprint string, serverURLs []string, token string, progress func(stage, detail string)) error {
	urls := uniqueStrings(serverURLs)
	if len(urls) == 0 {
		return errors.New("未提供终端可访问的服务端地址")
	}
	verify := func(_ string, _ net.Addr, k ssh.PublicKey) error {
		if ssh.FingerprintSHA256(k) != fingerprint {
			return fmt.Errorf("主机指纹不匹配：期望 %s，实际 %s", fingerprint, ssh.FingerprintSHA256(k))
		}
		return nil
	}
	cl, err := dial(ctx, t, verify)
	if err != nil {
		return err
	}
	defer cl.Close()
	step := func(stage, detail string) {
		if progress != nil {
			progress(stage, redact(detail, token))
		}
	}
	step("connect", "SSH 已连接，主机指纹校验通过")

	out, err := run(ctx, cl, "id -u", nil, 15*time.Second)
	if err != nil {
		return fmt.Errorf("查询远程用户失败：%w", err)
	}
	root := strings.TrimSpace(out) == "0"

	hasSudo, passwordless := root, true
	if !root {
		if out, err := run(ctx, cl, "command -v sudo >/dev/null 2>&1 && echo yes || echo no", nil, 15*time.Second); err != nil {
			return fmt.Errorf("查询远程提权方式失败：%w", err)
		} else {
			hasSudo = strings.TrimSpace(out) == "yes"
		}
		if _, serr := run(ctx, cl, "sudo -n true", nil, 15*time.Second); serr != nil {
			passwordless = false
		}
	}
	mode, err := sudoMode(root, hasSudo, passwordless)
	if err != nil {
		return err
	}

	sudoPrefix := "sudo -n"
	sudoStdin := []byte(nil)
	if mode == "sudo-password" {
		pw := t.SudoPassword
		if pw == "" && t.Password != "" {
			pw = t.Password
		}
		if pw == "" {
			return ErrSudoRequired
		}
		sudoPrefix = "sudo -S -p ''"
		sudoStdin = []byte(pw + "\n")
	}

	chosen := ""
	const scriptPath = "/tmp/zephyr-agent-install.sh"
	var attempts []string
	for _, serverURL := range urls {
		scriptURL := strings.TrimRight(serverURL, "/") + "/dl/agent-install.sh"
		step("download", "正在下载安装脚本")
		out, err := run(ctx, cl, "curl -fsSL --max-time 45 "+quote(scriptURL)+" -o "+quote(scriptPath), nil, 55*time.Second)
		if err == nil {
			chosen = serverURL
			break
		}
		attempts = append(attempts, candidateError(serverURL, err, out, token))
	}
	if chosen == "" {
		return fmt.Errorf("下载安装脚本失败：%s", strings.Join(attempts, "；"))
	}

	runCmd := "bash " + quote(scriptPath) + " --server " + quote(chosen) + " --token " + quote(token)
	if mode != "root" {
		runCmd = sudoPrefix + " " + runCmd
	}
	step("install", "正在安装终端 Agent")
	out, err = run(ctx, cl, runCmd, sudoStdin, 8*time.Minute)
	if err != nil {
		return fmt.Errorf("安装脚本执行失败：%w%s", err, tail(out, token))
	}

	step("verify", "安装完成，等待终端上线")
	ver, _ := run(ctx, cl, "if command -v hifihub-agent >/dev/null 2>&1; then command -v hifihub-agent; elif [ -x /usr/local/bin/hifihub-agent ]; then printf '%s\\n' /usr/local/bin/hifihub-agent; fi", nil, 15*time.Second)
	if strings.TrimSpace(ver) == "" {
		return errors.New("安装脚本执行完毕，但未找到 hifihub-agent，请检查安装日志")
	}
	return nil
}

func dial(ctx context.Context, t Target, hostKey ssh.HostKeyCallback) (*ssh.Client, error) {
	var auth []ssh.AuthMethod
	if strings.TrimSpace(t.PrivateKey) != "" {
		var (
			signer ssh.Signer
			err    error
		)
		if t.Passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(t.PrivateKey), []byte(t.Passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(t.PrivateKey))
		}
		if err != nil {
			return nil, fmt.Errorf("私钥解析失败：%w", err)
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if t.Password != "" {
		auth = append(auth, ssh.Password(t.Password))
	}
	if len(auth) == 0 {
		return nil, errors.New("需要 SSH 密码或私钥")
	}
	addr := net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
	cfg := &ssh.ClientConfig{User: t.User, Auth: auth, HostKeyCallback: hostKey, Timeout: 15 * time.Second}
	d := net.Dialer{Timeout: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("连接 %s 失败：%w", addr, err)
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("SSH 握手失败：%w", err)
	}
	return ssh.NewClient(c, chans, reqs), nil
}

func run(ctx context.Context, cl *ssh.Client, cmd string, stdin []byte, timeout time.Duration) (string, error) {
	sess, err := cl.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	var buf syncBuffer
	sess.Stdout = &buf
	sess.Stderr = &buf
	if len(stdin) > 0 {
		sess.Stdin = bytes.NewReader(stdin)
	}
	if err := sess.Start(cmd); err != nil {
		return buf.String(), err
	}
	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case err := <-done:
		return buf.String(), err
	case <-tctx.Done():
		sess.Close()
		<-done
		return buf.String(), fmt.Errorf("远程命令超时（%s）", timeout)
	}
}

// syncBuffer lets stdout and stderr copy goroutines share one writer safely,
// mirroring ssh.Session.CombinedOutput.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *syncBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *syncBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// quote wraps s in single quotes for POSIX shells.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func uniqueStrings(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func candidateError(serverURL string, err error, out, token string) string {
	return fmt.Sprintf("%s：%s%s", redact(serverURL, token), redact(err.Error(), token), tail(out, token))
}

func tail(out, token string) string {
	out = strings.TrimSpace(redact(out, token))
	if out == "" {
		return ""
	}
	if len(out) > 1500 {
		out = "…" + out[len(out)-1500:]
	}
	return "：" + out
}

func redact(s, token string) string {
	if token != "" {
		s = strings.ReplaceAll(s, token, "***")
	}
	return s
}
