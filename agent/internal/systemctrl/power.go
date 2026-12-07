package systemctrl

import (
	"context"
	"fmt"
	"strings"

	"hifihub/zat"
)

// powerActions maps the HOST_ACTION verbs to the systemctl words that probe and
// perform them, in the order the console lists them. Nothing from the wire
// reaches systemctl except through this table.
var powerActions = []struct {
	name, probe, verb string
}{
	{zat.PowerReboot, "can-reboot", "reboot"},
	{zat.PowerShutdown, "can-poweroff", "poweroff"},
	{zat.PowerSuspend, "can-suspend", "suspend"},
}

// PowerActions lists the verbs this terminal will actually honour: what
// allow_power permits and what systemd answers "yes" to. An agent that predates
// the message advertises nothing, and neither does a terminal whose operator
// turned power control off — the server shows buttons only for what is listed.
func (c *Controller) PowerActions() []string {
	if !c.allowPower {
		return nil
	}
	var out []string
	for _, a := range powerActions {
		stdout, err := c.run.Run(context.Background(), "systemctl", a.probe)
		if err != nil || !strings.EqualFold(strings.TrimSpace(stdout), "yes") {
			continue
		}
		out = append(out, a.name)
	}
	return out
}

// Power runs one verb. The name is checked before anything executes, so a wrong
// or unadvertised action cannot reach a command line.
func (c *Controller) Power(action string) error {
	if !c.allowPower {
		return fmt.Errorf("power actions are disabled on this terminal")
	}
	for _, a := range powerActions {
		if a.name != action {
			continue
		}
		out, err := c.run.Run(context.Background(), "systemctl", a.verb)
		if err != nil {
			return fmt.Errorf("%s: %w (%s)", a.verb, err, strings.TrimSpace(out))
		}
		return nil
	}
	return fmt.Errorf("unknown power action %q", action)
}

// Suspend asks logind to suspend the terminal (gated by allowPower). Audio stops
// with the machine; the session is rebuilt when it wakes.
func (c *Controller) Suspend() error { return c.Power(zat.PowerSuspend) }
