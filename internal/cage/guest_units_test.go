package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
)

// A start whose units did not change must not make systemd read them again;
// one that was interrupted before the reload must still catch up on it.
func TestGuestUnitsReloadOnlyAfterChange(t *testing.T) {
	skipGuestScriptOnWindows(t)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is unavailable")
	}
	dir := t.TempDir()
	units, run := filepath.Join(dir, "units"), filepath.Join(dir, "run")
	for _, path := range []string{units, run} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	functions := strings.NewReplacer("/etc/systemd/system", units, "/run/", run+"/").Replace(guestUnitFunctions)
	start := func(text, reload string) string {
		t.Helper()
		cmd := exec.Command(bash, "-c", `set -euo pipefail
sudo() { "$@"; }
systemctl() { echo "$*"; `+reload+`; }
`+functions+`
cage_unit example.service <<'UNIT'
`+text+`
UNIT
cage_reload_units`)
		out, _ := cmd.CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	for i, step := range []struct{ text, reload, want string }{
		{"[Unit]\nDescription=One", "true", "daemon-reload"},
		{"[Unit]\nDescription=One", "true", ""},
		{"[Unit]\nDescription=Two", "false", "daemon-reload"},
		{"[Unit]\nDescription=Two", "true", "daemon-reload"},
		{"[Unit]\nDescription=Two", "true", ""},
	} {
		if got := start(step.text, step.reload); got != step.want {
			t.Fatalf("step %d ran %q, want %q", i, got, step.want)
		}
		data, err := os.ReadFile(filepath.Join(units, "example.service"))
		if err != nil || string(data) != step.text+"\n" {
			t.Fatalf("step %d left %q, %v", i, data, err)
		}
	}
	if left, _ := os.ReadDir(units); len(left) != 1 {
		t.Fatalf("temporary files left behind: %v", left)
	}
}

// Each environment has its own account names. Only an account that is not yet
// in the group is added to it.
func TestGuestAudioGroupUsesEnvironmentAccounts(t *testing.T) {
	skipGuestScriptOnWindows(t)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is unavailable")
	}
	start := strings.Index(guestAudio, "getent group pulse-access")
	end := strings.Index(guestAudio, "sudo install -d -m 0755 /etc/workbench")
	if start < 0 || end < start {
		t.Fatal("group step not found in guest-audio.sh")
	}
	profile := &guestprofile.Profile{Options: guestprofile.Options{Username: "worker", BrowserUsername: "viewer"}}
	for member, want := range map[string]string{
		"":              "usermod -a -G pulse-access worker\nusermod -a -G pulse-access viewer",
		"worker":        "usermod -a -G pulse-access viewer",
		"worker viewer": "",
	} {
		cmd := exec.Command(bash, "-c", `set -euo pipefail
getent() { true; }
sudo() { echo "$*"; }
id() {
  case "$1" in worker|viewer) ;; *) echo "no such user $1"; return 1 ;; esac
  case " `+member+` " in *" $1 "*) echo "uid=1000($1) groups=1000($1),998(pulse-access)" ;; *) echo "uid=1000($1) groups=1000($1)" ;; esac
}
`+profile.Linux(guestAudio[start:end]))
		out, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Fatalf("members %q: ran %q, %v; want %q", member, got, err, want)
		}
	}
}

// A start must not wait for the package sources it does not use. The first
// installation does wait, so that it uses the ones just chosen.
func TestStartChoosesDebianSourcesInBackground(t *testing.T) {
	skipGuestScriptOnWindows(t)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is unavailable")
	}
	dir := t.TempDir()
	script := `set -euo pipefail
cage_maintenance_dir=` + dir + `
probe_time=$1
sudo() {
  case "$*" in
    *CAGE_APT_LOCK_WAIT*) cat >/dev/null ;;
    *"sh -s -e --"*) cat >/dev/null; sleep "$probe_time"; echo chosen >"$cage_maintenance_dir/chosen" ;;
    *apt-get*) cat "$cage_maintenance_dir/chosen" 2>/dev/null || echo unchosen ;;
  esac
}
` + StartPrelude + guestAPT + `
if [ -e "$cage_maintenance_dir/chosen" ]; then echo waited; else echo started; fi
cage_apt_get update
`
	out, err := exec.Command(bash, "-c", script, "bash", "0.5").CombinedOutput()
	if got := strings.Fields(string(out)); err != nil || len(got) != 2 || got[0] != "started" || got[1] != "chosen" {
		t.Fatalf("got %q, %v; want the start first and the chosen sources for APT", out, err)
	}
	if strings.Contains(StartPrelude, DebianPrepareScript) || !strings.Contains(StartPrelude, DebianMirrorsScript) {
		t.Fatal("the start does not choose its sources in the background")
	}
}
