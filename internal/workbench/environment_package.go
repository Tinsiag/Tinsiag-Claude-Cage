package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/desktopclient"
	"github.com/Lee-xeo/Claude-Cage/internal/envpackage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestos"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/state"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

// The environment travels to another computer as one encrypted file: the
// virtual disk, and the settings, nodes, accounts and passwords that belong
// to it. What lets the environment reach into the computer it runs on is not
// packaged. Projects, tool permissions, host plugins and the network card
// stay those of each computer.

const (
	environmentExportJob = "environment-export"
	environmentImportJob = "environment-import"

	// maxPackagedFile bounds every packaged file but the virtual disk.
	maxPackagedFile = 64 << 20
)

// packagedProfile are the files of the profile that a package holds, besides
// the folders in packagedFolders. Its config.json is the configuration file,
// whatever that is called here.
var packagedProfile = []string{
	"config.json", "dns.json", "workbench.json", "guest-profile.json", "proxy/sources.json",
	"appearance.json", "guest-theme.json", "favorites.json",
	"claude-accounts.json", "host-cli-account.json", "password-vault.json", "token-usage.json",
}

var packagedFolders = []string{"mobile-cli-sessions", "companion"}

// packagedMarkers are the records Cage keeps of a VM next to it.
var packagedMarkers = map[string]string{
	"version": state.VersionOf, "built-by": state.BuiltByOf, "sshfs": state.SSHFSOf, "term": state.TermOf,
}

// packagedVM are the files of the VM itself.
var packagedVM = []string{"lima.yaml", "lima-version", "vz-identifier", "vz-efi", "disk"}

const packagedAccountKey = "secret/account-key"

var packagedFolderFile = regexp.MustCompile(`^profile/(mobile-cli-sessions/[0-9a-f-]{36}\.json|companion/settings\.json|companion/pets/[^/]+/.+)$`)

// packagedName reports whether a package may hold name.
func packagedName(name string) bool {
	folder, rel, _ := strings.Cut(name, "/")
	switch folder {
	case "vm":
		return slices.Contains(packagedVM, rel)
	case "markers":
		return packagedMarkers[rel] != ""
	case "profile":
		return slices.Contains(packagedProfile, rel) || envpackage.ValidName(name) && packagedFolderFile.MatchString(name)
	}
	return name == packagedAccountKey
}

// environmentPackages outlives the request that starts an export or import.
type environmentPackages struct {
	mu     sync.Mutex
	cancel context.CancelFunc // ends the running one, while that is possible
	result *environmentPackageResult

	// online says that the environment keeps running meanwhile, so that its
	// network lease must be renewed. Guarded by Server.mu.
	online bool
}

// environmentPackageResult is what the last export, import or restore did. A
// finished job only says that it is done, and the page is loaded anew after
// an import.
type environmentPackageResult struct {
	Kind         string `json:"kind"` // export, import, restore, or recovered after an interruption
	Path         string `json:"path,omitempty"`
	Bytes        int64  `json:"bytes,omitempty"`
	ArchiveID    string `json:"archive_id,omitempty"`
	KeyChanged   bool   `json:"key_changed,omitempty"`
	DroppedNodes int    `json:"dropped_nodes,omitempty"`
	NeedsNode    bool   `json:"needs_node,omitempty"`
	// CompletedAt lets a page tell whether it was loaded before or after, in
	// milliseconds as an import is followed by a reload within the second.
	CompletedAt int64 `json:"completed_at_ms"`
}

// begin lets the running job be cancelled without ending it: it still removes
// what it wrote and starts the environment again.
func (p *environmentPackages) begin(job context.Context) (ctx context.Context, end func()) {
	ctx, cancel := context.WithCancel(job)
	p.mu.Lock()
	p.cancel, p.result = cancel, nil
	p.mu.Unlock()
	return ctx, func() {
		_ = p.seal(ctx)
		cancel()
	}
}

// seal ends the time in which the job can be cancelled, and reports whether
// it was.
func (p *environmentPackages) seal(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cancel = nil
	return ctx.Err()
}

func (p *environmentPackages) finish(result environmentPackageResult) {
	result.CompletedAt = time.Now().UnixMilli()
	p.mu.Lock()
	p.result = &result
	p.mu.Unlock()
}

func (s *Server) registerEnvironmentPackage(mux *desktopclient.DiscoverableMux) {
	mux.HandleFunc("GET /api/environment/package", s.environmentPackageStatus)
	mux.HandleFunc("GET /api/environment/package/estimate", s.estimateEnvironmentPackage)
	mux.HandleFunc("POST /api/environment/package/inspect", s.inspectEnvironmentPackage)
	mux.HandleFunc("POST /api/environment/package/export", s.exportEnvironmentPackage)
	mux.HandleFunc("POST /api/environment/package/import", s.importEnvironmentPackage)
	mux.HandleFunc("POST /api/environment/package/cancel", s.cancelEnvironmentPackage)
}

// packageAccess admits only the Cage window on this computer. A package holds
// every login of the environment, and an import replaces all of them.
func (s *Server) packageAccess(w http.ResponseWriter, r *http.Request) bool {
	if !s.hasTrustedView(r) || desktopclient.RequestInitiator(r) == desktopclient.JobInitiatorAgent {
		http.Error(w, "请在本机 Cage 窗口导出或导入环境", http.StatusForbidden)
		return false
	}
	return true
}

type environmentPackageView struct {
	Supported bool `json:"supported"`
	// Why an export or an import cannot start now; empty when it can.
	ExportBlocked string `json:"export_blocked,omitempty"`
	ImportBlocked string `json:"import_blocked,omitempty"`
	Running       bool   `json:"running"`
	// Replaces says that an import replaces an environment or its data.
	Replaces    bool                      `json:"replaces"`
	DefaultName string                    `json:"default_name"`
	Cancelable  bool                      `json:"cancelable"`
	Result      *environmentPackageResult `json:"result,omitempty"`
}

func (s *Server) environmentPackageStatus(w http.ResponseWriter, r *http.Request) {
	if !s.packageAccess(w, r) {
		return
	}
	if !s.localVMStorage() {
		jsonReply(w, environmentPackageView{})
		return
	}
	view := environmentPackageView{Supported: true, Running: s.vmRunning(), Replaces: s.replaceableEnvironment(), DefaultName: "Cage-" + time.Now().Format("2006-01-02") + envpackage.Extension}
	if err := s.packageBlocked(); err != nil {
		view.ExportBlocked, view.ImportBlocked = err.Error(), err.Error()
	} else if !limaInstanceReady(s.instanceDir()) {
		view.ExportBlocked = errNothingToExport.Error()
	}
	p := &s.packages
	p.mu.Lock()
	view.Cancelable, view.Result = p.cancel != nil, p.result
	p.mu.Unlock()
	jsonReply(w, view)
}

// estimateEnvironmentPackage tells how large an export will be. It samples
// the virtual disk, which the status, read again and again, does not wait for.
func (s *Server) estimateEnvironmentPackage(w http.ResponseWriter, r *http.Request) {
	if !s.packageAccess(w, r) {
		return
	}
	usage, err := cage.DiskImageUsage(s.instanceDir())
	if err != nil {
		http.Error(w, errNothingToExport.Error(), http.StatusConflict)
		return
	}
	size, err := envpackage.Estimate(usage.Path)
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]int64{"disk_bytes": usage.HostAllocatedBytes, "package_bytes": size})
}

func (s *Server) cancelEnvironmentPackage(w http.ResponseWriter, r *http.Request) {
	if !s.packageAccess(w, r) {
		return
	}
	p := &s.packages
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancel == nil {
		http.Error(w, "现在不能取消，请等待当前步骤完成", http.StatusConflict)
		return
	}
	p.cancel()
	jsonReply(w, map[string]string{"status": "ok"})
}

var (
	errNothingToExport = errors.New("这台电脑上还没有可以导出的 Linux 环境")
	errPackagePath     = errors.New("请填写导出包的完整路径")
)

// packageBlocked reports what has to be finished before the environment can
// be exported or replaced.
func (s *Server) packageBlocked() error {
	if !s.localVMStorage() {
		return errors.New("只有本机虚拟机环境支持导出与导入")
	}
	if err := s.requireStorageReady(); err != nil {
		return err
	}
	if s.account.view().TrustedLocal {
		return errNoAccountPassword
	}
	if s.hostnameChangePending() {
		return errors.New("请先恢复上次中断的主机名修改，再导出或导入环境")
	}
	if system := s.abandonedEnvironmentSystem(); system != "" {
		return errors.New(abandonedGuestMessage(system))
	}
	pending, err := guestos.LoadInstallation(s.profile)
	if err == nil && pending != nil {
		err = errors.New("请先完成或取消正在进行的系统安装，再导出或导入环境")
	}
	if err == nil {
		_, err = s.installedLinuxSystem()
	}
	return err
}

// replaceableEnvironment reports whether an import would replace anything the
// user could miss: a VM, nodes, logins or saved passwords.
func (s *Server) replaceableEnvironment() bool {
	nodes, err := managedproxy.Load(s.profile)
	return err != nil || nodes.Count() > 0 || exists(s.instanceDir()) ||
		exists(filepath.Join(s.profile, "claude-accounts.json")) || exists(filepath.Join(s.profile, "password-vault.json"))
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// environmentFile is where a file with this name in a package is while the
// environment is in use. instance names the VM its markers belong to.
func (s *Server) environmentFile(instance, name string) string {
	folder, rel, _ := strings.Cut(name, "/")
	switch {
	case folder == "markers":
		return filepath.Join(s.profile, "state", packagedMarkers[rel]+instance)
	case rel == "config.json":
		return s.configPath
	}
	return filepath.Join(s.profile, filepath.FromSlash(rel))
}

// environmentFiles names the packaged files of the profile that exist.
func (s *Server) environmentFiles() ([]string, error) {
	var names []string
	for _, rel := range packagedProfile {
		name := "profile/" + rel
		if info, err := os.Stat(s.environmentFile("", name)); err == nil && info.Mode().IsRegular() {
			names = append(names, name)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	for _, folder := range packagedFolders {
		err := filepath.WalkDir(filepath.Join(s.profile, folder), func(path string, entry os.DirEntry, err error) error {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			rel, err := filepath.Rel(s.profile, path)
			// Anything else there, such as a file still being written, is not
			// part of the environment.
			if name := "profile/" + filepath.ToSlash(rel); err == nil && packagedName(name) {
				names = append(names, name)
			}
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return names, nil
}

// storageLockWait is how long commands that end with the environment they
// used, such as cage claude in a terminal, have to do so.
var storageLockWait = 15 * time.Second

func (s *Server) lockEnvironmentStorage() (*os.File, cage.StorageLocation, error) {
	for deadline := time.Now().Add(storageLockWait); ; time.Sleep(100 * time.Millisecond) {
		lock, location, err := cage.LockStorage(s.profile)
		if !errors.Is(err, cage.ErrStorageInUse) || time.Now().After(deadline) || s.operationContext().Err() != nil {
			return lock, location, err
		}
	}
}

// renewNetwork keeps the running environment online while a package is read
// or written. The returned function ends that.
func (s *Server) renewNetwork(ctx context.Context) func() {
	online := func(on bool) {
		s.mu.Lock()
		s.packages.online = on
		s.mu.Unlock()
	}
	online(true)
	stop := s.keepNetworkAliveDuringInstall(ctx)
	return func() {
		stop()
		online(false)
	}
}

func (s *Server) packageProgress(step string) envpackage.Progress {
	return func(done, total int64) {
		s.setMessage(fmt.Sprintf("%s · %.1f / %.1f GiB", step, float64(done)/(1<<30), float64(total)/(1<<30)))
	}
}

// importReserve is left free on the volume of the environment.
const importReserve = 2 << 30

// importProblem reports why a package with this header cannot be imported
// here now.
func (s *Server) importProblem(h envpackage.Header) error {
	if err := s.packageBlocked(); err != nil {
		return err
	}
	arch, vmType := nativePlatform()
	if !version.AtLeast(version.Version, h.CageVersion) {
		return fmt.Errorf("导出包由 Cage %s 创建，本机是 %s，请先更新本机的 Cage", h.CageVersion, version.Version)
	}
	if h.Arch != arch {
		names := map[string]string{"x86_64": "x64", "aarch64": "ARM64"}
		return fmt.Errorf("导出包来自 %s 处理器的电脑，不能在本机的 %s 处理器上使用", names[h.Arch], names[arch])
	}
	if h.VMType != vmType {
		return errors.New("导出包使用另一种虚拟机格式：Apple 芯片 Mac 的导出包只能在 Apple 芯片 Mac 上使用")
	}
	free, ok := host.FreeGiB(filepath.Join(s.profile, "state"))
	if need := (h.RequiredBytes + importReserve + 1<<30 - 1) >> 30; ok && int64(free) < need {
		return fmt.Errorf("导入需要约 %d GiB 可用空间，环境存储所在磁盘只有 %d GiB", need, free)
	}
	return nil
}

type inspectedPackage struct {
	CreatedAt     int64  `json:"created_at"`
	CageVersion   string `json:"cage_version"`
	System        string `json:"system"`
	PackageBytes  int64  `json:"package_bytes"`
	RequiredBytes int64  `json:"required_bytes"`
	// Problem says why the package cannot be imported here, if it cannot.
	Problem  string `json:"problem,omitempty"`
	Replaces bool   `json:"replaces"`
}

func (s *Server) inspectEnvironmentPackage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if !s.packageAccess(w, r) || !readJSON(w, r, &in) {
		return
	}
	header, size, err := inspectPackage(in.Path)
	if err != nil {
		requestError(w, err)
		return
	}
	view := inspectedPackage{CreatedAt: header.CreatedAt, CageVersion: header.CageVersion, System: header.GOOS, PackageBytes: size, RequiredBytes: header.RequiredBytes, Replaces: s.replaceableEnvironment()}
	if err := s.importProblem(header); err != nil {
		view.Problem = err.Error()
	}
	jsonReply(w, view)
}

func inspectPackage(path string) (envpackage.Header, int64, error) {
	if !filepath.IsAbs(path) {
		return envpackage.Header{}, 0, errPackagePath
	}
	header, size, err := envpackage.Inspect(path)
	return header, size, readablePackage(err)
}

// readablePackage replaces what the system says about a file the user named.
func readablePackage(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("找不到这个导出包，请检查文件位置")
	case errors.Is(err, os.ErrPermission):
		return errors.New("没有读取这个文件的权限")
	}
	return err
}
