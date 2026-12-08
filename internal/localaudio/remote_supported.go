//go:build linux && !android

package localaudio

// RemoteSupported reports that this build can open a remote output: the sink that feeds an
// external process through a command pipe exists here, so a registered RemoteSpec can be
// played through. It is a compile-time fact, which is what lets the console state the reason
// an output kind is unavailable instead of offering a switch that fails on use.
const RemoteSupported = true
