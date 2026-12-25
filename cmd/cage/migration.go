//go:build !cage_cloud

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
)

type migrationSource interface {
	CurrentIdentity(context.Context, string) (vm.IdentityInfo, error)
	Shell(context.Context, string, vm.ShellOpts) (int, error)
}

// Report only portable public settings. Never serialize Config or the entire
// profile, which include routes, account names and machine-local paths.
func migrationSnapshot(src migrationSource, name string, cfg cage.Config, out io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p := cfg.GuestProfile
	if p == nil {
		return errors.New("没有可导出的设备配置")
	}
	info, err := src.CurrentIdentity(ctx, name)
	if err != nil || info.Identity == nil {
		return errors.New("未找到当前环境的设备信息")
	}
	var output strings.Builder
	code, err := src.Shell(ctx, name, vm.ShellOpts{Args: []string{"cat", "/etc/machine-id"}, Stdout: &output, Stderr: io.Discard})
	if err != nil || code != 0 {
		return errors.New("请先启动需要导出的环境")
	}
	device := guestprofile.Migration{Hardware: *info.Identity, MachineID: strings.TrimSpace(output.String())}
	if err := device.Validate(p.Hostname); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]any{
		"migration": device, "width": p.DisplayWidth, "height": p.DisplayHeight,
		"browserWidth": p.BrowserWidth, "browserHeight": p.BrowserHeight,
		"webgl": p.WebGL, "canvas": p.Canvas,
		"country": cfg.ExitPolicy.CountryCode, "timezone": cfg.Timezone,
	})
}

func exportMigration(profile, state string, cfg cage.Config) error {
	l, err := vm.NewLima(os.Getenv("AGENT_VM_LIMA_HOME"), state)
	if err != nil {
		return err
	}
	return migrationSnapshot(l, cage.InstanceName(profile, cage.EnvironmentDir(profile)), cfg, os.Stdout)
}
