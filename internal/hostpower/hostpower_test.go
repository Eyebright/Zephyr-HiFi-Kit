package hostpower

import (
	"context"
	"errors"
	"strings"
	"testing"

	"hifihub/zat"
)

// fakeRun answers logind's Can* methods from a policy map and records every command
// with its arguments, so a test can prove the action verb never ran when policy
// denied it, and that the probe is a D-Bus call rather than a systemctl verb.
func fakeRun(verdicts map[string]string, denyAction bool) (runner, *[]string) {
	var calls []string
	return func(_ context.Context, name string, args ...string) (string, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if name == loginProbeBinary {
			method := args[len(args)-1]
			verdict, ok := verdicts[method]
			if !ok {
				verdict = "no"
			}
			return "s \"" + verdict + "\"\n", nil
		}
		if name != "systemctl" {
			return "", errors.New("only busctl and systemctl may run")
		}
		if denyAction {
			return "Failed to execute operation: Interactive authorization required", errors.New("exit status 1")
		}
		return "", nil
	}, &calls
}

// probeCall is the one line every probe must reduce to.
func probeCall(method string) string {
	return loginProbeBinary + " " + strings.Join(probeArgs(method), " ")
}

func TestCapabilitiesReadsTheProbes(t *testing.T) {
	all, _ := fakeRun(map[string]string{"CanReboot": "yes", "CanPowerOff": "yes", "CanSuspend": "yes"}, false)
	if got := capabilities(all); strings.Join(got, ",") != "reboot,shutdown,suspend" {
		t.Fatalf("all-yes policy = %v", got)
	}
	// "challenge" is an interactive prompt; a service has nobody to answer it, so
	// it is a no for both the capability list and the action.
	part, calls := fakeRun(map[string]string{"CanReboot": "challenge", "CanPowerOff": "yes"}, false)
	if got := capabilities(part); strings.Join(got, ",") != "shutdown" {
		t.Fatalf("challenge must not advertise: %v", got)
	}
	for _, c := range *calls {
		if c != probeCall("CanReboot") && c != probeCall("CanPowerOff") && c != probeCall("CanSuspend") {
			t.Fatalf("probing ran something other than a logind method: %s", c)
		}
	}
	if got := capabilities(nil); got != nil {
		t.Fatalf("a build with no power path advertises %v", got)
	}
}

func TestDoChecksPolicyBeforeActing(t *testing.T) {
	allowed, calls := fakeRun(map[string]string{"CanReboot": "yes"}, false)
	if err := do(context.Background(), allowed, zat.PowerReboot); err != nil {
		t.Fatal(err)
	}
	if strings.Join(*calls, "|") != probeCall("CanReboot")+"|systemctl reboot" {
		t.Fatalf("calls = %v", *calls)
	}

	denied, calls := fakeRun(nil, false)
	if err := do(context.Background(), denied, zat.PowerShutdown); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("denied policy = %v", err)
	}
	if strings.Join(*calls, "|") != probeCall("CanPowerOff") {
		t.Fatalf("a refused verb still ran: %v", *calls)
	}

	// Policy that flipped since the capability read is caught by the probe only
	// when it says no; a hard failure reaches the caller with systemctl's own
	// reason, which is what makes a missing polkit rule diagnosable.
	raced, calls := fakeRun(map[string]string{"CanReboot": "yes"}, true)
	err := do(context.Background(), raced, zat.PowerReboot)
	if err == nil || !strings.Contains(err.Error(), "Interactive authorization required") {
		t.Fatalf("action failure lost the systemctl reason: %v", err)
	}
	if strings.Join(*calls, "|") != probeCall("CanReboot")+"|systemctl reboot" {
		t.Fatalf("calls = %v", *calls)
	}
}

// A machine with no busctl on PATH, so no logind to ask, answers with an exec
// failure. That is a missing capability, not a bug to report: nothing is
// advertised and no action is attempted.
func TestMissingLogindReportsNoVerdict(t *testing.T) {
	for _, c := range []struct {
		out string
		yes bool
	}{
		{`s "yes"` + "\n", true},
		{`s "challenge"` + "\n", false},
		{`s "no"` + "\n", false},
		{"yes", true},
		{"", false},
	} {
		if got := allowed(stubRun(c.out, nil), context.Background(), "CanReboot"); got != c.yes {
			t.Fatalf("verdict %q = %v, want %v", c.out, got, c.yes)
		}
	}
	broken := stubRun("Failed to connect to bus: No such file or directory", errors.New("exit status 1"))
	if got := capabilities(broken); len(got) != 0 {
		t.Fatalf("no busctl advertised %v", got)
	}
	if err := do(context.Background(), broken, zat.PowerSuspend); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("no busctl = %v", err)
	}
}

// stubRun answers every probe with one fixed command result.
func stubRun(out string, err error) runner {
	return func(_ context.Context, name string, _ ...string) (string, error) {
		if name != loginProbeBinary {
			return "", errors.New("only the probe may run")
		}
		return out, err
	}
}

// Anything outside the table must fail before a command is built: the request
// string never becomes an argument.
func TestDoAcceptsOnlyWhitelistedActions(t *testing.T) {
	for _, name := range []string{"halt", "exit", "poweroff", "reboot; rm -rf /", "", "SUSPEND"} {
		ran, calls := fakeRun(map[string]string{"CanReboot": "yes"}, false)
		if err := do(context.Background(), ran, name); !errors.Is(err, ErrUnknownAction) {
			t.Fatalf("%q = %v, want unknown", name, err)
		}
		if len(*calls) != 0 {
			t.Fatalf("%q reached a command line: %v", name, *calls)
		}
	}
	none, _ := fakeRun(nil, false)
	if err := do(context.Background(), none, zat.PowerReboot); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("no policy = %v", err)
	}
	if err := do(context.Background(), nil, zat.PowerReboot); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("no runner = %v", err)
	}
}
