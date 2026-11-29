package main

import (
	"debug/buildinfo"
	"runtime/debug"
	"testing"
)

func TestBuildDebSupportsAudioArchitectures(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64", "armhf"} {
		if _, err := buildDeb(nil, nil, nil, nil, nil, nil, "0.83.0", arch, true); err != nil {
			t.Fatalf("%s audio package: %v", arch, err)
		}
	}
}

func TestBuildDebRejectsUnknownArchitecture(t *testing.T) {
	if _, err := buildDeb(nil, nil, nil, nil, nil, nil, "0.83.0", "mips", false); err == nil {
		t.Fatal("unknown package architecture must be rejected")
	}
}

func TestBuildDebManagementAndAudio(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64", "armhf"} {
		for _, audio := range []bool{false, true} {
			deb, err := buildDeb([]byte("agent"), nil, nil, nil, nil, []byte("install"), "0.83.0", arch, audio)
			if err != nil || len(deb) == 0 {
				t.Fatalf("arch=%s audio=%t len=%d err=%v", arch, audio, len(deb), err)
			}
		}
	}
}

func TestValidateAudioBuildInfo(t *testing.T) {
	for _, tc := range []struct {
		arch, goarch, goarm string
	}{
		{"amd64", "amd64", ""}, {"arm64", "arm64", ""}, {"armhf", "arm", "7"},
	} {
		info := &buildinfo.BuildInfo{Settings: []debug.BuildSetting{
			{Key: "GOOS", Value: "linux"}, {Key: "CGO_ENABLED", Value: "1"},
			{Key: "GOARCH", Value: tc.goarch}, {Key: "GOARM", Value: tc.goarm},
		}}
		if err := validateAudioBuildInfo(info, tc.arch); err != nil {
			t.Fatalf("valid %s audio build rejected: %v", tc.arch, err)
		}
	}
	for _, tc := range []struct {
		name, key, value, arch string
	}{
		{"wrong OS", "GOOS", "windows", "amd64"},
		{"stub build", "CGO_ENABLED", "0", "amd64"},
		{"wrong architecture", "GOARCH", "arm64", "armhf"},
		{"old ARM baseline", "GOARM", "6", "armhf"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &buildinfo.BuildInfo{Settings: []debug.BuildSetting{
				{Key: "GOOS", Value: "linux"}, {Key: "CGO_ENABLED", Value: "1"},
				{Key: "GOARCH", Value: "amd64"}, {Key: "GOARM", Value: "7"},
			}}
			for i := range info.Settings {
				if info.Settings[i].Key == tc.key {
					info.Settings[i].Value = tc.value
				}
			}
			if err := validateAudioBuildInfo(info, tc.arch); err == nil {
				t.Fatal("invalid audio build accepted")
			}
		})
	}
}
