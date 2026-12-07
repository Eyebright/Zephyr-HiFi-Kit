// Package hostpower runs power actions on the machine that hosts the server.
//
// The server process is deliberately not root. Every verb goes to systemctl,
// which asks logind, and logind decides by policy — the polkit rule shipped in
// packaging/server — whether this user may reboot or power off the box. Because
// the same policy answers `systemctl can-*`, capability probing and execution
// cannot disagree: an install without the rule reports no actions instead of
// offering a button that fails when clicked.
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

// action binds one protocol verb to the two systemctl words that describe it.
type action struct {
	name  string
	probe string
	verb  string
}

// actions is the whole whitelist. Nothing from a request reaches systemctl
// except through this table, so no caller can name an argument.
var actions = []action{
	{zat.PowerReboot, "can-reboot", "reboot"},
	{zat.PowerShutdown, "can-poweroff", "poweroff"},
	{zat.PowerSuspend, "can-suspend", "suspend"},
}

// runner executes one command and returns its combined output. Tests replace it.
type runner func(ctx context.Context, name string, args ...string) (string, error)

// platformRun is declared in the build-tagged files and is nil where no power
// path exists.

// Capabilities lists the actions this machine will honour, in protocol order.
// It runs a systemctl probe per verb, so call it when a session is (re)established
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
		if allowed(run, context.Background(), a.probe) {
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
	if !allowed(run, ctx, found.probe) {
		return ErrNotAllowed
	}
	stdout, err := run(ctx, "systemctl", found.verb)
	if err != nil {
		return fmt.Errorf("systemctl %s: %w (%s)", found.verb, err, strings.TrimSpace(stdout))
	}
	return nil
}

// allowed reads a `systemctl can-*` verdict. Only "yes" is a yes: "challenge"
// means an interactive polkit prompt, which a service has nobody to answer.
func allowed(run runner, ctx context.Context, probe string) bool {
	stdout, err := run(ctx, "systemctl", probe)
	if err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(stdout), "yes")
}
