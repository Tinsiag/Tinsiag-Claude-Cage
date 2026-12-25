package remotehost

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Exercise the actual macOS shell tools without attaching a disk or accessing
// the user's installation. A killed transfer must not block the next attempt.
func TestMacInterruptedInstall(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires macOS stat, head and lockf on the target")
	}
	if _, err := os.Lstat("/Applications/Cage.app"); !os.IsNotExist(err) {
		t.Skip("system-wide app already present, installer must refuse to run")
	}
	apps := t.TempDir()
	stage := filepath.Join(apps, ".cage-install")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(stage, ".owner")
	write := func(file, body string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(want int) {
		t.Helper()
		cmd := exec.Command("/usr/bin/lockf", "-t", "0", filepath.Join(apps, ".cage-install.lock"), "/bin/sh", "-c", macInstall, "mac-install", apps, "arm64", "0.2.8", strings.Repeat("a", 64), "100")
		cmd.Stdin = strings.NewReader("truncated")
		out, err := cmd.CombinedOutput()
		if err == nil || cmd.ProcessState.ExitCode() != want {
			t.Fatalf("expected %d, got %v (%s)", want, err, out)
		}
	}
	archive := filepath.Join(stage, "Cage.dmg")
	write(archive, "unrelated")
	run(64)
	if data, err := os.ReadFile(archive); err != nil || string(data) != "unrelated" {
		t.Fatal("unrecognized folder modified")
	}
	write(marker, "io.github.lee-xeo.claude-cage.install-v1\n")
	run(65)
	if entries, err := os.ReadDir(apps); err != nil || len(entries) != 0 {
		t.Fatalf("interrupted installation left files: %v %v", entries, err)
	}
	app := filepath.Join(apps, "Cage.app")
	write(app, "existing")
	run(64)
	if data, err := os.ReadFile(app); err != nil || string(data) != "existing" {
		t.Fatal("existing installation modified")
	}
}

func TestMacStartUsesExplicitConfiguration(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Getuid() == 0 {
		t.Skip("requires a non-root macOS SSH user")
	}
	dir := t.TempDir()
	p := HostProfile{ConfigPath: filepath.Join(dir, "work 'one'.json"), Executable: filepath.Join(dir, "my Cage")}
	script := "#!/bin/sh\n" + `case "$*" in
 version) echo 0.2.8 ;;
 "agent service.start") printf '%s' "$CLAUDE_CAGE_CONFIG" > "$HOME/started" ;;
 "server-entry --json") printf '%s' "$CLAUDE_CAGE_CONFIG" ;;
 *) exit 1 ;;
esac`
	if err := os.WriteFile(p.Executable, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	run := func(action string, args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-c", macCommand(p, action, args...))
		cmd.Env = []string{"HOME=" + dir}
		data, _ := cmd.CombinedOutput()
		return strings.TrimSpace(string(data)), cmd.ProcessState.ExitCode()
	}
	if output, code := run("probe"); code == 61 {
		t.Skip("target requires macOS 14 and hardware virtualization")
	} else if code != 62 {
		t.Fatalf("missing config treated as usable: %q %d", output, code)
	}
	if err := os.WriteFile(p.ConfigPath, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	probe, code := run("probe")
	args := strings.Fields(probe)
	if code != 0 || len(args) != 3 || args[0] != "custom" || args[2] != "0.2.8" {
		t.Fatalf("probe: %q %d", probe, code)
	}
	if _, code = run("start", "user", args[1], args[2]); code != 64 {
		t.Fatalf("accepted a changed installation: %d", code)
	}
	if _, err := os.Stat(filepath.Join(dir, "started")); !os.IsNotExist(err) {
		t.Fatal("probe or stale request started service")
	}
	output, code := run("start", args...)
	started, err := os.ReadFile(filepath.Join(dir, "started"))
	if err != nil || code != 0 || output != p.ConfigPath || string(started) != p.ConfigPath {
		t.Fatalf("wrong profile: %q %q %v %d", output, started, err, code)
	}
}
