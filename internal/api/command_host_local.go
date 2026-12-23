// Read-only terminal commands executed for the server's own machine.
//
// The console queues a command, watches it turn done and reads the stored state. A
// terminal's agent performs that dance; the host has nobody to fetch the row, so the
// server measures itself in a goroutine and reports through the same Result path — which
// is why the drawers, the stored netdiag and osupdates rows, and the command list all
// stay one shape for both node kinds.
//
// Two things bound this. The verbs are only the read-only pair, and the network probe
// addresses are the server's own listener plus the two well-known multicast groups: the
// request supplies no target at all, so this cannot be turned into a scanner for somebody
// else's machine. Every round is audited because it does open sockets on the host.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"hifihub/server/internal/catalog"
	"hifihub/server/internal/commands"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/hostapt"
	"hifihub/server/internal/netdiag"
)

// hostCommandTimeout bounds one in-process round. The probe set needs about fifteen
// seconds at worst and apt list parses the whole index, so the ceiling is generous but
// finite: a wedged read must not hold the serialisation lock forever.
const hostCommandTimeout = 90 * time.Second

// hostCommandMu serialises rounds. Two overlapping netdiag runs would race the same
// multicast socket and produce timings that mean nothing, and one operator clicking twice
// deserves a "still running" answer rather than a second queue row.
var hostCommandMu sync.Mutex

// hostCommand answers a read-only command for the host node in this process. It reports
// whether the request was its to handle: a verb outside the read-only pair, a node that
// is not the host, or a node that does not exist all fall through to the normal queue,
// where the refusal or the 404 is worded for agents.
func (a *API) hostCommand(w http.ResponseWriter, r *http.Request, id, typ string) bool {
	if !commands.LocalReadOnly(typ) {
		return false
	}
	n, err := a.nodes.Get(id)
	if err != nil || !n.Local {
		return false
	}
	if !hostCommandMu.TryLock() {
		writeErrorCode(w, http.StatusConflict, "host_command_busy", "本机已有一项检查在进行，请等待它完成")
		return true
	}
	c, err := a.cmds.QueueLocal(id, typ)
	if err != nil {
		hostCommandMu.Unlock()
		if errors.Is(err, catalog.ErrNotFound) {
			writeErrorCode(w, http.StatusNotFound, "node_not_found", "终端不存在")
		} else {
			writeServiceError(w, http.StatusBadRequest, err, "command_invalid")
		}
		return true
	}
	go a.finishHostCommand(c, a.hostProbeURL(r), clientIP(r))
	writeJSON(w, http.StatusCreated, c)
	return true
}

// hostProbeURL is the address the network probes measure. It is built from the server's
// own interfaces and its configured listen port, never from the request's Host header:
// the console may be reached through a tunnel, and a diagnostic that probes whatever the
// caller names is a scanner. With no usable LAN address the loopback listener still
// answers the "can this process reach itself" half of the question.
func (a *API) hostProbeURL(r *http.Request) string {
	if urls := a.localServerURLs(r); len(urls) > 0 {
		return urls[0]
	}
	return "http://" + net.JoinHostPort("127.0.0.1", a.listenPort())
}

func (a *API) finishHostCommand(c domain.Command, serverURL, ip string) {
	defer hostCommandMu.Unlock()
	status, log, data := a.runHostCommand(c.Type, serverURL)
	raw, err := json.Marshal(data)
	if err != nil {
		status, log = "err", fmt.Sprintf("本机检查结果无法编码：%v", err)
		raw = nil
	}
	if _, err := a.cmds.Result(c.ID, status, log, json.RawMessage(raw)); err != nil {
		slog.Warn("host command result not stored", "command", c.ID, "type", c.Type, "err", err)
	}
	a.logHostCommand(c, status, ip)
}

func (a *API) runHostCommand(typ, serverURL string) (status, log string, data any) {
	// A panic here would otherwise leave the row pending and the drawer spinning until
	// its poll budget ran out, which reads as a dead server rather than a failed probe.
	defer func() {
		if p := recover(); p != nil {
			status, log, data = "err", fmt.Sprintf("本机检查异常：%v", p), nil
			slog.Error("host command panicked", "type", typ, "panic", p)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), hostCommandTimeout)
	defer cancel()
	switch typ {
	case domain.CommandNetdiag:
		state, transcript := netdiag.Run(ctx, time.Now().Unix(), serverURL)
		return "ok", transcript, state
	case domain.CommandOSCheck:
		rep, transcript := hostapt.Check(ctx)
		if !rep.Available {
			// Nothing was measured, so the stored state must not move.
			return "err", transcript, nil
		}
		return "ok", transcript, rep
	}
	return "err", "本机不支持该命令类型：" + typ, nil
}

// logHostCommand records the round. The middleware sees the POST but not what was
// measured, and these are the only commands the server runs against its own machine.
func (a *API) logHostCommand(c domain.Command, status, ip string) {
	slog.Info("host command finished", "node_id", c.NodeID, "type", c.Type, "result", status)
	if a.aud == nil {
		return
	}
	if err := a.aud.Write(domain.Audit{
		Actor: "admin", IP: ip, Action: "node_command_host", Target: c.NodeID,
		Result: status, Detail: "type=" + c.Type + " cmd=" + c.ID,
	}); err != nil {
		slog.Warn("host command audit failed", "err", err)
	}
}
