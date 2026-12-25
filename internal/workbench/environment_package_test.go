//go:build !cage_cloud

package workbench

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/desktopclient"
	"github.com/Lee-xeo/Claude-Cage/internal/envpackage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

const packagePassword = "package password"

// packagedComputer is a workbench whose VM only exists on disk. Its name
// marks everything that belongs to its environment.
type packagedComputer struct {
	*Server
	t             *testing.T
	name          string
	starts, stops int
	onStart       func() error
	onStop        func()
}

func newPackagedComputer(t *testing.T, name string) *packagedComputer {
	t.Helper()
	c := &packagedComputer{Server: testServer(t), t: t, name: name}
	if name != "alpha" {
		linkState(t, c.profile)
	}
	c.reopen()
	c.must(c.account.create(name, c.password(), ""))
	c.must(c.prepareEnvironment())
	return c
}

func (c *packagedComputer) password() string { return c.name + " account password" }

func (c *packagedComputer) must(err error) {
	c.t.Helper()
	if err != nil {
		c.t.Fatal(err)
	}
}

// reopen forgets everything in memory, like a restart of Cage.
func (c *packagedComputer) reopen() {
	c.t.Helper()
	old := c.Server
	account, err := loadLocalAccount(old.profile)
	c.must(err)
	c.t.Cleanup(account.lock)
	c.Server = &Server{account: account, profile: old.profile, configPath: old.configPath, origin: old.origin, token: old.token, session: old.session, preferences: old.preferences}
	if prefs, err := readPreferences(filepath.Join(c.profile, "workbench.json")); err == nil {
		c.preferences = prefs
	}
	c.deviceReset = deviceResetHooks{
		stopEnv: func() error {
			c.stops++
			if c.onStop != nil {
				c.onStop()
			}
			return removeWhenFree(filepath.Join(c.instanceDir(), "cage-running.json"))
		},
		startEnv: func(bool) error {
			c.starts++
			if c.onStart != nil {
				if err := c.onStart(); err != nil {
					return err
				}
			}
			return c.boot()
		},
	}
}

// boot makes the VM look like one that this process runs.
func (c *packagedComputer) boot() error {
	return os.WriteFile(filepath.Join(c.instanceDir(), "cage-running.json"), fmt.Appendf(nil, `{"pid":%d}`, os.Getpid()), 0o600)
}

func (c *packagedComputer) write(name, content string) {
	c.t.Helper()
	path := filepath.Join(c.profile, filepath.FromSlash(name))
	c.must(os.MkdirAll(filepath.Dir(path), 0o700))
	c.must(os.WriteFile(path, []byte(content), 0o600))
}

func testDisk(name string) []byte {
	disk := make([]byte, 3<<20)
	if _, vmType := nativePlatform(); vmType != "vz" {
		copy(disk, "QFI\xfb")
		binary.BigEndian.PutUint32(disk[4:], 3)
		binary.BigEndian.PutUint32(disk[20:], 16)
		binary.BigEndian.PutUint64(disk[24:], 1<<20)
		binary.BigEndian.PutUint32(disk[36:], 1)
		binary.BigEndian.PutUint64(disk[40:], 1<<16)
		binary.BigEndian.PutUint32(disk[96:], 4)
		binary.BigEndian.PutUint32(disk[100:], 104)
	}
	copy(disk[2<<20:], name)
	return disk
}

// install gives the computer an environment that has been in use.
func (c *packagedComputer) install() *packagedComputer {
	c.t.Helper()
	arch, _ := nativePlatform()
	dir := c.instanceDir()
	c.must(os.MkdirAll(dir, 0o700))
	config := fmt.Sprintf(`images:
- location: https://cloud.debian.org/images/cloud/trixie/debian-13-genericcloud.qcow2
  arch: %s
  digest: sha256:%s
mounts:
- location: %q
  writable: true
cpus: 2
memory: 2GiB
disk: 24GiB
mountType: reverse-sshfs
mountTypesUnsupported: [9p]
user:
  name: %s
  home: /home/%[4]s
  uid: 1000
portForwards:
- guestIP: 0.0.0.0
  guestIPMustBeZero: false
  guestPortRange: [1, 65535]
  proto: any
  ignore: true
`, arch, strings.Repeat("0", 64), filepath.ToSlash(c.profile), c.name)
	c.must(os.WriteFile(filepath.Join(dir, "lima.yaml"), []byte(config), 0o600))
	c.must(os.WriteFile(filepath.Join(dir, "disk"), testDisk(c.name), 0o600))
	c.must(os.WriteFile(filepath.Join(dir, "lima-version"), []byte("2.0.0"), 0o600))
	for kind, prefix := range packagedMarkers {
		c.write("state/"+prefix+filepath.Base(dir), c.name+" "+kind)
	}
	_, err := guestprofile.Create(c.profile, guestprofile.Options{Hostname: strings.ToUpper(c.name) + "-PC", Username: c.name, BrowserUsername: c.name + "web"})
	c.must(err)

	nodes, err := managedproxy.Load(c.profile)
	c.must(err)
	nodes.Sources[0].Name, nodes.Auth = c.name, managedproxy.Token()
	c.must(nodes.Save(c.profile))
	cfg, err := cage.Load(c.configPath)
	c.must(err)
	cfg.ProxyURL = nodes.Endpoint()
	c.must(writePrivate(c.configPath, cfg))
	c.must(c.account.withVault(c.t.Context(), true, func(db *vaultData) error {
		return db.save(vaultEntry{Origin: "https://" + c.name + ".example", Username: c.name, Password: "secret"})
	}))
	c.must(c.account.withPluginSecrets(true, func(secrets map[string]map[string]string) error {
		secrets["plugin"] = map[string]string{"token": c.name}
		return nil
	}))
	c.preferences.BrowserHomeURL = "https://" + c.name + ".example/"
	c.preferences.MobileRelay = "https://relay." + c.name + ".example"
	c.preferences.HostPluginsOff = c.name
	c.must(c.prepareEnvironment())
	c.write("favorites.json", c.name)
	c.write("mobile-cli-sessions/"+c.conversation()+".json", c.name)
	c.write("companion/settings.json", c.name)
	c.write("companion/pets/"+c.name+"/pet.json", c.name)
	c.write("host-grants.json", c.name)
	c.write("previous-profile.json", c.name)
	c.write("initialization.json", `{"version":1,"completed":true}`)
	return c
}

// conversation is the ID of a conversation, different for every name.
func (c *packagedComputer) conversation() string {
	return fmt.Sprintf("%08x-0000-4000-8000-000000000000", []byte(c.name)[:4])
}

func (c *packagedComputer) post(path string, input any, code int) string {
	c.t.Helper()
	body, err := json.Marshal(input)
	c.must(err)
	w := desktopRequestForTest(c.Server, http.MethodPost, path, body)
	if w.Code != code {
		c.t.Fatalf("%s answered %d: %s", path, w.Code, w.Body)
	}
	return w.Body.String()
}

func (c *packagedComputer) wait() Job {
	c.t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(5 * time.Millisecond) {
		if job := c.jobs.snapshot(); !job.Running {
			return job
		}
		if time.Now().After(deadline) {
			c.t.Fatal("job did not end")
		}
	}
}

func (c *packagedComputer) status() environmentPackageView {
	c.t.Helper()
	w := desktopRequestForTest(c.Server, http.MethodGet, "/api/environment/package", nil)
	var view environmentPackageView
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil {
		c.t.Fatalf("status answered %d: %s", w.Code, w.Body)
	}
	return view
}

func (c *packagedComputer) export() string {
	c.t.Helper()
	path := filepath.Join(settledTempDir(c.t), "backup.cagepkg")
	c.post("/api/environment/package/export", map[string]any{"path": path, "password": packagePassword, "account_password": c.password()}, http.StatusOK)
	if job := c.wait(); job.Error != "" || job.Canceled {
		c.t.Fatalf("export: %+v", job)
	}
	return path
}

func (c *packagedComputer) take(path string) Job {
	c.t.Helper()
	c.post("/api/environment/package/import", map[string]any{"path": path, "password": packagePassword, "account_password": c.password(), "replace": true}, http.StatusOK)
	return c.wait()
}

// holds checks that the environment in use is the one marked with name.
func (c *packagedComputer) holds(name string) {
	c.t.Helper()
	disk, err := os.ReadFile(filepath.Join(c.instanceDir(), "disk"))
	c.must(err)
	if !bytes.Equal(disk, testDisk(name)) {
		c.t.Fatal("disk of another environment")
	}
	instance := filepath.Base(c.instanceDir())
	for file, want := range map[string]string{
		"state/" + packagedMarkers["version"] + instance:  name + " version",
		"state/" + packagedMarkers["built-by"] + instance: name + " built-by",
		"favorites.json":                       name,
		"companion/settings.json":              name,
		"companion/pets/" + name + "/pet.json": name,
		"mobile-cli-sessions/" + (&packagedComputer{name: name}).conversation() + ".json": name,
		// Not part of an environment.
		"host-grants.json": c.name,
	} {
		data, err := os.ReadFile(filepath.Join(c.profile, filepath.FromSlash(file)))
		if err != nil || string(data) != want {
			c.t.Fatalf("%s holds %q: %v", file, data, err)
		}
	}
	for _, folder := range []string{"mobile-cli-sessions", "companion/pets"} {
		if entries, err := os.ReadDir(filepath.Join(c.profile, folder)); err != nil || len(entries) != 1 {
			c.t.Fatalf("%s holds %v: %v", folder, entries, err)
		}
	}
	profile, err := guestprofile.Load(c.profile)
	if err != nil || profile == nil || profile.Username != name {
		c.t.Fatalf("guest profile %+v: %v", profile, err)
	}
	cfg, err := cage.Load(c.configPath)
	c.must(err)
	nodes, err := managedproxy.Applied(c.profile, cfg.ProxyURL, cfg.ProxyRevision)
	if err != nil || nodes.Sources[0].Name != name {
		c.t.Fatalf("nodes %+v: %v", nodes.Sources, err)
	}
	if home := c.preferences.BrowserHomeURL; home != "https://"+name+".example/" {
		c.t.Fatalf("preferences of %s", home)
	}
	c.must(c.account.withVault(c.t.Context(), false, func(db *vaultData) error {
		if len(db.Entries) != 1 || db.Entries[0].Username != name {
			return fmt.Errorf("vault holds %+v", db.Entries)
		}
		return nil
	}))
}

// keepsOwn checks what an import must leave to the computer.
func (c *packagedComputer) keepsOwn() {
	c.t.Helper()
	saved, err := readPreferences(filepath.Join(c.profile, "workbench.json"))
	c.must(err)
	for _, prefs := range []Preferences{c.preferences, saved} {
		if prefs.HostPluginsOff != c.name || prefs.MobileRelay != "https://relay."+c.name+".example" {
			c.t.Fatalf("host permissions of the package: %+v", prefs)
		}
	}
	c.must(c.account.withPluginSecrets(false, func(secrets map[string]map[string]string) error {
		if secrets["plugin"]["token"] != c.name {
			return fmt.Errorf("plugin secrets %v", secrets)
		}
		return nil
	}))
	if c.account.record.Username != c.name {
		c.t.Fatal("account of another computer")
	}
}

// tidy checks that nothing but the given number of archives is left over.
func (c *packagedComputer) tidy(archives int) {
	c.t.Helper()
	for _, dir := range []string{c.profile, filepath.Join(c.profile, "state")} {
		entries, err := os.ReadDir(dir)
		c.must(err)
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), stagingPrefix) || entry.Name() == cage.ReplacementFile || strings.HasSuffix(entry.Name(), ".restoring") {
				c.t.Fatalf("%s left in %s", entry.Name(), dir)
			}
		}
	}
	entries, err := os.ReadDir(c.deviceResetArchivesRoot())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		c.t.Fatal(err)
	}
	if listed := c.archiveViews(); len(listed) != archives || len(entries) != archives {
		c.t.Fatalf("%d archives listed, %d on disk", len(listed), len(entries))
	}
}

func TestPackagedVMFiles(t *testing.T) {
	if !slices.Equal(packagedVM, []string{filenames.LimaYAML, filenames.LimaVersion, filenames.VzIdentifier, filenames.VzEfi, filenames.Disk}) {
		t.Fatal(packagedVM)
	}
}

func TestEnvironmentPackageOnANewComputer(t *testing.T) {
	old := newPackagedComputer(t, "alpha").install()
	old.must(old.boot())
	path := old.export()
	if old.starts != 1 || old.stops != 1 || !old.vmRunning() {
		t.Fatalf("environment started %d and stopped %d times", old.starts, old.stops)
	}
	if view := old.status(); view.Result == nil || view.Result.Kind != "export" || view.Result.Path != path || !view.Running || view.ExportBlocked != "" {
		t.Fatalf("status %+v", view)
	}
	var estimate map[string]int64
	if w := desktopRequestForTest(old.Server, http.MethodGet, "/api/environment/package/estimate", nil); json.Unmarshal(w.Body.Bytes(), &estimate) != nil || estimate["package_bytes"] == 0 {
		t.Fatalf("estimate answered %d: %s", w.Code, w.Body)
	}
	old.holds("alpha")
	old.tidy(0)

	fresh := newPackagedComputer(t, "gamma")
	fresh.must(os.RemoveAll(managedproxy.Dir(fresh.profile)))
	for _, name := range []string{"LOCALAPPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(name, fresh.profile)
	}
	devices, err := trustedDevicesDir()
	fresh.must(err)
	fresh.must(fresh.account.trustedLogin("enable", fresh.password(), devices))
	fresh.write("host-grants.json", "gamma")
	fresh.write("initialization.json", `{"version":1}`)
	if view := fresh.status(); view.Replaces || view.ExportBlocked == "" || view.ImportBlocked != "" {
		t.Fatalf("status %+v", view)
	}
	var found inspectedPackage
	fresh.must(json.Unmarshal([]byte(fresh.post("/api/environment/package/inspect", map[string]string{"path": path}, http.StatusOK)), &found))
	if found.Problem != "" || found.Replaces || found.CageVersion != version.Version || found.System != runtime.GOOS || found.PackageBytes == 0 {
		t.Fatalf("inspected %+v", found)
	}
	oldKey := fresh.account.keyID()
	fresh.post("/api/environment/package/import", map[string]any{"path": path, "password": packagePassword, "account_password": fresh.password()}, http.StatusOK)
	if job := fresh.wait(); job.Error != "" {
		t.Fatalf("import: %+v", job)
	}
	check := func() {
		t.Helper()
		fresh.holds("alpha")
		if fresh.account.record.Username != "gamma" || fresh.account.record.Recovery != nil || fresh.account.keyID() == oldKey || fresh.account.keyID() != old.account.keyID() {
			t.Fatal("account not adapted")
		}
		if fresh.preferences.HostPluginsOff != "" || fresh.preferences.MobileRelay != "" {
			t.Fatalf("host permissions of the package: %+v", fresh.preferences)
		}
		fresh.tidy(0)
	}
	check()
	// The first-run window goes on with the start and its checks.
	setUp := func() {
		t.Helper()
		if setup, err := fresh.initializationState(); err != nil || !setup.Required || !setup.Started || !setup.Prepared || !setup.Imported || fresh.starts != 0 {
			t.Fatalf("setup %+v, started %d times: %v", setup, fresh.starts, err)
		}
	}
	setUp()
	if result := fresh.status().Result; result == nil || result.Kind != "import" || !result.KeyChanged || result.NeedsNode || result.DroppedNodes != 0 || result.ArchiveID != "" {
		t.Fatalf("result %+v", result)
	}
	config, err := os.ReadFile(filepath.Join(fresh.instanceDir(), "lima.yaml"))
	if err != nil || !strings.Contains(string(config), "alpha") || strings.Contains(string(config), filepath.Base(old.profile)) {
		t.Fatalf("lima.yaml %s: %v", config, err)
	}
	fresh.reopen()
	if undone, err := fresh.recoverSwitch(); undone || err != nil {
		t.Fatal(undone, err)
	}
	fresh.recallImport()
	// The system user is still let in without a password.
	fresh.must(fresh.account.trustedLogin("resume", "", devices))
	if result := fresh.status().Result; result == nil || result.Kind != "import" || !result.KeyChanged {
		t.Fatalf("result after a restart %+v", result)
	}
	check()
	setUp()
	fresh.post("/api/environment/initialization", map[string]string{"action": "install"}, http.StatusOK)
	setUp()
	fresh.account.lock()
	fresh.must(fresh.account.unlock(fresh.password()))
	check()
}

func TestEnvironmentPackageReplacesAndRestores(t *testing.T) {
	path := newPackagedComputer(t, "alpha").install().export()
	c := newPackagedComputer(t, "gamma").install()
	c.must(c.boot())
	c.post("/api/environment/package/import", map[string]any{"path": path, "password": packagePassword, "account_password": c.password()}, http.StatusConflict)
	if job := c.take(path); job.Error != "" {
		t.Fatalf("import: %+v", job)
	}
	c.holds("alpha")
	c.keepsOwn()
	c.tidy(1)
	if c.starts != 1 || c.stops != 1 || !c.vmRunning() {
		t.Fatalf("environment started %d and stopped %d times", c.starts, c.stops)
	}
	archive := c.archiveViews()[0]
	if archive.State != "ready" || archive.Kind != importArchive || !archive.HasInstance || archive.PreviousHostname != "GAMMA-PC" || !archive.NeedsPassword || archive.Files != nil || archive.KeyID != "" || archive.Bytes == 0 {
		t.Fatalf("archive %+v", archive)
	}
	if result := c.status().Result; result == nil || result.ArchiveID != archive.ID || !result.KeyChanged {
		t.Fatalf("result %+v", result)
	}

	// The archive belongs to the data key from before the import. Nobody
	// remembers that, so the window asks for the password of that time.
	c.must(c.account.changePassword(c.password(), "a new password"))
	c.post("/api/environment/device-reset/restore", map[string]string{"kind": "archive", "id": archive.ID, "account_password": "a new password"}, http.StatusBadRequest)
	c.account.nextAttempt = time.Time{}
	c.post("/api/environment/device-reset/restore", map[string]string{"kind": "archive", "id": archive.ID, "account_password": c.password()}, http.StatusOK)
	if job := c.wait(); job.Error != "" {
		t.Fatalf("restore: %+v", job)
	}
	c.holds("gamma")
	c.keepsOwn()
	c.tidy(1)
	if views := c.archiveViews(); views[0].ID == archive.ID || views[0].PreviousHostname != "ALPHA-PC" {
		t.Fatalf("archive %+v", views[0])
	}
	if result := c.status().Result; result == nil || result.Kind != "restore" || !result.KeyChanged {
		t.Fatalf("result %+v", result)
	}
	c.reopen()
	c.recallImport()
	c.must(c.account.unlock(c.password()))
	c.holds("gamma")
	c.keepsOwn()
	if result := c.status().Result; result != nil {
		t.Fatalf("result after a restart %+v", result)
	}

	// And the archive can be deleted like any other.
	c.post("/api/environment/device-reset/delete-archive", map[string]string{"kind": "archive", "id": c.archiveViews()[0].ID}, http.StatusOK)
	c.tidy(0)
}

func TestEnvironmentPackageFromLinkedStorage(t *testing.T) {
	path := newPackagedComputer(t, "gamma").install().export()
	c := newPackagedComputer(t, "alpha").install()
	if job := c.take(path); job.Error != "" {
		t.Fatalf("import: %+v", job)
	}
	c.holds("gamma")
	c.keepsOwn()
	c.tidy(1)
}

// A package of the same environment, such as a backup, leaves the account
// alone, and its archive needs no password.
func TestEnvironmentPackageOfTheSameAccount(t *testing.T) {
	c := newPackagedComputer(t, "alpha").install()
	path := c.export()
	account, err := os.ReadFile(c.account.path)
	c.must(err)
	c.write("favorites.json", "later")
	if job := c.take(path); job.Error != "" {
		t.Fatalf("import: %+v", job)
	}
	c.holds("alpha")
	c.keepsOwn()
	c.tidy(1)
	if now, err := os.ReadFile(c.account.path); err != nil || !bytes.Equal(now, account) || c.account.record.Recovery == nil {
		t.Fatal("account rewritten", err)
	}
	archive := c.archiveViews()[0]
	if archive.NeedsPassword {
		t.Fatal("password asked for the same account")
	}
	c.post("/api/environment/device-reset/restore", map[string]string{"kind": "archive", "id": archive.ID}, http.StatusOK)
	if job := c.wait(); job.Error != "" {
		t.Fatalf("restore: %+v", job)
	}
	if data, err := os.ReadFile(filepath.Join(c.profile, "favorites.json")); err != nil || string(data) != "later" {
		t.Fatalf("favorites %q: %v", data, err)
	}
}

func TestEnvironmentPackageThatDoesNotStart(t *testing.T) {
	path := newPackagedComputer(t, "alpha").install().export()
	c := newPackagedComputer(t, "gamma").install()
	c.must(c.boot())
	c.onStart = func() error {
		if c.starts == 1 {
			return errors.New("kernel panic")
		}
		return nil
	}
	job := c.take(path)
	if !strings.Contains(job.Error, "已换回原来的环境") || !strings.Contains(job.Error, "kernel panic") {
		t.Fatalf("import: %+v", job)
	}
	c.holds("gamma")
	c.keepsOwn()
	c.tidy(0)
	if c.starts != 2 || !c.vmRunning() || c.status().Result != nil {
		t.Fatalf("old environment started %d times", c.starts-1)
	}
	c.reopen()
	c.must(c.account.unlock(c.password()))
	c.holds("gamma")
}

// Its start applies the nodes anew, which saves settings in other jobs.
func TestEnvironmentPackageJobsSaveNoSettings(t *testing.T) {
	for kind, saved := range map[string]bool{"start": true, environmentExportJob: false, environmentImportJob: false} {
		var manager jobManager
		if _, err := manager.submit(new(sync.Mutex), kind, 0, nil, nil, func() error {
			manager.execution().settingsSaved()
			manager.execution().message("step")
			if message := manager.snapshot().Message; strings.HasPrefix(message, "设置已保存") != saved {
				t.Errorf("%s says %s", kind, message)
			}
			return errors.New("failed")
		}); err != nil {
			t.Fatal(err)
		}
		if state := awaitJobIdle(t, &manager); state.SettingsSaved != saved || !saved && state.Message != jobName(kind)+"失败" {
			t.Fatalf("%s: %+v", kind, state)
		}
		manager.close()
	}
}

func TestEnvironmentPackageOffline(t *testing.T) {
	path := newPackagedComputer(t, "alpha").install().export()
	c := newPackagedComputer(t, "gamma").install()
	c.onStart = func() error {
		c.must(c.boot())
		return networkCheckError{errors.New("node unreachable")}
	}
	if job := c.take(path); !job.NetworkCheckFailed {
		t.Fatalf("import: %+v", job)
	}
	c.holds("alpha")
	c.tidy(1)
	if c.starts != 1 || c.status().Result.Kind != "import" {
		t.Fatalf("started %d times", c.starts)
	}
}

// Stopping an environment also pauses its network, which only its next start
// releases, and here the import starts it. The user's own pause stays.
func TestEnvironmentPackageReleasesOnlyThePauseOfAStop(t *testing.T) {
	path := newPackagedComputer(t, "alpha").install().export()
	for _, running := range []bool{false, true} {
		for _, pausedMeanwhile := range []bool{false, true} {
			c := newPackagedComputer(t, "gamma").install()
			if running {
				c.must(c.boot())
			}
			pause := func() {
				c.mu.Lock()
				defer c.mu.Unlock()
				c.safety.pauseVersion++
				c.must(c.saveNetworkIntentLocked(true))
			}
			pause()
			c.onStop = func() {
				if pausedMeanwhile {
					pause()
				}
			}
			if job := c.take(path); job.Error != "" {
				t.Fatalf("import: %+v", job)
			}
			if want := running || pausedMeanwhile; c.networkPaused != want {
				t.Fatalf("running %v, paused during the import %v: paused %v", running, pausedMeanwhile, c.networkPaused)
			}
			c.must(c.restoreNetworkIntent())
			if want := running || pausedMeanwhile; c.networkPaused != want {
				t.Fatalf("saved as paused %v", c.networkPaused)
			}
		}
	}
}

// Stopping the environment while the new one starts is not a failure of it.
func TestEnvironmentPackageStoppedDuringItsStart(t *testing.T) {
	path := newPackagedComputer(t, "alpha").install().export()
	c := newPackagedComputer(t, "gamma").install()
	c.onStart = func() error {
		c.post("/api/environment/package/cancel", nil, http.StatusConflict)
		c.jobs.cancel()
		return context.Canceled
	}
	if job := c.take(path); !job.Canceled {
		t.Fatalf("import: %+v", job)
	}
	c.holds("alpha")
	c.tidy(1)
}

func TestEnvironmentPackageWithoutItsNode(t *testing.T) {
	old := newPackagedComputer(t, "alpha").install()
	nodes, err := managedproxy.Load(old.profile)
	old.must(err)
	nodes.Selected = ""
	old.must(nodes.Save(old.profile))
	path := old.export()
	c := newPackagedComputer(t, "gamma").install()
	if job := c.take(path); job.Error != "" {
		t.Fatalf("import: %+v", job)
	}
	if result := c.status().Result; !result.NeedsNode || c.starts != 0 {
		t.Fatalf("result %+v, started %d times", result, c.starts)
	}
	c.tidy(1)
}

func TestEnvironmentExportCancelled(t *testing.T) {
	c := newPackagedComputer(t, "alpha").install()
	c.must(c.boot())
	c.onStop = func() { c.post("/api/environment/package/cancel", nil, http.StatusOK) }
	folder := settledTempDir(t)
	c.post("/api/environment/package/export", map[string]any{"path": filepath.Join(folder, "backup"), "password": packagePassword, "account_password": c.password()}, http.StatusOK)
	if job := c.wait(); !job.Canceled {
		t.Fatalf("export: %+v", job)
	}
	if entries, err := os.ReadDir(folder); err != nil || len(entries) != 0 {
		t.Fatalf("%v left over: %v", entries, err)
	}
	if c.starts != 1 || !c.vmRunning() || c.status().Cancelable {
		t.Fatalf("environment started %d times", c.starts)
	}
}

func TestEnvironmentImportCancelled(t *testing.T) {
	path := newPackagedComputer(t, "alpha").install().export()
	c := newPackagedComputer(t, "gamma").install()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.unpackEnvironment(ctx, path, packagePassword); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	c.holds("gamma")
	c.tidy(0)
}

func TestEnvironmentPackageRefusals(t *testing.T) {
	c := newPackagedComputer(t, "alpha").install()
	path := c.export()
	folder := filepath.Dir(path)
	export := func(path, password, account string, code int, want string) {
		t.Helper()
		c.account.nextAttempt = time.Time{}
		answer := c.post("/api/environment/package/export", map[string]any{"path": path, "password": password, "account_password": account}, code)
		if !strings.Contains(answer, want) {
			t.Fatalf("answered %s", answer)
		}
	}
	export("backup.cagepkg", packagePassword, c.password(), http.StatusBadRequest, "完整路径")
	export(filepath.Join(folder, "missing", "backup"), packagePassword, c.password(), http.StatusBadRequest, "保存位置不存在")
	export(filepath.Join(c.profile, "backup"), packagePassword, c.password(), http.StatusBadRequest, "数据目录以外")
	export(filepath.Join(c.profile, "state", "backup"), packagePassword, c.password(), http.StatusBadRequest, "数据目录以外")
	export(path, packagePassword, c.password(), http.StatusConflict, "该文件已存在")
	export(filepath.Join(folder, "other"), "short", c.password(), http.StatusBadRequest, "至少 8 个字符")
	export(filepath.Join(folder, "other"), packagePassword, "wrong password", http.StatusBadRequest, "账户密码不正确")

	take := func(path, password, account, want string) {
		t.Helper()
		c.account.nextAttempt = time.Time{}
		answer := c.post("/api/environment/package/import", map[string]any{"path": path, "password": password, "account_password": account, "replace": true}, http.StatusBadRequest)
		if !strings.Contains(answer, want) {
			t.Fatalf("answered %s", answer)
		}
	}
	take(filepath.Join(folder, "missing.cagepkg"), packagePassword, c.password(), "找不到这个导出包")
	take(c.configPath, packagePassword, c.password(), "不是 Cage 导出包")
	take(path, "wrong password", c.password(), "导出包密码不正确")
	take(path, packagePassword, "wrong password", "账户密码不正确")

	c.account.record.TrustedDevice = "this computer"
	if view := c.status(); view.ExportBlocked != errNoAccountPassword.Error() || view.ImportBlocked != errNoAccountPassword.Error() {
		t.Fatalf("status without a password: %+v", view)
	}
	export(filepath.Join(folder, "other"), packagePassword, "", http.StatusBadRequest, "设置密码")
	c.account.record.TrustedDevice = ""

	config := filepath.Join(c.instanceDir(), "lima.yaml")
	saved, err := os.ReadFile(config)
	c.must(err)
	c.must(os.WriteFile(config, append(slices.Clone(saved), "additionalDisks: [data]\n"...), 0o600))
	export(filepath.Join(folder, "other"), packagePassword, c.password(), http.StatusBadRequest, "附加磁盘")
	c.must(os.WriteFile(config, saved, 0o600))

	c.must(os.Rename(c.instanceDir(), c.instanceDir()+"-gone"))
	export(filepath.Join(folder, "other"), packagePassword, c.password(), http.StatusBadRequest, "还没有可以导出")
	if entries, err := os.ReadDir(folder); err != nil || len(entries) != 1 || c.stops != 1 {
		t.Fatalf("%v written, environment stopped %d times: %v", entries, c.stops, err)
	}
}

func TestEnvironmentPackageFromElsewhere(t *testing.T) {
	c := newPackagedComputer(t, "gamma").install()
	arch, vmType := nativePlatform()
	usual := envpackage.Header{CageVersion: version.Version, GOOS: "linux", Arch: arch, VMType: vmType, DiskFormat: "qcow2"}
	files := func(names ...string) (files []envpackage.File) {
		for _, name := range names {
			files = append(files, envpackage.File{Name: name, Data: []byte("{}")})
		}
		return files
	}
	required := []string{packagedAccountKey, "vm/lima.yaml", "vm/disk", "profile/config.json", "profile/workbench.json"}
	for name, test := range map[string]struct {
		change func(*envpackage.Header)
		files  []string
		want   string
	}{
		"newer":     {func(h *envpackage.Header) { h.CageVersion = "999.0.0" }, required, "请先更新本机的 Cage"},
		"processor": {func(h *envpackage.Header) { h.Arch = "riscv64" }, required, "处理器"},
		"driver":    {func(h *envpackage.Header) { h.VMType = "other" }, required, "虚拟机格式"},
		"too large": {func(h *envpackage.Header) { h.RequiredBytes = 1 << 60 }, required, "可用空间"},
		"foreign":   {func(*envpackage.Header) {}, append([]string{"profile/host-grants.json"}, required...), envpackage.ErrDamaged.Error()},
		"folder":    {func(*envpackage.Header) {}, append([]string{"profile/plugins/x/plugin.json"}, required...), envpackage.ErrDamaged.Error()},
		"partial":   {func(*envpackage.Header) {}, required[:3], envpackage.ErrDamaged.Error()},
		"short key": {func(*envpackage.Header) {}, required, envpackage.ErrDamaged.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			header := usual
			test.change(&header)
			path := filepath.Join(t.TempDir(), "made.cagepkg")
			if _, err := envpackage.Write(t.Context(), path, packagePassword, header, files(test.files...), nil); err != nil {
				t.Fatal(err)
			}
			if _, err := c.unpackEnvironment(t.Context(), path, packagePassword); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatal(err)
			}
			c.tidy(0)
		})
	}
	c.holds("gamma")
}

func TestEnvironmentPackageAccess(t *testing.T) {
	c := newPackagedComputer(t, "alpha").install()
	send := func(method, path string, change func(*http.Request)) int {
		r := httptest.NewRequest(method, c.origin+path, strings.NewReader("{}"))
		r.Header.Set("Origin", c.origin)
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: c.cookieName(), Value: c.session})
		r.AddCookie(&http.Cookie{Name: c.cookieName() + "-desktop", Value: desktopclient.TrustedViewProof(c.token)})
		change(r)
		w := httptest.NewRecorder()
		c.handler().ServeHTTP(w, r)
		return w.Code
	}
	routes := map[string]string{"": http.MethodGet, "/estimate": http.MethodGet, "/inspect": http.MethodPost, "/export": http.MethodPost, "/import": http.MethodPost, "/cancel": http.MethodPost}
	for route, method := range routes {
		path := "/api/environment/package" + route
		if code := send(method, path, func(r *http.Request) { r.Header.Set(desktopclient.JobInitiatorHeader, desktopclient.JobInitiatorAgent) }); code != http.StatusForbidden {
			t.Fatalf("%s answered an agent with %d", path, code)
		}
		if w := request(c.Server, method, path, c.origin, "{}", true); w.Code != http.StatusForbidden {
			t.Fatalf("%s answered a browser with %d", path, w.Code)
		}
	}
	c.account.lock()
	if code := send(http.MethodGet, "/api/environment/package", func(*http.Request) {}); code != http.StatusLocked {
		t.Fatalf("locked workbench answered %d", code)
	}
	c.must(c.account.unlock(c.password()))
	c.remote = desktopclient.NewGateway(c.profile)
	defer c.remote.Manager.Close()
	c.remote.SetRemote(true)
	for route, method := range routes {
		if code := send(method, "/api/environment/package"+route, func(*http.Request) {}); code != http.StatusForbidden {
			t.Fatalf("remote connection answered %d for %s", code, route)
		}
	}
}
