//go:build android

package androidcore

/*
#cgo CFLAGS: -Wall
#include <jni.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static JavaVM *zj_vm;
static jclass zj_class;

static void zj_set(JavaVM *vm, jclass cls) {
    zj_vm = vm;
    zj_class = cls;
}

static char *zj_error(const char *message) {
    size_t n = strlen(message) + 32;
    char *out = (char *)malloc(n);
    if (!out) return NULL;
    snprintf(out, n, "{\"error\":\"%s\"}", message);
    return out;
}

static char *zj_usb_call(const char *request) {
    if (!zj_vm || !zj_class) return zj_error("USB JNI unavailable");
    JNIEnv *env = NULL;
    jint attached = (*zj_vm)->GetEnv(zj_vm, (void **)&env, JNI_VERSION_1_6);
    if (attached < 0 && (*zj_vm)->AttachCurrentThread(zj_vm, &env, NULL) < 0) {
        return zj_error("cannot attach USB callback thread");
    }
    jstring arg = (*env)->NewStringUTF(env, request);
    jstring reply = (jstring)(*env)->CallStaticObjectMethod(
        env, zj_class, (*env)->GetStaticMethodID(env, zj_class, "usbPlaybackEvent", "(Ljava/lang/String;)Ljava/lang/String;"), arg);
    char *out = NULL;
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
        out = zj_error("USB host callback failed");
    } else if (!reply) {
        out = zj_error("USB host returned no response");
    } else {
        const char *text = (*env)->GetStringUTFChars(env, reply, NULL);
        if (text) {
            out = strdup(text);
            (*env)->ReleaseStringUTFChars(env, reply, text);
        } else {
            out = zj_error("USB host response decode failed");
        }
    }
    (*env)->DeleteLocalRef(env, arg);
    if (reply) (*env)->DeleteLocalRef(env, reply);
    if (attached < 0) (*zj_vm)->DetachCurrentThread(zj_vm);
    return out;
}
*/
import "C"

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"unsafe"

	"hifihub/agent/internal/usbplayer"
	"hifihub/agent/internal/zatclient"
)

// ZatSetJNI receives the process JavaVM and a global ZatCore class reference.
//
//export ZatSetJNI
func ZatSetJNI(vm *C.JavaVM, cls C.jclass) { C.zj_set(vm, cls) }

type androidUSBProvider struct {
	mu      sync.RWMutex
	devices []usbplayer.Device
}

func (p *androidUSBProvider) Devices() []usbplayer.Device {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return append([]usbplayer.Device(nil), p.devices...)
}

func (p *androidUSBProvider) Open(req usbplayer.Request) (usbplayer.Response, error) {
	return p.call(req)
}

func (p *androidUSBProvider) Close() error {
	_, err := p.call(struct {
		Op string `json:"op"`
	}{Op: "close"})
	return err
}

// Note forwards pump telemetry to the Kotlin host, which writes it to logcat.
func (p *androidUSBProvider) Note(msg string) {
	_, _ = p.call(struct {
		Op  string `json:"op"`
		Msg string `json:"msg"`
	}{Op: "note", Msg: msg})
}

func (p *androidUSBProvider) call(req any) (usbplayer.Response, error) {
	encoded, err := json.Marshal(req)
	if err != nil {
		return usbplayer.Response{}, err
	}
	cRequest := C.CString(string(encoded))
	defer C.free(unsafe.Pointer(cRequest))
	answer := C.zj_usb_call(cRequest)
	if answer == nil {
		return usbplayer.Response{}, errors.New("androidcore: USB callback allocation failed")
	}
	defer C.free(unsafe.Pointer(answer))
	var out struct {
		usbplayer.Response
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(C.GoString(answer)), &out); err != nil {
		return usbplayer.Response{}, err
	}
	if out.Error != "" {
		return usbplayer.Response{}, errors.New(out.Error)
	}
	return out.Response, nil
}

// ZatUsbSetDevices publishes the Kotlin host's hotplugged DAC capabilities to ZAT.
//
//export ZatUsbSetDevices
func ZatUsbSetDevices(in *C.char) *C.char {
	if in == nil {
		return C.CString(usbError(errors.New("androidcore: missing USB capabilities")))
	}
	var devices []usbplayer.Device
	if err := json.Unmarshal([]byte(C.GoString(in)), &devices); err != nil {
		return C.CString(usbError(err))
	}
	clean := devices[:0]
	for _, d := range devices {
		if !strings.HasPrefix(d.ID, "usb:") || len(d.Rates) == 0 || len(d.Formats) == 0 {
			continue
		}
		clean = append(clean, d)
	}
	androidUSB.mu.Lock()
	androidUSB.devices = append([]usbplayer.Device(nil), clean...)
	androidUSB.mu.Unlock()
	return C.CString("{}")
}

var androidUSB = &androidUSBProvider{}

func installUSB(client *zatclient.Client) { client.WithUSBProvider(androidUSB) }
