//go:build !cage_cloud

package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/cli"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"
)

type diskRequest struct {
	Path     string `json:"path"`
	Password string `json:"password"`
}

// The archive is a conventional tar.gz encrypted with age. Exclude launch
// commands, host shares, SSH keys, the proxy directory and management logs.
func diskArchive(w io.Writer, password string, inst *vm.Instance, info vm.IdentityInfo, cfg cage.Config, accounts json.RawMessage) error {
	if inst.Status != vm.Stopped || inst.Orphaned || inst.ConfigErr != nil {
		return errors.New("请先停止当前环境再备份")
	}
	recipient, err := age.NewScryptRecipient(password)
	if err != nil {
		return err
	}
	encrypted, err := age.Encrypt(w, recipient)
	if err != nil {
		return err
	}
	compressed, err := gzip.NewWriterLevel(encrypted, gzip.BestSpeed)
	if err != nil {
		return err
	}
	archive := tar.NewWriter(compressed)
	manifest, err := json.Marshal(diskManifest{Version: 1, Arch: inst.Arch, Driver: inst.VMType, Hardware: info.Identity, Profile: cfg.GuestProfile, Country: cfg.ExitPolicy.CountryCode, TimeZone: cfg.Timezone, Locale: cfg.Locale, Language: cfg.BrowserLanguage, Accounts: accounts, DiskSize: inst.Disk})
	if err != nil {
		return err
	}
	if err = archive.WriteHeader(&tar.Header{Name: "device.json", Size: int64(len(manifest)), Mode: 0600}); err != nil {
		return err
	}
	if _, err = archive.Write(manifest); err != nil {
		return err
	}
	for _, name := range diskFiles {
		path := filepath.Join(inst.Dir, name)
		stat, err := os.Lstat(path)
		if name == filenames.Disk && (os.IsNotExist(err) || err == nil && stat.Mode()&os.ModeSymlink != 0) {
			legacy := filepath.Join(inst.Dir, filenames.DiffDiskLegacy)
			if err == nil {
				resolved, e := filepath.EvalSymlinks(path)
				expected, e2 := filepath.EvalSymlinks(inst.Dir)
				if e != nil || e2 != nil || resolved != filepath.Join(expected, filenames.DiffDiskLegacy) {
					return errors.New("磁盘链接不受支持")
				}
			}
			path = legacy
			stat, err = os.Lstat(path)
		}
		if os.IsNotExist(err) && name != filenames.Disk {
			continue
		}
		if err != nil || !stat.Mode().IsRegular() || name == filenames.Disk && stat.Size() == 0 {
			return errors.New("磁盘缺失或格式不受支持")
		}
		if err = archive.WriteHeader(&tar.Header{Name: name, Size: stat.Size(), Mode: 0600, Format: tar.FormatPAX}); err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, err = io.CopyN(archive, f, stat.Size())
		f.Close()
		if err != nil {
			return err
		}
	}
	return errors.Join(archive.Close(), compressed.Close(), encrypted.Close())
}

func offlineBackup(profile, state string, in io.Reader) error {
	var request diskRequest
	if json.NewDecoder(io.LimitReader(in, 16384)).Decode(&request) != nil || !filepath.IsAbs(request.Path) ||
		!strings.HasSuffix(request.Path, ".tar.gz.age") || len([]rune(request.Password)) < 10 {
		return errors.New("备份路径或密码无效")
	}
	if _, err := os.Lstat(request.Path); !os.IsNotExist(err) {
		return errors.New("请使用新的备份文件名")
	}
	name := cage.InstanceName(profile, cage.EnvironmentDir(profile))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unlock, err := cli.LockVM(ctx, state, name, io.Discard)
	if err != nil {
		return err
	}
	defer unlock()
	l, err := vm.NewLima(os.Getenv("AGENT_VM_LIMA_HOME"), state)
	if err != nil {
		return err
	}
	inst, err := l.Get(ctx, name)
	if err != nil {
		return err
	}
	if inst.Status != vm.Stopped {
		return errors.New("请先停止当前环境再备份")
	}
	info, err := l.CurrentIdentity(ctx, name)
	if err != nil {
		return err
	}
	cfg, err := cage.Load(filepath.Join(profile, "config.json"))
	if err != nil {
		return err
	}
	accounts, err := workbench.DiskAccounts(profile)
	if err != nil {
		return err
	}
	p := cfg.GuestProfile
	if info.Identity == nil || info.Identity.Validate() != nil || p == nil || p.Hostname != info.Identity.Hostname {
		return errors.New("设备信息不完整，无法备份")
	}
	f, err := os.CreateTemp(filepath.Dir(request.Path), ".disk-*.partial")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = diskArchive(f, request.Password, inst, info, cfg, accounts); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Link(f.Name(), request.Path)
}
