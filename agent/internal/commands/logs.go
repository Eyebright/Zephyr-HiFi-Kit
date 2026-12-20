package commands

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"hifihub/agent/internal/serverclient"
)

// AgentLogUnit is the systemd unit whose journal agent-logs tails. It matches
// the unit installed by the packaging chain (agent/packaging/install.sh and
// the deb postinst both manage hifihub-agent.service).
const AgentLogUnit = "hifihub-agent"

// agentLogLines bounds one fetch so a chatty terminal cannot inflate the
// stored command result without limit.
const agentLogLines = "500"

// Redaction for V9/T22: the journal may quote secrets (registration tokens,
// credentials, key material) inside plain log lines. Following the token
// substitution idea of internal/remote, values of secret-looking fields and
// PEM private-key blocks are masked before the log ever leaves the terminal.
var (
	// Field-style assignments whose name mentions a secret-ish word, e.g.
	// token=abc, "password": "x", api_key: y. The optional quote lets JSON-style
	// keys match too; the value is replaced while the key stays visible.
	secretKVRe = regexp.MustCompile(`(?i)\b([A-Za-z0-9_.\-]*(?:secret|token|passw(?:or)?d|credential|api[_-]?key|private[_-]?key)[A-Za-z0-9_.\-]*)(\s*"?\s*[=:]\s*)(?:"[^"\n]*"|'[^'\n]*'|[^\s,;]+)`)
	// Authorization headers or bearer/basic credentials in either header or
	// assignment form.
	authRe = regexp.MustCompile(`(?i)\b(authorization)(\s*[=:]\s*)(?:bearer\s+|basic\s+)?[^\s,;]+`)
	// Whole PEM private-key blocks, spanning lines.
	pemKeyRe = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
)

// RedactSecrets masks secret-looking values in s. It is a pure function so the
// redaction guarantee can be unit-tested without running journalctl.
func RedactSecrets(s string) string {
	s = pemKeyRe.ReplaceAllString(s, "[redacted private key]")
	s = secretKVRe.ReplaceAllString(s, "${1}${2}***")
	s = authRe.ReplaceAllString(s, "${1}${2}***")
	return s
}

// agentLogs tails the agent systemd journal and returns it with secrets
// redacted. journalctl is Linux-only, so other platforms answer with a clear
// error instead of an empty log.
func (e *Executor) agentLogs(ctx context.Context) serverclient.CommandResult {
	if e.hostOS != "linux" {
		return serverclient.CommandResult{Status: "err",
			Log: fmt.Sprintf("远程取日志仅支持 Linux 终端（journalctl）；当前平台 %s 不支持", e.hostOS)}
	}
	lctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	args := []string{"-u", AgentLogUnit, "-n", agentLogLines, "--no-pager"}
	var log strings.Builder
	log.WriteString("$ journalctl " + strings.Join(args, " ") + "\n")
	out, err := e.run.Run(lctx, "journalctl", args...)
	log.WriteString(RedactSecrets(out))
	if err != nil {
		log.WriteString(fmt.Sprintf("\njournalctl 失败: %v\n", err))
		return serverclient.CommandResult{Status: "err", Log: log.String()}
	}
	return serverclient.CommandResult{Status: "ok", Log: log.String()}
}
