package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/durable"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// An import, or the restore of what an import replaced, exchanges the VM and
// the settings that belong to it. They are many files on up to two volumes,
// so the exchange is journaled: every replaced file is complete in an archive
// before the first one changes, and after a crash the next start of Cage
// finishes the exchange or undoes it.

const (
	// stagingPrefix names the folders, in the profile and in state, that hold
	// an environment until it is exchanged. Both end in the exchange's ID.
	stagingPrefix = ".environment-import-"

	importArchive = "import"
	// Earlier versions would restore such an archive without its settings, so
	// they must not see it as ready.
	importArchiveReady = "ready-with-settings"
)

// environmentSwitch is the journal, cage.ReplacementFile in the profile.
type environmentSwitch struct {
	Version int    `json:"version"`
	ID      string `json:"id"` // of the archive that takes the replaced environment
	// Source is the archive being restored; empty for an import.
	Source      string `json:"source,omitempty"`
	Instance    string `json:"instance"`
	HadInstance bool   `json:"had_instance"`
	NewInstance bool   `json:"new_instance"`
	// Keep says that the replaced environment is worth an archive.
	Keep bool `json:"keep"`
	// Files are named as in a package.
	Files     []switchedFile `json:"files"`
	Switched  bool           `json:"switched"`
	Committed bool           `json:"committed"`
}

type switchedFile struct {
	Name string `json:"name"`
	Had  bool   `json:"had"` // the replaced environment has it
	New  bool   `json:"new"` // the new environment has it
}

// staleSettings refer to the settings that go. They are archived with them.
var staleSettings = []string{"profile/previous-profile.json", "profile/previous-dns.json", "profile/last-safety-report.json"}

// ownSettings of this computer change with an exchange only when the new
// environment brings an adapted copy.
var ownSettings = []string{"profile/account.json", "profile/" + pluginSecretsFile, "profile/resource-limits.json", "profile/initialization.json"}

func switchedName(name string) bool {
	return packagedName(name) && name != packagedAccountKey && !strings.HasPrefix(name, "vm/") || slices.Contains(staleSettings, name) || slices.Contains(ownSettings, name)
}

func (s *Server) switchPath() string { return filepath.Join(s.profile, cage.ReplacementFile) }

func (s *Server) writeSwitch(j *environmentSwitch) error {
	if err := writePrivate(s.switchPath(), j); err != nil {
		return err
	}
	return durable.SyncDir(s.profile)
}

func (s *Server) readSwitch() (*environmentSwitch, error) {
	data, err := os.ReadFile(s.switchPath())
	if err != nil {
		return nil, err
	}
	var j environmentSwitch
	valid := json.Unmarshal(data, &j) == nil && j.Version == 1 && deviceResetIDPattern.MatchString(j.ID) && (j.Source == "" || deviceResetIDPattern.MatchString(j.Source)) &&
		filepath.Base(j.Instance) == j.Instance && filepath.IsLocal(j.Instance)
	for _, file := range j.Files {
		valid = valid && switchedName(file.Name)
	}
	if !valid {
		return nil, errors.New("环境切换记录无效，请保留现有数据并导出诊断包")
	}
	return &j, nil
}

// environmentStaging holds the new environment: its settings laid out like a
// profile, its VM and the records of the VM.
type environmentStaging struct{ settings, state string }

func (s *Server) stagingFor(id string) environmentStaging {
	return environmentStaging{settings: filepath.Join(s.profile, stagingPrefix+id), state: filepath.Join(s.profile, "state", stagingPrefix+id)}
}

func (e environmentStaging) vm() string { return filepath.Join(e.state, "vm") }

func (e environmentStaging) file(name string) string {
	if folder, rel, _ := strings.Cut(name, "/"); folder == "profile" {
		return filepath.Join(e.settings, filepath.FromSlash(rel))
	}
	return filepath.Join(e.state, filepath.FromSlash(name))
}

func (e environmentStaging) create() error {
	// state itself may be a link to the storage the user chose.
	if err := os.MkdirAll(filepath.Dir(e.state), 0o700); err != nil {
		return err
	}
	for _, dir := range []string{e.settings, e.state, e.vm()} {
		if err := host.EnsurePrivateDir(dir); err != nil {
			return err
		}
	}
	return nil
}

func (e environmentStaging) remove() {
	for _, dir := range []string{e.settings, e.state} {
		if err := host.RemoveAllWritable(dir); err != nil {
			diagnostics.Log("warn", "environment-package", "remove staging: "+err.Error())
		}
	}
}

func (s *Server) archiveDir(id string) string { return filepath.Join(s.deviceResetArchivesRoot(), id) }

func archivedVM(archive string) string { return filepath.Join(archive, "lima-instance") }

func archivedFile(archive, name string) string {
	return filepath.Join(archive, filepath.FromSlash(name))
}

func (j *environmentSwitch) kind() string {
	if j.Source != "" {
		return "restore"
	}
	return "import"
}

// keyChanged reports whether the new environment came with another account
// data key: an exchange replaces the account only then.
func (j *environmentSwitch) keyChanged() bool {
	return slices.ContainsFunc(j.Files, func(file switchedFile) bool { return file.Name == "profile/account.json" && file.New })
}

func (j *environmentSwitch) vmSource(s *Server) string {
	if j.Source != "" {
		return archivedVM(s.archiveDir(j.Source))
	}
	return s.stagingFor(j.ID).vm()
}

// planSwitch lists what changes when the staged environment id takes over.
func (s *Server) planSwitch(id, source string) (*environmentSwitch, error) {
	j := &environmentSwitch{Version: 1, ID: id, Source: source, Instance: cage.InstanceName(s.profile, s.environmentDir()), Keep: s.replaceableEnvironment()}
	j.HadInstance, j.NewInstance = exists(s.instanceDir()), exists(j.vmSource(s))
	names, err := s.environmentFiles()
	if err != nil {
		return nil, err
	}
	for _, name := range staleSettings {
		if exists(s.environmentFile("", name)) {
			names = append(names, name)
		}
	}
	for kind := range packagedMarkers {
		if name := "markers/" + kind; exists(s.environmentFile(j.Instance, name)) {
			names = append(names, name)
		}
	}
	staging := s.stagingFor(id)
	for _, root := range []struct{ dir, prefix string }{{staging.settings, "profile/"}, {filepath.Join(staging.state, "markers"), "markers/"}} {
		err := filepath.WalkDir(root.dir, func(path string, entry fs.DirEntry, err error) error {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil || entry.IsDir() {
				return err
			}
			rel, err := filepath.Rel(root.dir, path)
			if name := root.prefix + filepath.ToSlash(rel); err == nil && !slices.Contains(names, name) {
				names = append(names, name)
			}
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	slices.Sort(names)
	for _, name := range names {
		if !switchedName(name) {
			return nil, fmt.Errorf("unexpected file in the staged environment: %s", name)
		}
		j.Files = append(j.Files, switchedFile{Name: name, Had: exists(s.environmentFile(j.Instance, name)), New: exists(staging.file(name))})
	}
	return j, nil
}

// switchEnvironment exchanges the current environment for the staged one. The
// caller holds the storage lock and the locks of the files. After an error
// the current environment is back in place, unless a journal is left.
func (s *Server) switchEnvironment(j *environmentSwitch, keyID string) error {
	archive := s.archiveDir(j.ID)
	if err := s.archiveSettings(j, archive, keyID); err != nil {
		_ = host.RemoveAllWritable(archive)
		return fmt.Errorf("备份当前环境失败，未做任何改动：%w", err)
	}
	err := s.writeSwitch(j)
	if err == nil {
		err = s.exchange(j, archive)
	}
	if err == nil {
		j.Switched = true
		err = s.writeSwitch(j)
	}
	if err == nil {
		return nil
	}
	if undoErr := s.undoSwitch(j); undoErr != nil {
		return errors.Join(err, undoErr)
	}
	return fmt.Errorf("切换环境失败，已保留原来的环境：%w", err)
}

// archiveSettings copies every file the exchange replaces or removes. The VM
// is moved into the archive later.
func (s *Server) archiveSettings(j *environmentSwitch, archive, keyID string) error {
	if err := host.EnsurePrivateDir(archive); err != nil {
		return err
	}
	_, vmType := nativePlatform()
	manifest := deviceResetArchive{ID: j.ID, State: "staging", Kind: importArchive, CreatedAt: time.Now().Unix(), RuntimeKind: vmType, InstanceName: j.Instance, HasInstance: j.HadInstance, KeyID: keyID}
	if current, _ := guestprofile.Load(s.profile); current != nil {
		manifest.PreviousProfile, manifest.PreviousHostname, manifest.PreviousUsername = current, current.Hostname, current.Username
	}
	for _, file := range j.Files {
		if file.Had {
			manifest.Files = append(manifest.Files, file.Name)
		}
	}
	if err := writePrivate(filepath.Join(archive, "manifest.json"), manifest); err != nil {
		return err
	}
	folders := map[string]bool{archive: true}
	for _, name := range manifest.Files {
		to := archivedFile(archive, name)
		if err := host.EnsurePrivateDir(filepath.Dir(to)); err != nil {
			return err
		}
		if err := copyPrivateFileSynced(s.environmentFile(j.Instance, name), to); err != nil {
			return err
		}
		folders[filepath.Dir(to)] = true
	}
	for folder := range folders {
		if err := durable.SyncDir(folder); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) exchange(j *environmentSwitch, archive string) error {
	live := filepath.Join(s.profile, "state", "lima", j.Instance)
	if j.HadInstance {
		if err := renameWhenFree(live, archivedVM(archive)); err != nil {
			return err
		}
	}
	if j.NewInstance {
		if err := os.MkdirAll(filepath.Dir(live), 0o700); err != nil {
			return err
		}
		if err := renameWhenFree(j.vmSource(s), live); err != nil {
			return err
		}
	}
	// Files that go are removed first: two names that differ only in case are
	// one file on some systems.
	staging := s.stagingFor(j.ID)
	folders := map[string]bool{filepath.Dir(live): true}
	for _, replace := range []bool{false, true} {
		for _, file := range j.Files {
			if file.New != replace {
				continue
			}
			path := s.environmentFile(j.Instance, file.Name)
			var err error
			if file.New {
				if err = s.folderFor(path); err == nil {
					err = renameWhenFree(staging.file(file.Name), path)
				}
			} else {
				err = s.dropFile(path)
			}
			if err != nil && !petFile(file.Name, err) {
				return err
			}
			folders[filepath.Dir(path)] = true
		}
	}
	for folder := range folders {
		if err := durable.SyncDir(folder); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// petFile reports whether name belongs to the desktop pet. It has a process of
// its own that may keep these files in use, and no exchange fails for them.
func petFile(name string, err error) bool {
	if !strings.HasPrefix(name, "profile/companion/") {
		return false
	}
	diagnostics.Log("warn", "environment-package", "desktop pet not replaced: "+err.Error())
	return true
}

// folderFor creates the folder of a file in the profile. state itself may be
// a link to the storage the user chose.
func (s *Server) folderFor(path string) error {
	folder := filepath.Dir(path)
	if folder == filepath.Join(s.profile, "state") {
		return os.MkdirAll(folder, 0o700)
	}
	return host.EnsurePrivateDir(folder)
}

// dropFile removes path, and the folders of a desktop pet once they are empty.
func (s *Server) dropFile(path string) error {
	if err := removeWhenFree(path); err != nil {
		return err
	}
	pets := filepath.Join(s.profile, "companion", "pets") + string(filepath.Separator)
	for dir := filepath.Dir(path); strings.HasPrefix(dir, pets) && os.Remove(dir) == nil; {
		dir = filepath.Dir(dir)
	}
	return nil
}

// undoSwitch puts the replaced environment back. It can be repeated after an
// interruption at any point. The caller holds the storage lock and, while
// Cage is in use, the locks of the files.
func (s *Server) undoSwitch(j *environmentSwitch) error {
	fail := func(err error) error {
		return fmt.Errorf("恢复原来的环境失败，数据仍保留在环境存储中：%w", err)
	}
	if j.Switched {
		j.Switched = false
		if err := s.writeSwitch(j); err != nil {
			return fail(err)
		}
	}
	archive, source := s.archiveDir(j.ID), j.vmSource(s)
	live := filepath.Join(s.profile, "state", "lima", j.Instance)
	// Until the old VM is in the archive, the one in place is the old one.
	moved := !j.HadInstance || exists(archivedVM(archive))
	if j.NewInstance && moved && exists(live) {
		if err := renameWhenFree(live, source); err != nil {
			return fail(err)
		}
	}
	if j.HadInstance && moved {
		if err := renameWhenFree(archivedVM(archive), live); err != nil {
			return fail(err)
		}
	}
	for _, file := range j.Files {
		path := s.environmentFile(j.Instance, file.Name)
		var err error
		if !file.Had {
			err = s.dropFile(path)
		} else if err = s.folderFor(path); err == nil {
			if err = copyPrivateFileSynced(archivedFile(archive, file.Name), path+".restoring"); err == nil {
				err = renameWhenFree(path+".restoring", path)
			}
			if err != nil {
				_ = os.Remove(path + ".restoring")
			}
		}
		if err != nil && !petFile(file.Name, err) {
			return fail(err)
		}
	}
	if err := os.Remove(s.switchPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(err)
	}
	_ = durable.SyncDir(s.profile)
	// Nothing refers to these any more.
	_ = host.RemoveAllWritable(archive)
	s.stagingFor(j.ID).remove()
	return nil
}

// commitSwitch makes the exchange final. It returns the ID of the archive, or
// "" when the replaced environment held nothing worth keeping.
func (s *Server) commitSwitch(j *environmentSwitch) (string, error) {
	if !j.Committed {
		j.Committed = true
		if err := s.writeSwitch(j); err != nil {
			return "", err
		}
	}
	id := j.ID
	if j.Keep {
		if err := s.keepArchive(id); err != nil {
			return "", err
		}
	} else {
		_ = host.RemoveAllWritable(s.archiveDir(id))
		id = ""
	}
	if j.Source != "" {
		if err := host.RemoveAllWritable(s.archiveDir(j.Source)); err != nil {
			diagnostics.Log("warn", "environment-package", "remove the restored archive: "+err.Error())
		}
	}
	if err := os.Remove(s.switchPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return id, err
	}
	s.stagingFor(j.ID).remove()
	return id, nil
}

// keepArchive lists the archive for the user, to be restored or deleted.
func (s *Server) keepArchive(id string) error {
	archive := s.archiveDir(id)
	path := filepath.Join(archive, "manifest.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var manifest deviceResetArchive
	if err := json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	manifest.State, manifest.Bytes = importArchiveReady, s.measureDirBytes(archive)
	return writePrivate(path, manifest)
}

// abandonSwitch is for an exchange that can be neither completed nor undone,
// when the user has a new VM built instead. The old one, if it was archived
// already, can still be restored.
func (s *Server) abandonSwitch() {
	err := s.settleSwitch()
	if err == nil {
		return
	}
	diagnostics.Log("warn", "environment-package", "gave up on an interrupted exchange: "+err.Error())
	if j, err := s.readSwitch(); err == nil && exists(archivedVM(s.archiveDir(j.ID))) {
		_ = s.keepArchive(j.ID)
	}
}

// recoverSwitch completes or undoes an exchange that was interrupted, as by a
// power cut. It reports whether the replaced environment was put back.
func (s *Server) recoverSwitch() (undone bool, err error) {
	j, err := s.readSwitch()
	if errors.Is(err, os.ErrNotExist) {
		s.sweepStaging()
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Once switched, the new environment is complete and may have been used,
	// and the old one can be restored from its archive.
	if j.Switched || j.Committed {
		id, err := s.commitSwitch(j)
		if err == nil {
			s.packages.finish(environmentPackageResult{Kind: j.kind(), ArchiveID: id, KeyChanged: j.keyChanged()})
		}
		return false, err
	}
	lock, _, err := s.lockEnvironmentStorage()
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if err := s.undoSwitch(j); err != nil {
		return false, err
	}
	diagnostics.Log("warn", "environment-package", "undid an interrupted environment import")
	s.packages.finish(environmentPackageResult{Kind: "recovered"})
	return true, nil
}

// sweepStaging removes what an import left that ended before its exchange
// began. Without a journal nothing in use refers to it.
func (s *Server) sweepStaging() {
	for _, dir := range []string{s.profile, filepath.Join(s.profile, "state")} {
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			if id, ok := strings.CutPrefix(entry.Name(), stagingPrefix); ok && deviceResetIDPattern.MatchString(id) && entry.IsDir() {
				s.stagingFor(id).remove()
			}
		}
	}
	entries, _ := os.ReadDir(s.deviceResetArchivesRoot())
	for _, entry := range entries {
		dir := s.archiveDir(entry.Name())
		var manifest deviceResetArchive
		data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
		if err != nil || json.Unmarshal(data, &manifest) != nil || manifest.Kind != importArchive || manifest.State != "staging" || exists(archivedVM(dir)) {
			continue
		}
		_ = host.RemoveAllWritable(dir)
	}
}
