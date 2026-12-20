package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

// TestMatchPlaylist pins the resolution ladder of T18: ls index first, then
// exact id/name, then a guess only when exactly one row could mean it.
func TestMatchPlaylist(t *testing.T) {
	rows := []playlistRow{
		{ID: "pl-jazz", Name: "深夜爵士"},
		{ID: "pl-commute", Name: "通勤"},
		{ID: "pl-gym", Name: "健身 深夜场"},
	}
	for _, tc := range []struct {
		arg  string
		want string
		ok   bool
	}{
		{"0", "pl-jazz", true},
		{"2", "pl-gym", true},
		{"pl-commute", "pl-commute", true},
		{"通勤", "pl-commute", true},
		{"深夜爵士", "pl-jazz", true}, // exact name outranks the shared substring
		{" 通勤 ", "pl-commute", true},
		{"-1", "", false},          // out-of-range index does not fall through
		{"9", "", false},           // to name matching either
		{"pl-", "", false},         // two id prefixes: ambiguous
		{"深夜", "", false},         // two name substrings: ambiguous
		{"爵士", "pl-jazz", true},  // only one name contains it
		{"健身", "pl-gym", true},   // substring beats nothing else
		{"不存在", "", false},
		{"", "", false},
	} {
		got, ok := matchPlaylist(rows, tc.arg)
		if got != tc.want || ok != tc.ok {
			t.Errorf("matchPlaylist(%q) = %q,%v want %q,%v", tc.arg, got, ok, tc.want, tc.ok)
		}
	}
}

func TestPlaylistVerbParse(t *testing.T) {
	for _, tc := range []struct {
		argv []string
		verb string
		args string
	}{
		{[]string{"playlist"}, "playlist", ""},
		{[]string{"playlist", "ls"}, "playlist", "ls"},
		{[]string{"playlist", "play", "深夜爵士"}, "playlist", "play 深夜爵士"},
		{[]string{"playlist", "show", "pl-a", "-json"}, "playlist", "show pl-a"},
		{[]string{"-node", "n-1", "playlist", "play", "0"}, "playlist", "play 0"},
		{[]string{"dsp"}, "dsp", ""},
		{[]string{"-device", "hw:0,0", "dsp"}, "dsp", ""},
	} {
		o := parseFlags(tc.argv)
		if o.verb != tc.verb || strings.Join(o.args, " ") != tc.args {
			t.Errorf("parseFlags(%v) = %q %v, want %q [%s]", tc.argv, o.verb, o.args, tc.verb, tc.args)
		}
	}
}

func TestPlaylistPushContract(t *testing.T) {
	srv, st := newStubServer(t)
	ctx := context.Background()
	c, err := newClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c.cfg = &config{Version: configVersion, path: tempConfigPath(t)}

	out := captureStdout(t, func() {
		err = cmdPlaylist(ctx, c, runOpts{node: "n-1", device: "hw:3,0", args: []string{"play", "深夜"}})
	})
	if err != nil {
		t.Fatalf("playlist play: %v", err)
	}
	st.mu.Lock()
	path, body := st.pushPath, st.pushBody
	st.mu.Unlock()
	if path != "/api/v1/playlists/pl-jazz/push" {
		t.Fatalf("push path = %q", path)
	}
	// The push handler decodes node_id/device_key from the body, not the query.
	if body == nil || body["node_id"] != "n-1" || body["device_key"] != "n-1::hw:3,0" {
		t.Fatalf("push body = %v", body)
	}
	if !strings.Contains(out, "已推送播放列表 深夜爵士") {
		t.Errorf("push output = %q", out)
	}

	// Ambiguous and unknown picks must fail before any request goes out.
	for _, arg := range []string{"pl-", "不存在"} {
		if err := cmdPlaylist(ctx, c, runOpts{node: "n-1", device: "hw:3,0", args: []string{"show", arg}}); err == nil {
			t.Errorf("playlist show %q should fail", arg)
		}
	}
	if err := cmdPlaylist(ctx, c, runOpts{args: []string{"nope"}}); err == nil {
		t.Error("unknown playlist subcommand should fail")
	}
	if err := cmdPlaylist(ctx, c, runOpts{args: []string{"play"}}); err == nil {
		t.Error("play without a target should fail")
	}

	// ls renders both rows with counts.
	out = captureStdout(t, func() {
		err = cmdPlaylist(ctx, c, runOpts{args: []string{"ls"}})
	})
	if err != nil || !strings.Contains(out, "深夜爵士") || !strings.Contains(out, "通勤") {
		t.Fatalf("playlist ls = %q err=%v", out, err)
	}
}

func TestDSPVerbIsReadOnly(t *testing.T) {
	srv, st := newStubServer(t)
	ctx := context.Background()
	c, err := newClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c.cfg = &config{Version: configVersion, path: tempConfigPath(t)}

	out := captureStdout(t, func() {
		err = cmdDSP(ctx, c, runOpts{node: "n-1", device: "hw:3,0"})
	})
	if err != nil {
		t.Fatalf("dsp: %v", err)
	}
	for _, want := range []string{"EQ 启用", "低音增强 (bass)", "前级: -3.0 dB", "25Hz  +6.0dB"} {
		if !strings.Contains(out, want) {
			t.Errorf("dsp panel missing %q in:\n%s", want, out)
		}
	}
	// An unactivated output surfaces the server's own error, localized.
	err = cmdDSP(ctx, c, runOpts{node: "n-1", device: "hw:9,9"})
	var ae *apiError
	if !errors.As(err, &ae) || ae.Code != "device_not_activated" {
		t.Fatalf("dsp unknown device = %v", err)
	}
	// Without any device hint the verb refuses instead of guessing a hw name.
	if err := cmdDSP(ctx, c, runOpts{node: "n-1", device: "n-1::"}); err == nil || !strings.Contains(err.Error(), "hw") {
		t.Fatalf("dsp without device = %v", err)
	}
	// Nothing above may write: the stub only ever served GETs for dsp, and a
	// mutation that skipped the gate would have tripped one of the checks.
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.pushBody != nil && st.pushPath != "/api/v1/playlists/pl-jazz/push" {
		t.Fatalf("unexpected push %s", st.pushPath)
	}
}

func tempConfigPath(t *testing.T) string {
	t.Helper()
	return t.TempDir() + "/config.json"
}

// captureStdout grabs the panel output; the verbs print human text and the
// tests assert on it, so stdout is part of the contract under test.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	done := make(chan []byte, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		done <- buf.Bytes()
	}()
	fn()
	_ = w.Close()
	os.Stdout = old
	return string(<-done)
}
