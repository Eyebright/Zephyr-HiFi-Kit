package zatserver

import (
	"errors"
	"log/slog"
	"slices"

	"hifihub/zat"
)

// ErrPowerUnknown rejects a verb outside the protocol's three. It is a caller
// bug, so it stays distinct from a terminal that simply does not offer the action.
var ErrPowerUnknown = errors.New("未知的电源动作")

// ErrPowerUnsupported means this endpoint never advertised the action: an older
// agent with no caps.power, a machine whose policy refuses it, or a typo.
var ErrPowerUnsupported = errors.New("该终端未声明此电源动作")

// powerActions is what the wire accepts. A node advertises a subset; nothing
// else reaches systemctl.
var powerActions = []string{zat.PowerReboot, zat.PowerShutdown, zat.PowerSuspend}

// PowerActions lists what one node can do to its own machine, for the console.
// An endpoint that is not connected has no answer to give: the capabilities came
// in its HELLO, and guessing from the node row would show buttons for a machine
// that is not listening.
func (s *Server) PowerActions(nodeID string) []string {
	e := s.endpoint(nodeID)
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.caps.Power)
}

// Power asks the machine behind one node to reboot, power off or suspend. Audio
// is stopped first: a stream that is still pushing PCM when the machine goes down
// resumes as noise, and on the host the sink is a child process this one would
// have to abandon.
//
// The action then follows the same path as any other control frame, so the
// server's own machine and a terminal differ only in what receives the frame —
// hostpower here, the agent's own power code there.
func (s *Server) Power(nodeID, action string) error {
	if !slices.Contains(powerActions, action) {
		return ErrPowerUnknown
	}
	e := s.endpoint(nodeID)
	if e == nil {
		return ErrNotConnected
	}
	e.mu.Lock()
	offered := slices.Contains(e.caps.Power, action)
	e.mu.Unlock()
	if !offered {
		return ErrPowerUnsupported
	}
	if err := s.Stop(nodeID); err != nil {
		// A stream that will not stop is not a reason to leave the operator
		// without the button they pressed; the sink goes down with the machine.
		slog.Warn("power: stop before host action", "node", nodeID, "err", err)
	}
	// One frame, two receivers: the local sink handles it in-process, a terminal
	// runs its own power code. Either way the endpoint is the thing being asked,
	// which is why this carries no session id.
	return e.control(zat.TypeHostAction, zat.HostAction{Action: action})
}
