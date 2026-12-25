package workbench

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/envpackage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func (s *Server) importEnvironmentPackage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path            string `json:"path"`
		Password        string `json:"password"`
		AccountPassword string `json:"account_password"`
		Replace         bool   `json:"replace"`
	}
	if !s.packageAccess(w, r) || !readJSON(w, r, &in) {
		return
	}
	header, _, err := inspectPackage(in.Path)
	if err == nil {
		err = s.importProblem(header)
	}
	if err != nil {
		requestError(w, err)
		return
	}
	if s.replaceableEnvironment() && !in.Replace {
		http.Error(w, "本机已有环境，请先确认用导出包替换它", http.StatusConflict)
		return
	}
	key, err := s.account.transferKey(in.AccountPassword)
	clear(key)
	if err == nil {
		// Report a wrong password while the user still has the form.
		var opened *envpackage.Reader
		if opened, err = envpackage.Open(r.Context(), in.Path, in.Password, nil); err == nil {
			opened.Close()
		}
	}
	if err != nil {
		requestError(w, readablePackage(err))
		return
	}
	s.launchRequest(w, r, environmentImportJob, func() error {
		return s.importEnvironment(in.Path, in.Password, in.AccountPassword)
	})
}

// stagedEnvironment is ready to be exchanged with the current one.
type stagedEnvironment struct {
	environmentStaging
	id     string
	source string // the archive it is restored from; empty for an import
	key    []byte // the data key of its account
	// trustedLogin is set when that differs from the key of this account,
	// which then has to renew its quick login.
	trustedLogin bool

	droppedNodes int
	needsNode    bool
}

func (s *Server) importEnvironment(path, password, accountPassword string) error {
	ctx, end := s.packages.begin(s.operationContext())
	defer end()
	if err := s.settleSwitch(); err != nil {
		return err
	}
	if err := s.packageBlocked(); err != nil {
		return err
	}
	stop := s.renewNetwork(ctx)
	staged, err := s.unpackEnvironment(ctx, path, password)
	stop()
	if err != nil {
		return readablePackage(err)
	}
	defer clear(staged.key)
	// From here on the import is completed or undone, not cancelled.
	if err := s.packages.seal(ctx); err != nil {
		staged.remove()
		return err
	}
	return s.takeEnvironment(staged, accountPassword)
}

// unpackEnvironment stages the packaged environment next to the current one,
// which goes on running.
func (s *Server) unpackEnvironment(ctx context.Context, path, password string) (_ *stagedEnvironment, err error) {
	id, err := randomArchiveID()
	if err != nil {
		return nil, err
	}
	staged := &stagedEnvironment{environmentStaging: s.stagingFor(id), id: id}
	defer func() {
		if err != nil {
			clear(staged.key)
			staged.remove()
		}
	}()
	in, err := envpackage.Open(ctx, path, password, s.packageProgress("正在解包并校验"))
	if err != nil {
		return nil, err
	}
	defer in.Close()
	// Only now is the header known to be what the exporter wrote.
	if err := s.importProblem(in.Header); err != nil {
		return nil, err
	}
	files := in.Files()
	for name := range files {
		if !packagedName(name) {
			return nil, envpackage.ErrDamaged
		}
	}
	for _, name := range []string{packagedAccountKey, "vm/lima.yaml", "vm/disk", "profile/config.json", "profile/workbench.json"} {
		if _, ok := files[name]; !ok {
			return nil, envpackage.ErrDamaged
		}
	}
	if err := staged.create(); err != nil {
		return nil, err
	}
	for {
		name, _, err := in.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err == nil {
			switch name {
			case packagedAccountKey:
				if staged.key, err = in.Bytes(32); err == nil && len(staged.key) != 32 {
					err = envpackage.ErrDamaged
				}
			case "vm/disk":
				err = in.Extract(staged.file(name), cage.SparseFile)
			default:
				var data []byte
				if data, err = in.Bytes(maxPackagedFile); err == nil {
					err = writeStaged(staged.file(name), data)
				}
			}
		}
		if err != nil {
			return nil, err
		}
	}
	diskBytes, err := s.prepareImportedVM(ctx, staged.vm())
	if err != nil {
		return nil, err
	}
	return staged, s.adaptSettings(staged, in.Header.GOOS, diskBytes)
}

func writeStaged(path string, data []byte) error {
	if err := host.EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	return host.CreatePrivateFile(path, data)
}

// adaptSettings checks the unpacked settings like ones entered here, and
// takes from this computer what the package must not decide.
func (s *Server) adaptSettings(staged *stagedEnvironment, goos string, diskBytes int64) error {
	invalid := func(err error) error { return fmt.Errorf("导出包中的设置无效：%w", err) }
	configPath := staged.file("profile/config.json")
	cfg, err := cage.Load(configPath)
	if err != nil {
		return invalid(err)
	}
	prefs, err := readPreferences(staged.file("profile/workbench.json"))
	if err != nil {
		return invalid(err)
	}
	// The checks run without the values of this computer, which they could
	// refuse for a reason that has nothing to do with the package.
	s.mu.Lock()
	current := s.preferences
	s.mu.Unlock()
	if goos != runtime.GOOS {
		// The shortcuts follow the keyboard of the computer.
		prefs.Keyboard = current.Keyboard
	}
	cfg, prefs, err = proposedSettings(settingsView(cfg, keepHostPreferences(prefs, Preferences{})), cfg, s.profile)
	if err != nil {
		return invalid(err)
	}
	if err := errors.Join(writePrivate(configPath, cfg), cage.SaveDNSOptions(configPath, cfg.DNS), writePrivate(staged.file("profile/workbench.json"), keepHostPreferences(prefs, current))); err != nil {
		return err
	}

	if data, err := os.ReadFile(staged.file("profile/proxy/sources.json")); err == nil {
		nodes, dropped, err := managedproxy.Transferred(data)
		if err != nil {
			return invalid(err)
		}
		nodes.GuestDNS, nodes.BootstrapDNS = cfg.DNSEndpoints(), cfg.BootstrapEndpoints()
		if err := nodes.Save(staged.settings); err != nil {
			return err
		}
		staged.droppedNodes = dropped
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	staged.checkNode(cfg)

	profile, err := guestprofile.Load(staged.settings)
	if err != nil {
		return invalid(err)
	}
	if profile != nil && profile.GPUBackend == "virgl" && (runtime.GOOS != "linux" || checkVirGLHost() != nil) {
		profile.GPUBackend = "default"
		if err := guestprofile.Replace(staged.settings, profile); err != nil {
			return err
		}
	}

	// Memory and CPUs are for this computer; the disk is as large as it is.
	limits, err := cage.LoadResourceAllocation(s.configPath)
	if err == nil && !limits.Automatic && limits.DiskGiB != 0 {
		limits.DiskGiB = int((diskBytes + 1<<30 - 1) >> 30)
		if err := writePrivate(staged.file("profile/resource-limits.json"), limits); err != nil {
			return err
		}
	}
	// First-run setup goes on with the checks that follow an installation.
	setup, err := s.initializationState()
	if err != nil {
		return err
	}
	if setup.Required {
		return writePrivate(staged.file("profile/initialization.json"), initializationRecord{Version: 1, Started: true, Imported: true})
	}
	return nil
}

func (staged *stagedEnvironment) checkNode(cfg cage.Config) {
	_, err := managedproxy.Applied(staged.settings, cfg.ProxyURL, cfg.ProxyRevision)
	staged.needsNode = err != nil
}

// readPreferences reads the saved preferences at path. A profile without the
// language setting is from before it existed, and used manual ones.
func readPreferences(path string) (Preferences, error) {
	p := Preferences{Keyboard: defaultKeyboard(), AutoTimezone: true, ProjectFileCache: true}
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &p)
	}
	return p, err
}

// keepHostPreferences is p with the settings that let the environment, or a
// phone, reach into this computer as they are in current.
func keepHostPreferences(p, current Preferences) Preferences {
	p.HostTools, p.HostPluginsOff, p.MobileRelay = current.HostTools, current.HostPluginsOff, current.MobileRelay
	p.Workspace, p.EgressInterface, p.TransferAllowUnclean = current.Workspace, current.EgressInterface, current.TransferAllowUnclean
	return p
}

// takeEnvironment exchanges the current environment for the staged one and
// starts it. An imported environment that does not start is exchanged back.
func (s *Server) takeEnvironment(staged *stagedEnvironment, accountPassword string) error {
	running := s.vmRunning()
	if err := s.hookStopEnv(); err != nil {
		staged.remove()
		return fmt.Errorf("停止当前环境失败，未做任何改动：%w", err)
	}
	s.setMessage("正在切换环境…")
	j, previousKey, err := s.exchangeStaged(staged, accountPassword)
	defer clear(previousKey)
	if err != nil {
		if exists(s.switchPath()) {
			return s.failStorageRecovery(err)
		}
		staged.remove()
		if running && s.operationContext().Err() == nil {
			err = errors.Join(err, s.startExchanged(false))
		}
		return err
	}
	s.reloadEnvironment()
	result := environmentPackageResult{Kind: j.kind(), KeyChanged: j.keyChanged(), DroppedNodes: staged.droppedNodes, NeedsNode: staged.needsNode}
	commit := func() error {
		id, err := s.commitSwitch(j)
		result.ArchiveID = id
		s.packages.finish(result)
		if staged.trustedLogin {
			s.renewTrustedLogin(accountPassword)
		}
		return err
	}
	setup, err := s.initializationState()
	start := err == nil && !setup.Required && !staged.needsNode && j.NewInstance
	// Only the start shows whether an imported environment works here. One
	// that was in use here before is kept either way.
	trial := start && j.HadInstance && staged.source == ""
	if !trial {
		if err := errors.Join(err, commit()); err != nil || !start {
			return err
		}
	}
	if !running {
		// Stopping an environment pauses its network until it is started again.
		// A pause of a running one is the user's and stays. If the release
		// cannot be saved, the state of the network says so.
		_ = s.resumeNetworkIntentAt(s.jobs.execution().pauseVersion)
	}
	err = s.startExchanged(true)
	if !trial {
		return err
	}
	var offline networkCheckError
	if err != nil && !errors.As(err, &offline) && s.operationContext().Err() == nil {
		return s.exchangeBack(j, previousKey, running, err, commit)
	}
	return errors.Join(err, commit())
}

func (s *Server) startExchanged(syncTimezone bool) error {
	if err := s.prepareEnvironment(); err != nil {
		return err
	}
	return s.hookStartEnv(syncTimezone)
}

// exchangeStaged puts the staged environment in place of the stopped one. It
// also returns the data key the account had.
func (s *Server) exchangeStaged(staged *stagedEnvironment, accountPassword string) (j *environmentSwitch, previousKey []byte, err error) {
	if err := stopProxyCore(s.profile); err != nil {
		return nil, nil, err
	}
	// The port of the nodes may be in use on this computer.
	if nodes, err := managedproxy.Load(staged.settings); err == nil && !nodes.AutoPort && !portFree(nodes.Port) {
		nodes.AutoPort = true
		if err := nodes.Save(staged.settings); err != nil {
			return nil, nil, err
		}
	}
	lock, _, err := s.lockEnvironmentStorage()
	if err != nil {
		return nil, nil, err
	}
	defer lock.Close()
	unlock, err := s.lockEnvironmentFiles()
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	previousKey = slices.Clone(s.account.key)
	if err := s.stageAccountLocked(staged, accountPassword); err != nil {
		return nil, previousKey, err
	}
	j, err = s.planSwitch(staged.id, staged.source)
	if err == nil {
		err = s.switchEnvironment(j, accountKeyID(previousKey))
	}
	if err != nil {
		return nil, previousKey, err
	}
	if err = s.adoptEnvironmentLocked(staged.key); err != nil {
		err = errors.Join(err, s.undoSwitch(j))
	}
	return j, previousKey, err
}

// exchangeBack returns to the environment that was replaced, because the new
// one did not start.
func (s *Server) exchangeBack(j *environmentSwitch, key []byte, start bool, cause error, commit func() error) error {
	s.setMessage("新环境未能启动，正在换回原来的环境…")
	err := s.hookStopEnv()
	if err == nil {
		err = stopProxyCore(s.profile)
	}
	var lock *os.File
	if err == nil {
		lock, _, err = s.lockEnvironmentStorage()
	}
	if err != nil {
		// Both environments are complete. Leave the choice to the user.
		return errors.Join(fmt.Errorf("新环境未能启动，也无法自动换回。原来的环境已保留，可在「旧环境归档与恢复」中恢复：%w", cause), err, commit())
	}
	unlock, err := s.lockEnvironmentFiles()
	if err == nil {
		if err = s.undoSwitch(j); err == nil {
			err = s.adoptEnvironmentLocked(key)
		}
		unlock()
	}
	lock.Close()
	if err != nil {
		return errors.Join(cause, s.failStorageRecovery(err))
	}
	s.reloadEnvironment()
	err = fmt.Errorf("新环境未能启动，已换回原来的环境：%w", cause)
	if start {
		err = errors.Join(err, s.startExchanged(false))
	}
	return err
}

func portFree(port int) bool {
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	return l.Close() == nil
}

// stageAccountLocked seals the data key of the staged environment for the
// account of this computer. The caller holds the locks of the files.
func (s *Server) stageAccountLocked(staged *stagedEnvironment, password string) error {
	a := s.account
	if len(a.key) != 32 {
		return errors.New("Cage 已锁定，请解锁后重新操作")
	}
	account, secrets := staged.file("profile/account.json"), staged.file("profile/"+pluginSecretsFile)
	if len(staged.key) != 32 || hmac.Equal(staged.key, a.key) {
		return errors.Join(removeWhenFree(account), removeWhenFree(secrets))
	}
	if staged.source == "" {
		staged.trustedLogin = a.record.TrustedUnlock != nil
		current, err := a.transferKeyLocked(password)
		if err != nil {
			return fmt.Errorf("Cage 账户已改变，请重新导入：%w", err)
		}
		clear(current)
		record, err := a.adoptedRecordLocked(password, staged.key)
		if err != nil {
			return err
		}
		if err := writePrivate(account, record); err != nil {
			return err
		}
	}
	// The secrets of host plugins stay, sealed with the key that comes.
	values, err := openPluginSecrets(filepath.Join(s.profile, pluginSecretsFile), a.key)
	if err != nil {
		diagnostics.Log("warn", "environment-package", "plugin secrets not carried over: "+err.Error())
		return nil
	}
	if len(values) == 0 {
		return removeWhenFree(secrets)
	}
	sealed, err := sealPluginSecrets(values, staged.key)
	if err != nil {
		return err
	}
	return writePrivate(secrets, sealed)
}

// lockEnvironmentFiles takes the locks of all files an exchange replaces.
// Other code takes some of them in an order of its own, so none is waited for
// while others are held.
func (s *Server) lockEnvironmentFiles() (unlock func(), err error) {
	locks := []*sync.Mutex{&s.pluginSettingsMu, &s.account.mu, &s.claudeAccounts.mu, &s.mobileCLI.mu, &s.favorites().mu, &s.usage().mu, &s.guestThemeMu}
	release := func(locks []*sync.Mutex) {
		for _, lock := range slices.Backward(locks) {
			lock.Unlock()
		}
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		held := 0
		for held < len(locks) && locks[held].TryLock() {
			held++
		}
		if held == len(locks) {
			return func() { release(locks) }, nil
		}
		release(locks[:held])
		if time.Now().After(deadline) {
			return nil, errors.New("其他操作正在读写账户或会话，请稍后重试")
		}
	}
}

// adoptEnvironmentLocked takes over the files of an exchange. key is the data
// key of the account that came with them; without it Cage is locked. The
// caller holds the locks of the files.
func (s *Server) adoptEnvironmentLocked(key []byte) error {
	loaded, err := loadLocalAccount(s.profile)
	if err != nil {
		return err
	}
	a := s.account
	if a.record == nil || loaded.record == nil || !bytes.Equal(a.record.SealedKey, loaded.record.SealedKey) {
		a.record = loaded.record
		a.setKey(slices.Clone(key))
		a.nextAttempt = time.Time{}
	}
	m := &s.claudeAccounts
	clear(m.recent)
	clear(m.attempted)
	clear(m.notices)
	m.lastPick, m.noticesKey, m.noticesAt = "", "", time.Time{}
	m.defaultChecked, m.defaultReading, m.defaultError = time.Time{}, claudeGuestSnapshot{}, nil
	m.loginNotice, m.loginAccount, m.replacement, m.recoveredDraft, m.recoveredOwner = "", "", nil, "", ""
	c := &s.mobileCLI
	c.active, c.catalog, c.running, c.desktop, c.generation = nil, nil, nil, nil, ""
	return nil
}

// reloadEnvironment replaces what else Cage remembers of the environment.
func (s *Server) reloadEnvironment() {
	prefs, err := readPreferences(filepath.Join(s.profile, "workbench.json"))
	s.mu.Lock()
	if err == nil {
		s.preferences = prefs
	}
	s.location, s.lastSettingsProbe, s.locations = nil, nil, nil
	s.locationError, s.exitProbeError = "", ""
	s.safety.Report, s.safety.ExitIP, s.safety.VerifiedAt = nil, "", time.Time{}
	s.recovery = networkRecovery{}
	s.mu.Unlock()
	s.conversationMu.Lock()
	s.conversationDiscovered, s.conversationViews = conversationDiscovery{}, nil
	s.conversationMu.Unlock()
	s.invalidateConversationDiscovery()
	s.desktopStatus.invalidate()
	s.desktopCatalogRevision.Add(1)
}

// renewTrustedLogin lets this system user in without a password again, as
// before the data key changed.
func (s *Server) renewTrustedLogin(password string) {
	devices, err := trustedDevicesDir()
	if err == nil {
		err = s.account.trustedLogin("enable", password, devices)
	}
	if err != nil {
		diagnostics.Log("warn", "environment-package", "quick login not renewed: "+err.Error())
	}
}

// settleSwitch completes or undoes an exchange that could not be ended when
// it was made.
func (s *Server) settleSwitch() error {
	if !exists(s.switchPath()) {
		return nil
	}
	unlock, err := s.lockEnvironmentFiles()
	if err != nil {
		return err
	}
	undone, err := s.recoverSwitch()
	if undone {
		err = s.adoptEnvironmentLocked(nil)
	}
	unlock()
	if undone {
		s.reloadEnvironment()
	}
	return err
}

// recallImport is for a start of Cage in the middle of the first run. What the
// import before it left to do is told at the end of the first run.
func (s *Server) recallImport() {
	setup, err := s.initializationState()
	if err != nil || !setup.Imported || s.packages.result != nil {
		return
	}
	s.packages.finish(environmentPackageResult{Kind: "import", KeyChanged: !s.account.view().RecoveryReady})
}

// archivedAccountKey opens the data key of the environment in an import
// archive. It is nil when this account already uses it.
func (s *Server) archivedAccountKey(manifest deviceResetArchive, password string) ([]byte, error) {
	a := s.account
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.key) != 32 {
		return nil, errors.New("请先解锁 Cage")
	}
	if manifest.KeyID == accountKeyID(a.key) {
		return nil, nil
	}
	if time.Now().Before(a.nextAttempt) {
		return nil, errors.New("请稍后再试")
	}
	var record accountRecord
	data, err := os.ReadFile(archivedFile(s.archiveDir(manifest.ID), "profile/account.json"))
	if err != nil || json.Unmarshal(data, &record) != nil || len(record.Salt) != 16 || len(record.Nonce) != 12 {
		return nil, errors.New("旧环境归档缺少账户资料，无法恢复")
	}
	key, err := openAccountKey(&record, password)
	if err != nil || accountKeyID(key) != manifest.KeyID {
		a.nextAttempt = time.Now().Add(time.Second)
		return nil, errors.New("密码不正确。旧环境使用导入前的 Cage 账户密码")
	}
	return key, nil
}

// restoreImportArchive exchanges the current environment for the one that an
// import replaced.
func (s *Server) restoreImportArchive(manifest deviceResetArchive, key []byte) error {
	defer clear(key)
	if err := s.settleSwitch(); err != nil {
		return err
	}
	if err := s.packageBlocked(); err != nil {
		return err
	}
	id, err := randomArchiveID()
	if err != nil {
		return err
	}
	staged := &stagedEnvironment{environmentStaging: s.stagingFor(id), id: id, source: manifest.ID, key: key}
	if err := s.stageArchive(staged, manifest); err != nil {
		staged.remove()
		return fmt.Errorf("读取旧环境归档失败，未做任何改动：%w", err)
	}
	return s.takeEnvironment(staged, "")
}

func (s *Server) stageArchive(staged *stagedEnvironment, manifest deviceResetArchive) error {
	if err := staged.create(); err != nil {
		return err
	}
	for _, name := range manifest.Files {
		if !switchedName(name) {
			return errors.New("旧环境归档元数据无效")
		}
		to := staged.file(name)
		if err := host.EnsurePrivateDir(filepath.Dir(to)); err != nil {
			return err
		}
		if err := copyPrivateFileSynced(archivedFile(s.archiveDir(manifest.ID), name), to); err != nil {
			return err
		}
	}
	path := staged.file("profile/workbench.json")
	prefs, err := readPreferences(path)
	if err == nil {
		s.mu.Lock()
		prefs = keepHostPreferences(prefs, s.preferences)
		s.mu.Unlock()
		err = writePrivate(path, prefs)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return err
	}
	if cfg, err := cage.Load(staged.file("profile/config.json")); err == nil {
		staged.checkNode(cfg)
	} else {
		staged.needsNode = true
	}
	return nil
}
