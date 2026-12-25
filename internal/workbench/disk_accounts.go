package workbench

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// Keep the mappings between the account panel and the directories on the
// backed-up disk. Never bind the new environment to the old host's routes.
func DiskAccounts(profile string) (json.RawMessage, error) {
	s := &Server{profile: profile}
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return nil, err
	}
	if list.PendingLogin != "" || list.PendingDesktop != "" {
		return nil, errors.New("请先完成或取消正在进行的登录")
	}
	list.PendingProxyNode = ""
	for i := range list.Accounts {
		a := &list.Accounts[i]
		a.ProxyNodeID = ""
		a.DesktopDedicatedNetwork = false
		a.UsageChecking = false
		a.Quota = nil
		a.Rebind = nil
	}
	return json.Marshal(list)
}

func RestoreDiskAccounts(profile string, data json.RawMessage) error {
	if len(data) == 0 {
		return nil
	}
	var list claudeAccountList
	if json.Unmarshal(data, &list) != nil || list.Accounts == nil {
		return errors.New("备份中的账号列表无效")
	}
	path := filepath.Join(profile, "claude-accounts.json")
	if err := host.CreatePrivateFile(path, data); err != nil {
		return err
	}
	// Verify with the same loader used by the panel before publication.
	clean, err := DiskAccounts(profile)
	if err != nil {
		return err
	}
	if err = os.Remove(path); err != nil {
		return err
	}
	return host.CreatePrivateFile(path, clean)
}
