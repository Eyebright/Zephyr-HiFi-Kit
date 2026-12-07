package systemctrl

import (
	"context"
	"fmt"
	"strings"

	"hifihub/zat"
)

// powerActions maps the HOST_ACTION verbs to the logind method that reports
// whether this machine will honour them and the systemctl word that performs
// them, in the order the console lists them. Nothing from the wire reaches a
// command line except through this table.
var powerActions = []struct {
	name, method, verb string
}{
	{zat.PowerReboot, "CanReboot", "reboot"},
	{zat.PowerShutdown, "CanPowerOff", "poweroff"},
	{zat.PowerSuspend, "CanSuspend", "suspend"},
}

// The capability question is a D-Bus method on logind's Manager object. It is not
// a systemctl verb — no released systemd answers `systemctl can-reboot`, so
// probing with that reports "no" on every machine, which would leave a terminal
// with working power control showing no buttons at all.
const (
	loginBus    = "org.freedesktop.login1"
	loginObject = "/org/freedesktop/login1"
	loginIface  = "org.freedesktop.login1.Manager"
	loginBinary = "busctl"
)

func probeArgs(method string) []string {
	return []string{"call", loginBus, loginObject, loginIface, method}
}

// PowerActions lists the verbs this terminal will actually honour: what
// allow_power permits and what logind answers "yes" to. An agent that predates
// the message advertises nothing, and neither does a terminal whose operator
// turned power control off — the server shows buttons only for what is listed.
func (c *Controller) PowerActions() []string {
	if !c.allowPower {
		return nil
	}
	var out []string
	for _, a := range powerActions {
		stdout, err := c.run.Run(context.Background(), loginBinary, probeArgs(a.method)...)
		if err != nil || !strings.EqualFold(verdict(stdout), "yes") {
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
