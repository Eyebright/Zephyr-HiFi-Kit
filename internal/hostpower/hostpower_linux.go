//go:build linux

package hostpower

import (
	"context"
	"os/exec"
)

// platformRun hands the verb to systemd. Running the machine's own power state
// through systemctl rather than through a syscall is what keeps this process
// unprivileged: logind applies the polkit rule and runs the action, so the
// server never needs CAP_SYS_BOOT and never needs to be root.
var platformRun runner = run

func run(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}
