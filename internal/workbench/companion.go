package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// The desktop companion (the Windows desktop pet) follows Claude's work
// through one event stream on this computer's own desktop window:
//
//   - "activity": a terminal session's live state from the guest watcher
//     (busy, current tool with a short safe detail, streamed reply tail,
//     approvals, turns completed, prompts submitted, failures);
//   - "desktop": each step of a call to a plugin that sees the screen or uses
//     the mouse and keyboard, from hostbridge, for the screen-edge glow;
//   - "desktop-control": the user's pause, takeover or input hold, which the
//     gate below enforces before any such call runs.
//
// Desktop tool calls go through a stateless bridge shared by every session,
// so they carry no session; the hooks of the session that made the call
// report the same tool by name, which is how the companion ties the two.

// companionEvent is one message on GET /api/companion/events.
type companionEvent struct {
	Kind string `json:"kind"`
	// For "activity".
	TerminalID    string          `json:"terminal_id,omitempty"`
	SessionID     string          `json:"session_id,omitempty"`
	CLISessionID  string          `json:"cli_session_id,omitempty"`
	Connection    string          `json:"connection,omitempty"`
	TerminalTitle string          `json:"terminal_title,omitempty"`
	WorkspaceName string          `json:"workspace_name,omitempty"`
	Activity      json.RawMessage `json:"activity,omitempty"`
	// For "desktop".
	Call     uint64 `json:"call,omitempty"`
	Plugin   string `json:"plugin,omitempty"`
	Tool     string `json:"tool,omitempty"`
	Phase    string `json:"phase,omitempty"`
	FromView bool   `json:"from_view,omitempty"`
	Detail   string `json:"detail,omitempty"`
	// For "desktop-control".
	State string `json:"state,omitempty"`
	Hold  bool   `json:"hold,omitempty"`
}

// Desktop control states set by the user through the companion.
const (
	desktopRunning   = "running"
	desktopPaused    = "paused"
	desktopTakenOver = "taken_over"
)

type companionHub struct {
	mu          sync.Mutex
	subscribers map[chan companionEvent]struct{}
	// The newest activity per terminal, replayed to a new subscriber so the
	// pet starts from the real state instead of waiting for the next hook.
	latest map[string]companionEvent
	// The gate for desktop tools.
	state string
	hold  bool
}

// watched reports whether a pet window listens, so the guest watcher runs
// for Claude Desktop sessions even with no Cage terminal open.
func (h *companionHub) watched() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subscribers) > 0
}

func (h *companionHub) subscribe() (<-chan companionEvent, []companionEvent, func()) {
	ch := make(chan companionEvent, 64)
	h.mu.Lock()
	if h.subscribers == nil {
		h.subscribers = map[chan companionEvent]struct{}{}
	}
	h.subscribers[ch] = struct{}{}
	replay := []companionEvent{h.controlLocked()}
	for _, event := range h.latest {
		replay = append(replay, event)
	}
	h.mu.Unlock()
	var once sync.Once
	return ch, replay, func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subscribers, ch)
			h.mu.Unlock()
		})
	}
}

func (h *companionHub) publish(event companionEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if event.Kind == "activity" && event.TerminalID != "" {
		if h.latest == nil {
			h.latest = map[string]companionEvent{}
		}
		h.latest[event.TerminalID] = event
	}
	for ch := range h.subscribers {
		select {
		case ch <- event:
		default:
			// A stalled window misses intermediate states, not the next one.
		}
	}
}

// forget drops a terminal that closed, so it is not replayed.
func (h *companionHub) forget(terminalID string) {
	h.mu.Lock()
	delete(h.latest, terminalID)
	h.mu.Unlock()
}

func (h *companionHub) controlLocked() companionEvent {
	state := h.state
	if state == "" {
		state = desktopRunning
	}
	return companionEvent{Kind: "desktop-control", State: state, Hold: h.hold}
}

func (h *companionHub) control() companionEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.controlLocked()
}

// setControl changes the gate and tells every window. state "" keeps it.
func (h *companionHub) setControl(state string, hold *bool) (companionEvent, error) {
	switch state {
	case "", desktopRunning, desktopPaused, desktopTakenOver:
	default:
		return companionEvent{}, fmt.Errorf("unknown desktop control state %q", state)
	}
	h.mu.Lock()
	if state != "" {
		h.state = state
	}
	if hold != nil {
		h.hold = *hold
	}
	event := h.controlLocked()
	h.mu.Unlock()
	h.publish(event)
	return event, nil
}

var (
	errDesktopPaused    = errors.New("用户已在 Cage 桌宠中暂停桌面操作；请等待用户继续后再操作电脑")
	errDesktopTakenOver = errors.New("用户已接管电脑，桌面操作已停止；请不要继续操作电脑，等待用户的新指示")
	errDesktopHold      = errors.New("用户正在 Cage 桌宠输入框中输入，桌面操作暂时停止；请稍后重试")
)

// desktopPlugin reports whether a plugin sees the screen or acts with the
// mouse and keyboard, by what its manifest declares.
func desktopPlugin(permissions []string) bool {
	return slices.Contains(permissions, "input") || slices.Contains(permissions, "screen")
}

// gate refuses a desktop plugin's call while the user has paused, taken over
// or is typing in the companion. Calls from the plugin's own page, and
// plugins that neither see the screen nor use input, are not affected.
func (h *companionHub) gate(permissions func(string) []string) func(hostbridge.ToolRequest) error {
	return func(request hostbridge.ToolRequest) error {
		if request.FromView || !desktopPlugin(permissions(request.Plugin)) {
			return nil
		}
		event := h.control()
		switch {
		case event.State == desktopTakenOver:
			return errDesktopTakenOver
		case event.State == desktopPaused:
			return errDesktopPaused
		case event.Hold:
			return errDesktopHold
		}
		return nil
	}
}

// observe publishes each step of a desktop plugin's calls.
func (h *companionHub) observe(permissions func(string) []string) func(hostbridge.CallEvent) {
	return func(call hostbridge.CallEvent) {
		if !desktopPlugin(permissions(call.Plugin)) {
			return
		}
		detail := call.Detail
		if len(detail) > 200 {
			detail = detail[:200]
		}
		h.publish(companionEvent{Kind: "desktop", Call: call.Call, Plugin: call.Plugin, Tool: call.Tool, Phase: call.Phase, FromView: call.FromView, Detail: detail})
	}
}

// dispatchCompanionActivity forwards a guest activity snapshot for a terminal
// this application manages.
func (s *Server) dispatchCompanionActivity(raw guestChannelEvent) {
	if raw.Connection == "" || len(raw.Activity) == 0 || len(raw.Activity) > 16<<10 || !json.Valid(raw.Activity) {
		return
	}
	if strings.HasPrefix(raw.Connection, "desktop-") {
		// A Claude Desktop session, read from its transcript in the guest.
		var meta struct {
			Title     string `json:"title"`
			Workspace string `json:"workspace"`
			Closed    bool   `json:"closed"`
		}
		_ = json.Unmarshal(raw.Activity, &meta)
		title := meta.Title
		if title == "" {
			title = "Claude Desktop"
		}
		s.companion.publish(companionEvent{Kind: "activity", TerminalID: raw.Connection, CLISessionID: raw.CLIID,
			Connection: raw.Connection, TerminalTitle: title, WorkspaceName: meta.Workspace, Activity: raw.Activity})
		return
	}
	terminal := s.terminals.forConversation(raw.Connection)
	if terminal == nil {
		return
	}
	terminal.mu.Lock()
	terminalID, title, sharedID, workspace, closed := terminal.id, terminal.title, terminal.sharedID, terminal.workspace, terminal.closed
	terminal.mu.Unlock()
	if terminalID == "" {
		return
	}
	if closed {
		s.companion.forget(terminalID)
		return
	}
	workspaceName := ""
	if workspace != "" {
		if base := filepath.Base(strings.TrimRight(workspace, "/\\")); base != "." && base != "/" && base != "\\" {
			workspaceName = base
		}
	}
	s.companion.publish(companionEvent{Kind: "activity", TerminalID: terminalID, SessionID: sharedID, CLISessionID: raw.CLIID,
		Connection: raw.Connection, TerminalTitle: title, WorkspaceName: workspaceName, Activity: raw.Activity})
}

// companionEvents streams the companion's events to this computer's own
// desktop window only: session titles and progress never go to a browser,
// phone or remote client.
func (s *Server) companionEvents(w http.ResponseWriter, r *http.Request) {
	if !s.hasTrustedView(r) {
		http.Error(w, "桌宠事件仅发送到本机 Cage 窗口", http.StatusForbidden)
		return
	}
	controller := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	events, replay, unsubscribe := s.companion.subscribe()
	defer unsubscribe()
	write := func(event companionEvent) bool {
		payload, err := json.Marshal(event)
		if err != nil {
			return true
		}
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := w.Write([]byte("event: companion\ndata: " + string(payload) + "\n\n")); err != nil {
			return false
		}
		return controller.Flush() == nil
	}
	_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := w.Write([]byte(": connected\n\n")); err != nil || controller.Flush() != nil {
		return
	}
	for _, event := range replay {
		if !write(event) {
			return
		}
	}
	s.notifications.wake() // start the guest watcher now if terminals are open
	life := s.lifetimeContext()
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-life.Done():
			return
		case <-ticker.C:
			_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := w.Write([]byte(": heartbeat\n\n")); err != nil || controller.Flush() != nil {
				return
			}
		case event := <-events:
			if !write(event) {
				return
			}
		}
	}
}

// companionDesktopControl reads or sets the pause, takeover and input hold
// for desktop plugins. Only this computer's own window may change them.
func (s *Server) companionDesktopControl(w http.ResponseWriter, r *http.Request) {
	if !s.hasTrustedView(r) {
		http.Error(w, "仅本机 Cage 窗口可以控制桌面操作", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodGet {
		jsonReply(w, s.companion.control())
		return
	}
	var input struct {
		State string `json:"state"`
		Hold  *bool  `json:"hold"`
	}
	if !readJSON(w, r, &input, 4<<10) {
		return
	}
	event, err := s.companion.setControl(input.State, input.Hold)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	jsonReply(w, event)
}
