package core

import (
	"context"
	"errors"
	"log"

	"hifihub/agent/internal/enrollment"
	"hifihub/agent/internal/serveraddr"
	wire "hifihub/zat/enrollment"
)

// RunEnrollment is independent of both the console and signed recovery discovery.
// Disabling either discovery switch must never expose the unregistered claim API.
func (c *Core) RunEnrollment(ctx context.Context) {
	c.enrollmentMu.Lock()
	defer c.enrollmentMu.Unlock()
	if !c.cfg.MDNS || !c.cfg.Discovery || c.st.Snapshot().Registered {
		return
	}
	enrollment.Run(ctx, enrollment.Settings{
		DataDir: c.cfg.DataDir, ListenAddr: c.cfg.ListenAddr, MachineID: c.machineID,
		Arch: c.arch, Version: c.cfg.AgentVersion, Alias: c.cfg.Alias,
		Registered: func() bool { return c.st.Snapshot().Registered },
		Claim:      c.acceptEnrollment, Logf: log.Printf,
	})
}

// ServerURL supplies a live address to the console and legacy recovery loop.
func (c *Core) ServerURL() string {
	c.endpointMu.Lock()
	defer c.endpointMu.Unlock()
	return c.cfg.ServerURL
}

func (c *Core) pinSaver(addr string) func(string) {
	return func(pin string) {
		if err := serveraddr.SavePin(c.cfg.DataDir, addr, pin); err != nil {
			log.Printf("zat client: persist pinned key: %v", err)
		}
	}
}

// adoptEnrollmentEndpoint is called under endpointMu and before Registered is
// published; all three clients must see the endpoint before any credentialed dial.
func (c *Core) adoptEnrollmentEndpoint(ep serveraddr.State) {
	c.client.SetBaseURL(ep.ServerURL)
	c.zat.SetEndpoint(ep.ZATAddr, ep.ZATTLS, ep.ZATSPKI, c.pinSaver(ep.ZATAddr))
	c.cmdExec.SetServerURL(ep.ServerURL)
	c.cfg.ServerURL, c.cfg.ZATAddr = ep.ServerURL, ep.ZATAddr
	c.cfg.ZATTLS, c.cfg.ZATSPKI = ep.ZATTLS, ep.ZATSPKI
}

// acceptEnrollment is reached only after the TLS handler validates the immutable
// probe metadata and source-bound endpoints. Token registration uses the same gate.
func (c *Core) acceptEnrollment(req wire.Claim) error {
	c.registrationMu.Lock()
	defer c.registrationMu.Unlock()
	s := c.st.Snapshot()
	if s.Registered {
		if c.acceptedClaim != nil && *c.acceptedClaim == req && s.NodeID == req.NodeID && s.Secret == req.Secret {
			return nil
		}
		return enrollment.ErrRegistered
	}
	c.endpointMu.Lock()
	defer c.endpointMu.Unlock()
	prev := serveraddr.State{ServerURL: c.cfg.ServerURL, ZATAddr: c.cfg.ZATAddr,
		ZATTLS: c.cfg.ZATTLS, ZATSPKI: c.cfg.ZATSPKI}
	next := prev.WithTransport(req.ServerURL, req.ZATAddr, req.ZATTLS, req.ZATSPKI)
	// An already pinned address must not silently acquire a different identity.
	if req.ZATSPKI != "" && next.ZATSPKI != req.ZATSPKI {
		return errors.New("enrollment conflicts with pinned endpoint")
	}
	alias := c.cfg.Alias
	if alias == "" {
		alias = "Zephyr agent"
	}
	if err := serveraddr.Commit(c.cfg.DataDir, next, func() error {
		c.adoptEnrollmentEndpoint(next)
		if err := c.st.SetRegistration(req.NodeID, alias, c.arch, req.Secret); err != nil {
			c.adoptEnrollmentEndpoint(prev)
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	accepted := req
	c.acceptedClaim = &accepted
	// This is enrollment, not evidence of liveness. Only the normal heartbeat loop
	// reports online status, using the new endpoint on its very first request.
	return nil
}
