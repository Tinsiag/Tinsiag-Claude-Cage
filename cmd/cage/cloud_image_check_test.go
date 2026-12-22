package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// deploy/cloud/build-guest.sh feeds containerInstallScript's output into the
// build container, then accepts the committed image only if the files it
// expects exist. Every file the acceptance step requires must be one the
// install scripts (or the build script itself) actually put there, otherwise a
// rename on the guest side fails every image build (#1651).
func TestCloudImageCheckRequiresOnlyFilesTheInstallScriptsWrite(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "cloud", "build-guest.sh"))
	if err != nil {
		t.Fatal(err)
	}
	build := string(raw)
	start := strings.Index(build, "'test ! -s /etc/machine-id;")
	if start < 0 {
		t.Fatal("image acceptance command not found in build-guest.sh")
	}
	check := build[start:]
	check = check[:strings.Index(check, "\n")]

	var written strings.Builder
	for _, kind := range []string{"tools", "services"} {
		script, err := containerInstallScript(kind)
		if err != nil {
			t.Fatal(err)
		}
		written.WriteString(script)
	}
	installed := written.String()
	copied := regexp.MustCompile(`engine cp "\$cage_binary" "\$cage_container_id:([^"]+)"`).FindAllStringSubmatch(build, -1)

	required := regexp.MustCompile(`test -[sxf] (/[^;'\s]+)`).FindAllStringSubmatch(check, -1)
	if len(required) == 0 {
		t.Fatal("image acceptance checks no installed files")
	}
	for _, match := range required {
		path := match[1]
		ok := strings.Contains(installed, "tee "+path+" ")
		for _, cp := range copied {
			ok = ok || cp[1] == path
		}
		if !ok {
			t.Errorf("image acceptance requires %s, which neither the install scripts nor build-guest.sh write", path)
		}
	}
}

// Run just the install steps with the shared APT helper. A successful apt-get
// used to abort the services step because its shell treated status as read-only.
func TestCloudImageInstallStepsCanRunAPT(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the cloud image builder runs under Bash on Linux")
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "cloud", "build-guest.sh"))
	if err != nil {
		t.Fatal(err)
	}
	_, block, ok := strings.Cut(string(b), "> \"$cage_stage/install-services.sh\"\n")
	steps, _, end := strings.Cut(block, `engine exec --interactive "$cage_container_id" sh -s`)
	if !ok || !end {
		t.Fatal("missing cloud install steps")
	}
	dir := t.TempDir()
	fixture := []byte("set -eu\nsudo() { return 0; }\n" + cage.APTFunctions + "cage_apt_get update\necho installed\n")
	for _, step := range []string{"tools", "services"} {
		if err := os.WriteFile(filepath.Join(dir, "install-"+step+".sh"), fixture, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Replace only the container boundary. Run the chosen shell on its real stdin.
	cmd := exec.Command("bash", "-ec", `cage_stage=$PWD
cage_container_id=fixture
engine() { while [[ $1 != "$cage_container_id" ]]; do shift; done; shift; "$@"; }
`+steps)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "PATH=" + os.Getenv("PATH")}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("cloud install: %v\n%s", err, out)
	}
	for _, step := range []string{"tools", "services"} {
		log, err := os.ReadFile(filepath.Join(dir, step+".log"))
		if err != nil || !strings.Contains(string(log), "installed\n") {
			t.Errorf("%s install did not finish: %v\n%s", step, err, log)
		}
	}
}
