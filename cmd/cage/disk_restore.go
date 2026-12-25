//go:build !cage_cloud

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/cli"
	"github.com/Lee-xeo/Claude-Cage/internal/desktopclient"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
	"github.com/Lee-xeo/Claude-Cage/shared/guestidentity"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"
)

type diskManifest struct {
	Country  string                  `json:"country,omitempty"`
	TimeZone string                  `json:"timezone,omitempty"`
	Locale   string                  `json:"locale,omitempty"`
	Language string                  `json:"language,omitempty"`
	Version  int                     `json:"version"`
	Arch     string                  `json:"arch"`
	Driver   string                  `json:"driver"`
	Hardware *guestidentity.Identity `json:"hardware"`
	Profile  *guestprofile.Profile   `json:"profile"`
	Accounts json.RawMessage         `json:"accounts,omitempty"`
	DiskSize int64                   `json:"diskSize,omitempty"`
}

var diskFiles = []string{filenames.Disk, filenames.BaseDiskLegacy, filenames.VzIdentifier, filenames.VzEfi, filenames.Kernel, filenames.Initrd, filenames.KernelCmdline}
var invalidBackup = errors.New("磁盘备份无效、已损坏或密码错误")

// Authenticate through EOF, including the final age block after the tar
// end markers. Only ordinary files with known, flat names are ever written.
func extractDisk(src io.Reader, password, stage string) (diskManifest, error) {
	var m diskManifest
	id, err := age.NewScryptIdentity(password)
	if err != nil {
		return m, invalidBackup
	}
	id.SetMaxWorkFactor(20)
	raw, err := age.Decrypt(src, id)
	if err != nil {
		return m, invalidBackup
	}
	gz, err := gzip.NewReader(raw)
	if err != nil {
		return m, invalidBackup
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	h, err := tr.Next()
	if err != nil || h.Typeflag != tar.TypeReg || h.Name != "device.json" || h.Size > 8<<20 {
		return m, invalidBackup
	}
	data, err := io.ReadAll(tr)
	if err != nil || json.Unmarshal(data, &m) != nil || m.Version != 1 || m.Profile == nil || m.Profile.Validate() != nil || m.Hardware.Validate() != nil || m.Profile.Hostname != m.Hardware.Hostname || m.DiskSize < 0 || m.DiskSize > 16<<40 {
		return m, invalidBackup
	}
	seen := map[string]bool{}
	for {
		h, err = tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || h.Typeflag != tar.TypeReg || !slices.Contains(diskFiles, h.Name) || seen[h.Name] || h.Size > 16<<40 || h.Name == filenames.Disk && h.Size == 0 {
			return m, invalidBackup
		}
		seen[h.Name] = true
		f, err := os.OpenFile(filepath.Join(stage, h.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return m, err
		}
		err = copyArchiveFile(f, tr, h.Size)
		if e := errors.Join(err, f.Sync(), f.Close()); e != nil {
			return m, e
		}
	}
	if !seen[filenames.Disk] {
		return m, invalidBackup
	}
	if n, err := io.Copy(io.Discard, io.LimitReader(gz, 1)); n != 0 || err != nil {
		return m, invalidBackup
	}
	if n, err := io.Copy(io.Discard, io.LimitReader(raw, 1)); n != 0 || err != nil {
		return m, invalidBackup
	}
	return m, nil
}

// Keep unused space sparse when restoring a raw virtual disk. Truncate
// preserves the logical size even if the last block was entirely zero.
func copyArchiveFile(dst *os.File, src io.Reader, size int64) error {
	const block = 256 << 10
	var zeros [block]byte
	buf := make([]byte, block)
	for left := size; left > 0; {
		chunk := buf[:min(left, block)]
		if _, err := io.ReadFull(src, chunk); err != nil {
			return err
		}
		if bytes.Equal(chunk, zeros[:len(chunk)]) {
			if _, err := dst.Seek(int64(len(chunk)), io.SeekCurrent); err != nil {
				return err
			}
		} else if _, err := dst.Write(chunk); err != nil {
			return err
		}
		left -= int64(len(chunk))
	}
	return dst.Truncate(size)
}

// A portable QEMU disk must never resolve a backing file or external data
// file outside the restored directory, even if supplied by a third party.
func checkDiskLinks(path string, allowBase bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var header [80]byte
	n, err := f.ReadAt(header[:], 0)
	if n < 4 || string(header[:4]) != "QFI\xfb" {
		return nil
	}
	if err != nil {
		return invalidBackup
	}
	u := binary.BigEndian
	version := u.Uint32(header[4:])
	if version != 2 && version != 3 || version == 3 && u.Uint64(header[72:])&4 != 0 {
		return invalidBackup
	}
	offset, size := u.Uint64(header[8:]), u.Uint32(header[16:])
	if offset == 0 && size == 0 {
		return nil
	}
	if !allowBase || size != uint32(len(filenames.BaseDiskLegacy)) || offset > 1<<21 {
		return invalidBackup
	}
	buf := make([]byte, size)
	if _, err = f.ReadAt(buf, int64(offset)); err != nil || string(buf) != filenames.BaseDiskLegacy {
		return invalidBackup
	}
	return checkDiskLinks(filepath.Join(filepath.Dir(path), filenames.BaseDiskLegacy), false)
}

// Only accept an unpublished, freshly initialized profile. Recreate all
// launch settings from the installed template. Never import another host's
// mounts, launch scripts, proxy settings, or management keys.
func offlineRestore(profile, state string, in io.Reader) error {
	var req diskRequest
	if json.NewDecoder(io.LimitReader(in, 16384)).Decode(&req) != nil || !filepath.IsAbs(req.Path) || !strings.HasSuffix(req.Path, ".tar.gz.age") || req.Password == "" {
		return invalidBackup
	}
	name := cage.InstanceName(profile, cage.EnvironmentDir(profile))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unlock, err := cli.LockVM(ctx, state, name, io.Discard)
	if err != nil {
		return err
	}
	defer unlock()
	for _, path := range []string{filepath.Join(profile, guestprofile.Filename), filepath.Join(profile, "claude-accounts.json"), filepath.Join(profile, "import.json"), filepath.Join(state, "lima", name), filepath.Join(state, "lima", "base")} {
		if _, err = os.Lstat(path); !os.IsNotExist(err) {
			return errors.New("只能恢复到新的独立容器")
		}
	}
	src, err := os.Open(req.Path)
	if err != nil {
		return err
	}
	defer src.Close()
	stage, err := os.MkdirTemp(state, ".restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	m, err := extractDisk(src, req.Password, stage)
	if err != nil {
		return err
	}
	if err = checkDiskLinks(filepath.Join(stage, filenames.Disk), true); err != nil {
		return err
	}
	if m.TimeZone != "" {
		configPath := filepath.Join(profile, "config.json")
		cfg, err := cage.Load(configPath)
		if err != nil {
			return err
		}
		cfg.Timezone, cfg.Locale, cfg.BrowserLanguage = m.TimeZone, m.Locale, m.Language
		cfg.ExitPolicy = cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: m.Country}
		if cfg.Validate() != nil || cfg.ExitPolicy.Validate() != nil {
			return invalidBackup
		}
		if err = desktopclient.WritePrivate(configPath, cfg); err != nil {
			return err
		}
	}
	data, err := json.Marshal(m.Profile)
	if err != nil {
		return err
	}
	if err = host.CreatePrivateFile(filepath.Join(profile, guestprofile.Filename), data); err != nil {
		return err
	}
	if err = workbench.RestoreDiskAccounts(profile, m.Accounts); err != nil {
		return err
	}
	l, err := vm.NewLima(os.Getenv("AGENT_VM_LIMA_HOME"), state)
	if err != nil {
		return err
	}
	ctx, cancelBoot := context.WithTimeout(context.Background(), time.Minute)
	defer cancelBoot()
	none := []vm.Mount{}
	opts := vm.Settings{Mounts: &none, NoContainerd: true, DiskGiB: int((m.DiskSize + (1 << 30) - 1) >> 30)}
	if err = l.Create(ctx, name, "template:debian-13", opts, io.Discard); err != nil {
		return err
	}
	inst, err := l.Get(ctx, name)
	if err != nil {
		return err
	}
	if inst.Status != vm.Stopped || inst.Arch != m.Arch || inst.VMType != m.Driver {
		return errors.New("备份的处理器架构或虚拟化驱动与本机不匹配")
	}
	if _, _, err = l.RotateIdentity(ctx, name, m.Hardware); err != nil {
		return err
	}
	for _, file := range diskFiles {
		path := filepath.Join(stage, file)
		if _, err = os.Stat(path); os.IsNotExist(err) {
			continue
		}
		if err = os.Rename(path, filepath.Join(inst.Dir, file)); err != nil {
			return err
		}
	}
	inst, err = l.Get(ctx, name)
	if err != nil || inst.DiskFormat == "" || inst.DiskFromOtherDriver() || inst.ConfigErr != nil {
		return invalidBackup
	}
	info, err := l.CurrentIdentity(ctx, name)
	if err != nil || info.Identity == nil || *info.Identity != *m.Hardware {
		return invalidBackup
	}
	return nil
}
