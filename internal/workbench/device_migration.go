package workbench

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
)

type deviceImport struct {
	Device  guestprofile.Migration `json:"migration"`
	Width   int                    `json:"width"`
	Height  int                    `json:"height"`
	Display struct {
		Width  int    `json:"browser_width"`
		Height int    `json:"browser_height"`
		WebGL  string `json:"webgl"`
		Canvas string `json:"canvas"`
	} `json:"display"`
}

func (s *Server) importDeviceHandler(w http.ResponseWriter, r *http.Request) {
	if !s.hasTrustedView(r) || !s.canManageGuestHostname(r) {
		http.Error(w, "仅支持本机已解锁的虚拟机", http.StatusForbidden)
		return
	}
	var input deviceImport
	if !readJSON(w, r, &input) {
		return
	}
	if err := input.Device.Validate(input.Device.Hardware.Hostname); err != nil {
		requestError(w, err)
		return
	}
	s.launchRequest(w, r, "device-migration", func() error { return s.importDevice(input) })
}

func (s *Server) importDevice(input deviceImport) error {
	// The job owns s.op. Also exclude asynchronous account discovery, which
	// can otherwise publish a new login after the preview.
	m := &s.claudeAccounts
	m.mu.Lock()
	list, err := s.loadClaudeAccounts()
	if err != nil || len(list.Accounts) != 0 || list.UnboundBrowser != "" || list.PendingLogin != "" || list.PendingDesktop != "" || m.defaultReading.LoggedIn || m.replacement != nil {
		m.mu.Unlock()
		return errors.New("本机已有账号或待确认的登录，不能覆盖设备")
	}
	m.migrating.Store(true)
	m.mu.Unlock()
	defer m.migrating.Store(false)
	if s.hostnameChangePending() {
		return errors.New("请先恢复上次主机名修改")
	}
	ctx := s.operationContext()
	p, err := guestprofile.Load(s.profile)
	if err != nil || p == nil {
		return errors.New("无法读取当前设备配置")
	}
	instance := cage.InstanceName(s.profile, s.environmentDir())
	info, err := s.hookCurrentLima(ctx, instance)
	if err != nil || info.Identity == nil || info.Identity.Validate() != nil {
		return errors.New("无法读取当前硬件信息")
	}
	target := input.Device.Hardware
	p.Hostname = target.Hostname
	p.Migration = &input.Device
	p.DisplayWidth, p.DisplayHeight = input.Width, input.Height
	p.BrowserWidth, p.BrowserHeight = input.Display.Width, input.Display.Height
	p.WebGL, p.Canvas = input.Display.WebGL, input.Display.Canvas
	if p.WebGL == "disabled" {
		p.GraphicsBackend = ""
	}
	if err := p.Validate(); err != nil {
		return err
	}

	// A failed stop, metadata write or restart can be resumed using the same
	// package. Do not apply an interrupted operation to a different machine.
	path, err := s.deviceStatePath("pending-device-import.json")
	if err != nil {
		return err
	}
	var pending struct {
		Input        deviceImport
		PreviousUUID string
		Prepared     bool
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		pending.Input = input
		pending.PreviousUUID = info.Identity.UUID
	} else if err != nil || json.Unmarshal(data, &pending) != nil || pending.Input != input ||
		(pending.PreviousUUID != info.Identity.UUID && target.UUID != info.Identity.UUID) {
		return errors.New("请使用上次的环境包完成未结束的设备迁移")
	}
	if !pending.Prepared {
		s.mu.Lock()
		ready := s.ready && !s.closing
		s.mu.Unlock()
		if !ready {
			return errors.New("请先启动当前环境")
		}
		if err := writePrivate(path, pending); err != nil {
			return err
		}
		s.setMessage("正在更新本机设备配置…")
		data, err = s.runGuestDeviceReset(ctx, map[string]any{"action": "migrate", "hostname": target.Hostname,
			"machine_id": input.Device.MachineID, "old_mac": info.Identity.MACAddress, "new_mac": target.MACAddress})
		var result guestResetActionResponse
		if err != nil || json.Unmarshal(data, &result) != nil || result.Status != "ok" || !result.OSRotated || result.BatchID != "" {
			return errors.New("系统标识更新未完成，请用同一包重试")
		}
		pending.Prepared = true
		if err := writePrivate(path, pending); err != nil {
			return err
		}
	}
	s.setMessage("正在重启并核对设备信息…")
	if err := s.hookStopEnv(); err != nil {
		return err
	}
	if *info.Identity != target {
		if _, _, err := s.hookRotateLima(ctx, instance, &target); err != nil {
			return err
		}
	}
	if err := guestprofile.Replace(s.profile, p); err != nil {
		return err
	}
	if err := s.hookStartEnv(false); err != nil {
		return err
	}
	after, err := s.hookCurrentLima(ctx, instance)
	if err != nil || after.Identity == nil || *after.Identity != target {
		return errors.New("重启后硬件信息与包内不一致")
	}
	data, err = s.runGuestDeviceReset(ctx, map[string]any{"action": "verify_migration", "hostname": target.Hostname,
		"machine_id": input.Device.MachineID, "new_mac": target.MACAddress})
	var verification struct {
		Matches bool `json:"matches"`
	}
	if err != nil || json.Unmarshal(data, &verification) != nil || !verification.Matches {
		return errors.New("重启后系统设备信息未通过核对")
	}
	return os.Remove(path)
}
