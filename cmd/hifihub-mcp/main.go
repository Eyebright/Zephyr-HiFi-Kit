// Command hifihub-mcp exposes Zephyr HiFi Kit player control as a stdio MCP
// server so external agents (Qoder, WorkBuddy, ...) can browse the library and
// drive playback through the existing admin HTTP API. The protocol, tool table
// and dispatch live in internal/mcp, shared with the server's own Streamable
// HTTP endpoint; this binary only adds the stdio loop and the HTTP client.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"hifihub/server/internal/mcp"
)

// pluginVersion is stamped by scripts/build-plugin.sh from
// .qoder-plugin/plugin.json so the MCP handshake matches the shipped manifest.
var pluginVersion = "0.1.1"

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func main() {
	base := strings.TrimRight(envOr("HIFIHUB_BASE_URL", "http://127.0.0.1:8080"), "/")
	c := &client{base: base, cookie: os.Getenv("HIFIHUB_SESSION_COOKIE"), http: &http.Client{Timeout: 60 * time.Second}}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	enc := json.NewEncoder(os.Stdout)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var req rpcReq
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		if req.ID == nil {
			continue // notification
		}
		result, rerr := mcp.Dispatch(c, "hifihub-player", pluginVersion, req.Method, req.Params, false)
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rerr != nil {
			resp["error"] = rerr
		} else {
			resp["result"] = result
		}
		if err := enc.Encode(resp); err != nil {
			fmt.Fprintln(os.Stderr, "hifihub-mcp: write:", err)
			return
		}
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// client talks to the server admin API. Loopback deployments auto-authenticate
// via GET /api/v1/settings/session; remote deployments pass a session cookie
// through HIFIHUB_SESSION_COOKIE.
type client struct {
	base   string
	cookie string
	http   *http.Client
}

func (c *client) login() error {
	resp, err := c.http.Get(c.base + "/api/v1/settings/session")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	for _, ck := range resp.Cookies() {
		if ck.Value != "" {
			c.cookie = ck.Name + "=" + ck.Value
			return nil
		}
	}
	return fmt.Errorf("no session cookie (remote hosts need HIFIHUB_SESSION_COOKIE)")
}

func (c *client) Do(method, path string, q url.Values, body any) (int, []byte, error) {
	if c.cookie == "" {
		if err := c.login(); err != nil {
			return 0, nil, err
		}
	}
	for attempt := 0; ; attempt++ {
		u := c.base + path
		if len(q) > 0 {
			u += "?" + q.Encode()
		}
		var rdr io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				return 0, nil, err
			}
			rdr = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, u, rdr)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Origin", c.base)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Cookie", c.cookie)
		if body != nil || method != http.MethodGet {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return 0, nil, err
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if err != nil {
			return 0, nil, err
		}
		if (resp.StatusCode == 401 || resp.StatusCode == 403) && attempt == 0 && strings.Contains(string(data), "settings_login_required") {
			if err := c.login(); err != nil {
				return resp.StatusCode, data, nil
			}
			continue
		}
		return resp.StatusCode, data, nil
	}
}
