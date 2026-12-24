// The Streamable HTTP MCP endpoint. External agents connect with a bearer
// token minted on the settings page (two tiers: read / control); the endpoint
// speaks JSON-RPC exactly like the stdio plugin because both share
// internal/mcp. Tool calls are replayed through this server's own HTTP API with
// a process-internal token, so scope enforcement happens on a real request and
// cannot skip any handler-level gate.
package api

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"hifihub/server/internal/agenttokens"
	"hifihub/server/internal/mcp"
	"hifihub/server/internal/metrics"
)

// newInternalToken mints the per-process secret used by mcpSelfCaller. It is
// never persisted and never leaves the process.
func newInternalToken() string {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return ""
	}
	return "int_" + base64.RawURLEncoding.EncodeToString(raw)
}

func bearerToken(r *http.Request) string {
	v := r.Header.Get("Authorization")
	if len(v) > 7 && strings.EqualFold(v[:7], "bearer ") {
		return strings.TrimSpace(v[7:])
	}
	return ""
}

// internalBearer reports whether the request carries the process-internal
// token. The constant-time compare keeps a timing side channel from doubling as
// a probe for the secret.
func (a *API) internalBearer(r *http.Request) bool {
	got := bearerToken(r)
	if a == nil || a.internalToken == "" || got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(a.internalToken)) == 1
}

// mcpSelfCaller replays MCP tool calls against this same API handler over
// loopback HTTP, authenticated with the internal token. Going through the real
// stack (not a direct service call) keeps every handler's own validation in the
// picture for agent traffic.
type mcpSelfCaller struct {
	base  string
	token string
	http  *http.Client
}

func (c *mcpSelfCaller) Do(method, path string, q url.Values, body any) (int, []byte, error) {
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
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Origin", c.base)
	if body != nil || method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, data, nil
}

func (a *API) mcpEndpoint(w http.ResponseWriter, r *http.Request) {
	// Browser-embedded agents (WorkBuddy web views, IDE webviews) reach the
	// endpoint cross-origin. No ambient credentials ride these requests — the
	// bearer token is the whole auth — so a permissive CORS policy is the
	// documented MCP server guidance for HTTP transports.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, GET, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, MCP-Protocol-Version, Mcp-Session-Id, Last-Event-ID")
	w.Header().Set("Access-Control-Expose-Headers", "MCP-Session-Id, MCP-Protocol-Version, Content-Type")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if a.agents == nil || a.internalToken == "" {
		writeErrorCode(w, http.StatusServiceUnavailable, "mcp_unavailable", "智能体接口未启用")
		return
	}
	tok, err := a.agents.Authenticate(r.Context(), bearerToken(r))
	if err != nil {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeErrorCode(w, http.StatusUnauthorized, "mcp_token_invalid", "智能体令牌无效或已吊销")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST, OPTIONS")
		writeErrorCode(w, http.StatusMethodNotAllowed, "mcp_post_required", "MCP 端点只接受 POST")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErrorCode(w, http.StatusRequestEntityTooLarge, "mcp_body_too_large", "请求体过大")
		return
	}
	// The self-calls address this very server through its public listener, so the
	// Host of the incoming request is the right base; the internal token carries
	// the admin tier instead of a cookie.
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	caller := &mcpSelfCaller{base: scheme + "://" + r.Host, token: a.internalToken,
		http: &http.Client{Timeout: 60 * time.Second}}
	out, herr := mcp.HandleMessage(caller, "hifihub-player", metrics.Version, body, tok.Scope == agenttokens.ScopeRead)
	if herr != nil {
		writeErrorCode(w, http.StatusUnprocessableEntity, "mcp_encode_failed", herr.Error())
		return
	}
	if out == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

func (a *API) listAgentTokens(w http.ResponseWriter, r *http.Request) {
	if a.agents == nil {
		writeJSON(w, http.StatusOK, []agenttokens.Token{})
		return
	}
	list, err := a.agents.List(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (a *API) createAgentToken(w http.ResponseWriter, r *http.Request) {
	if a.agents == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "mcp_unavailable", "智能体接口未启用")
		return
	}
	var req struct {
		Label string `json:"label"`
		Scope string `json:"scope"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	tok, secret, err := a.agents.Create(r.Context(), req.Label, req.Scope)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "agent_token_invalid", err.Error(), "")
		return
	}
	// withAudit already records the mutation on an admin-scoped route.
	writeJSON(w, http.StatusOK, map[string]any{"token": tok, "secret": secret})
}

func (a *API) deleteAgentToken(w http.ResponseWriter, r *http.Request) {
	if a.agents == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "mcp_unavailable", "智能体接口未启用")
		return
	}
	id := r.PathValue("id")
	if err := a.agents.Delete(r.Context(), id); err != nil {
		if errors.Is(err, agenttokens.ErrNotFound) {
			writeErrorCode(w, http.StatusNotFound, "agent_token_not_found", "令牌不存在或已删除")
			return
		}
		fail(w, err)
		return
	}
	// withAudit records the delete on the admin-scoped route.
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
