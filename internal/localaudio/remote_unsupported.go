//go:build !(linux && !android)

package localaudio

// RemoteSupported is false where no sink can drive a remote output: Windows plays through the
// host's own audio endpoints, and the Android terminal through its own. Registering a remote
// spec still validates and lists, so the feature can be tested without the player, but nothing
// can be opened through it, and the console says so rather than showing a dead switch.
const RemoteSupported = false
