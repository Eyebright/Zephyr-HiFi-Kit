package main

import "testing"

func TestBuildDebRejectsUnsupportedAudioArchitecture(t *testing.T) {
	if _, err := buildDeb(nil, nil, nil, nil, nil, nil, "0.83.0", "armhf", true); err == nil {
		t.Fatal("armhf audio package must be rejected")
	}
}

func TestBuildDebRejectsUnknownArchitecture(t *testing.T) {
	if _, err := buildDeb(nil, nil, nil, nil, nil, nil, "0.83.0", "mips", false); err == nil {
		t.Fatal("unknown package architecture must be rejected")
	}
}

func TestBuildDebManagementAndAudio(t *testing.T) {
	for _, audio := range []bool{false, true} {
		deb, err := buildDeb([]byte("agent"), nil, nil, nil, nil, []byte("install"), "0.83.0", "amd64", audio)
		if err != nil || len(deb) == 0 {
			t.Fatalf("audio=%t len=%d err=%v", audio, len(deb), err)
		}
	}
}
