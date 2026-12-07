//go:build android

package androidcore

/*
#include <stdlib.h>
*/
import "C"

// ZatAudioSetDevices publishes the outputs the Kotlin shell enumerated through
// AudioManager. The shell calls it at startup and on every hotplug; the next
// status report carries the list to the server.
//
//export ZatAudioSetDevices
func ZatAudioSetDevices(in *C.char) *C.char {
	if in == nil {
		return C.CString(usbError(errEmptyAudioReport))
	}
	if err := applyAudioDeviceReport([]byte(C.GoString(in))); err != nil {
		return C.CString(usbError(err))
	}
	return C.CString("{}")
}
