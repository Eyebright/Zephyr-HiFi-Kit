// Package hostpower runs power actions on the machine that hosts the server.
//
// The server process is deliberately not root. Whether a verb is offered comes
// from logind's `CanReboot`/`CanPowerOff`/`CanSuspend` methods, and the action
// itself goes to systemctl; logind guards both with the same policy check — the
// polkit rule shipped in packaging/server — so probing and executing cannot
// disagree: an install without the rule reports no actions instead of offering a
// button that fails when clicked.
package hostpower

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"hifihub/zat"
)

var (
	// ErrUnsupported means this build has no power path at all.
	ErrUnsupported = errors.New("本机没有可用的电源控制")
	// ErrNotAllowed means the machine refuses this verb for this user: no
	// logind, a policy that says challenge/no, or a suspend method it lacks.
	ErrNotAllowed = errors.New("系统未授权该电源动作")
	// ErrUnknownAction names a verb outside the whitelist. Kept separate from
	// ErrNotAllowed because the console shows it as a bug, not as a refusal.
	ErrUnknownAction = errors.New("未知的电源动作")
)

// action binds one protocol verb to the logind method that says whether this
// caller may ask for it and the systemctl word that performs it.
type action struct {
	name   string
	method string
	verb   string
}

// actions is the whole whitelist. Nothing from a request reaches a command line
// except through this table, so no caller can name an argument.
var actions = []action{
	{zat.PowerReboot, "CanReboot", "reboot"},
	{zat.PowerShutdown, "CanPowerOff", "poweroff"},
	{zat.PowerSuspend, "CanSuspend", "suspend"},
}

// logind answers the capability question over D-Bus, not from a systemctl verb:
// `systemctl can-reboot` is not a command any released systemd implements, and
// probing with it reports "no" forever, buttons and all. The Can* answers are
// methods on the Manager object, not properties, and each replies with a single
// word — yes, no, challenge or unknown.
const (
	loginBus    = "org.freedesktop.login1"
	loginObject = "/org/freedesktop/login1"
	loginIface  = "org.freedesktop.login1.Manager"
	// loginProbeBinary is part of systemd, so it is present wherever logind is.
	loginProbeBinary = "busctl"
)

// probeArgs is the read-only half of the same check that guards the action. The
// method name comes from the table above, never from a request.
func probeArgs(method string) []string {
	return []string{"call", loginBus, loginObject, loginIface, method}
}

// runner executes one command and returns its combined output. Tests replace it.
type runner func(ctx context.Context, name string, args ...string) (string, error)

// platformRun is declared in the build-tagged files and is nil where no power
// path exists.

// Capabilities lists the actions this machine will honour, in protocol order.
// It asks logind once per verb, so call it when a session is (re)established
// rather than on every status read.
func Capabilities() []string { return capabilities(platformRun) }

// Do performs one action. It re-reads the policy first: the console may be
// showing capabilities from before an operator changed the rule.
func Do(ctx context.Context, name string) error {
	return do(ctx, platformRun, name)
}

func capabilities(run runner) []string {
	if run == nil {
		return nil
	}
	out := make([]string, 0, len(actions))
	for _, a := range actions {
		if allowed(run, context.Background(), a.method) {
			out = append(out, a.name)
		}
	}
	return out
}

func do(ctx context.Context, run runner, name string) error {
	var found *action
	for i, a := range actions {
		if a.name == name {
			found = &actions[i]
			break
		}
	}
	if found == nil {
		return fmt.Errorf("%w：%s", ErrUnknownAction, name)
	}
	if run == nil {
		return ErrUnsupported
	}
	if !allowed(run, ctx, found.method) {
		return ErrNotAllowed
	}
	stdout, err := run(ctx, "systemctl", found.verb)
	if err != nil {
		return fmt.Errorf("systemctl %s: %w (%s)", found.verb, err, strings.TrimSpace(stdout))
	}
	return nil
}

// allowed reads logind's verdict for one verb. Only "yes" is a yes: "challenge"
// means an interactive polkit prompt, which a service has nobody to answer, and an
// error means this user is not even allowed to ask.
func allowed(run runner, ctx context.Context, method string) bool {
	stdout, err := run(ctx, loginProbeBinary, probeArgs(method)...)
	if err != nil {
		return false
	}
	return strings.EqualFold(verdict(stdout), "yes")
}

// verdict extracts logind's word out of busctl's `s "yes"` reply. A bare word
// parses too.
func verdict(out string) string {
	s := strings.TrimSpace(out)
	first := strings.IndexByte(s, '"')
	if first < 0 {
		return s
	}
	rest := s[first+1:]
	if end := strings.IndexByte(rest, '"'); end >= 0 {
		return rest[:end]
	}
	return rest
}
