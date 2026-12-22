package workbench

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// cliPetEnabled reads the desktop pet's switch, which the pet saves with its
// other settings (desktop/windows.companion/CompanionSettings.cs).
func cliPetEnabled(profile string) bool {
	data, err := os.ReadFile(filepath.Join(profile, "companion", "settings.json"))
	if err != nil {
		return false
	}
	var settings struct{ Enabled bool }
	return json.Unmarshal(data, &settings) == nil && settings.Enabled
}

// cliPetTerminals names the object that exists while a `cage claude` terminal
// of this profile is open.
func cliPetTerminals(profile string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(profile))))
	return `Local\Cage-terminals-` + hex.EncodeToString(sum[:12])
}

// cliShowsPet reports whether a command is a conversation the pet can follow,
// and not a quick subcommand such as `cage claude mcp list`.
func cliShowsPet(action string, tty bool, args []string) bool {
	return tty && (action == "run" || action == "run-by-name") && !cliGlobal(args) && !cliSubcommand(args)
}
