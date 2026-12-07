package systemctrl

import (
	"context"
	"errors"
	"strings"
	"testing"

	"hifihub/zat"
)

// policyRunner answers logind's Can* methods from a verdict table and records every
// command, so a test can prove nothing ran when a verb was refused — and that the
// probe went over D-Bus instead of a systemctl verb no systemd implements.
type policyRunner struct {
	verdicts map[string]string
	calls    []string
	err      error
}

func (p *policyRunner) Run(_ context.Context, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	p.calls = append(p.calls, line)
	if name == loginBinary {
		if v, ok := p.verdicts[args[len(args)-1]]; ok {
			return `s "` + v + `"` + "\n", nil
		}
		return "", p.err
	}
	if v, ok := p.verdicts[strings.Join(args, " ")]; ok {
		return v, nil
	}
	return "", p.err
}

// What the machine says it can do is what the server is allowed to offer.
// "challenge" needs a human at a polkit prompt, which a headless terminal does
// not have, so it counts as no.
func TestPowerActionsProbesPolicy(t *testing.T) {
	off := New(&policyRunner{verdicts: map[string]string{"CanReboot": "yes"}}, false)
	if got := off.PowerActions(); got != nil {
		t.Fatalf("allow_power=false advertised %v", got)
	}
	on := New(&policyRunner{verdicts: map[string]string{
		"CanReboot": "yes", "CanPowerOff": "no", "CanSuspend": "challenge",
	}}, true)
	if got := on.PowerActions(); strings.Join(got, ",") != zat.PowerReboot {
		t.Fatalf("verdicts = %v, want only reboot", got)
	}
	probed := &policyRunner{verdicts: map[string]string{"CanReboot": "yes"}}
	New(probed, true).PowerActions()
	if len(probed.calls) != len(powerActions) {
		t.Fatalf("probe calls = %v, want one per verb", probed.calls)
	}
	for i, a := range powerActions {
		want := loginBinary + " " + strings.Join(probeArgs(a.method), " ")
		if probed.calls[i] != want {
			t.Fatalf("call %d = %q, want %q", i, probed.calls[i], want)
		}
	}
	// A machine with no systemd answers nothing at all; that is a missing
	// capability, not a failure the agent should report.
	none := &policyRunner{err: errors.New("System has not been booted with systemd")}
	if got := New(none, true).PowerActions(); got != nil {
		t.Fatalf("no-systemd advertised %v", got)
	}
}

func TestPowerRunsOnlyWhitelistedVerbs(t *testing.T) {
	unknown := &policyRunner{}
	if err := New(unknown, true).Power("halt"); err == nil {
		t.Fatal("unknown verb accepted")
	}
	if len(unknown.calls) != 0 {
		t.Fatalf("unknown verb reached systemctl: %v", unknown.calls)
	}
	for action, want := range map[string]string{
		zat.PowerReboot: "systemctl reboot", zat.PowerShutdown: "systemctl poweroff", zat.PowerSuspend: "systemctl suspend",
	} {
		ran := &policyRunner{}
		if err := New(ran, true).Power(action); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if strings.Join(ran.calls, ";") != want {
			t.Fatalf("%s ran %v, want %q", action, ran.calls, want)
		}
	}
	// The three named methods are the same path, so the old callers keep their
	// gating instead of growing a second implementation.
	gated := &policyRunner{}
	c := New(gated, false)
	for _, err := range []error{c.Reboot(), c.Shutdown(), c.Suspend()} {
		if err == nil {
			t.Fatal("power action ran with allow_power off")
		}
	}
	if len(gated.calls) != 0 {
		t.Fatalf("gated calls reached systemctl: %v", gated.calls)
	}
}
