package main

// music-usb-mount is the root-side half of the USB volume discovery chain.
// The udev rule (udev/99-music-usb.rules) boots one instance of
// music-usb-mount@.service per block device; this binary mounts the
// partition read-only under /run/music-usb/<UUID> and posts an appeared /
// disappeared line to the server's watcher socket. The server itself never
// mounts anything: it only files the volume for operator confirmation.
//
// Exit status matters because systemd records it: a mount failure exits
// non-zero with the reason on stderr (visible in the journal via
// `systemctl status music-usb-mount@<dev>`), while deliberate skips — a
// filesystem that is not a music volume, a device without a UUID — exit 0
// after stating the reason. Nothing is ever swallowed silently.

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) != 3 || (os.Args[1] != "add" && os.Args[1] != "remove") || !validDevName(os.Args[2]) {
		fmt.Fprintln(os.Stderr, "usage: music-usb-mount add|remove <kernel-device-name>   (e.g. sdb1)")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "add":
		err = doAdd(os.Args[2])
	case "remove":
		err = doRemove(os.Args[2])
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "music-usb-mount: %v\n", err)
		os.Exit(1)
	}
}
