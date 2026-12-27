package workbench

import (
	"cmp"
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
)

// mobileTasks is what runs in Cage's sessions now, for the ongoing status on
// a phone. Unlike events it is a state: a phone that missed some changes
// needs only the newest. Guarded by mobileNotificationHub.mu.
type mobileTasks struct {
	seq     uint64
	running map[string]mobilelink.TaskState // by guest connection
	seen    map[string]time.Time            // last report of each
	sent    time.Time
	later   *time.Timer
	asked   time.Time // by a phone, which keeps asking while it follows
}

// A phone redraws a system notification for each change, and the system
// limits how often. A new step can wait a moment; an approval or the end of
// a turn cannot.
const mobileTaskInterval = 3 * time.Second

// Claude Desktop does not report that a session of its own was closed.
const desktopTaskSilence = 15 * time.Minute

func (h *mobileNotificationHub) followed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return time.Since(h.tasks.asked) < time.Minute
}

func (t *mobileTasks) list() []mobilelink.TaskState {
	list := make([]mobilelink.TaskState, 0, len(t.running))
	for _, task := range t.running {
		list = append(list, task)
	}
	slices.SortFunc(list, func(a, b mobilelink.TaskState) int {
		return cmp.Or(cmp.Compare(a.StartedMS, b.StartedMS), strings.Compare(a.SessionID, b.SessionID))
	})
	return list
}

func (h *mobileNotificationHub) publishTasksLocked() {
	h.tasks.seq++
	h.tasks.sent = time.Now()
	if h.tasks.later != nil {
		h.tasks.later.Stop()
		h.tasks.later = nil
	}
	h.signalLocked()
}

// setTask changes one task; change returns false to remove it.
func (h *mobileNotificationHub) setTask(connection string, change func(*mobilelink.TaskState) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := &h.tasks
	before, had := t.running[connection]
	next := before
	if !change(&next) {
		if had {
			delete(t.running, connection)
			delete(t.seen, connection)
			h.publishTasksLocked()
		}
		return
	}
	if t.running == nil {
		t.running, t.seen = map[string]mobilelink.TaskState{}, map[string]time.Time{}
	}
	t.seen[connection] = time.Now()
	if had && before == next {
		return
	}
	t.running[connection] = next
	step := before
	step.Tool, step.Detail = next.Tool, next.Detail
	wait := mobileTaskInterval - time.Since(t.sent)
	if !had || step != next || wait <= 0 {
		h.publishTasksLocked()
	} else if t.later == nil {
		t.later = time.AfterFunc(wait, func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			if t.later != nil {
				h.publishTasksLocked()
			}
		})
	}
}

func (h *mobileNotificationHub) clearTasks() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.tasks.running) > 0 {
		clear(h.tasks.running)
		clear(h.tasks.seen)
		h.publishTasksLocked()
	}
}

// keepTasks forgets the tasks of terminals that are gone, and those of Claude
// Desktop that the guest stream, started then, did not report again.
func (h *mobileNotificationHub) keepTasks(connections []string, started time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	removed := false
	for connection, task := range h.tasks.running {
		gone := !slices.Contains(connections, connection)
		if task.Desktop {
			seen := h.tasks.seen[connection]
			gone = time.Since(seen) > desktopTaskSilence || seen.Before(started) && time.Since(started) > 10*time.Second
		}
		if gone {
			delete(h.tasks.running, connection)
			delete(h.tasks.seen, connection)
			removed = true
		}
	}
	if removed {
		h.publishTasksLocked()
	}
}

// observeMobileTask follows the guest's activity snapshots of a session.
func (s *Server) observeMobileTask(connection, sessionID, workspace string, activity json.RawMessage, desktop bool) {
	var now struct {
		Seq       int64 `json:"seq"`
		Busy      bool  `json:"busy"`
		Closed    bool  `json:"closed"`
		Stopped   bool  `json:"stopped"`
		Approvals int   `json:"approvals"`
		Tool      *struct {
			Name   string `json:"name"`
			Detail string `json:"detail"`
		} `json:"tool"`
	}
	if !mobileID(sessionID) || workspace == "" || json.Unmarshal(activity, &now) != nil {
		return
	}
	// Claude Desktop answers its own requests.
	waiting := now.Approvals > 0 && !now.Closed && !desktop
	title := s.mobileTaskTitle(sessionID)
	s.mobileNotifications.setTask(connection, func(task *mobilelink.TaskState) bool {
		if !waiting && (!now.Busy || now.Closed || now.Stopped) {
			return false
		}
		if desktop {
			// Once taken over, the session reports from its terminal.
			for _, other := range s.mobileNotifications.tasks.running {
				if other.SessionID == sessionID && !other.Desktop {
					return false
				}
			}
		}
		if task.SessionID != sessionID {
			*task = mobilelink.TaskState{SessionID: sessionID, StartedMS: time.Now().UnixMilli()}
		}
		task.Workspace, task.Title, task.Desktop = workspace, title, desktop
		if waiting {
			task.Status = "approval"
			return true
		}
		task.Status, task.Approval, task.Tool, task.Detail = "running", nil, "", ""
		if now.Tool != nil {
			task.Tool, task.Detail = now.Tool.Name, now.Tool.Detail
		}
		return true
	})
	if waiting {
		go s.describeMobileTask(connection, sessionID)
	}
}

func (s *Server) mobileTaskTitle(sessionID string) string {
	m := &s.mobileCLI
	m.mu.Lock()
	defer m.mu.Unlock()
	summary, ok := m.catalog[sessionID]
	if !ok {
		return ""
	}
	title := cmp.Or(summary.CustomTitle, summary.Title)
	if utf8.RuneCountInString(title) > 60 {
		title = string([]rune(title)[:60]) + "…"
	}
	return title
}

// describeMobileTask adds the pending tool call, read from the conversation
// that the phone's decision is checked against.
func (s *Server) describeMobileTask(connection, sessionID string) {
	epoch, ok := s.account.access()
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(epoch, 10*time.Second)
	defer cancel()
	view, err := s.terminalConversationView(ctx, sessionID)
	if err != nil || len(view.Turns) == 0 {
		return
	}
	last := view.Turns[len(view.Turns)-1]
	if last.Approval == nil {
		return
	}
	approval := describeApproval(*last.Approval)
	s.mobileNotifications.setTask(connection, func(task *mobilelink.TaskState) bool {
		if task.SessionID == sessionID && task.Status == "approval" && (task.Approval == nil || *task.Approval != approval) {
			task.TurnID, task.Approval = last.ID, &approval
		}
		return task.SessionID != ""
	})
}

const approvalDetailLimit = 200

var approvalToolName = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,80}$`)

// describeApproval names the call's one decisive argument. Anything it does
// not show makes it incomplete: the user then decides in the conversation.
func describeApproval(approval mobileApproval) mobilelink.TaskApproval {
	result := mobilelink.TaskApproval{ID: approval.ID}
	if !approvalToolName.MatchString(approval.Tool) {
		return result
	}
	result.Tool = approval.Tool
	shown := map[string]struct {
		key   string
		other []string
	}{
		"Bash":       {"command", []string{"description", "timeout"}},
		"PowerShell": {"command", []string{"description", "timeout"}},
		"Read":       {"file_path", []string{"offset", "limit"}},
		"WebSearch":  {"query", nil},
	}[approval.Tool]
	var input map[string]any
	if json.Unmarshal(approval.Input, &input) != nil {
		return result
	}
	key, complete := shown.key, shown.key != "" && !approval.Preview
	if key == "" {
		for _, name := range []string{"file_path", "notebook_path", "url", "path"} {
			if _, ok := input[name].(string); ok {
				key = name
				break
			}
		}
	}
	detail, ok := input[key].(string)
	if !ok {
		return result
	}
	for name := range input {
		complete = complete && (name == key || slices.Contains(shown.other, name))
	}
	// Line breaks and invisible or direction characters could make a command
	// look like another one.
	plain := strings.Map(func(r rune) rune {
		if r == ' ' || unicode.IsPrint(r) && !unicode.Is(unicode.Cf, r) {
			return r
		}
		complete = false
		return ' '
	}, detail)
	if utf8.RuneCountInString(plain) > approvalDetailLimit {
		complete = false
		plain = string([]rune(plain)[:approvalDetailLimit]) + "…"
	}
	result.Detail, result.Complete = plain, complete && strings.TrimSpace(plain) != ""
	return result
}
