package remote

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestSudoMode(t *testing.T) {
	if mode, err := sudoMode(true, false, false); err != nil || mode != "root" {
		t.Fatalf("root session must run without escalation: %q %v", mode, err)
	}
	if _, err := sudoMode(false, false, true); !errors.Is(err, ErrSudoMissing) {
		t.Fatalf("host without sudo: %v", err)
	}
	if mode, err := sudoMode(false, true, true); err != nil || mode != "sudo" {
		t.Fatalf("passwordless sudo: %q %v", mode, err)
	}
	if mode, err := sudoMode(false, true, false); err != nil || mode != "sudo-password" {
		t.Fatalf("sudo needing a password: %q %v", mode, err)
	}
}

func TestQuote(t *testing.T) {
	cases := map[string]string{
		"simple":       "'simple'",
		"a'b":          `'a'\''b'`,
		"http://x/y?z": "'http://x/y?z'",
		"":             "''",
	}
	for in, want := range cases {
		if got := quote(in); got != want {
			t.Errorf("quote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRedactAndTail(t *testing.T) {
	tok := strings.Repeat("ab", 24)
	out := "echo " + tok + " done"
	if got := redact(out, tok); strings.Contains(got, tok) {
		t.Fatalf("token not redacted: %q", got)
	}
	long := strings.Repeat("x", 3000) + " end"
	got := tail(long, tok)
	if len(got) > 1600 || !strings.HasSuffix(got, "end") {
		t.Fatalf("tail wrong length %d", len(got))
	}
	if tail("  \n", tok) != "" {
		t.Fatal("blank output should produce empty detail")
	}
}

func TestTargetAuth(t *testing.T) {
	if _, err := dial(t.Context(), Target{Host: "127.0.0.1", Port: 1, User: "u"}, nil); err == nil || !strings.Contains(err.Error(), "密码或私钥") {
		t.Fatalf("expected credential error, got %v", err)
	}
	_, err := dial(t.Context(), Target{Host: "127.0.0.1", Port: 1, User: "u", PrivateKey: "not-a-key"}, nil)
	if err == nil || !strings.Contains(err.Error(), "私钥解析失败") {
		t.Fatalf("expected key parse error, got %v", err)
	}
}

func TestProbeCommandsAvoidBareHostname(t *testing.T) {
	for _, c := range probeCommands() {
		if c.field != "hostname" {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(c.cmd), "hostname") {
			t.Fatalf("hostname probe must not rely on the hostname binary: %q", c.cmd)
		}
		if !strings.Contains(c.cmd, "/proc/sys/kernel/hostname") || !strings.Contains(c.cmd, "uname -n") {
			t.Fatalf("hostname probe needs a kernel fallback chain: %q", c.cmd)
		}
		return
	}
	t.Fatal("no hostname probe command registered")
}

func startFakeSSHServer(t *testing.T, handler func(cmd string) (string, int)) (string, int) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
			return &ssh.Permissions{}, nil
		},
		PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
			return &ssh.Permissions{}, nil
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	t.Cleanup(func() {
		ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			c.Close()
		}
	})
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, nc)
			mu.Unlock()
			go func() {
				sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					nc.Close()
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for nch := range chans {
					if nch.ChannelType() != "session" {
						nch.Reject(ssh.UnknownChannelType, "session only")
						continue
					}
					ch, chReqs, err := nch.Accept()
					if err != nil {
						continue
					}
					go func(ch ssh.Channel, in <-chan *ssh.Request) {
						defer ch.Close()
						for req := range in {
							if req.Type != "exec" {
								req.Reply(false, nil)
								continue
							}
							var payload struct{ Cmd string }
							if err := ssh.Unmarshal(req.Payload, &payload); err != nil {
								req.Reply(false, nil)
								return
							}
							req.Reply(true, nil)
							out, status := handler(payload.Cmd)
							if out != "" {
								fmt.Fprint(ch, out)
							}
							ch.CloseWrite()
							ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(status)}))
							return
						}
					}(ch, chReqs)
				}
			}()
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port
}

// A minimal host without `hostname` (status 127) must still probe cleanly:
// the wizard only needs the fingerprint plus whatever fields are available.
func TestProbeToleratesMissingUtility(t *testing.T) {
	host, port := startFakeSSHServer(t, func(cmd string) (string, int) {
		switch {
		case strings.Contains(cmd, "/proc/sys/kernel/hostname"):
			return "bash: hostname: command not found\n", 127
		case strings.Contains(cmd, "uname -m"):
			return "x86_64\n", 0
		case strings.Contains(cmd, "/usr/lib/os-release"):
			return "Arch Linux\n", 0
		case strings.Contains(cmd, "id -u"):
			return "none\n", 0
		default:
			return "", 0
		}
	})
	info, err := Probe(t.Context(), Target{Host: host, Port: port, User: "root", Password: "secret"})
	if err != nil {
		t.Fatalf("probe should tolerate exit 127: %v", err)
	}
	if info.Fingerprint == "" || info.HostKey == "" {
		t.Fatalf("fingerprint missing: %+v", info)
	}
	if info.Hostname != "" || info.Arch != "x86_64" || info.OSRelease != "Arch Linux" || info.Sudo != "none" {
		t.Fatalf("unexpected probe result: %+v", info)
	}
}

func TestProbeSucceedsWhenEveryCommandFails(t *testing.T) {
	host, port := startFakeSSHServer(t, func(string) (string, int) {
		return "sh: command not found\n", 127
	})
	info, err := Probe(t.Context(), Target{Host: host, Port: port, User: "root", Password: "secret"})
	if err != nil {
		t.Fatalf("informational failures must not abort probe: %v", err)
	}
	if info.Fingerprint == "" {
		t.Fatalf("fingerprint missing: %+v", info)
	}
}

func TestInstallFallsBackToReachableServerCandidate(t *testing.T) {
	const bad = "https://zephyr.local:443"
	const good = "http://192.168.0.42:80"
	var (
		mu       sync.Mutex
		commands []string
	)
	host, port := startFakeSSHServer(t, func(cmd string) (string, int) {
		mu.Lock()
		commands = append(commands, cmd)
		mu.Unlock()
		switch {
		case strings.Contains(cmd, "id -u"):
			return "0\n", 0
		case strings.Contains(cmd, "curl") && strings.Contains(cmd, bad):
			return "curl: (6) Could not resolve host: zephyr.local\n", 6
		case strings.Contains(cmd, "curl"):
			return "", 0
		case strings.Contains(cmd, "bash /tmp/zephyr-agent-install.sh"):
			return "installed\n", 0
		case strings.Contains(cmd, "command -v hifihub-agent"):
			return "/usr/bin/hifihub-agent\n", 0
		default:
			return "", 0
		}
	})
	target := Target{Host: host, Port: port, User: "root", Password: "secret"}
	info, err := Probe(t.Context(), target)
	if err != nil || info.Fingerprint == "" {
		t.Fatalf("prepare fingerprint: info=%+v err=%v", info, err)
	}
	mu.Lock()
	commands = nil
	mu.Unlock()

	if err := Install(t.Context(), target, info.Fingerprint, []string{bad, good}, "reg-token", nil); err != nil {
		t.Fatalf("install should fall back to the IP candidate: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(commands) < 4 {
		t.Fatalf("too few install commands: %q", commands)
	}
	var downloads []string
	for _, cmd := range commands {
		if strings.Contains(cmd, "/dl/agent-install.sh") {
			downloads = append(downloads, cmd)
		}
	}
	if len(downloads) != 2 {
		t.Fatalf("expected two download attempts, got %q", downloads)
	}
	if !strings.Contains(downloads[0], bad+"/dl/agent-install.sh") {
		t.Fatalf("first candidate was not attempted: %q", downloads[0])
	}
	if !strings.Contains(downloads[1], good+"/dl/agent-install.sh") {
		t.Fatalf("second candidate was not attempted after DNS failure: %q", downloads[1])
	}
	var runCmd string
	for _, cmd := range commands {
		if strings.HasPrefix(cmd, "bash ") {
			runCmd = cmd
			break
		}
	}
	if !strings.Contains(runCmd, "bash '/tmp/zephyr-agent-install.sh' --server '"+good+"'") {
		t.Fatalf("install script did not use selected candidate: %q", runCmd)
	}
}

func TestInstallRejectsEmptyCandidates(t *testing.T) {
	err := Install(t.Context(), Target{}, "SHA256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", nil, "reg-token", nil)
	if err == nil || !strings.Contains(err.Error(), "终端可访问") {
		t.Fatalf("expected missing candidate error, got %v", err)
	}
}
