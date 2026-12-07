package hostpower

import (
	"context"
	"errors"
	"strings"
	"testing"

	"hifihub/zat"
)

// fakeRun answers the can-* probes from a policy map and records every systemctl
// argument list, so a test can prove the action verb never ran when policy
// denied it.
func fakeRun(verdicts map[string]string, denyAction bool) (runner, *[]string) {
	var calls []string
	return func(_ context.Context, name string, args ...string) (string, error) {
		if name != "systemctl" {
			calls = append(calls, "!!"+name)
			return "", errors.New("only systemctl may run")
		}
		calls = append(calls, strings.Join(args, " "))
		if strings.HasPrefix(args[0], "can-") {
			if v, ok := verdicts[args[0]]; ok {
				return v + "\n", nil
			}
			return "no\n", nil
		}
		if denyAction {
			return "Failed to execute operation: Interactive authorization required", errors.New("exit status 1")
		}
		return "", nil
	}, &calls
}

func TestCapabilitiesReadsTheProbes(t *testing.T) {
	all, _ := fakeRun(map[string]string{"can-reboot": "yes", "can-poweroff": "yes", "can-suspend": "yes"}, false)
	if got := capabilities(all); strings.Join(got, ",") != "reboot,shutdown,suspend" {
		t.Fatalf("all-yes policy = %v", got)
	}
	// "challenge" is an interactive prompt; a service has nobody to answer it, so
	// it is a no for both the capability list and the action.
	part, calls := fakeRun(map[string]string{"can-reboot": "challenge", "can-poweroff": "yes"}, false)
	if got := capabilities(part); strings.Join(got, ",") != "shutdown" {
		t.Fatalf("challenge must not advertise: %v", got)
	}
	for _, c := range *calls {
		if !strings.HasPrefix(c, "can-") {
			t.Fatalf("probing ran an action verb: %s", c)
		}
	}
	if got := capabilities(nil); got != nil {
		t.Fatalf("a build with no power path advertises %v", got)
	}
}

func TestDoChecksPolicyBeforeActing(t *testing.T) {
	allowed, calls := fakeRun(map[string]string{"can-reboot": "yes"}, false)
	if err := do(context.Background(), allowed, zat.PowerReboot); err != nil {
		t.Fatal(err)
	}
	if strings.Join(*calls, "|") != "can-reboot|reboot" {
		t.Fatalf("calls = %v", *calls)
	}

	denied, calls := fakeRun(nil, false)
	if err := do(context.Background(), denied, zat.PowerShutdown); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("denied policy = %v", err)
	}
	if strings.Join(*calls, "|") != "can-poweroff" {
		t.Fatalf("a refused verb still ran: %v", *calls)
	}

	// Policy that flipped since the capability read is caught by the probe only
	// when it says no; a hard failure reaches the caller with systemctl's own
	// reason, which is what makes a missing polkit rule diagnosable.
	raced, calls := fakeRun(map[string]string{"can-reboot": "yes"}, true)
	err := do(context.Background(), raced, zat.PowerReboot)
	if err == nil || !strings.Contains(err.Error(), "Interactive authorization required") {
		t.Fatalf("action failure lost the systemctl reason: %v", err)
	}
	if strings.Join(*calls, "|") != "can-reboot|reboot" {
		t.Fatalf("calls = %v", *calls)
	}
}

// Anything outside the table must fail before a command is built: the request
// string never becomes an argument.
func TestDoAcceptsOnlyWhitelistedActions(t *testing.T) {
	for _, name := range []string{"halt", "exit", "poweroff", "reboot; rm -rf /", "", "SUSPEND"} {
		ran, calls := fakeRun(map[string]string{"can-reboot": "yes"}, false)
		if err := do(context.Background(), ran, name); !errors.Is(err, ErrUnknownAction) {
			t.Fatalf("%q = %v, want unknown", name, err)
		}
		if len(*calls) != 0 {
			t.Fatalf("%q reached systemctl: %v", name, *calls)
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
