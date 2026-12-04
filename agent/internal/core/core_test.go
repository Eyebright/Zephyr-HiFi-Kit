package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"hifihub/agent/internal/config"
	"hifihub/agent/internal/serverclient"
)

func TestManagementClientUsesRegisteredAndRestoredSecret(t *testing.T) {
	const issuedSecret = "registered-secret"
	headers := make(chan http.Header, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers <- r.Header.Clone()
		switch r.URL.Path {
		case "/api/v1/nodes/register":
			_ = json.NewEncoder(w).Encode(serverclient.Node{NodeID: "n-123", Alias: "test", Secret: issuedSecret})
		case "/api/v1/nodes/n-123/heartbeat":
			_ = json.NewEncoder(w).Encode(serverclient.Policy{OK: true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfg := config.Config{ServerURL: srv.URL, DataDir: t.TempDir(), Alias: "test", Token: "123456"}
	c, err := newCore(cfg, "test-machine-id")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if len((<-headers).Values("X-Node-Secret")) != 0 {
		t.Fatal("first registration must not send a node secret")
	}
	if c.st.Snapshot().Secret != issuedSecret {
		t.Fatal("registration did not persist the node secret")
	}
	checkHeartbeat := func(c *Core, want string) {
		t.Helper()
		if _, err := c.client.Heartbeat(ctx, c.st.Snapshot().NodeID, serverclient.Heartbeat{}); err != nil {
			t.Fatal(err)
		}
		if (<-headers).Get("X-Node-Secret") != want {
			t.Fatal("management client did not read the current persisted secret")
		}
	}
	checkHeartbeat(c, issuedSecret)
	restored, err := newCore(cfg, "test-machine-id")
	if err != nil {
		t.Fatal(err)
	}
	checkHeartbeat(restored, issuedSecret)
	if err := restored.st.SetSecret("rotated-secret"); err != nil {
		t.Fatal(err)
	}
	checkHeartbeat(restored, "rotated-secret")
}

func TestResolvePlaybackDeviceKey(t *testing.T) {
	const nodeID = "n-1"
	devices := []serverclient.PlayDevice{
		{DeviceKey: nodeID + "::hw:0,0", HW: "hw:0,0", Present: true, Online: true},
		{DeviceKey: nodeID + "::hw:1,0", HW: "hw:1,0", Present: true, Online: true},
	}
	cases := []struct {
		name   string
		nodeID string
		local  string
		status serverclient.PlayStatus
		want   string
	}{
		{name: "local session", nodeID: nodeID, local: "hw:0,0", want: nodeID + "::hw:0,0"},
		{name: "configured output", nodeID: nodeID, status: serverclient.PlayStatus{PlayDevices: devices, ConfiguredDevice: "hw:1,0"}, want: nodeID + "::hw:1,0"},
		{name: "live session", nodeID: nodeID, status: serverclient.PlayStatus{PlayDevices: devices, DeviceKey: nodeID + "::hw:0,0", ConfiguredDevice: "hw:1,0"}, want: nodeID + "::hw:0,0"},
		{name: "sole activated output", nodeID: nodeID, status: serverclient.PlayStatus{PlayDevices: devices[:1], ConfiguredDevice: "default"}, want: nodeID + "::hw:0,0"},
		{name: "ambiguous outputs keep configured", nodeID: nodeID, status: serverclient.PlayStatus{PlayDevices: devices, ConfiguredDevice: "default"}, want: nodeID + "::default"},
		{name: "offline output ignored", nodeID: nodeID, status: serverclient.PlayStatus{PlayDevices: []serverclient.PlayDevice{{DeviceKey: nodeID + "::hw:0,0", HW: "hw:0,0", Present: true}}, ConfiguredDevice: "default"}, want: nodeID + "::default"},
		{name: "unregistered", status: serverclient.PlayStatus{PlayDevices: devices[:1]}, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolvePlaybackDeviceKey(tc.nodeID, tc.local, tc.status); got != tc.want {
				t.Fatalf("device key = %q, want %q", got, tc.want)
			}
		})
	}
}
