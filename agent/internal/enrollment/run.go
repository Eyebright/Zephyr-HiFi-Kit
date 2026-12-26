package enrollment

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	wire "hifihub/zat/enrollment"
	"hifihub/zat/mdns"
)

type Advertisement interface{ Stop() }

// Settings keeps network and time boundaries injectable; tests never need to
// advertise on a real LAN, read host identity, or wait a minute between retries.
type Settings struct {
	DataDir, ListenAddr, MachineID, Arch, Version, Alias string
	Registered                                           func() bool
	Claim                                                func(wire.Claim) error
	Logf                                                 func(string, ...any)
	Listen                                               func(context.Context, string, string) (net.Listener, error)
	Advertise                                            func(context.Context, mdns.Params) (Advertisement, error)
	After                                                func(time.Duration) <-chan time.Time
	// OnAdvertised reports the metadata actually broadcast, including the ephemeral
	// listener port. Android uses it to mirror the Go responder onto NsdManager
	// (system mDNS), which needs the same TXT facts; nil on Linux.
	OnAdvertised func(wire.Metadata)
}

// Run keeps a dedicated ephemeral TLS listener and advertisement alive only while
// unregistered. Console binding and discovery's legacy recovery path are untouched.
func Run(ctx context.Context, s Settings) {
	if ctx.Err() != nil || s.Registered() {
		return
	}
	if s.Logf == nil {
		s.Logf = func(string, ...any) {}
	}
	if s.After == nil {
		s.After = time.After
	}
	if s.Listen == nil {
		s.Listen = (&net.ListenConfig{}).Listen
	}
	if s.Advertise == nil {
		s.Advertise = func(ctx context.Context, p mdns.Params) (Advertisement, error) { return mdns.Start(ctx, p) }
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// This independent watcher also interrupts long broadcast/listener backoffs.
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		for {
			if s.Registered() {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-s.After(500 * time.Millisecond):
			}
		}
	}()
	defer func() { cancel(); <-watchDone }()
	// Whatever the exit reason, the LAN no longer sees this agent: report the
	// cleared metadata once so mirrors (Android NsdManager) tear down in step.
	defer func() {
		if s.OnAdvertised != nil {
			s.OnAdvertised(wire.Metadata{})
		}
	}()

	backoff := time.Second
	for ctx.Err() == nil && !s.Registered() {
		id, err := LoadIdentity(s.DataDir, s.MachineID)
		if err == nil {
			err = serve(ctx, s, id)
		}
		if ctx.Err() != nil {
			return
		}
		// No key, credentials, claim body or potentially sensitive errors in logs.
		if err != nil {
			s.Logf("enrollment: listener unavailable; retrying in %s", backoff)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.After(backoff):
		}
		backoff = nextBackoff(backoff)
	}
}

func serve(ctx context.Context, s Settings, id Identity) error {
	host, _, err := net.SplitHostPort(s.ListenAddr)
	if err != nil {
		return err
	}
	ln, err := s.Listen(ctx, "tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return err
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		return err
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		return err
	}
	meta := wire.Metadata{Protocol: wire.Protocol, MachineID: id.MachineID, Arch: s.Arch,
		Version: s.Version, Fingerprint: id.Fingerprint, Port: n}
	if err := meta.Validate(); err != nil {
		return err
	}
	if s.OnAdvertised != nil {
		s.OnAdvertised(meta)
	}
	alias := strings.TrimSpace(s.Alias)
	if alias == "" {
		alias = "Zephyr agent"
	}
	srv := &http.Server{
		Handler:           Handler(wire.Probe{Metadata: meta, Alias: alias}, s.Registered, s.Claim),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 4096,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	defer func() {
		// Close the listener now, but allow a successful claim's response to finish.
		shCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		_ = srv.Shutdown(shCtx)
		_ = srv.Close()
	}()
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(tls.NewListener(ln, id.TLS)) }()

	backoff := time.Second
	for ctx.Err() == nil {
		adv, err := s.Advertise(ctx, mdns.Params{
			Instance: "zephyr-agent-" + id.MachineID, ServiceType: mdns.AgentServiceType,
			Text: meta.TXT(), ZATPort: meta.Port, Logf: s.Logf,
		})
		if err == nil && adv != nil {
			defer adv.Stop()
			select {
			case <-ctx.Done():
				return nil
			case err := <-serveErr:
				return err
			}
		}
		if adv != nil {
			adv.Stop()
		}
		s.Logf("enrollment: broadcast unavailable; retrying in %s", backoff)
		select {
		case <-ctx.Done():
			return nil
		case err := <-serveErr:
			return err
		case <-s.After(backoff):
		}
		backoff = nextBackoff(backoff)
	}
	return errors.New("enrollment cancelled")
}

func nextBackoff(d time.Duration) time.Duration {
	d *= 2
	if d > time.Minute {
		return time.Minute
	}
	return d
}
