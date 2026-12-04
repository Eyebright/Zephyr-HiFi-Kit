package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/domain"
	"hifihub/server/internal/node"
)

const (
	nodeAuthOrigin         = "https://music.example"
	nodeAuthRemote         = "192.0.2.44:1234"
	nodeAuthWrong          = "node-auth-invalid-secret-never-log"
	nodeAuthPrivatePackage = "private-command-payload"
)

type nodeAuthRoute struct {
	name, method, path, body string
}

func nodeAuthRoutes(nodeID, commandID string) []nodeAuthRoute {
	return []nodeAuthRoute{
		{"heartbeat", "POST", "/nodes/" + nodeID + "/heartbeat", `{"playing":true,"active_proto":"zat","agent_version":"auth-test"}`},
		{"snapshot", "POST", "/nodes/" + nodeID + "/snapshot", `{"kernel":"auth-updated-kernel","arch":"arm64"}`},
		{"commands", "GET", "/nodes/" + nodeID + "/commands?status=pending", ""},
		{"result", "POST", "/commands/" + commandID + "/result", `{"status":"ok","log":"auth-result","data":{"reboot_required":true}}`},
	}
}

// A nil secrets slice means an absent header; no shared client supplies implicit credentials.
func nodeAuthCall(a *API, route nodeAuthRoute, secrets []string, tweak func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(route.method, nodeAuthOrigin+"/api/v1"+route.path, strings.NewReader(route.body))
	r.RemoteAddr = nodeAuthRemote
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", nodeAuthOrigin)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if secrets != nil {
		r.Header["X-Node-Secret"] = secrets
	}
	if tweak != nil {
		tweak(r)
	}
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	return w
}

func nodeAuthRegister(t *testing.T, a *API) (domain.Node, string) {
	t.Helper()
	token, _, err := a.nodes.IssueToken(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	n, secret, err := a.nodes.Register(node.RegisterRequest{
		Token: token, Alias: t.Name(), Arch: "arm64", Kernel: "original-kernel",
	}, "192.0.2.44")
	if err != nil {
		t.Fatal(err)
	}
	if secret == "" {
		t.Fatal("registration returned an empty secret")
	}
	// Read the persisted form so defaulted fields match subsequent state checks.
	n, err = a.nodes.Get(n.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	return n, secret
}

func nodeAuthCommand(t *testing.T, a *API, nodeID string) domain.Command {
	t.Helper()
	c, err := a.cmds.Create(nodeID, domain.CommandOSCheck, domain.CommandParams{
		Packages: []string{nodeAuthPrivatePackage},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func nodeAuthNoLeak(t *testing.T, body string, c domain.Command) {
	t.Helper()
	for _, private := range []string{c.ID, nodeAuthPrivatePackage, `"params"`, `"os-check"`} {
		if strings.Contains(body, private) {
			t.Errorf("denied response leaked command content: %s", body)
		}
	}
}

func nodeAuthCheck(t *testing.T, a *API, route nodeAuthRoute, w *httptest.ResponseRecorder, before domain.Node, command domain.Command, allowed bool) {
	t.Helper()
	want := http.StatusUnauthorized
	if allowed {
		want = http.StatusOK
	}
	if w.Code != want {
		t.Fatalf("%s: status %d, want %d: %s", route.name, w.Code, want, w.Body.String())
	}
	n, err := a.nodes.Get(before.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.cmds.Get(command.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !allowed {
		if got := mustJSON(t, w.Body.Bytes())["code"]; got != "node_auth_required" {
			t.Errorf("denied error code = %v", got)
		}
		nodeAuthNoLeak(t, w.Body.String(), command)
		if !reflect.DeepEqual(n, before) {
			t.Error("denied request changed node state (including playing/kernel)")
		}
		if !reflect.DeepEqual(c, command) {
			t.Errorf("denied request changed command: %+v", c)
		}
		return
	}
	switch route.name {
	case "heartbeat":
		if !n.Playing || n.ActiveProto != "zat" || n.AgentVersion != "auth-test" {
			t.Error("authorized heartbeat did not update playing state")
		}
	case "snapshot":
		if n.Kernel != "auth-updated-kernel" {
			t.Errorf("authorized snapshot kernel = %q", n.Kernel)
		}
	case "commands":
		var cs []domain.Command
		if err := json.Unmarshal(w.Body.Bytes(), &cs); err != nil || len(cs) != 1 || cs[0].ID != command.ID || !reflect.DeepEqual(cs[0].Params, command.Params) {
			t.Errorf("authorized command poll = %s (%v)", w.Body.String(), err)
		}
	case "result":
		if c.Status != "done" || c.ResultStatus != "ok" || c.Log != "auth-result" {
			t.Errorf("authorized command result = %+v", c)
		}
	}
}

func TestNodeAuthStrictAndGrace(t *testing.T) {
	_, _, _, a := setupFullAPI(t, "dev")
	if a.cfg.NodeAuthGrace {
		t.Fatal("zero-value configuration must default to strict node authentication")
	}
	_, otherSecret := nodeAuthRegister(t, a)
	for _, grace := range []bool{false, true} {
		t.Run(fmt.Sprintf("grace=%t", grace), func(t *testing.T) {
			a.cfg.NodeAuthGrace = grace
			for routeIndex, routeName := range []string{"heartbeat", "snapshot", "commands", "result"} {
				t.Run(routeName, func(t *testing.T) {
					for _, header := range []string{"correct", "wrong", "missing", "empty", "no-values", "duplicate", "valid-then-wrong", "wrong-then-valid", "cross-node"} {
						t.Run(header, func(t *testing.T) {
							n, secret := nodeAuthRegister(t, a)
							c := nodeAuthCommand(t, a, n.NodeID)
							values := map[string][]string{
								"correct": {secret}, "wrong": {nodeAuthWrong}, "missing": nil,
								"empty": {""}, "no-values": {}, "duplicate": {secret, secret},
								"valid-then-wrong": {secret, nodeAuthWrong}, "wrong-then-valid": {nodeAuthWrong, secret},
								"cross-node": {otherSecret},
							}[header]
							route := nodeAuthRoutes(n.NodeID, c.ID)[routeIndex]
							w := nodeAuthCall(a, route, values, nil)
							nodeAuthCheck(t, a, route, w, n, c, header == "correct" || (grace && header == "missing"))
						})
					}
				})
			}
		})
	}
}

func TestNodeAuthResultOwnership(t *testing.T) {
	_, _, _, a := setupFullAPI(t, "dev")
	owner, ownerSecret := nodeAuthRegister(t, a)
	other, otherSecret := nodeAuthRegister(t, a)
	owned := nodeAuthCommand(t, a, owner.NodeID)
	otherCommand := nodeAuthCommand(t, a, other.NodeID)
	route := nodeAuthRoutes(owner.NodeID, owned.ID)[3]
	// Only the command's stored owner defines which node secret can report its result.
	route.path += "?node_id=" + other.NodeID
	route.body = fmt.Sprintf(`{"node_id":%q,"status":"ok","log":"auth-result"}`, other.NodeID)
	w := nodeAuthCall(a, route, []string{otherSecret}, func(r *http.Request) {
		r.Header.Set("X-Node-ID", other.NodeID)
	})
	nodeAuthCheck(t, a, route, w, owner, owned, false)
	otherRoute := nodeAuthRoutes(other.NodeID, otherCommand.ID)[3]
	nodeAuthCheck(t, a, otherRoute, nodeAuthCall(a, otherRoute, []string{otherSecret}, nil), other, otherCommand, true)
	nodeAuthCheck(t, a, route, nodeAuthCall(a, route, []string{ownerSecret}, nil), owner, owned, true)
}

func TestNodeAuthAdminAndPlaySessions(t *testing.T) {
	base, root, _, a := setupFullAPI(t, "dev")
	u, err := url.Parse(root + "/api/v1/")
	if err != nil {
		t.Fatal(err)
	}
	var adminCookie *http.Cookie
	for _, cookie := range testClient(root).Jar.Cookies(u) {
		if cookie.Name == settingsCookie {
			adminCookie = cookie
		}
	}
	if adminCookie == nil {
		t.Fatal("setup did not issue an administrator cookie")
	}
	withAdmin := func(r *http.Request) { r.AddCookie(adminCookie) }
	for i, name := range []string{"heartbeat", "snapshot", "commands", "result"} {
		t.Run("admin/"+name, func(t *testing.T) {
			n, _ := nodeAuthRegister(t, a)
			c := nodeAuthCommand(t, a, n.NodeID)
			route := nodeAuthRoutes(n.NodeID, c.ID)[i]
			nodeAuthCheck(t, a, route, nodeAuthCall(a, route, nil, withAdmin), n, c, name == "commands")
		})
	}

	n, secret := nodeAuthRegister(t, a)
	c := nodeAuthCommand(t, a, n.NodeID)
	read := nodeAuthRoutes(n.NodeID, c.ID)[2]
	read.path = strings.Split(read.path, "?")[0] // Administrator history read, without the agent's pending filter.
	for _, tc := range []struct {
		name    string
		headers []string
	}{
		{"wrong", []string{nodeAuthWrong}}, {"empty", []string{""}}, {"duplicate", []string{secret, secret}},
	} {
		t.Run("admin-header/"+tc.name, func(t *testing.T) {
			nodeAuthCheck(t, a, read, nodeAuthCall(a, read, tc.headers, withAdmin), n, c, false)
		})
	}
	for _, tc := range []struct {
		name   string
		status int
		code   string
		tweak  func(*http.Request)
	}{
		{"same-origin", http.StatusOK, "", func(r *http.Request) {}},
		{"cross-origin", http.StatusForbidden, "settings_cross_origin_denied", func(r *http.Request) { r.Header.Set("Origin", "https://attacker.example") }},
		{"duplicate-origin", http.StatusForbidden, "settings_cross_origin_denied", func(r *http.Request) { r.Header.Add("Origin", nodeAuthOrigin) }},
		{"cross-site", http.StatusForbidden, "settings_cross_site_denied", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }},
		{"forged-tls", http.StatusUnauthorized, "node_auth_required", func(r *http.Request) {
			r.TLS = nil
			r.URL.Scheme = "http"
			r.Header.Set("Origin", "http://music.example")
			r.Header.Set("X-Forwarded-Proto", "https")
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
		}},
		{"invalid-session", http.StatusUnauthorized, "node_auth_required", func(r *http.Request) {
			r.Header.Del("Cookie")
			r.AddCookie(&http.Cookie{Name: settingsCookie, Value: "invalid-session"})
		}},
	} {
		t.Run("admin-security/"+tc.name, func(t *testing.T) {
			w := nodeAuthCall(a, read, nil, func(r *http.Request) { withAdmin(r); tc.tweak(r) })
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.status, w.Body.String())
			}
			if tc.status != http.StatusOK {
				nodeAuthNoLeak(t, w.Body.String(), c)
				if got := mustJSON(t, w.Body.Bytes())["code"]; got != tc.code {
					t.Errorf("error code = %v, want %s", got, tc.code)
				}
			} else {
				nodeAuthCheck(t, a, read, w, n, c, true)
			}
		})
	}

	pairingGate(a)
	phone := newLANClient(t, a)
	pairAndApprove(t, base, phone)
	playToken := phone.cookies[playCookie]
	if playToken == "" {
		t.Fatal("approved phone has no play cookie")
	}
	for _, route := range nodeAuthRoutes(n.NodeID, c.ID) {
		t.Run("play-only/"+route.name, func(t *testing.T) {
			w := nodeAuthCall(a, route, nil, func(r *http.Request) {
				r.AddCookie(&http.Cookie{Name: playCookie, Value: playToken})
				if a.requestScope(r) != scopePlay {
					t.Fatal("test cookie must be a valid play-only grant")
				}
			})
			nodeAuthCheck(t, a, route, w, n, c, false)
		})
	}
}

func TestNodeAuthGraceRejectsLocalAndUnknown(t *testing.T) {
	_, _, _, a := setupFullAPI(t, "dev")
	a.cfg.NodeAuthGrace = true
	_, secret := nodeAuthRegister(t, a)
	for _, id := range []string{node.LocalNodeID, "unknown-node"} {
		for _, route := range nodeAuthRoutes(id, "unknown-command")[:3] {
			for _, values := range [][]string{nil, {""}, {secret}} {
				t.Run(id+"/"+route.name+fmt.Sprintf("/headers=%d", len(values)), func(t *testing.T) {
					w := nodeAuthCall(a, route, values, nil)
					if w.Code != http.StatusUnauthorized || mustJSON(t, w.Body.Bytes())["code"] != "node_auth_required" {
						t.Fatalf("grace accepted local/unknown node: %d %s", w.Code, w.Body.String())
					}
				})
			}
		}
	}
}

func TestNodeAuthAuditAndLogs(t *testing.T) {
	_, _, _, a := setupFullAPI(t, "dev")
	// Intentionally not parallel: only this serial test temporarily captures slog.
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	type expectedLog struct{ result, reason, method string }
	expected := map[string]expectedLog{}
	secrets := []string{nodeAuthWrong}
	for _, mode := range []string{"missing", "wrong", "duplicate", "grace"} {
		for i, name := range []string{"heartbeat", "snapshot", "commands", "result"} {
			t.Run(mode+"/"+name, func(t *testing.T) {
				a.cfg.NodeAuthGrace = mode == "grace"
				n, secret := nodeAuthRegister(t, a)
				secrets = append(secrets, secret)
				c := nodeAuthCommand(t, a, n.NodeID)
				route := nodeAuthRoutes(n.NodeID, c.ID)[i]
				var headers []string
				result, reason := "denied", "missing_secret"
				if mode == "wrong" {
					headers = []string{nodeAuthWrong}
					reason = "invalid_secret"
				} else if mode == "duplicate" {
					headers = []string{secret, secret}
					reason = "invalid_secret"
				} else if mode == "grace" {
					result, reason = "grace", "legacy_missing_secret"
				}
				w := nodeAuthCall(a, route, headers, func(r *http.Request) {
					r.Header.Set("X-Forwarded-For", "203.0.113.99")
					r.Header.Set("X-Actor", "forged-admin")
				})
				nodeAuthCheck(t, a, route, w, n, c, mode == "grace")
				expected[n.NodeID] = expectedLog{result, reason, route.method}
				entries, err := a.aud.All()
				if err != nil {
					t.Fatal(err)
				}
				found := 0
				for _, e := range entries {
					if e.Action != "node_auth" || e.Target != n.NodeID {
						continue
					}
					found++
					if e.IP != "192.0.2.44" || e.Actor != "unauthenticated-node" || e.Result != result || !strings.HasPrefix(e.Detail, reason+" ") {
						t.Errorf("authentication audit attribution: %+v", e)
					}
					if !strings.Contains(e.Detail, route.method+" ") {
						t.Errorf("audit missing request method: %+v", e)
					}
				}
				if found != 1 {
					t.Errorf("found %d node_auth records for request, want 1", found)
				}
			})
		}
	}
	slog.SetDefault(previous)
	entries, err := a.aud.All()
	if err != nil {
		t.Fatal(err)
	}
	auditJSON, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if bytes.Contains(logs.Bytes(), []byte(secret)) || bytes.Contains(auditJSON, []byte(secret)) {
			t.Error("header secret leaked into logs or audit records")
		}
	}
	if strings.Contains(logs.String(), "203.0.113.99") || bytes.Contains(auditJSON, []byte("203.0.113.99")) {
		t.Error("forwarded address was trusted for authentication logging")
	}
	for _, line := range bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatalf("invalid structured log: %v", err)
		}
		if record["msg"] != "node authentication" {
			continue
		}
		id, _ := record["node_id"].(string)
		want, ok := expected[id]
		if !ok {
			t.Errorf("unexpected authentication log for %q", id)
			continue
		}
		if record["source"] != nodeAuthRemote || record["reason"] != want.reason || record["result"] != want.result || record["method"] != want.method {
			t.Errorf("authentication log attribution: %v", record)
		}
		delete(expected, id)
	}
	if len(expected) != 0 {
		t.Errorf("missing %d authentication warning logs", len(expected))
	}
}
