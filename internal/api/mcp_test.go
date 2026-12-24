package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"hifihub/server/internal/agenttokens"
)

func mcpCall(t *testing.T, url, secret string, msg map[string]any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(msg)
	req, err := http.NewRequest("POST", url, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return resp.StatusCode, out
}

func toolResult(t *testing.T, out map[string]any) (bool, string) {
	t.Helper()
	res, _ := out["result"].(map[string]any)
	isErr, _ := res["isError"].(bool)
	text := ""
	if content, _ := res["content"].([]any); len(content) == 1 {
		if m, _ := content[0].(map[string]any); true {
			text, _ = m["text"].(string)
		}
	}
	return isErr, text
}

func TestMCPEndpointTokensAndTiers(t *testing.T) {
	_, root, _, a := setupFullAPI(t, "test")
	
	url := root + "/api/v1/mcp"

	// A missing or bogus bearer never reaches the protocol.
	if st, _ := mcpCall(t, url, "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"}); st != http.StatusUnauthorized {
		t.Fatalf("no token status=%d", st)
	}
	if st, _ := mcpCall(t, url, "zhi_nonsense", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"}); st != http.StatusUnauthorized {
		t.Fatalf("bad token status=%d", st)
	}

	readTok, readSecret, err := a.agents.Create(t.Context(), "阅读器", agenttokens.ScopeRead)
	if err != nil {
		t.Fatal(err)
	}
	ctrlTok, ctrlSecret, err := a.agents.Create(t.Context(), "遥控器", agenttokens.ScopeControl)
	if err != nil {
		t.Fatal(err)
	}
	if readTok.Scope != agenttokens.ScopeRead || ctrlTok.Scope != agenttokens.ScopeControl {
		t.Fatalf("scopes=%q/%q", readTok.Scope, ctrlTok.Scope)
	}

	if st, out := mcpCall(t, url, readSecret, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"}); st != http.StatusOK || out["error"] != nil {
		t.Fatalf("initialize status=%d out=%v", st, out)
	} else {
		info, _ := out["result"].(map[string]any)["serverInfo"].(map[string]any)
		if info["name"] != "hifihub-player" {
			t.Fatalf("serverInfo=%v", info)
		}
	}

	// tools/list honours the tier: read sees only the query tools.
	st, out := mcpCall(t, url, readSecret, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	readTools := toolNames(t, out)
	if st != http.StatusOK || len(readTools) != 7 {
		t.Fatalf("read tools/list status=%d names=%v", st, readTools)
	}
	for _, n := range readTools {
		if n == "pause" || n == "play_track" || n == "eq_set" {
			t.Fatalf("read tier leaked a write tool: %v", readTools)
		}
	}
	st, out = mcpCall(t, url, ctrlSecret, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	if len(toolNames(t, out)) != 21 {
		t.Fatalf("control tier must list all 21 tools: %v", toolNames(t, out))
	}

	// A read token calling a write tool is refused inside the envelope, not by
	// transport error, so agents see a clean tool error.
	st, out = mcpCall(t, url, readSecret, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "pause", "arguments": map[string]any{"node_id": "n-x"}}})
	isErr, text := toolResult(t, out)
	if st != http.StatusOK || !isErr || !bytes.Contains([]byte(text), []byte("read-only")) {
		t.Fatalf("read tier pause: status=%d isErr=%v text=%s", st, isErr, text)
	}

	// A control token reaches the real handler: the node does not exist, so the
	// admin API answers — proof the call went through the HTTP stack.
	st, out = mcpCall(t, url, ctrlSecret, map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "pause", "arguments": map[string]any{"node_id": "n-x"}}})
	isErr, text = toolResult(t, out)
	if st != http.StatusOK || !isErr {
		t.Fatalf("control tier pause: status=%d out=%v", st, out)
	}
	if text == "" || text == "{}" {
		t.Fatalf("control tier pause returned no upstream answer: %q", text)
	}

	// list_nodes works on either tier and answers from the live API.
	if st, out := mcpCall(t, url, readSecret, map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/call",
		"params": map[string]any{"name": "list_nodes", "arguments": map[string]any{}}}); st != http.StatusOK {
		t.Fatalf("list_nodes status=%d out=%v", st, out)
	}

	// Revocation: delete through the admin API, then the secret is dead.
	if st, _ := doJSON(t, "DELETE", root+"/api/v1/settings/agent-tokens/"+readTok.ID, nil); st != http.StatusOK {
		t.Fatalf("revoke status=%d", st)
	}
	if st, _ := mcpCall(t, url, readSecret, map[string]any{"jsonrpc": "2.0", "id": 6, "method": "initialize"}); st != http.StatusUnauthorized {
		t.Fatalf("revoked token status=%d", st)
	}
	// The list endpoint shows only what remains, never the secret.
	st, body := doJSON(t, "GET", root+"/api/v1/settings/agent-tokens", nil)
	if st != http.StatusOK || !bytes.Contains(body, []byte("遥控器")) || bytes.Contains(body, []byte(ctrlSecret)) {
		t.Fatalf("token list status=%d body=%s", st, body)
	}
}

func toolNames(t *testing.T, out map[string]any) []string {
	t.Helper()
	res, _ := out["result"].(map[string]any)
	list, _ := res["tools"].([]any)
	names := []string{}
	for _, item := range list {
		if m, _ := item.(map[string]any); m != nil {
			if n, _ := m["name"].(string); n != "" {
				names = append(names, n)
			}
		}
	}
	return names
}
