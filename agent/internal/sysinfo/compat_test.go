package sysinfo

import "testing"

func supportedInput() CompatibilityInput {
	return CompatibilityInput{
		Distro: OSRelease{ID: "ubuntu", VersionID: "24.04", PrettyName: "Ubuntu 24.04 LTS"},
		Arch:   "amd64", Flavor: "audio", APT: true, Dpkg: true, Systemd: true,
		ALSAUtils: true, ALSALibrary: true, SoundAvailable: true, DeviceCount: 1,
	}
}

func checkStatus(t *testing.T, report CompatibilityReport, id string) string {
	t.Helper()
	for _, check := range report.Checks {
		if check.ID == id {
			return check.Status
		}
	}
	t.Fatalf("missing check %q", id)
	return ""
}

func TestEvaluateCompatibilitySupported(t *testing.T) {
	report := EvaluateCompatibility(supportedInput())
	if report.Status != CompatibilityPass {
		t.Fatalf("status=%s checks=%+v", report.Status, report.Checks)
	}
}

func TestEvaluateCompatibilityArchitecture(t *testing.T) {
	in := supportedInput()
	in.Arch = "armhf"
	report := EvaluateCompatibility(in)
	if report.Status != CompatibilityPass || checkStatus(t, report, "arch") != CompatibilityPass {
		t.Fatalf("armhf audio must pass: %+v", report)
	}
	in.Flavor = "management"
	report = EvaluateCompatibility(in)
	if checkStatus(t, report, "arch") != CompatibilityPass {
		t.Fatalf("armhf management must pass architecture check: %+v", report)
	}
	in.Arch = "mips"
	if got := checkStatus(t, EvaluateCompatibility(in), "arch"); got != CompatibilityFail {
		t.Fatalf("unsupported architecture status=%s", got)
	}
}

func TestEvaluateCompatibilityDistro(t *testing.T) {
	in := supportedInput()
	in.Distro = OSRelease{ID: "fedora", VersionID: "42"}
	if got := EvaluateCompatibility(in).Status; got != CompatibilityWarn {
		t.Fatalf("unsupported distro status=%s", got)
	}
	in.Distro = OSRelease{ID: "ubuntu", VersionID: "26.04"}
	if got := EvaluateCompatibility(in).Status; got != CompatibilityWarn {
		t.Fatalf("unlisted Ubuntu status=%s", got)
	}
	in.Distro = OSRelease{ID: "raspbian", VersionID: "12"}
	in.Arch = "arm64"
	if got := EvaluateCompatibility(in).Status; got != CompatibilityPass {
		t.Fatalf("Raspberry Pi OS status=%s", got)
	}
	in.Distro = OSRelease{ID: "armbian", VersionID: "12", PrettyName: "Armbian 23.08 Bookworm", IDLike: []string{"debian"}}
	in.Arch = "arm64"
	if got := checkStatus(t, EvaluateCompatibility(in), "os"); got != CompatibilityWarn {
		t.Fatalf("debian-derived distro status=%s", got)
	}
	in.Distro = OSRelease{ID: "fedora", VersionID: "42", IDLike: []string{"linux"}}
	if got := checkStatus(t, EvaluateCompatibility(in), "os"); got != CompatibilityWarn {
		t.Fatalf("non debian-derived distro status=%s", got)
	}
	in.Distro = OSRelease{VersionID: "12"}
	if got := checkStatus(t, EvaluateCompatibility(in), "os"); got != CompatibilityFail {
		t.Fatalf("missing distro id status=%s", got)
	}
}

func TestEvaluateCompatibilityNonDebianArch(t *testing.T) {
	in := CompatibilityInput{
		Distro: OSRelease{ID: "arch", PrettyName: "Arch Linux"},
		Arch:   "amd64", Flavor: "management", Systemd: true,
		ALSALibrary: true, SoundAvailable: true, DeviceCount: 1,
	}
	report := EvaluateCompatibility(in)
	if report.Status != CompatibilityWarn {
		t.Fatalf("status=%s checks=%+v", report.Status, report.Checks)
	}
	if got := checkStatus(t, report, "os"); got != CompatibilityWarn {
		t.Fatalf("arch os status=%s", got)
	}
	if got := checkStatus(t, report, "package_manager"); got != CompatibilityWarn {
		t.Fatalf("arch package_manager status=%s", got)
	}
	if got := checkStatus(t, report, "systemd"); got != CompatibilityPass {
		t.Fatalf("arch systemd status=%s", got)
	}
	for _, check := range report.Checks {
		if check.Status == CompatibilityFail {
			t.Fatalf("arch management must not fail: %+v", check)
		}
	}
}

func TestEvaluateCompatibilityMissingALSAUtils(t *testing.T) {
	in := supportedInput()
	in.ALSAUtils = false
	if got := checkStatus(t, EvaluateCompatibility(in), "alsa_utils"); got != CompatibilityWarn {
		t.Fatalf("audio without aplay status=%s", got)
	}
	in.Flavor = "management"
	if got := checkStatus(t, EvaluateCompatibility(in), "alsa_utils"); got != CompatibilityPass {
		t.Fatalf("management without aplay status=%s", got)
	}
}

func TestParseOSReleaseDetails(t *testing.T) {
	got := parseOSReleaseDetails("NAME=Debian\nID=debian\nVERSION_ID=\"12\"\nVERSION_CODENAME=bookworm\nPRETTY_NAME='Debian GNU/Linux 12 (bookworm)'\n")
	if got.ID != "debian" || got.VersionID != "12" || got.VersionCodename != "bookworm" || got.PrettyName != "Debian GNU/Linux 12 (bookworm)" {
		t.Fatalf("os-release=%+v", got)
	}
	got = parseOSReleaseDetails("ID=armbian\nVERSION_ID=12\nID_LIKE=\"debian\"\nPRETTY_NAME=\"Armbian 23.08\"\n")
	if len(got.IDLike) != 1 || got.IDLike[0] != "debian" {
		t.Fatalf("id_like=%+v", got.IDLike)
	}
}

func TestEvaluateCompatibilityAudioFailures(t *testing.T) {
	in := supportedInput()
	in.Systemd = false
	in.ALSALibrary = false
	in.SoundAvailable = false
	report := EvaluateCompatibility(in)
	for _, id := range []string{"systemd", "alsa_library", "sound_device"} {
		if got := checkStatus(t, report, id); got != CompatibilityFail {
			t.Fatalf("%s status=%s", id, got)
		}
	}
}

func TestEvaluateCompatibilityManagementWithoutSound(t *testing.T) {
	in := supportedInput()
	in.Flavor = "management"
	in.SoundAvailable = false
	in.DeviceCount = 0
	report := EvaluateCompatibility(in)
	if report.Status != CompatibilityWarn || checkStatus(t, report, "sound_device") != CompatibilityWarn {
		t.Fatalf("management without sound should warn: %+v", report)
	}
}

func TestEvaluateCompatibilityProbeErrorAndDAC(t *testing.T) {
	in := supportedInput()
	in.DeviceError = "aplay failed"
	if got := EvaluateCompatibility(in).Status; got != CompatibilityFail {
		t.Fatalf("probe error status=%s", got)
	}
	in = supportedInput()
	in.DACBusy = true
	if got := EvaluateCompatibility(in).Status; got != CompatibilityWarn {
		t.Fatalf("busy DAC status=%s", got)
	}
}
