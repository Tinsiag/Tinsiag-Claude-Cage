package workbench

import (
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/windows"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/desktopclient"
)

// cliPetTerminalsEnv must match TerminalCompanion.cs.
const cliPetTerminalsEnv = "CAGE_COMPANION_TERMINALS"

// showCLIPet shows the desktop pet, when its switch is on, for as long as this
// terminal is open. The pet runs in its own process without the Cage window.
// It leaves when no terminal holds the named object any more, which Windows
// also releases if this process is killed. The pet is an extra: a failure to
// show it never stops Claude.
func showCLIPet(config string) func() {
	profile := filepath.Dir(config)
	if !cliPetEnabled(profile) {
		return func() {}
	}
	name := cliPetTerminals(profile)
	wide, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return func() {}
	}
	// The handle is not inheritable, so the pet cannot keep it open itself.
	// A second terminal gets a valid handle along with ERROR_ALREADY_EXISTS.
	held, _ := windows.CreateEvent(nil, 1, 0, wide)
	if held == 0 {
		return func() {}
	}
	if exe, err := os.Executable(); err == nil {
		if exe, err = filepath.EvalSymlinks(exe); err == nil {
			// A pet that already runs, or the open Cage window, keeps the
			// new process from showing a second one.
			_ = desktopclient.StartDetached(desktopclient.WindowVisible, func() *exec.Cmd {
				cmd := exec.Command(filepath.Join(filepath.Dir(filepath.Dir(exe)), "Cage.exe"), "--companion")
				cmd.Dir = filepath.Dir(filepath.Dir(exe))
				cmd.Env = append(workloadEnv(), cage.ConfigEnv+"="+config, cliPetTerminalsEnv+"="+name)
				return cmd
			})
		}
	}
	return func() { _ = windows.CloseHandle(held) }
}
