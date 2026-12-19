package workbench

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// companionDelivery answers a note sent from the desktop companion.
type companionDelivery struct {
	// accepted: the session's channel gave it to Claude.
	// held: Claude works; its next step, or the end of the turn, takes it.
	// busy: Claude works and the session cannot hold it; send it again later.
	// unavailable: nothing reached the session for now; the same request id
	// may be sent again at once.
	// failed: it cannot be sent.
	Outcome string `json:"outcome"`
	Detail  string `json:"detail,omitempty"`
	// Milliseconds on this computer's monotonic clock, and for Channel on the
	// guest's: durations only, as the two clocks are not compared.
	Timing companionTiming `json:"timing"`
}

type companionTiming struct {
	Lock    float64 `json:"lock_ms"`    // waiting for another environment operation
	Guest   float64 `json:"guest_ms"`   // the whole round trip to the session's channel
	Channel float64 `json:"channel_ms"` // inside the channel server, included in Guest
	Total   float64 `json:"total_ms"`
}

// companionOperationWait bounds how long a note waits for an operation that
// holds the environment, such as the periodic network check.
const companionOperationWait = 2 * time.Second

// Refusals by the session's channel that end by themselves.
const (
	channelBusyMessage     = "这段会话已有消息正在处理，请等待后重试"
	channelSwitchedMessage = "终端已切换会话，请重新读取列表"
)

func milliseconds(since time.Time) float64 {
	return float64(time.Since(since).Microseconds()) / 1000
}

// companionMessage sends a note from the desktop companion to the session it
// was written for. The phone's message route first reads the whole session
// view in the guest and answers every obstacle with the same conflict; this
// one hands the note straight to the session's channel, which checks under
// its own lock that it still serves that session, and says what happened.
func (s *Server) companionMessage(w http.ResponseWriter, r *http.Request) {
	if !s.hasTrustedView(r) {
		http.Error(w, "仅本机 Cage 窗口可以发送桌宠消息", http.StatusForbidden)
		return
	}
	var input struct {
		Session string `json:"session_id"`
		ID      string `json:"request_id"`
		Text    string `json:"text"`
	}
	if !readJSON(w, r, &input, 72<<10) {
		return
	}
	if !mobileID(input.Session) || !mobileID(input.ID) || strings.TrimSpace(input.Text) == "" || len(input.Text) > mobilePromptLimit || !utf8.ValidString(input.Text) {
		http.Error(w, "需要有效的会话、发送编号和 32 KiB 以内的消息", http.StatusBadRequest)
		return
	}
	jsonReply(w, s.deliverCompanionMessage(r.Context(), input.Session, input.ID, input.Text))
}

func (s *Server) deliverCompanionMessage(ctx context.Context, session, request, text string) (delivery companionDelivery) {
	started := time.Now()
	defer func() { delivery.Timing.Total = milliseconds(started) }()
	locked := s.lockForCompanion(ctx)
	delivery.Timing.Lock = milliseconds(started)
	if !locked {
		delivery.Outcome, delivery.Detail = "unavailable", "运行环境正在执行其他操作"
		return
	}
	defer s.op.Unlock()
	for attempt := 0; ; attempt++ {
		record, err := s.companionRecord(ctx, session)
		if err != nil {
			delivery.Outcome, delivery.Detail = "failed", err.Error()
			return
		}
		if record.Connection == "" {
			delivery.Outcome, delivery.Detail = "unavailable", "会话连接尚未就绪"
			return
		}
		var answer channelAnswer
		sent := time.Now()
		// A channel started by an earlier version ignores "note" and refuses
		// while Claude works, as it always did.
		err = s.runCLIChannel(ctx, "rpc", map[string]any{"action": "send", "note": true, "request_id": request, "text": text,
			"cli_id": record.CLIID, "connection": record.Connection}, &answer)
		delivery.Timing.Guest += milliseconds(sent)
		delivery.Timing.Channel = answer.Channel
		if err == nil && answer.Error == channelSwitchedMessage && attempt == 0 {
			// The record is behind the terminal, after /clear for example.
			// Reading the view brings it up to date; a terminal that moved on
			// to another conversation then no longer belongs to this one.
			if _, err := s.terminalConversationView(ctx, session); err == nil {
				continue
			}
		}
		delivery.Outcome, delivery.Detail = answer.outcome(err)
		return
	}
}

// channelAnswer is the session channel's answer to a send.
type channelAnswer struct {
	OK      bool    `json:"ok"`
	Held    bool    `json:"held"`
	Error   string  `json:"error"`
	Channel float64 `json:"channel_ms"`
}

func (a channelAnswer) outcome(err error) (outcome, detail string) {
	switch {
	case err != nil:
		// The session drops a repeated request id, so this is safe to retry.
		return "unavailable", err.Error()
	case a.OK && a.Held:
		return "held", "Claude 正在工作，完成当前步骤后收到"
	case a.OK:
		return "accepted", "已交给 Claude"
	case a.Error == channelBusyMessage:
		return "busy", "Claude 正在执行任务"
	case strings.HasPrefix(a.Error, "Claude 已暂停"), strings.HasPrefix(a.Error, "此会话正在切换账号"),
		strings.HasPrefix(a.Error, "等待中的补充消息"):
		return "busy", a.Error
	}
	return "failed", a.Error
}

// companionRecord checks a session as the message route does, from this
// computer's own record alone.
func (s *Server) companionRecord(ctx context.Context, id string) (*mobileRecord, error) {
	s.account.mu.Lock()
	authorized := s.mobileAuthorized(ctx)
	s.account.mu.Unlock()
	if !authorized {
		return nil, errMobileLocked
	}
	m := &s.mobileCLI
	m.mu.Lock()
	record, err := m.record(s.profile, id)
	m.mu.Unlock()
	switch {
	case errors.Is(err, os.ErrNotExist) || err == nil && record.Deleted:
		return nil, errors.New("会话已不存在")
	case err != nil:
		return nil, errors.New("无法读取主机上的 CLI 会话记录")
	case record.Archived:
		return nil, errors.New("此会话已归档，请先撤销归档")
	case !record.Terminal:
		return nil, errors.New("此会话没有正在运行的终端")
	}
	if _, err := s.projectWorkspace(record.Workspace); err != nil {
		return nil, errors.New("项目未授权或已不可用")
	}
	return record, nil
}

// lockForCompanion takes the operation lock, waiting briefly for whatever
// holds it: most holders finish in a moment, and answering "busy" at once
// would only move the wait to the companion's retry.
func (s *Server) lockForCompanion(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, companionOperationWait)
	defer cancel()
	for !s.lockProjectOperation(ctx) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(projectOperationRetry):
		}
	}
	return true
}

// warmGuestLink opens the shared connection to the environment when the user
// starts typing, so that the note does not wait for an SSH handshake.
func (s *Server) warmGuestLink() {
	go func() {
		ctx, cancel := context.WithTimeout(s.lifetimeContext(), 15*time.Second)
		defer cancel()
		_, _, _ = s.link().shared(ctx, ":", nil, 0)
	}()
}
