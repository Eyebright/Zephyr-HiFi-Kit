package api

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"hifihub/server/internal/discovery"
	"hifihub/server/internal/domain"
	"hifihub/zat/enrollment"
)

// agentPeer is the network half of a claim. Keeping it behind a field lets the
// persistence and audit paths be exercised without a second listener answering on
// a lab address; discovery.Peer is the production implementation.
type agentPeer interface {
	Probe() enrollment.Probe
	Claim(context.Context, enrollment.Claim) error
	LocalIP() string
	Close()
}

type agentDialer func(context.Context, discovery.Pending) (agentPeer, error)

func connectAgentPeer(ctx context.Context, p discovery.Pending) (agentPeer, error) {
	peer, err := discovery.Connect(ctx, p)
	if err != nil {
		return nil, err
	}
	return peer, nil
}

func (a *API) pendingAgents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	pending := []discovery.Pending{}
	if a.discovery != nil {
		pending = a.discovery.List()
	}
	writeJSON(w, http.StatusOK, pending)
}

func (a *API) discoveryError(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, discovery.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, discovery.ErrMismatch), errors.Is(err, discovery.ErrBusy):
		status = http.StatusConflict
	}
	writeError(w, status, err.Error())
}

func (a *API) claimAgent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if a.discovery == nil || a.nodes == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "agent_discovery_unavailable", "终端发现未启用")
		return
	}
	p, err := a.discovery.Begin(r.PathValue("id"))
	if err != nil {
		a.discoveryError(w, err)
		return
	}
	remove := false
	defer func() { a.discovery.Finish(p, remove) }()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	peer, err := a.connectAgent(ctx, p)
	if err != nil {
		a.auditDiscovery(r, p, "denied", "probe_failed")
		a.discoveryError(w, err)
		return
	}
	defer peer.Close()
	if err := discovery.ValidateProbe(p, peer.Probe()); err != nil {
		a.auditDiscovery(r, p, "denied", "probe_mismatch")
		a.discoveryError(w, err)
		return
	}
	_, portText, err := net.SplitHostPort(a.cfg.ListenAddr)
	port, parseErr := strconv.Atoi(portText)
	if err != nil || parseErr != nil || port <= 0 || port > 65535 {
		writeErrorCode(w, http.StatusServiceUnavailable, "agent_discovery_port_unusable", "服务端监听端口不可用于终端注册")
		return
	}
	n, err := a.nodes.Enroll(peer.Probe(), p.IP)
	if err != nil {
		fail(w, err)
		return
	}
	claim := enrollment.Claim{
		Metadata: p.Metadata, NodeID: n.NodeID, Secret: n.Secret,
		ServerURL: "http://" + net.JoinHostPort(peer.LocalIP(), strconv.Itoa(port)),
		ZATAddr:   net.JoinHostPort(peer.LocalIP(), strconv.Itoa(zatPort(a.cfg.ZATAddr))),
	}
	if a.zat != nil {
		claim.ZATTLS, claim.ZATSPKI = a.zat.TLSPolicy(), a.zat.TLSPin()
	}
	if err := peer.Claim(ctx, claim); err != nil {
		a.auditDiscovery(r, p, "err", "delivery_unconfirmed")
		a.discoveryError(w, err)
		return
	}
	remove = true
	a.auditDiscovery(r, p, "ok", "claimed_waiting_heartbeat")
	writeJSON(w, http.StatusCreated, n)
}

func (a *API) ignoreAgent(w http.ResponseWriter, r *http.Request) {
	if a.discovery == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "agent_discovery_unavailable", "终端发现未启用")
		return
	}
	if err := a.discovery.Ignore(r.PathValue("id")); err != nil {
		a.discoveryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *API) auditDiscovery(r *http.Request, p discovery.Pending, result, reason string) {
	if a.aud == nil {
		return
	}
	if err := a.aud.Write(domain.Audit{Actor: "admin", IP: clientIP(r), Action: "agent_claim", Target: p.ID, Result: result,
		Detail: reason + " ip=" + p.IP + " fingerprint=" + p.Fingerprint}); err != nil {
		slog.Warn("agent claim audit failed", "err", err)
	}
}
