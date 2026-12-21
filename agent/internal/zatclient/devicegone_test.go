package zatclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"syscall"
	"testing"
	"time"

	"hifihub/agent/internal/player"
	"hifihub/agent/internal/usbplayer"
	"hifihub/zat"
)

// TestDeviceGoneReasonClassification pins the T13 mapping from render errors to
// the machine-readable reason token carried in the device_gone ERROR detail.
func TestDeviceGoneReasonClassification(t *testing.T) {
	c := New("", "test", func() (string, string) { return "n", "s" }, nil)
	usb := &testUSBProvider{devices: []usbplayer.Device{{ID: "usb:gone", Name: "DAC"}}}
	c.WithUSBProvider(usb)
	usbPlayer, device := c.playerFor("usb:gone")
	if device != "usb:gone" {
		t.Fatalf("playerFor usb:gone = %q", device)
	}
	plain := &testPlayer{}
	enodev := fmt.Errorf("snd_pcm_writei: %w", syscall.ENODEV)
	if got := deviceGoneReason(usbPlayer, enodev); got != zat.DeviceGoneUSB {
		t.Fatalf("usb ENODEV reason = %q, want %q", got, zat.DeviceGoneUSB)
	}
	if got := deviceGoneReason(plain, enodev); got != zat.DeviceGoneAlsa {
		t.Fatalf("alsa ENODEV reason = %q, want %q", got, zat.DeviceGoneAlsa)
	}
	if got := deviceGoneReason(plain, fmt.Errorf("reopen: %w", player.ErrDeviceGone)); got != zat.DeviceGoneAAudio {
		t.Fatalf("sentinel reason = %q, want %q", got, zat.DeviceGoneAAudio)
	}
	for _, err := range []error{nil, syscall.EPIPE, syscall.EIO, errors.New("aaudio write stalled")} {
		if got := deviceGoneReason(plain, err); got != "" {
			t.Fatalf("ordinary error %v classified as gone: %q", err, got)
		}
	}
}

// TestDeviceGoneReportKeepsSession is the terminal half of the T13 unified
// flow: an ALSA write against a vanished card must park the session in STOPPED
// and file a NON-fatal device_gone ERROR whose detail leads with the reason
// token, without dropping the connection — the source demotes the stream over
// the very same socket.
func TestDeviceGoneReportKeepsSession(t *testing.T) {
	f := newFakeSource(t)
	defer f.close()
	fp := &testPlayer{}
	c := newTestClient(f.addr(), fp)
	done := runClient(c)
	f.accept()
	f.read() // HELLO
	f.send(zat.TypeHelloAck, zat.HelloAck{ServerVersion: "test/0.1", Caps: zat.Caps{MaxChannels: 2}})
	f.send(zat.TypeSetup, zat.Setup{SessionID: "s-gone", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "hw:1,0"})
	for {
		fr := f.read()
		if fr.Type == zat.TypeSetupAck {
			break
		}
	}
	f.send(zat.TypePlay, zat.Play{SessionID: "s-gone"})
	fp.mu.Lock()
	fp.writeErr = fmt.Errorf("snd_pcm_writei: %w", syscall.ENODEV)
	fp.mu.Unlock()
	f.sendAudio(0, rampPCM(882, 2, 2))

	var report *zat.Error
	deadline := time.Now().Add(5 * time.Second)
	for report == nil && time.Now().Before(deadline) {
		fr := f.read()
		if fr.Type != zat.TypeError {
			continue
		}
		var ze zat.Error
		if json.Unmarshal(fr.Payload, &ze) == nil && ze.Code == zat.ErrDeviceGone {
			report = &ze
		}
	}
	if report == nil {
		t.Fatal("no device_gone ERROR after the write failure")
	}
	if report.Fatal {
		t.Fatal("device_gone must be non-fatal: the source demotes over this connection")
	}
	if zat.DeviceGoneReason(report.Detail) != zat.DeviceGoneAlsa {
		t.Fatalf("detail lacks the machine-readable reason: %q", report.Detail)
	}

	// The session parks stopped, hands the device back, and keeps reporting
	// STATUS on the same connection (a fatal report used to end the endpoint).
	sawStopped := false
	for time.Now().Before(deadline) {
		fr := f.read()
		if fr.Type != zat.TypeStatus {
			continue
		}
		var st zat.Status
		if json.Unmarshal(fr.Payload, &st) != nil {
			continue
		}
		if st.State == string(zat.StateStopped) && st.ALSADevice == "" {
			sawStopped = true
			break
		}
	}
	if !sawStopped {
		t.Fatal("session never reported STOPPED with the device released")
	}
	if snap := c.Snapshot(); !snap.Connected {
		t.Fatal("device_gone dropped the source connection")
	}
	select {
	case <-done:
		t.Fatal("connectAndServe returned after the non-fatal device_gone report")
	default:
	}

	// The dead handle is gone, not parked for reuse: a SETUP naming the vanished
	// device re-opens through the normal path instead of claiming the handle.
	f.send(zat.TypeSetup, zat.Setup{SessionID: "s-two", TrackID: "trk-2", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "null"})
	for {
		fr := f.read()
		if fr.Type == zat.TypeSetupAck {
			var ack zat.SetupAck
			_ = json.Unmarshal(fr.Payload, &ack)
			if ack.SessionID == "s-two" {
				break
			}
		}
	}
	if opens, _, _, closes := fp.counts(); opens != 2 || closes != 1 {
		t.Fatalf("gone handle was not closed before reopening: opens=%d closes=%d", opens, closes)
	}
}

// TestDeviceGoneSentinelClassification: a backend error wrapped in the player
// sentinel (the AAudio removal shape) reaches the render loop as aaudio_disconnected
// through the same single report path.
func TestDeviceGoneSentinelReport(t *testing.T) {
	f := newFakeSource(t)
	defer f.close()
	fp := &testPlayer{}
	c := newTestClient(f.addr(), fp)
	runClient(c)
	f.accept()
	f.read() // HELLO
	f.send(zat.TypeHelloAck, zat.HelloAck{ServerVersion: "test/0.1", Caps: zat.Caps{MaxChannels: 2}})
	f.send(zat.TypeSetup, zat.Setup{SessionID: "s-aa", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "and:7"})
	for {
		if fr := f.read(); fr.Type == zat.TypeSetupAck {
			break
		}
	}
	f.send(zat.TypePlay, zat.Play{SessionID: "s-aa"})
	fp.mu.Lock()
	fp.writeErr = fmt.Errorf("%w: AAudio stream gone after 3 reopens", player.ErrDeviceGone)
	fp.mu.Unlock()
	f.sendAudio(0, rampPCM(882, 2, 2))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		fr := f.read()
		if fr.Type != zat.TypeError {
			continue
		}
		var ze zat.Error
		if json.Unmarshal(fr.Payload, &ze) != nil || ze.Code != zat.ErrDeviceGone {
			continue
		}
		if ze.Fatal {
			t.Fatal("sentinel removal reported fatal")
		}
		if zat.DeviceGoneReason(ze.Detail) != zat.DeviceGoneAAudio {
			t.Fatalf("sentinel reason = %q, want %q", zat.DeviceGoneReason(ze.Detail), zat.DeviceGoneAAudio)
		}
		return
	}
	t.Fatal("no device_gone ERROR for the sentinel removal")
}

// TestOrdinaryWriteErrorStaysUnderrun: a write failure that is not a removal
// (EPIPE starvation) must keep the old non-fatal underrun report and leave the
// handle open — the demotion path may not fire on jitter.
func TestOrdinaryWriteErrorStaysUnderrun(t *testing.T) {
	f := newFakeSource(t)
	defer f.close()
	fp := &testPlayer{}
	c := newTestClient(f.addr(), fp)
	runClient(c)
	f.accept()
	f.read() // HELLO
	f.send(zat.TypeHelloAck, zat.HelloAck{ServerVersion: "test/0.1", Caps: zat.Caps{MaxChannels: 2}})
	f.send(zat.TypeSetup, zat.Setup{SessionID: "s-ur", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2})
	for {
		if fr := f.read(); fr.Type == zat.TypeSetupAck {
			break
		}
	}
	f.send(zat.TypePlay, zat.Play{SessionID: "s-ur"})
	fp.mu.Lock()
	fp.writeErr = syscall.EPIPE
	fp.mu.Unlock()
	f.sendAudio(0, rampPCM(882, 2, 2))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		fr := f.read()
		if fr.Type != zat.TypeError {
			continue
		}
		var ze zat.Error
		if json.Unmarshal(fr.Payload, &ze) != nil {
			continue
		}
		if ze.Code != zat.ErrUnderrun || ze.Fatal {
			t.Fatalf("ordinary write error misreported: %+v", ze)
		}
		if _, _, _, closes := fp.counts(); closes == 0 {
			t.Fatal("persistent write failure did not try rebuilding/releasing the handle")
		}
		return
	}
	t.Fatal("no underrun ERROR for the write failure")
}

// TestDeviceGoneClearsPreferredDevice: the removal must not leave the dead
// output pinned as the local preference (regression on the old USB path, now
// shared by every reason).
func TestDeviceGoneClearsPreferredDevice(t *testing.T) {
	f := newFakeSource(t)
	defer f.close()
	fp := &testPlayer{}
	c := newTestClient(f.addr(), fp)
	c.SetDevice("hw:1,0")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.connectAndServe(ctx, "n-1", "secret-1") }()
	f.accept()
	f.read() // HELLO
	f.send(zat.TypeHelloAck, zat.HelloAck{ServerVersion: "test/0.1", Caps: zat.Caps{MaxChannels: 2}})
	f.send(zat.TypeSetup, zat.Setup{SessionID: "s-pref", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "hw:9,9"})
	for {
		if fr := f.read(); fr.Type == zat.TypeSetupAck {
			break
		}
	}
	f.send(zat.TypePlay, zat.Play{SessionID: "s-pref"})
	fp.mu.Lock()
	fp.writeErr = syscall.EBADF
	fp.mu.Unlock()
	f.sendAudio(0, rampPCM(882, 2, 2))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if c.PreferredDevice() == "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if c.PreferredDevice() != "" {
		t.Fatal("the vanished device stayed preferred after device_gone")
	}
	_ = f.conn.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}
