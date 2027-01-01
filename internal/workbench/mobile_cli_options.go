package workbench

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/Lee-xeo/Claude-Cage/internal/controlapi"
)

// sessionOptions are what a phone can choose for one of its sessions. Empty
// fields leave the user's own Claude Code settings in charge.
type sessionOptions struct {
	Model          string `json:"model,omitempty"`
	Effort         string `json:"effort,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
}

// Skipping every permission check is a decision for the computer.
func (o sessionOptions) valid() bool {
	return slices.Contains([]string{"", "fable", "opus", "sonnet", "haiku"}, o.Model) &&
		slices.Contains([]string{"", "low", "medium", "high", "xhigh", "max"}, o.Effort) &&
		slices.Contains([]string{"", "manual", "acceptEdits", "plan", "auto"}, o.PermissionMode)
}

func (s *Server) mobileSessionOptions(w http.ResponseWriter, r *http.Request) {
	var input sessionOptions
	if !readJSON(w, r, &input) {
		return
	}
	if !input.valid() {
		http.Error(w, "此选项无法在手机上设置", http.StatusBadRequest)
		return
	}
	s.mobileConnectMu.Lock()
	defer s.mobileConnectMu.Unlock()
	view, terminal, ok := s.authorizedMobileSessionRecord(w, r)
	if !ok {
		return
	}
	if !terminal || view.Archived {
		http.Error(w, "此会话不支持切换模型和权限", http.StatusConflict)
		return
	}
	restarted, err := s.changeSessionOptions(r.Context(), view.ID, input)
	switch {
	case errors.Is(err, errMobileLocked):
		http.Error(w, err.Error(), http.StatusLocked)
	case err != nil:
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		jsonReply(w, map[string]bool{"ok": true, "restarted": restarted})
	}
}

// changeSessionOptions saves the choice. An idle session that is running
// continues at once in a new process; otherwise the next start applies it.
func (s *Server) changeSessionOptions(ctx context.Context, id string, options sessionOptions) (restarted bool, err error) {
	if !s.op.TryLock() {
		return false, errTerminalBusy
	}
	defer s.op.Unlock()
	s.conversationMu.Lock()
	defer s.conversationMu.Unlock()
	s.account.mu.Lock()
	allowed := s.mobileAuthorized(ctx)
	s.account.mu.Unlock()
	if !allowed {
		return false, errMobileLocked
	}
	s.mu.Lock()
	launcher := claudeTerminalCommand(s.preferences)
	s.mu.Unlock()
	m := &s.mobileCLI
	m.mu.Lock()
	record, err := m.record(s.profile, id)
	m.mu.Unlock()
	if err != nil {
		return false, err
	}
	if launcher != "claude" || record.Launcher != "" && record.Launcher != "claude" {
		return false, errors.New("当前启动命令不支持在手机上切换，请在电脑设置")
	}
	if record.Switch != nil && record.Switch.Phase != "completed" {
		return false, errors.New("账号交接尚未完成，请先重试或取消交接")
	}
	if s.hostCLIRuns(record) {
		return false, errHostCLIOwnsSession
	}
	var state struct {
		Stopped bool   `json:"stopped"`
		Error   string `json:"error"`
	}
	if record.GuestConfig != "" {
		if err := s.runCLIChannel(ctx, "release", map[string]string{"cli_id": record.CLIID, "config": record.GuestConfig}, &state); err != nil {
			return false, err
		}
		if state.Error != "" {
			return false, errors.New(state.Error)
		}
	}
	m.mu.Lock()
	record, err = m.record(s.profile, id)
	if err == nil {
		record.Options = options
		if state.Stopped {
			if old := s.recordTerminal(record); old != nil {
				defer func(id string) { s.terminals.remove(id) }(old.id)
			}
			record.TerminalID, record.TerminalRunning = "", false
		}
		record.changed()
		err = writePrivate(mobileRecordPath(s.profile, id), record)
	}
	m.mu.Unlock()
	if err != nil || !state.Stopped {
		return false, err
	}
	// If this fails the conversation stays closed and keeps the choice; the
	// next message starts it as usual.
	_, err = s.createTerminalLocked(terminalRequest{TerminalRequest: controlapi.TerminalRequest{Workspace: record.Workspace, Kind: "claude"}, sharedID: id, requestContext: ctx})
	return err == nil, err
}
