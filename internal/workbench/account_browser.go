package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	pendingBrowserLabel      = "待登录账号"
	accountBrowserOpener     = "/usr/local/lib/desktop-auth-browser.py"
	accountBrowserClaudePage = "https://claude.ai/"
)

var errAccountBrowserIdentity = errors.New("登录身份与浏览器不匹配，请使用对应账号重新授权。")

// Untargeted links follow the global account when its browser is available.
// With no fixed account keep the sidebar order, without invoking scheduling.
func (s *Server) firstBrowser(list *claudeAccountList) (id string, changed bool, err error) {
	preferred := list.find(list.DefaultAccount)
	for _, a := range list.Accounts {
		if a.BrowserRemoved || preferred != nil && !preferred.BrowserRemoved && a.ID != preferred.ID {
			continue
		}
		if a.hasBrowser() {
			return a.BrowserInstanceID, false, nil
		}
		id, err = s.configureAccountBrowser(list, a.ID, "")
		return id, true, err
	}
	if list.UnboundBrowser != "" {
		return list.UnboundBrowser, false, nil
	}
	list.UnboundBrowser = randomToken()[:24]
	return list.UnboundBrowser, true, nil
}

// The caller holds the operation lock through delivery. Account-specific
// links never fall back to another owner's profile.
func (s *Server) browserForLink(accountID string) (claudeAccount, error) {
	if accountID != "" {
		a, err := s.accountForRoute(accountID)
		if err != nil || a.hasBrowser() {
			return a, err
		}
		return s.prepareAccountBrowser(accountID, a.guestID())
	}
	s.claudeAccounts.mu.Lock()
	defer s.claudeAccounts.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return claudeAccount{}, err
	}
	id, changed, err := s.firstBrowser(&list)
	if err == nil && changed {
		err = s.saveClaudeAccounts(list)
	}
	if err != nil {
		return claudeAccount{}, err
	}
	return *list.displayOwner(id), nil
}

// Terminal and DesktopPID come only from the guest's one-shot link.
// A click in xterm instead supplies the live session from the URL route.
type browserLink struct {
	URL, Account, Terminal string
	origin                 *terminalSession
	DesktopPID             uint32
}

func (s *Server) openBrowserLink(ctx context.Context, link browserLink) ([]byte, error) {
	if _, err := validateBrowserHome(link.URL); err != nil && link.URL != "about:blank" {
		return nil, browserInputError{errors.New("浏览器网址无效")}
	}
	interactive := link.Terminal != "" && link.DesktopPID == 0 && claudeAuthorizationURL(link.URL)
	fromTerminal := interactive || link.origin != nil
	if fromTerminal {
		// The one-shot handle has been consumed. A second login must wait
		// for the first browser to start instead of losing its link.
		s.op.Lock()
	} else if !s.op.TryLock() {
		return nil, errBrowserBusy
	}
	defer s.op.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if interactive {
		link.origin = s.terminals.loginSource(link.Terminal)
	}
	account := link.Account
	var profile string
	if fromTerminal {
		s.mu.Lock()
		ready := s.ready && !s.closing
		s.mu.Unlock()
		if !ready {
			return nil, errBrowserNotReady
		}
		if link.origin == nil || !link.origin.ownsConversation() {
			return nil, errors.New("登录终端已关闭，请重新发起登录")
		}
		var err error
		account, profile, err = s.terminalLoginOwner(link.origin, link.Account)
		if err != nil {
			return nil, err
		}
	}
	a, err := s.browserForLink(account)
	if err != nil {
		return nil, err
	}
	if interactive && link.Account != "" && link.Account != a.BrowserInstanceID {
		return nil, errAccountBrowserIdentity
	}
	result := map[string]string{"desktop_instance_id": a.BrowserInstanceID, "account_id": a.ID}
	var cancel context.CancelFunc
	if t := link.origin; t != nil && t.kind != "claude-login" {
		result["terminal_id"] = t.id
		result["login_request"], cancel = s.trackTerminalLogin(t, link.URL, profile, account, a.BrowserInstanceID)
	}
	if err = s.openAccountBrowserPage(ctx, a, link); err != nil {
		if cancel != nil {
			cancel()
		}
		return nil, err
	}
	if t := link.origin; t != nil {
		t.mu.Lock()
		t.loginRequested = time.Now()
		t.mu.Unlock()
	}
	return json.Marshal(result)
}

func (s *Server) newAccountBrowser(w http.ResponseWriter, r *http.Request) {
	var input struct {
		AccountID string `json:"account_id"`
		Label     string `json:"label"`
		Node      string `json:"proxy_node_id"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	if input.Node != "" {
		http.Error(w, errUnsupportedAccountNetwork.Error(), http.StatusBadRequest)
		return
	}
	if !s.accountDesktopsSupported() {
		http.Error(w, "此环境尚未支持浏览器", http.StatusNotImplemented)
		return
	}
	if !s.op.TryLock() {
		http.Error(w, "环境正在处理其他操作，请稍后重试", http.StatusConflict)
		return
	}
	defer s.op.Unlock()
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err == nil {
		var id string
		changed := true
		if input.AccountID == "" && input.Label == "" {
			id, changed, err = s.firstBrowser(&list)
		} else {
			id, err = s.configureAccountBrowser(&list, input.AccountID, input.Label)
		}
		if err == nil && changed {
			err = s.saveClaudeAccounts(list)
		}
		if err == nil {
			jsonReply(w, list.desktopEntry(id))
			return
		}
	}
	requestError(w, err)
}

// All first registrations, including passive Code and Desktop discovery,
// inherit the unbound display before the new catalog is published.
func (list *claudeAccountList) addAccount(account claudeAccount) *claudeAccount {
	list.Accounts = append(list.Accounts, account)
	list.claimFirstBrowser()
	return &list.Accounts[len(list.Accounts)-1]
}

func (list *claudeAccountList) claimFirstBrowser() {
	if list.UnboundBrowser == "" || len(list.Accounts) != 1 {
		return
	}
	a := &list.Accounts[0]
	// An existing Firefox or numbered Desktop already owns a private HOME.
	if a.BrowserProfile || validClaudeID(a.DesktopInstanceID) {
		return
	}
	a.bindBrowser(list.UnboundBrowser)
	list.UnboundBrowser = ""
}

func (a *claudeAccount) bindBrowser(id string) {
	// Earlier Code archives still use the original settings directory.
	if a.Source == "managed" && a.ProfileID != "" && a.ProfileID != a.ID {
		a.ArchivedCode = true
	}
	a.BrowserProfile, a.BrowserInstanceID = true, id
}

func (s *Server) configureAccountBrowser(list *claudeAccountList, accountID, label string) (string, error) {
	if accountID == "" {
		label = strings.TrimSpace(label)
		if !validClaudeLabel(label) {
			return "", errors.New("请填写浏览器名称，最多 64 个字符，不能含控制字符")
		}
		accountID = randomToken()[:24]
		if list.find(accountID) != nil || list.PendingLogin == accountID {
			return "", errors.New("浏览器标识冲突，请重试")
		}
		list.addAccount(claudeAccount{ID: accountID, Source: "managed", Status: "signed_out", Label: label})
	}
	a := list.find(accountID)
	if a == nil {
		return "", errors.New("未找到 Claude 账号，请刷新面板")
	}
	if !a.BrowserProfile {
		if s.claudeLoginActive(a.ID) {
			return "", errors.New("请先结束该账号的登录，再启用浏览器")
		}
		id := a.DesktopInstanceID
		if !validClaudeID(id) {
			id = a.ID
			if list.displayOwner(id) != nil || list.DesktopRedirects[id] != "" || id == list.PendingDesktop {
				id = randomToken()[:24]
			}
		}
		a.bindBrowser(id)
	}
	a.BrowserRemoved = false
	// A direct terminal login gets a browser first. Reserve Desktop once
	// the CLI confirms the identity, so abandoned links don't add Desktops.
	if label != "" {
		if _, err := list.createDesktop(a.ID); err != nil {
			return "", err
		}
	}
	return a.BrowserInstanceID, nil
}

// First login reserves a distinct account before the CLI opens its URL.
// A retry can reopen the same profile, even before the client knows the email.
func (s *Server) prepareAccountBrowser(id, guest string) (claudeAccount, error) {
	var empty claudeAccount
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return empty, err
	}
	a := list.find(id)
	if a == nil {
		if !validClaudeID(guest) || list.find(guest) != nil || (id != "" && (id != list.PendingLogin || id != guest)) {
			return empty, errors.New("账号记录已变化，请重新选择账号")
		}
		a = list.addAccount(claudeAccount{ID: guest, Source: "managed", Status: "signed_out", Label: pendingBrowserLabel})
		if id != "" {
			a.ProxyNodeID = list.PendingProxyNode
			list.PendingLogin, list.PendingProxyNode = "", ""
		}
	} else if a.hasBrowser() {
		return *a, nil
	}
	if _, err = s.configureAccountBrowser(&list, a.ID, ""); err != nil {
		return empty, err
	}
	if err = s.saveClaudeAccounts(list); err != nil {
		return empty, err
	}
	return *a, nil
}

// Start the registered profile and send the address under the same operation
// lock used to remove the instance.
func (s *Server) openAccountBrowserPage(ctx context.Context, a claudeAccount, link browserLink) error {
	if !a.hasBrowser() {
		return errors.New("此账号没有独立浏览器配置")
	}
	if err := s.changeAccountDesktop(ctx, a.BrowserInstanceID, a, "browser"); err != nil {
		return err
	}
	if s.browserDelivery != nil {
		return s.browserDelivery(ctx, a, link)
	}
	return s.sendAccountBrowser(ctx, a, link)
}

// Send the URL on stdin so SSH command arguments and sudo logs do not carry
// official authorization links. The guest opens it in the account display.
func (s *Server) sendAccountBrowser(parent context.Context, a claudeAccount, link browserLink) error {
	if !a.BrowserProfile || !validClaudeID(a.BrowserInstanceID) {
		return errors.New("浏览器配置无效")
	}
	// An already running Desktop can still need a cold Firefox start.
	// Allow the opener's 20s controller deadline plus the SSH round trip.
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	command := "exec " + accountBrowserOpener + " --account-id " + a.BrowserInstanceID
	if link.DesktopPID != 0 {
		command += " --desktop-pid " + strconv.FormatUint(uint64(link.DesktopPID), 10)
	}
	command += " --stdin"
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", command)
	cmd.Stdin = strings.NewReader(link.URL)
	if err := cmd.Run(); err != nil {
		return errors.New("浏览器未能打开页面，请确认配置已打开。")
	}
	return nil
}

// Unregister only the browser. Its reserved profile must never be handed to
// another account, even after the user removes the corresponding Desktop.
func (s *Server) removeAccountBrowser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validClaudeID(id) || !s.accountDesktopsSupported() {
		http.NotFound(w, r)
		return
	}
	if !s.op.TryLock() {
		http.Error(w, "另一个操作仍在进行，请稍候", http.StatusConflict)
		return
	}
	defer s.op.Unlock()
	m := &s.claudeAccounts
	m.mu.Lock()
	list, err := s.loadClaudeAccounts()
	m.mu.Unlock()
	if err != nil {
		requestError(w, err)
		return
	}
	a := list.displayOwner(id)
	if a == nil || a.ID == "" || a.BrowserInstanceID != id || a.BrowserRemoved {
		http.NotFound(w, r)
		return
	}
	if s.claudeLoginActive(a.ID) {
		http.Error(w, "请先关闭浏览器和 Desktop。", http.StatusConflict)
		return
	}
	if s.vmRunning() {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		observed, err := s.inspectDesktops(ctx)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if state := observed[id]; state.Running {
			if !state.BrowserOnly {
				http.Error(w, "请先关闭浏览器和 Desktop。", http.StatusConflict)
				return
			}
			if err := s.changeAccountDesktop(ctx, id, *a, "stop"); err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err = s.loadClaudeAccounts()
	if err != nil {
		requestError(w, err)
		return
	}
	owner := list.displayOwner(id)
	if owner == nil || owner.ID != a.ID || owner.BrowserInstanceID != id || s.claudeLoginActive(owner.ID) {
		http.Error(w, "账号记录已变化，请重新选择账号", http.StatusConflict)
		return
	}
	owner.BrowserRemoved = true
	if err := s.saveClaudeAccounts(list); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]bool{"ok": true})
}
