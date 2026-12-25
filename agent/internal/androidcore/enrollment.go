package androidcore

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"

	"hifihub/agent/internal/enrollment"
	"hifihub/agent/internal/serveraddr"
	wire "hifihub/zat/enrollment"
)

// enrollmentMu serializes claim acceptance; the watcher inside enrollment.Run
// already guarantees one listener, but a manual token registration could race a
// claim that finished its handshake, and two identities must not both land.
var enrollMu sync.Mutex

// acceptedClaim remembers the exact claim this install turned into a node, so a
// retried claim after a lost response is answered with success instead of
// ErrRegistered and the server stops backing off.
var acceptedClaim *wire.Claim

// advertisedMu guards the metadata the enrollment loop last put on the LAN. The
// Kotlin shell mirrors it onto NsdManager because several OEM stacks drop an
// app's own multicast until Android 16's local-network permission exists; the
// system responder is the reliable second channel. A zero Metadata means the
// advertisement is gone (claimed, stopped, or between retries).
var advertisedMu sync.Mutex
var advertised wire.Metadata

// EnrollmentInfoJSON reports the live enrollment advertisement to the shell.
func EnrollmentInfoJSON() string {
	advertisedMu.Lock()
	m := advertised
	advertisedMu.Unlock()
	if m.Port == 0 {
		return `{"port":0}`
	}
	b, err := json.Marshal(m)
	if err != nil {
		return `{"port":0}`
	}
	return string(b)
}

// RunEnrollment advertises this unpaired device on the LAN the same way the
// Linux agent does (_zephyr-agent._tcp plus a TLS-only claim listener), so the
// server's terminal center lists it for one-click approval and the phone never
// has to type a pairing code. enrollment.Run returns as soon as the device is
// registered, and its watcher stops the advertisement within a poll of the
// claim; the numeric code stays as the fallback when mDNS is blocked.
func (c *Core) RunEnrollment(ctx context.Context) {
	enrollment.Run(ctx, enrollment.Settings{
		DataDir: c.cfg.DataDir, ListenAddr: "0.0.0.0:0", MachineID: c.machineID,
		Arch: c.arch, Version: Version, Alias: c.enrollAlias(),
		Registered: func() bool { return c.st.Snapshot().Registered },
		Claim:      c.acceptEnrollment, Logf: log.Printf,
		OnAdvertised: func(m wire.Metadata) {
			advertisedMu.Lock()
			advertised = m
			advertisedMu.Unlock()
		},
	})
}

func (c *Core) enrollAlias() string {
	if alias := strings.TrimSpace(c.cfg.Alias); alias != "" {
		return alias
	}
	if h := c.sys.Sample().Hostname; h != "" {
		return h
	}
	return "android-terminal"
}

// acceptEnrollment adopts the identity the server issued with its claim: the
// node id and secret take the place of the pairing token, and the advertised
// transport follows the same pin-preservation rules as the code path in New.
func (c *Core) acceptEnrollment(req wire.Claim) error {
	enrollMu.Lock()
	defer enrollMu.Unlock()
	s := c.st.Snapshot()
	if s.Registered {
		if acceptedClaim != nil && *acceptedClaim == req && s.NodeID == req.NodeID && s.Secret == req.Secret {
			return nil
		}
		return enrollment.ErrRegistered
	}
	saved, _ := serveraddr.Load(c.cfg.DataDir)
	next := saved.WithTransport(req.ServerURL, req.ZATAddr, req.ZATTLS, req.ZATSPKI)
	// An address that already earned a pin must not silently describe another
	// source just because a claim arrived carrying a different key.
	if req.ZATSPKI != "" && next.ZATSPKI != "" && req.ZATSPKI != next.ZATSPKI {
		return errors.New("androidcore: enrollment conflicts with pinned endpoint")
	}
	alias := c.enrollAlias()
	if err := serveraddr.Commit(c.cfg.DataDir, next, func() error {
		c.client.SetBaseURL(next.ServerURL)
		c.zat.SetEndpoint(next.ZATAddr, next.ZATTLS, next.ZATSPKI, func(pin string) {
			if err := serveraddr.SavePin(c.cfg.DataDir, next.ZATAddr, pin); err != nil {
				log.Printf("androidcore: persist pinned key: %v", err)
			}
		})
		c.cfg.ServerURL, c.cfg.ZATAddr = next.ServerURL, next.ZATAddr
		c.cfg.ZATTLS, c.cfg.ZATSPKI = next.ZATTLS, next.ZATSPKI
		if err := c.st.SetNode(req.NodeID, alias, c.arch); err != nil {
			return err
		}
		if req.Secret != "" {
			if err := c.st.SetSecret(req.Secret); err != nil {
				return err
			}
		}
		acceptedClaim = &req
		return nil
	}); err != nil {
		return err
	}
	log.Printf("androidcore: enrolled by server claim (node %s)", req.NodeID)
	return nil
}
