package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/envpackage"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/storagepath"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

func (s *Server) exportEnvironmentPackage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path            string `json:"path"`
		Password        string `json:"password"`
		AccountPassword string `json:"account_password"`
		Overwrite       bool   `json:"overwrite"`
	}
	if !s.packageAccess(w, r) || !readJSON(w, r, &in) {
		return
	}
	target, err := s.exportTarget(in.Path)
	if err == nil {
		err = validAccountPassword(in.Password)
	}
	if err == nil {
		err = s.exportable(r.Context(), target)
	}
	if err != nil {
		requestError(w, err)
		return
	}
	if _, err := os.Lstat(target); err == nil && !in.Overwrite {
		http.Error(w, "该文件已存在，请换一个文件名", http.StatusConflict)
		return
	}
	key, err := s.account.transferKey(in.AccountPassword)
	if err != nil {
		requestError(w, err)
		return
	}
	s.launchRequest(w, r, environmentExportJob, func() error {
		defer clear(key)
		return s.exportEnvironment(target, in.Password, key)
	})
}

// exportTarget checks where the package should go and completes its name.
func (s *Server) exportTarget(path string) (string, error) {
	path = strings.TrimSpace(path)
	if !filepath.IsAbs(path) {
		return "", errPackagePath
	}
	path = filepath.Clean(path)
	if !strings.EqualFold(filepath.Ext(path), envpackage.Extension) {
		path += envpackage.Extension
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || !info.IsDir() {
		return "", errors.New("保存位置不存在，请先选择一个已有的文件夹")
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return "", errors.New("这个位置不能保存文件，请换一个文件名")
	}
	// A package inside the environment's own folders would go with them.
	folder, err := storagepath.Physical(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	for _, own := range []string{s.profile, filepath.Join(s.profile, "state")} {
		if own, err := storagepath.Physical(own); err == nil && storagepath.Contains(own, folder) {
			return "", errors.New("请把导出包保存到 Cage 数据目录以外的位置")
		}
	}
	return path, nil
}

// exportable refuses an environment that cannot be packaged and a drive that
// cannot take the package, before the environment is stopped for it.
func (s *Server) exportable(ctx context.Context, target string) error {
	if err := s.packageBlocked(); err != nil {
		return err
	}
	if !limaInstanceReady(s.instanceDir()) {
		return errNothingToExport
	}
	location, err := cage.GetStorageLocation(s.profile)
	if err != nil {
		return err
	}
	if _, _, err := s.exportedVM(ctx, location); err != nil {
		return err
	}
	usage, err := cage.DiskImageUsage(s.instanceDir())
	if err != nil {
		return errors.New("无法读取虚拟磁盘")
	}
	size, err := envpackage.Estimate(usage.Path)
	if err != nil {
		return fmt.Errorf("无法读取虚拟磁盘：%w", err)
	}
	folder := filepath.Dir(target)
	if size >= 4<<30 && host.SmallFilesOnly(folder) {
		return errors.New("所选磁盘是 FAT32 格式，存不下超过 4 GB 的文件，请换一个磁盘")
	}
	if free, ok := host.FreeGiB(folder); ok && int64(free) < (size+1<<30-1)>>30 {
		return fmt.Errorf("导出包约 %.1f GiB，所选磁盘只有 %d GiB 可用空间", float64(size)/(1<<30), free)
	}
	return nil
}

func (s *Server) exportEnvironment(target, password string, key []byte) error {
	ctx, end := s.packages.begin(s.operationContext())
	defer end()
	if err := s.packageBlocked(); err != nil {
		return err
	}
	running := s.vmRunning()
	if err := s.hookStopEnv(); err != nil {
		return err
	}
	partial := target + ".partial"
	summary, err := s.writeEnvironmentPackage(ctx, partial, password, key)
	var startErr error
	if running && s.operationContext().Err() == nil {
		startErr = s.hookStartEnv(false)
	}
	if err == nil {
		err = s.publishPackage(ctx, partial, target, password, summary)
	}
	if err != nil {
		if startErr != nil && errors.Is(err, context.Canceled) {
			return startErr
		}
		return errors.Join(err, startErr)
	}
	s.packages.finish(environmentPackageResult{Kind: "export", Path: target, Bytes: summary.Bytes})
	return startErr
}

// writeEnvironmentPackage writes the stopped environment to path. Nothing is
// left there when it fails.
func (s *Server) writeEnvironmentPackage(ctx context.Context, path, password string, key []byte) (envpackage.Summary, error) {
	lock, location, err := s.lockEnvironmentStorage()
	if err != nil {
		return envpackage.Summary{}, err
	}
	defer lock.Close()
	header, vmFiles, err := s.exportedVM(ctx, location)
	if err != nil {
		return envpackage.Summary{}, err
	}
	names, err := s.environmentFiles()
	if err != nil {
		return envpackage.Summary{}, err
	}
	instance := cage.InstanceName(s.profile, s.environmentDir())
	for kind := range packagedMarkers {
		names = append(names, "markers/"+kind)
	}
	files := []envpackage.File{{Name: packagedAccountKey, Data: key}}
	for _, name := range names {
		data, err := readPackaged(s.environmentFile(instance, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return envpackage.Summary{}, fmt.Errorf("无法读取 %s：%w", name, err)
		}
		files = append(files, envpackage.File{Name: name, Data: data})
	}
	files = append(files, vmFiles...)
	for _, file := range files {
		header.RequiredBytes += int64(len(file.Data))
	}
	header.CageVersion = version.Version
	// Left by an export that was interrupted.
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		if err := os.Remove(path); err != nil {
			return envpackage.Summary{}, err
		}
	}
	summary, err := envpackage.Write(ctx, path, password, header, files, s.packageProgress("正在写入导出包"))
	if errors.Is(err, os.ErrPermission) {
		err = errors.New("没有写入所选位置的权限，请换一个文件夹")
	}
	return summary, err
}

func readPackaged(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxPackagedFile {
		return nil, errors.New("文件过大")
	}
	return os.ReadFile(path)
}

// publishPackage gives the package its name once all of it has been read
// back from the drive.
func (s *Server) publishPackage(ctx context.Context, partial, target, password string, summary envpackage.Summary) error {
	stop := s.renewNetwork(ctx)
	err := envpackage.Verify(ctx, partial, password, summary, s.packageProgress("正在校验导出包"))
	stop()
	if err == nil {
		err = renameWhenFree(partial, target)
	}
	if err != nil {
		_ = os.Remove(partial)
	}
	return err
}

// whenFree repeats an operation on a file that another program on Windows,
// such as a virus scanner, may have open for a moment.
func whenFree(change func() error) error {
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if err := change(); err == nil || !fileBusy(err) || time.Now().After(deadline) {
			return err
		}
	}
}

func renameWhenFree(from, to string) error {
	return whenFree(func() error { return renameForDeviceReset(from, to) })
}

// removeWhenFree removes path if it is there.
func removeWhenFree(path string) error {
	err := whenFree(func() error { return os.Remove(path) })
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func fileBusy(err error) bool {
	const accessDenied, sharingViolation, lockViolation = syscall.Errno(5), syscall.Errno(32), syscall.Errno(33)
	return runtime.GOOS == "windows" && (errors.Is(err, accessDenied) || errors.Is(err, sharingViolation) || errors.Is(err, lockViolation))
}
