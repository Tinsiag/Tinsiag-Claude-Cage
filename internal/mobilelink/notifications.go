package mobilelink

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const NotificationPath = "/api/mobile/cli/notifications"

// Notification events deliberately carry no display text from the host.
type TaskEvent struct {
	Workspace  string `json:"-"` // Host-side grant check only.
	Seq        uint64 `json:"seq"`
	Kind       string `json:"kind"`
	SessionID  string `json:"session_id"`
	Status     string `json:"status,omitempty"`
	OccurredMS int64  `json:"occurred_ms,omitempty"`
}

type TaskEvents struct {
	Epoch  string      `json:"epoch"`
	SentMS int64       `json:"sent_ms,omitempty"`
	Seq    uint64      `json:"seq"`
	Events []TaskEvent `json:"events"`
	// TaskSeq tells a phone that this computer reports what runs now, and is
	// its cursor. Tasks is that state; nil means it has not changed.
	TaskSeq uint64      `json:"task_seq,omitempty"`
	Tasks   []TaskState `json:"tasks,omitzero"` // an empty list is sent: nothing runs
}

// TaskState is one session under way, for the ongoing status on a phone. It
// is sent only to a phone that asked for it. The phone puts it into words.
type TaskState struct {
	Workspace string        `json:"-"` // Host-side grant check only.
	SessionID string        `json:"session_id"`
	Status    string        `json:"status"` // running or approval
	Title     string        `json:"title,omitempty"`
	Tool      string        `json:"tool,omitempty"`
	Detail    string        `json:"detail,omitempty"`
	StartedMS int64         `json:"started_ms,omitempty"`
	TurnID    string        `json:"turn_id,omitempty"`
	Approval  *TaskApproval `json:"approval,omitempty"`
	Desktop   bool          `json:"desktop,omitempty"` // run by Claude Desktop: view only
}

// TaskApproval describes the pending tool call. Complete means that Detail
// shows everything it will do, so that it can be decided from a notification.
type TaskApproval struct {
	ID       string `json:"id"`
	Tool     string `json:"tool"`
	Detail   string `json:"detail,omitempty"`
	Complete bool   `json:"complete,omitempty"`
}

// Each connection has an independent cursor. A new stream starts at the
// current position, including after the account is locked and unlocked.
type NotificationCursor struct {
	epoch      string
	seq        uint64
	offsetMS   int64
	calibrated bool
	// Tasks asks for the ongoing status where the computer offers it.
	Tasks   bool
	offered bool
	taskSeq uint64
}

func (c NotificationCursor) Path() string {
	if c.epoch == "" {
		return NotificationPath
	}
	path := NotificationPath + "?after=" + strconv.FormatUint(c.seq, 10) + "&epoch=" + c.epoch
	if c.Tasks && c.offered {
		path += "&tasks=" + strconv.FormatUint(c.taskSeq, 10)
	}
	return path
}

// ForgetTasks makes the next read ask for the whole state of tasks again,
// after the phone dropped the one it had.
func (c *NotificationCursor) ForgetTasks() { c.taskSeq = 0 }

// validNotificationQuery accepts the cursor, followed by that of the tasks.
func validNotificationQuery(raw string) bool {
	if cursor, tasks, ok := strings.Cut(raw, "&tasks="); ok {
		if _, err := strconv.ParseUint(tasks, 10, 64); err != nil || tasks[0] == '+' {
			return false
		}
		return strings.Contains(cursor, "epoch=") && validCursorQuery(cursor)
	}
	return validCursorQuery(raw)
}

// Read returns new events and, when it changed, what is running now.
func (c *NotificationCursor) Read(reply *Reply) ([]TaskEvent, []TaskState, error) {
	if reply.Status != http.StatusOK {
		if reply.Status == http.StatusLocked || reply.Status == http.StatusForbidden || reply.Status == http.StatusUnauthorized {
			*c = NotificationCursor{Tasks: c.Tasks}
		}
		c.ForgetTasks()
		return nil, nil, nil
	}
	var batch TaskEvents
	if json.Unmarshal(reply.Body, &batch) != nil || !epochID.MatchString(batch.Epoch) || batch.Events == nil {
		return nil, nil, errors.New("invalid notification response")
	}
	fresh := batch.Epoch != c.epoch
	if fresh {
		*c = NotificationCursor{epoch: batch.Epoch, seq: batch.Seq, Tasks: c.Tasks}
	}
	// A delayed response overestimates the phone/desktop clock difference.
	// Use the shortest observed delivery delay within this stream. The
	// desktop stamps replies after long polling, including the initial sync.
	if batch.SentMS > 0 {
		offset := time.Now().UnixMilli() - batch.SentMS
		if !c.calibrated || offset < c.offsetMS {
			c.offsetMS, c.calibrated = offset, true
		}
	}
	var tasks []TaskState
	if c.offered = batch.TaskSeq > 0; c.Tasks && batch.Tasks != nil {
		tasks, c.taskSeq = batch.Tasks[:0], batch.TaskSeq
		for _, task := range batch.Tasks {
			if !epochID.MatchString(task.SessionID) || task.Status != "running" && task.Status != "approval" {
				continue
			}
			if c.calibrated && task.StartedMS > 0 {
				task.StartedMS += c.offsetMS
			}
			tasks = append(tasks, task)
		}
	}
	if fresh {
		return nil, tasks, nil
	}
	out := batch.Events[:0]
	for _, ev := range batch.Events {
		if ev.Seq <= c.seq || ev.Seq > batch.Seq || !epochID.MatchString(ev.SessionID) {
			continue
		}
		if ev.Kind != "turn_completed" && ev.Kind != "approval_requested" {
			continue
		}
		if c.calibrated && ev.OccurredMS > 0 && ev.OccurredMS <= batch.SentMS {
			ev.OccurredMS += c.offsetMS
		} else {
			ev.OccurredMS = 0 // Older desktops use visibility at delivery.
		}
		c.seq = ev.Seq
		out = append(out, ev)
	}
	c.seq = max(c.seq, batch.Seq)
	return out, tasks, nil
}
