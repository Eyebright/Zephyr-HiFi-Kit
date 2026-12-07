//go:build !linux

package hostpower

// Only the Linux deployment has a power path: logind, probed through systemctl
// and gated by a polkit rule. Elsewhere the host node advertises no actions, so
// the console shows no buttons instead of a control that would fail at click
// time. Adding Windows means a probe that can answer "will this machine
// actually do it" — not just an exec of shutdown.exe.
var platformRun runner
