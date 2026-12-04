package discovery

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"hifihub/zat"
	"hifihub/zat/enrollment"
)

type Peer struct {
	client    *http.Client
	transport *http.Transport
	base      string
	probe     enrollment.Probe
	mu        sync.Mutex
	localIP   string
}

func Connect(ctx context.Context, p Pending) (*Peer, error) {
	if p.Validate() != nil || net.ParseIP(p.IP) == nil {
		return nil, ErrMismatch
	}
	addr := net.JoinHostPort(p.IP, strconv.Itoa(p.Port))
	peer := &Peer{base: "https://" + addr}
	peer.transport = &http.Transport{
		DialTLSContext: func(ctx context.Context, network, target string) (net.Conn, error) {
			if target != addr {
				return nil, ErrMismatch
			}
			conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", addr)
			if err != nil {
				return nil, err
			}
			tc := tls.Client(conn, &tls.Config{
				MinVersion: tls.VersionTLS12,
				// Enrollment pins the advertised public key instead of a public CA name.
				InsecureSkipVerify: true,
				VerifyConnection: func(cs tls.ConnectionState) error {
					if len(cs.PeerCertificates) != 1 || zat.SPKIPin(cs.PeerCertificates[0].RawSubjectPublicKeyInfo) != p.Fingerprint {
						return ErrMismatch
					}
					return nil
				},
			})
			if err := tc.HandshakeContext(ctx); err != nil {
				conn.Close()
				return nil, err
			}
			ip, _, err := net.SplitHostPort(conn.LocalAddr().String())
			if err != nil {
				conn.Close()
				return nil, err
			}
			peer.mu.Lock()
			peer.localIP = ip
			peer.mu.Unlock()
			return tc, nil
		},
		MaxConnsPerHost:       1,
		ResponseHeaderTimeout: 5 * time.Second,
		IdleConnTimeout:       15 * time.Second,
	}
	peer.client = &http.Client{Transport: peer.transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := peer.request(ctx, http.MethodGet, enrollment.ProbePath, nil)
	if err != nil {
		peer.Close()
		return nil, err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(io.LimitReader(resp.Body, 8193))
	if err := dec.Decode(&peer.probe); err != nil {
		peer.Close()
		return nil, ErrMismatch
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		peer.Close()
		return nil, ErrMismatch
	}
	if err := ValidateProbe(p, peer.probe); err != nil {
		peer.Close()
		return nil, err
	}
	return peer, nil
}

// Probe returns the identity the terminal proved over the pinned connection.
func (p *Peer) Probe() enrollment.Probe { return p.probe }

func (p *Peer) LocalIP() string { p.mu.Lock(); defer p.mu.Unlock(); return p.localIP }
func (p *Peer) Close()          { p.transport.CloseIdleConnections() }

func (p *Peer) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var input io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		input = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.base+path, input)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("enrollment endpoint returned HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func (p *Peer) Claim(ctx context.Context, claim enrollment.Claim) error {
	resp, err := p.request(ctx, http.MethodPost, enrollment.ClaimPath, claim)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var reply struct {
		OK bool `json:"ok"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&reply) != nil || !reply.OK {
		return errors.New("terminal did not acknowledge enrollment")
	}
	return nil
}
