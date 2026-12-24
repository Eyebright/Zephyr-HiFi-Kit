package update

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// These gates pin the installer contract that zephyr.local tripped over when it
// was upgraded to 1.11: the packaged systemd unit used to hardcode
// ReadWritePaths=/var/lib/hifihub-server, and install.sh always overwrote
// /etc/systemd/system/hifihub-server.service with that packaged copy. An
// instance that keeps its library elsewhere (HIFIHUB_DATA_DIR) therefore came up
// with a read-only data directory under ProtectSystem=strict — health still
// said ok, while the service logged "attempt to write a readonly database" for
// every heartbeat and alert scan. install.sh now resolves the data directory
// (explicit environment value, then the existing conffile, then the default) and
// bakes it into the unit the same way it already does for
// hifihub-apply-update.path, because systemd does not expand variables in paths.

func readPackagingFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "packaging", "server", name))
	if err != nil {
		t.Fatalf("read packaging/server/%s: %v", name, err)
	}
	return string(b)
}

func skipWithoutShell(t *testing.T) {
	t.Helper()
	// Git Bash on Windows ships sh and sed, so the lookup is the real gate; the
	// installer itself is POSIX sh either way.
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh on PATH")
	}
	if _, err := exec.LookPath("sed"); err != nil {
		t.Skip("no sed on PATH")
	}
}

func TestShippedUnitCarriesNoHardcodedDataPath(t *testing.T) {
	unit := readPackagingFile(t, "hifihub-server.service")
	if !strings.Contains(unit, "ReadWritePaths=@DATA_DIR@ /run/music-usb") {
		t.Fatalf("unit lost the @DATA_DIR@ placeholder for the writable state path:\n%s", unit)
	}
	if strings.Contains(unit, "ReadWritePaths=/var/lib/hifihub-server") {
		t.Fatal("unit still pins ReadWritePaths to the default data directory; an instance with HIFIHUB_DATA_DIR elsewhere would get a read-only database")
	}
	// WorkingDirectory belongs to the same instance, not to the packaged default.
	if !strings.Contains(unit, "WorkingDirectory=@DATA_DIR@") {
		t.Fatalf("unit does not template WorkingDirectory:\n%s", unit)
	}
	if strings.Contains(unit, "/var/lib/hifihub-server") {
		t.Fatal("unit still carries a literal default state path")
	}
	install := readPackagingFile(t, "install.sh")
	if !strings.Contains(install, `sed "s|@DATA_DIR@|$DATA_DIR|g" "$SCRIPT_DIR/$UNIT"`) {
		t.Fatal("install.sh no longer substitutes the data directory into the main unit")
	}
	if !strings.Contains(install, "@DATA_DIR@") || !strings.Contains(install, "die \"$UNIT 里仍有未替换的 @DATA_DIR@") {
		t.Fatal("install.sh lost the leftover-marker guard that refuses to install an unrendered unit")
	}
}

func TestInstallerPrefersConfiguredDataDir(t *testing.T) {
	skipWithoutShell(t)
	install := readPackagingFile(t, "install.sh")
	fn := regexp.MustCompile(`(?s)pick_data_dir\(\) \{.*?\n\}`).FindString(install)
	if fn == "" {
		t.Fatal("install.sh has no pick_data_dir function to exercise")
	}

	dir := t.TempDir()
	harness := filepath.Join(dir, "harness.sh")
	body := "#!/bin/sh\nCONF_DIR=\"$1\"\n" + fn + "\nDATA_DIR=$(pick_data_dir)\nprintf '%s' \"$DATA_DIR\"\n"
	if err := os.WriteFile(harness, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	conf := filepath.Join(dir, "hifihub")
	if err := os.MkdirAll(conf, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(env map[string]string) string {
		t.Helper()
		cmd := exec.Command("sh", harness, conf)
		cmd.Env = os.Environ()
		for k, v := range env {
			if v == "" {
				cmd.Env = append(cmd.Env, k+"=")
				continue
			}
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("pick_data_dir: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}

	// No conffile yet: the packaged default must survive, otherwise an untouched
	// installation changes its state directory under itself.
	if got := run(nil); got != "/var/lib/hifihub-server" {
		t.Fatalf("default data dir: %q", got)
	}
	if err := os.WriteFile(filepath.Join(conf, "server.env"), []byte("HIFIHUB_DATA_DIR=/var/lib/zephyr-music-server\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := run(nil); got != "/var/lib/zephyr-music-server" {
		t.Fatalf("existing conffile must be honoured, got %q", got)
	}
	// A commented line must not win, surrounding quotes must be stripped, and
	// spacing around the assignment is tolerated (same reading rules as env_get).
	if err := os.WriteFile(filepath.Join(conf, "server.env"), []byte("#HIFIHUB_DATA_DIR=/old\nHIFIHUB_DATA_DIR = \"/srv/library\" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := run(nil); got != "/srv/library" {
		t.Fatalf("spacing-and-quote tolerant lookup: %q", got)
	}
	if got := run(map[string]string{"HIFIHUB_DATA_DIR": "/srv/explicit"}); got != "/srv/explicit" {
		t.Fatalf("environment must outrun the conffile, got %q", got)
	}
}

func TestRenderedUnitGrantsWritabilityToTheRealDataDir(t *testing.T) {
	skipWithoutShell(t)
	unit := readPackagingFile(t, "hifihub-server.service")
	dir := t.TempDir()
	src := filepath.Join(dir, "unit")
	if err := os.WriteFile(src, []byte(unit), 0o600); err != nil {
		t.Fatal(err)
	}
	// Exactly the substitution install.sh performs.
	out, err := exec.Command("sh", "-c", `sed "s|@DATA_DIR@|$1|g" "$2"`, "sh", "/var/lib/zephyr-music-server", src).CombinedOutput()
	if err != nil {
		t.Fatalf("render: %v\n%s", err, out)
	}
	got := string(out)
	if !strings.Contains(got, "ReadWritePaths=/var/lib/zephyr-music-server /run/music-usb") {
		t.Fatalf("rendered unit lost the state path or /run/music-usb:\n%s", got)
	}
	if !strings.Contains(got, "WorkingDirectory=/var/lib/zephyr-music-server") {
		t.Fatalf("rendered unit lost the working directory:\n%s", got)
	}
	if strings.Contains(got, "@DATA_DIR@") {
		t.Fatal("rendered unit still carries the marker")
	}
}
