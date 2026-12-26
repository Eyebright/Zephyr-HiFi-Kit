package zatserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The console decides whether to draw the buffer meter from one field, so both
// ends of that contract are pinned here: the JSON name the browser reads, and the
// rule that anything able to produce a level also says so.

func TestBufferKnownIsAlwaysOnTheWire(t *testing.T) {
	off, err := json.Marshal(PlayStatus{DeviceKey: "a::hw:1", BufferMS: 0})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(off), `"buffer_known":false`) {
		t.Fatalf("buffer_known must serialise even when false, otherwise a UPnP renderer's zero stays indistinguishable from an empty pipe: %s", off)
	}
	on, err := json.Marshal(PlayStatus{DeviceKey: "a::hw:1", BufferMS: 0, BufferKnown: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(on), `"buffer_known":true`) {
		t.Fatalf("a measured level must be flagged as known: %s", on)
	}
}

var bufferWrite = regexp.MustCompile(`e\.bufferMS\b[^=]*[^=!<>]=[^=]`)
var bufferKnownWrite = regexp.MustCompile(`e\.bufferKnown = (true|false)`)

// TestEveryBufferWriterMarksItKnown keeps the flag honest as sinks are added: a
// new path that stores a water level without saying whether it measured it (or
// threw the measurement away) would let the console paint a red 0 ms for a device
// that never reported anything.
func TestEveryBufferWriterMarksItKnown(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	writers := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(".", name))
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if !bufferWrite.MatchString(line) {
				continue
			}
			writers++
			if !bufferKnownWrite.MatchString(string(src)) {
				t.Fatalf("%s:%d stores e.bufferMS without ever assigning e.bufferKnown, so the console cannot tell a measured zero from silence", name, i+1)
			}
		}
	}
	if writers < 3 {
		t.Fatalf("expected the terminal report, the local sink and the pacing reset to all touch e.bufferMS, found %d", writers)
	}
}
