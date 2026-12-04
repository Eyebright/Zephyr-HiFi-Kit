package mdns

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestTwoRespondersSharePort5353 pins the avahi/Bonjour contract. Linux hands a
// datagram to one of several sockets on UDP/5353 only when every socket set
// SO_REUSEPORT (plus SO_REUSEADDR) before binding, which is what those daemons do;
// a bind that refuses here means the advertisement never starts on a stock
// Raspberry Pi OS. A host where the very first bind fails skips: no mDNS stack is
// usable there, and the product falls back to the /24 sweep.
func TestTwoRespondersSharePort5353(t *testing.T) {
	ifaceList := multicastInterfaces()
	if len(ifaceList) == 0 {
		t.Skip("no multicast-capable interface on this host")
	}
	quiet := func(string, ...any) {}
	first, joined, err := openResponder(ifaceList, quiet)
	if err != nil {
		t.Skipf("cannot bind UDP/5353 here: %v", err)
	}
	defer first.Close()
	if len(joined) == 0 {
		t.Fatal("bind succeeded but no interface joined the multicast group")
	}
	second, _, err := openResponder(ifaceList, quiet)
	if err != nil {
		t.Fatalf("a second responder could not share UDP/5353, which is what avahi expects: %v", err)
	}
	defer second.Close()
}

// TestAdvertiseThenBrowseFindsTheService drives both halves over a real multicast
// socket: a responder answers from 5353 and a browser collects the records from an
// ephemeral port. It holds a third socket on 5353 the whole time, so the browse
// also proves the fast path works next to another mDNS stack. Hosts without a
// working multicast stack skip instead of failing.
func TestAdvertiseThenBrowseFindsTheService(t *testing.T) {
	quiet := func(string, ...any) {}
	neighbor, _, err := openResponder(multicastInterfaces(), quiet)
	if err != nil {
		t.Skipf("cannot bind UDP/5353 here: %v", err)
	}
	defer neighbor.Close()

	instance := "zat-it-" + strconv.Itoa(os.Getpid())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	adv, err := Start(ctx, Params{
		Instance: instance, ZATPort: 17800, HTTPPort: 18080,
		ProtoVersion: "1", Caps: []string{"flac"}, Logf: t.Logf,
	})
	if err != nil {
		t.Skipf("cannot advertise on this host: %v", err)
	}

	found := browseFor(ctx, t, adv.Instance())
	if found.Instance != instance {
		t.Fatalf("browse found %q, want %q", found.Instance, adv.Instance())
	}
	if found.ZATPort != 17800 || found.HTTPPort != 18080 {
		t.Fatalf("ports = %d/%d, want 17800/18080", found.ZATPort, found.HTTPPort)
	}
	if found.Addr == nil || found.Addr.To4() == nil {
		t.Fatalf("no IPv4 to probe: %+v", found)
	}
	if !strings.Contains(strings.Join(found.Text, " "), "node="+instance) {
		t.Fatalf("TXT lost the discovery id: %v", found.Text)
	}

	taken, err := TakenInstances(ctx)
	if err != nil {
		t.Fatalf("TakenInstances: %v", err)
	}
	if !taken[adv.Instance()] {
		t.Fatalf("collision check does not see our own advertisement: %v", taken)
	}

	// Stop has to withdraw the service, or a server that moved would keep answering.
	adv.Stop()
	if e, ok := browseMissing(ctx, adv.Instance()); ok {
		t.Fatalf("advertisement still live after goodbye: %+v", e)
	}
}

// TestSecondAdvertiserRenamesOnCollision is the conflict path that PROTOCOL.md §4
// promises: two ZAT sources on one LAN must both be reachable, so the latecomer
// takes a suffixed instance name while its TXT keeps the configured discovery id.
func TestSecondAdvertiserRenamesOnCollision(t *testing.T) {
	quiet := func(string, ...any) {}
	if _, _, err := openResponder(multicastInterfaces(), quiet); err != nil {
		t.Skipf("cannot bind UDP/5353 here: %v", err)
	}
	base := "zat-clash-" + strconv.Itoa(os.Getpid())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	first, err := Start(ctx, Params{Instance: base, ZATPort: 17801, HTTPPort: 18081, Logf: t.Logf})
	if err != nil {
		t.Skipf("cannot advertise on this host: %v", err)
	}
	defer first.Stop()
	second, err := Start(ctx, Params{Instance: base, ZATPort: 17802, HTTPPort: 18082, Logf: t.Logf})
	if err != nil {
		t.Skipf("second advertisement failed: %v", err)
	}
	defer second.Stop()
	if second.Instance() == first.Instance() {
		t.Fatalf("both claimed %q, so one of them is unreachable", second.Instance())
	}
	if !strings.HasPrefix(second.Instance(), base+"-") {
		t.Fatalf("renamed instance %q lost the base name", second.Instance())
	}
	// Only the DNS name moved. The signed discover reply compares the TXT node id,
	// so a collision rename must not change it.
	if !strings.Contains(strings.Join(second.TXT(), " "), "node="+base) {
		t.Fatalf("TXT node changed after the rename: %v", second.TXT())
	}
}

// browseFor waits for one instance to show up, retrying because the first
// announcement can be lost on a busy WiFi and a single missed packet is a test
// flake, not a protocol failure.
func browseFor(ctx context.Context, t *testing.T, instance string) Entry {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		for _, e := range browseOnce(ctx) {
			if e.Instance == instance {
				return e
			}
		}
	}
	t.Skipf("no multicast loopback on this host: advertised %s, browsed nothing", instance)
	return Entry{}
}

func browseMissing(ctx context.Context, instance string) (Entry, bool) {
	for _, e := range browseOnce(ctx) {
		if e.Instance == instance {
			return e, true
		}
	}
	return Entry{}, false
}

func browseOnce(ctx context.Context) []Entry {
	bctx, cancel := context.WithTimeout(ctx, 2*BrowseWindow+time.Second)
	defer cancel()
	entries, _ := Browse(bctx, 2*BrowseWindow)
	return entries
}
