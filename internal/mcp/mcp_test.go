package mcp

import (
	"encoding/json"
	"net/url"
	"testing"
)

type fakeCaller struct{ calls int }

func (f *fakeCaller) Do(method, path string, q url.Values, body any) (int, []byte, error) {
	f.calls++
	return 200, []byte(`{"ok":true}`), nil
}

func TestToolDefsTiers(t *testing.T) {
	all := ToolDefs(false)
	read := ToolDefs(true)
	if len(all) != 21 || len(read) != 7 {
		t.Fatalf("counts: all=%d read=%d", len(all), len(read))
	}
	for _, item := range read {
		if name := item.(map[string]any)["name"]; name == "pause" || name == "eq_set" {
			t.Fatalf("read tier leaked %v", name)
		}
	}
}

func TestHandleMessageShapes(t *testing.T) {
	c := &fakeCaller{}
	// Notification: no response body.
	out, err := HandleMessage(c, "x", "1", []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), false)
	if err != nil || out != nil {
		t.Fatalf("notification out=%s err=%v", out, err)
	}
	// Batch: only the request with an id is answered.
	out, err = HandleMessage(c, "x", "1", []byte(`[{"jsonrpc":"2.0","method":"ping"},{"jsonrpc":"2.0","id":7,"method":"ping"}]`), false)
	if err != nil {
		t.Fatal(err)
	}
	var batch []map[string]any
	if err := json.Unmarshal(out, &batch); err != nil || len(batch) != 1 || batch[0]["id"].(float64) != 7 {
		t.Fatalf("batch out=%s err=%v", out, err)
	}
	// Read-only tier refuses write tools inside the envelope.
	out, err = HandleMessage(c, "x", "1", []byte(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"pause","arguments":{"node_id":"n"}}}`), true)
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil || !resp.Result.IsError || len(resp.Result.Content) == 0 {
		t.Fatalf("read-only call out=%s", out)
	}
}

func TestInitializeNegotiation(t *testing.T) {
	c := &browseCapFakeCaller{}
	for _, want := range []string{"2025-03-26", "2025-06-18", "2025-11-25"} {
		out, err := HandleMessage(c, "x", "1", []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+want+`","capabilities":{}}}`), false)
		if err != nil {
			t.Fatal(err)
		}
		var resp struct {
			Result struct {
				ProtocolVersion string `json:"protocolVersion"`
				Instructions    string `json:"instructions"`
			} `json:"result"`
		}
		if err := json.Unmarshal(out, &resp); err != nil || resp.Result.ProtocolVersion != want || resp.Result.Instructions == "" {
			t.Fatalf("echo %s: %s", want, out)
		}
	}
	out, err := HandleMessage(c, "x", "1", []byte(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2027-01-01","capabilities":{}}}`), false)
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Error struct {
			Code int `json:"code"`
			Data struct {
				Supported []string `json:"supported"`
			} `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out, &resp); err != nil || resp.Error.Code != -32022 || len(resp.Error.Data.Supported) != 3 {
		t.Fatalf("unknown version: %s", out)
	}
}

type browseCapFakeCaller struct{}

func (f *browseCapFakeCaller) Do(string, string, url.Values, any) (int, []byte, error) {
	return 200, []byte("{}"), nil
}
