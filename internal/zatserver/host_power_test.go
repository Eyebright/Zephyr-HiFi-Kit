package zatserver

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"hifihub/zat"
)

// Power is capability-driven and host-agnostic: the verbs come from the live
// endpoint's HELLO caps, an unknown verb never reaches the wire, and a machine is
// asked to reboot only after its stream has been stopped — the alternative is a
// half-flushed output buffer that comes back as noise.
func TestHostPowerActionGatesOnCapabilities(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-power", true)
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps:       zat.Caps{MaxChannels: 2, Power: []string{zat.PowerReboot}},
		persistent: true,
	}, ready, events)
	<-ready

	if got := h.srv.PowerActions(nodeID); !slices.Equal(got, []string{zat.PowerReboot}) {
		t.Fatalf("PowerActions = %v, want the advertised reboot", got)
	}
	if got := h.srv.PowerActions("n-never-seen"); got != nil {
		t.Fatalf("an unknown node advertised %v", got)
	}
	if err := h.srv.Power("n-never-seen", zat.PowerReboot); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("offline power = %v, want %v", err, ErrNotConnected)
	}
	if err := h.srv.Power(nodeID, "hibernate"); !errors.Is(err, ErrPowerUnknown) {
		t.Fatalf("unknown verb = %v, want %v", err, ErrPowerUnknown)
	}
	if err := h.srv.Power(nodeID, zat.PowerSuspend); !errors.Is(err, ErrPowerUnsupported) {
		t.Fatalf("unadvertised verb = %v, want %v", err, ErrPowerUnsupported)
	}
	expectNoEvent(t, events, zat.TypeHostAction, 200*time.Millisecond)

	trackID, _ := h.addWAVTrack(t, 200000)
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	waitEvent(t, events, zat.TypePlay, 3*time.Second)

	if err := h.srv.Power(nodeID, zat.PowerReboot); err != nil {
		t.Fatalf("Power: %v", err)
	}
	evs := collectEvents(events, 500*time.Millisecond)
	stopAt := -1
	actionAt := -1
	for i, ev := range evs {
		switch ev.typ {
		case zat.TypeStop:
			if stopAt < 0 {
				stopAt = i
			}
		case zat.TypeHostAction:
			if actionAt < 0 {
				actionAt = i
			}
			if ev.hostAct != zat.PowerReboot {
				t.Fatalf("host action = %q, want %q", ev.hostAct, zat.PowerReboot)
			}
		}
	}
	if actionAt < 0 {
		t.Fatalf("no HOST_ACTION among %d frames", len(evs))
	}
	if stopAt < 0 || stopAt > actionAt {
		t.Fatalf("stream not stopped before the action: stop=%d action=%d", stopAt, actionAt)
	}
}
