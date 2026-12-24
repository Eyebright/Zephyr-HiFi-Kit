package commands

import (
	"context"
	"errors"
	"strings"
	"testing"

	"hifihub/agent/internal/serverclient"
)

func TestRedactSecrets(t *testing.T) {
	in := strings.Join([]string{
		`register token=abc123DEF accepted`,
		`config: {"password": "hunter2", "user": "op"}`,
		`session_token: 9f8e7d6c5b4a refreshed`,
		`Authorization: Bearer eyJhbGciOi.secret-jwt`,
		`authorization=Basic dXNlcjpwYXNz`,
		`api_key=zorkmon key=value monkey=see device=hw:0,0`,
		"-----BEGIN EC PRIVATE KEY-----",
		"MHcCAQEEIH0secretkeymaterial",
		"-----END EC PRIVATE KEY-----",
		"plain line with no secrets",
	}, "\n")
	out := RedactSecrets(in)
	for _, leaked := range []string{"abc123DEF", "hunter2", "9f8e7d6c5b4a", "eyJhbGciOi.secret-jwt", "dXNlcjpwYXNz", "zorkmon", "MHcCAQEEIH0secretkeymaterial"} {
		if strings.Contains(out, leaked) {
			t.Fatalf("secret %q survived redaction:\n%s", leaked, out)
		}
	}
	// Field names stay visible so operators can tell what was masked.
	for _, kept := range []string{"token=***", `"password": ***`, "session_token: ***", "Authorization: ***", "authorization=***", "api_key=***"} {
		if !strings.Contains(out, kept) {
			t.Fatalf("expected %q in redacted output:\n%s", kept, out)
		}
	}
	if !strings.Contains(out, "[redacted private key]") {
		t.Fatalf("PEM block not replaced:\n%s", out)
	}
	// Innocent neighbours must not be touched.
	for _, kept := range []string{"key=value", "monkey=see", "device=hw:0,0", "plain line with no secrets"} {
		if !strings.Contains(out, kept) {
			t.Fatalf("over-redacted %q:\n%s", kept, out)
		}
	}
	if got := RedactSecrets(""); got != "" {
		t.Fatalf("empty input must stay empty, got %q", got)
	}
}

func TestAgentLogsLinux(t *testing.T) {
	run := &fakeRunner{}
	e := New(run, "http://server:8080", nil, nil)
	e.hostOS = "linux"
	res := e.Execute(context.Background(), serverclient.Command{Type: "agent-logs"})
	if res.Status != "ok" {
		t.Fatalf("expected ok, got %+v", res)
	}
	if len(run.calls) != 1 {
		t.Fatalf("expected one journalctl call, got %v", run.calls)
	}
	call := run.calls[0]
	want := []string{"journalctl", "-u", AgentLogUnit, "-n", "500", "--no-pager"}
	if strings.Join(call, " ") != strings.Join(want, " ") {
		t.Fatalf("journalctl args = %v, want %v", call, want)
	}
	if !strings.Contains(res.Log, "$ journalctl -u hifihub-agent -n 500 --no-pager") {
		t.Fatalf("command line missing from log:\n%s", res.Log)
	}
	if !strings.Contains(res.Log, "fake-output") {
		t.Fatalf("journalctl output missing from log:\n%s", res.Log)
	}
}

func TestAgentLogsRedactsJournalOutput(t *testing.T) {
	run := &scriptedRunner{out: "startup ok\nregister token=supersecretvalue done\n"}
	e := New(run, "http://server:8080", nil, nil)
	e.hostOS = "linux"
	res := e.Execute(context.Background(), serverclient.Command{Type: "agent-logs"})
	if res.Status != "ok" {
		t.Fatalf("expected ok, got %+v", res)
	}
	if strings.Contains(res.Log, "supersecretvalue") {
		t.Fatalf("token leaked into command log:\n%s", res.Log)
	}
	if !strings.Contains(res.Log, "token=***") {
		t.Fatalf("expected masked token in log:\n%s", res.Log)
	}
}

func TestAgentLogsNonLinux(t *testing.T) {
	run := &fakeRunner{}
	e := New(run, "http://server:8080", nil, nil)
	e.hostOS = "windows"
	res := e.Execute(context.Background(), serverclient.Command{Type: "agent-logs"})
	if res.Status != "err" {
		t.Fatalf("expected err on windows, got %+v", res)
	}
	if !strings.Contains(res.Log, "仅支持 Linux") || !strings.Contains(res.Log, "windows") {
		t.Fatalf("error message should name the platform and the Linux-only limit:\n%s", res.Log)
	}
	if len(run.calls) != 0 {
		t.Fatalf("journalctl must not run off Linux: %v", run.calls)
	}
}

func TestAgentLogsJournalctlFailure(t *testing.T) {
	run := &fakeRunner{err: errors.New("exit status 1")}
	e := New(run, "http://server:8080", nil, nil)
	e.hostOS = "linux"
	res := e.Execute(context.Background(), serverclient.Command{Type: "agent-logs"})
	if res.Status != "err" {
		t.Fatalf("expected err, got %+v", res)
	}
	if !strings.Contains(res.Log, "journalctl 失败") {
		t.Fatalf("failure reason missing from log:\n%s", res.Log)
	}
}

// scriptedRunner returns a fixed output once, unlike fakeRunner's constant.
type scriptedRunner struct{ out string }

func (s *scriptedRunner) Run(_ context.Context, _ string, _ ...string) (string, error) {
	return s.out, nil
}
