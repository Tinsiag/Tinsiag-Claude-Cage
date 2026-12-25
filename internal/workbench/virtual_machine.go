//go:build !cage_cloud

package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/envpackage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/Lee-xeo/Claude-Cage/shared/guestidentity"
)

func workloadChildEnv() []string { return vm.ChildEnv() }
func workloadEnv() []string      { return vm.Environ() }
func checkVirGLHost() error      { return vm.CheckVirGLHost() }

// withEnvironmentLima runs fn with the Lima home and state directory that
// cmd/cage uses for this profile. With moved storage (the packaged Windows
// default CageData included) state is a directory junction: a plain
// profile/state/lima home makes Lima resolve it, and the VM looks missing.
func (s *Server) withEnvironmentLima(fn func(*vm.Lima) error) error {
	location, err := cage.GetStorageLocation(s.profile)
	if err != nil {
		return err
	}
	return s.withLimaAt(location, fn)
}

// withLimaAt is withEnvironmentLima for a caller that holds the storage lock.
func (s *Server) withLimaAt(location cage.StorageLocation, fn func(*vm.Lima) error) error {
	home, err := cage.ProfileLimaHome(s.profile, location.Custom)
	if err != nil {
		return err
	}
	state := filepath.Join(s.profile, "state")
	if location.Custom {
		state = filepath.Dir(home)
	}
	return vm.WithLimaAt(home, state, location.Custom, fn)
}

func nativePlatform() (arch, vmType string) { return vm.NativePlatform() }

// exportedVM describes the VM for a package. To package it, the caller holds
// the storage lock, which takes a stopped VM.
func (s *Server) exportedVM(ctx context.Context, location cage.StorageLocation) (header envpackage.Header, files []envpackage.File, err error) {
	var p vm.Portable
	err = s.withLimaAt(location, func(l *vm.Lima) error {
		p, err = l.Export(ctx, cage.InstanceName(s.profile, s.environmentDir()))
		return err
	})
	if err != nil {
		return header, nil, err
	}
	usage, err := cage.DiskImageUsage(p.Dir)
	if err != nil {
		return header, nil, err
	}
	files = append(files, envpackage.File{Name: "vm/lima.yaml", Data: p.Config})
	for _, name := range packagedVM {
		if name == "lima.yaml" || name == "disk" {
			continue
		}
		data, err := readPackaged(filepath.Join(p.Dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return header, nil, err
		}
		files = append(files, envpackage.File{Name: "vm/" + name, Data: data})
	}
	header = envpackage.Header{GOOS: runtime.GOOS, DiskFormat: p.DiskFormat, DiskBytes: p.DiskBytes, RequiredBytes: usage.HostAllocatedBytes}
	header.Arch, header.VMType = vm.NativePlatform()
	return header, append(files, envpackage.File{Name: "vm/disk", Path: p.Disk}), nil
}

// prepareImportedVM makes the VM unpacked into dir safe to start here, and
// returns the capacity of its disk.
func (s *Server) prepareImportedVM(ctx context.Context, dir string) (diskBytes int64, err error) {
	err = s.withEnvironmentLima(func(l *vm.Lima) error {
		diskBytes, err = l.PrepareImported(ctx, dir)
		return err
	})
	return diskBytes, err
}

func (s *Server) hookCurrentLima(ctx context.Context, name string) (vm.IdentityInfo, error) {
	if s.deviceReset.currentLima != nil {
		return s.deviceReset.currentLima(ctx, name)
	}
	var info vm.IdentityInfo
	err := s.withEnvironmentLima(func(l *vm.Lima) error {
		var readErr error
		info, readErr = l.CurrentIdentity(ctx, name)
		return readErr
	})
	return info, err
}

func (s *Server) hookRotateLima(ctx context.Context, name string, next *guestidentity.Identity) (*guestidentity.Identity, bool, error) {
	if s.deviceReset.rotateLima != nil {
		return s.deviceReset.rotateLima(ctx, name, next)
	}
	var previous *guestidentity.Identity
	var vzReset bool
	err := s.withEnvironmentLima(func(l *vm.Lima) error {
		var rotateErr error
		previous, vzReset, rotateErr = l.RotateIdentity(ctx, name, next)
		return rotateErr
	})
	return previous, vzReset, err
}

func (s *Server) abandonedVMRunning(ctx context.Context, name string) (bool, error) {
	if s.abandonedVMState != nil {
		return s.abandonedVMState(ctx, name)
	}
	var inst *vm.Instance
	err := s.withEnvironmentLima(func(l *vm.Lima) error {
		var getErr error
		inst, getErr = l.Get(ctx, name)
		return getErr
	})
	if errors.Is(err, vm.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// A Broken VM whose config is readable still has one of its processes.
	return inst.Status == vm.Running || inst.Orphaned || inst.Status == vm.Broken && inst.ConfigErr == nil, nil
}

func (s *Server) writeHostnameMetadata(ctx context.Context, instance string, profile *guestprofile.Profile, identityHostname, profileHostname string) error {
	err := s.withEnvironmentLima(func(l *vm.Lima) error {
		return l.SetGuestHostname(ctx, instance, identityHostname)
	})
	if err != nil {
		return fmt.Errorf("写入 Lima 启动元数据失败: %w", err)
	}
	next := *profile
	next.Hostname = profileHostname
	if profile.Migration != nil {
		migration := *profile.Migration
		migration.Hardware.Hostname = profileHostname
		next.Migration = &migration
	}
	if err := guestprofile.Replace(s.profile, &next); err != nil {
		return fmt.Errorf("写入设备配置失败: %w", err)
	}
	return nil
}
