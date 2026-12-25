package workbench

import (
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/paths"
	"github.com/Lee-xeo/Claude-Cage/internal/storagepath"
)

const (
	oldConversation = "profile/mobile-cli-sessions/00000000-0000-4000-8000-000000000001.json"
	newConversation = "profile/mobile-cli-sessions/00000000-0000-4000-8000-000000000002.json"
)

// linkState keeps the environment in a folder that the user chose, which the
// profile links to. The first run on Windows offers this by default.
func linkState(t *testing.T, profile string) {
	t.Helper()
	folder, id := settledTempDir(t), strings.Repeat("ef", 16)
	target, link := filepath.Join(folder, "state"), filepath.Join(profile, "state")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, ".cage-storage-id"), []byte(id), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(profile, storagepath.LocationFile), storagepath.Record{Directory: folder, ID: id}); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	} else if out, err := exec.Command("cmd.exe", "/d", "/v:off", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("create directory junction: %v, %s", err, out)
	}
	if location, err := cage.GetStorageLocation(profile); err != nil || !location.Custom {
		t.Fatalf("storage %+v: %v", location, err)
	}
}

// stagedSwitch is a profile whose files say which environment they belong
// to, with another environment staged to replace it.
func stagedSwitch(t *testing.T, source string) (*Server, *environmentSwitch) {
	t.Helper()
	profile := settledTempDir(t)
	if source == "" {
		linkState(t, profile)
	}
	s := &Server{profile: profile, configPath: filepath.Join(profile, "workspace.json")}
	id := strings.Repeat("ab", 8)
	staging := s.stagingFor(id)
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := staging.create(); err != nil {
		t.Fatal(err)
	}
	vm := staging.vm()
	if source != "" {
		vm = archivedVM(s.archiveDir(source))
	}
	instance := filepath.Base(s.instanceDir())
	write(filepath.Join(s.instanceDir(), "disk"), "old")
	write(filepath.Join(vm, "disk"), "new")
	for _, name := range []string{"profile/config.json", "profile/favorites.json", oldConversation, "markers/version"} {
		write(s.environmentFile(instance, name), "old")
	}
	for _, name := range []string{"profile/config.json", "profile/dns.json", "profile/account.json", newConversation, "markers/version"} {
		write(staging.file(name), "new")
	}
	// These stay whatever happens.
	write(filepath.Join(profile, "host-grants.json"), "computer")
	write(filepath.Join(profile, "config.json"), "not the configuration file")
	j, err := s.planSwitch(id, source)
	if err != nil {
		t.Fatal(err)
	}
	return s, j
}

// environmentFilesIn maps every file in the profile, but the archives, to
// its content.
func environmentFilesIn(t *testing.T, s *Server) map[string]string {
	t.Helper()
	files := map[string]string{}
	state, err := paths.Resolve(filepath.Join(s.profile, "state"))
	if err != nil {
		t.Fatal(err)
	}
	for root, prefix := range map[string]string{s.profile: "", state: "state/"} {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			switch name := prefix + filepath.ToSlash(rel); {
			case name == "state", name == "state/device-reset-archives":
				if entry.IsDir() {
					return filepath.SkipDir
				}
			case !entry.IsDir() && name != "environment-storage.lock" && name != storagepath.LocationFile:
				data, err := os.ReadFile(path)
				files[name] = string(data)
				return err
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func replacedFiles(s *Server) map[string]string {
	instance := filepath.Base(s.instanceDir())
	return map[string]string{
		"state/lima/" + instance + "/disk": "new", "state/" + packagedMarkers["version"] + instance: "new",
		"workspace.json": "new", "dns.json": "new", "account.json": "new", strings.TrimPrefix(newConversation, "profile/"): "new",
		"host-grants.json": "computer", "config.json": "not the configuration file",
	}
}

func originalFiles(s *Server) map[string]string {
	instance := filepath.Base(s.instanceDir())
	return map[string]string{
		"state/lima/" + instance + "/disk": "old", "state/" + packagedMarkers["version"] + instance: "old",
		"workspace.json": "old", "favorites.json": "old", strings.TrimPrefix(oldConversation, "profile/"): "old",
		"host-grants.json": "computer", "config.json": "not the configuration file",
	}
}

type crash struct{}

// crashAt runs fn and stops it, like a crash would, right before it renames
// a file for the given time. It reports whether fn got that far.
func crashAt(rename int, fn func()) (crashed bool) {
	original := renameForDeviceReset
	defer func() {
		renameForDeviceReset = original
		if reason := recover(); reason != nil {
			if _, crashed = reason.(crash); !crashed {
				panic(reason)
			}
		}
	}()
	renameForDeviceReset = func(from, to string) error {
		if rename--; rename == 0 {
			panic(crash{})
		}
		return original(from, to)
	}
	fn()
	return false
}

// restarted is s after a restart of Cage.
func restarted(s *Server) *Server { return &Server{profile: s.profile, configPath: s.configPath} }

// switchCases are an import, interrupted at every rename, and the restore of
// an archive, which differs in where its VM comes from.
func switchCases(yield func(source string, steps int) bool) {
	_ = yield("", 100) && yield(strings.Repeat("cd", 8), 3)
}

func TestEnvironmentSwitchInterrupted(t *testing.T) {
	for source, steps := range switchCases {
		for step := 1; step <= steps; step++ {
			s, j := stagedSwitch(t, source)
			crashed := crashAt(step, func() {
				if err := s.switchEnvironment(j, "key"); err != nil {
					t.Error(err)
				}
			})
			if !crashed {
				if step < 8 {
					t.Fatalf("only %d steps", step-1)
				}
				break
			}
			if _, _, err := cage.AcquireStorageUse(s.profile); err == nil {
				t.Fatal("a command may use a half replaced environment")
			}
			s = restarted(s)
			undone, err := s.recoverSwitch()
			if err != nil || !undone {
				t.Fatalf("step %d: undone %v, %v", step, undone, err)
			}
			if got := environmentFilesIn(t, s); !maps.Equal(got, originalFiles(s)) {
				t.Fatalf("step %d left %v", step, got)
			}
			wantArchives(t, s, source, "")
			if s.packages.result == nil || s.packages.result.Kind != "recovered" {
				t.Fatalf("result %+v", s.packages.result)
			}
		}
	}
}

// wantArchives checks that exactly the given archives exist, with their VMs.
func wantArchives(t *testing.T, s *Server, ids ...string) {
	t.Helper()
	want := 0
	for _, id := range ids {
		if id == "" {
			continue
		}
		want++
		if !exists(filepath.Join(archivedVM(s.archiveDir(id)), "disk")) {
			t.Fatalf("archive %s lost its VM", id)
		}
	}
	if entries, _ := os.ReadDir(s.deviceResetArchivesRoot()); len(entries) != want {
		t.Fatalf("archives %v", entries)
	}
}

func TestEnvironmentSwitchUndoInterrupted(t *testing.T) {
	for source, steps := range switchCases {
		for step := 1; step <= steps; step++ {
			s, j := stagedSwitch(t, source)
			if err := s.switchEnvironment(j, "key"); err != nil {
				t.Fatal(err)
			}
			crashed := crashAt(step, func() {
				if err := s.undoSwitch(j); err != nil {
					t.Error(err)
				}
			})
			if crashed {
				s = restarted(s)
				if undone, err := s.recoverSwitch(); err != nil || !undone {
					t.Fatalf("step %d: undone %v, %v", step, undone, err)
				}
			}
			if got := environmentFilesIn(t, s); !maps.Equal(got, originalFiles(s)) {
				t.Fatalf("step %d left %v", step, got)
			}
			wantArchives(t, s, source, "")
			if !crashed {
				if step < 7 {
					t.Fatalf("only %d steps", step-1)
				}
				break
			}
		}
	}
}

// Once everything is in place, an interruption no longer costs the import.
func TestEnvironmentSwitchCompletedAfterInterruption(t *testing.T) {
	for _, committed := range []bool{false, true} {
		for _, source := range []string{"", strings.Repeat("cd", 8)} {
			s, j := stagedSwitch(t, source)
			if err := s.switchEnvironment(j, "key"); err != nil {
				t.Fatal(err)
			}
			if committed {
				j.Committed = true
				if err := s.writeSwitch(j); err != nil {
					t.Fatal(err)
				}
			}
			lock, _, err := cage.AcquireStorageUse(s.profile)
			if err != nil {
				t.Fatal("the new environment cannot be used", err)
			}
			s = restarted(s)
			// The lock is that of a VM the user started meanwhile.
			undone, err := s.recoverSwitch()
			lock.Close()
			if err != nil || undone {
				t.Fatal(undone, err)
			}
			if got := environmentFilesIn(t, s); !maps.Equal(got, replacedFiles(s)) {
				t.Fatalf("left %v", got)
			}
			wantArchives(t, s, j.ID)
			if result := s.packages.result; result == nil || result.Kind != j.kind() || result.ArchiveID != j.ID || !result.KeyChanged {
				t.Fatalf("result %+v", result)
			}
			archives := s.listDeviceResetArchives()
			if len(archives) != 1 || !archives[0].ready() || archives[0].KeyID != "key" || !archives[0].HasInstance {
				t.Fatalf("archives %+v", archives)
			}
			if undone, err := s.recoverSwitch(); undone || err != nil {
				t.Fatal(undone, err)
			}
		}
	}
}

// A failure that is no crash is undone right away.
func TestEnvironmentSwitchFailure(t *testing.T) {
	original := renameForDeviceReset
	defer func() { renameForDeviceReset = original }()
	for _, step := range []int{1, 2, 3, 7} {
		s, j := stagedSwitch(t, "")
		renames := 0
		renameForDeviceReset = func(from, to string) error {
			if renames++; renames == step {
				return os.ErrInvalid
			}
			return original(from, to)
		}
		if err := s.switchEnvironment(j, "key"); err == nil {
			t.Fatalf("step %d: failure ignored", step)
		}
		if exists(s.switchPath()) {
			t.Fatalf("step %d: not undone", step)
		}
		if got := environmentFilesIn(t, s); !maps.Equal(got, originalFiles(s)) {
			t.Fatalf("step %d left %v", step, got)
		}
	}
}

// A new VM can be built although an interrupted exchange cannot be undone,
// and the old one is then offered as an archive.
func TestEnvironmentSwitchAbandoned(t *testing.T) {
	s, j := stagedSwitch(t, "")
	if !crashAt(2, func() { _ = s.switchEnvironment(j, "key") }) {
		t.Fatal("not interrupted")
	}
	original := renameForDeviceReset
	defer func() { renameForDeviceReset = original }()
	renameForDeviceReset = func(string, string) error { return os.ErrInvalid }
	s = restarted(s)
	s.account = &localAccount{}
	if _, err := s.recoverSwitch(); err == nil || !exists(s.switchPath()) {
		t.Fatal("undone without its files", err)
	}
	s.abandonSwitch()
	if err := cage.ResetBrokenStorageForRebuild(s.profile); err != nil {
		t.Fatal(err)
	}
	lock, _, err := cage.AcquireStorageUse(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	if undone, err := s.recoverSwitch(); undone || err != nil {
		t.Fatal(undone, err)
	}
	wantArchives(t, s, j.ID)
	if archives := s.listDeviceResetArchives(); len(archives) != 1 || !archives[0].ready() {
		t.Fatalf("archives %+v", archives)
	}
}

func TestEnvironmentSwitchLeftovers(t *testing.T) {
	s, j := stagedSwitch(t, "")
	// Stopped before its journal was written.
	if err := s.archiveSettings(j, s.archiveDir(j.ID), "key"); err != nil {
		t.Fatal(err)
	}
	if undone, err := s.recoverSwitch(); undone || err != nil {
		t.Fatal(undone, err)
	}
	if got := environmentFilesIn(t, s); !maps.Equal(got, originalFiles(s)) {
		t.Fatalf("left %v", got)
	}
	wantArchives(t, s)
	for _, journal := range []string{"", "{}", `{"version":2,"id":"abababababababab","instance":"x"}`, `{"version":1,"id":"../x","instance":"x"}`,
		`{"version":1,"id":"abababababababab","instance":"../x"}`, `{"version":1,"id":"abababababababab","instance":"x","files":[{"name":"profile/../x"}]}`,
		`{"version":1,"id":"abababababababab","instance":"x","files":[{"name":"profile/host-grants.json"}]}`} {
		if err := os.WriteFile(s.switchPath(), []byte(journal), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.recoverSwitch(); err == nil {
			t.Fatalf("journal %q accepted", journal)
		}
	}
}
