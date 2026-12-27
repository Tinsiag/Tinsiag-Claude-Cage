package workbench

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
)

func TestMobileTasksReportTheNewestState(t *testing.T) {
	s := testServer(t)
	account, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, id, seen := &s.mobileNotifications, uuid.NewString(), uint64(0)
	first, _ := h.read(account, "", 0, nil)
	read := func() (mobilelink.TaskEvents, bool) {
		reply, wait := h.read(account, first.Epoch, first.Seq, &seen)
		if reply.Tasks != nil {
			seen = reply.TaskSeq
		}
		return reply, wait == nil
	}
	if reply, ready := read(); !ready || len(reply.Tasks) != 0 {
		t.Fatal("the first request must return the state, even an empty one")
	}
	observe := func(activity string) { s.observeMobileTask("c1", id, "/project", json.RawMessage(activity), false) }
	observe(`{"busy":false}`)
	if _, ready := read(); ready {
		t.Fatal("an idle session is not a task")
	}
	observe(`{"busy":true}`)
	reply, _ := read()
	if len(reply.Tasks) != 1 || reply.Tasks[0].Status != "running" || reply.Tasks[0].StartedMS == 0 {
		t.Fatalf("%+v", reply.Tasks)
	}
	started := reply.Tasks[0].StartedMS
	// A new step follows shortly after; the phone is not woken for each one.
	observe(`{"busy":true,"tool":{"name":"Read","detail":"a.go"}}`)
	observe(`{"busy":true,"tool":{"name":"Edit","detail":"main.go"}}`)
	if _, ready := read(); ready {
		t.Fatal("steps were not held back")
	}
	h.mu.Lock()
	pending := h.tasks.later != nil
	h.mu.Unlock()
	if !pending {
		t.Fatal("the newest step would never be sent")
	}
	// The end of a turn is not held back and carries nothing over.
	observe(`{"busy":true,"stopped":true}`)
	if reply, ready := read(); !ready || len(reply.Tasks) != 0 {
		t.Fatalf("a stopped session is still shown: %+v", reply.Tasks)
	}
	time.Sleep(2 * time.Millisecond)
	observe(`{"busy":true}`)
	if reply, _ := read(); reply.Tasks[0].StartedMS <= started || reply.Tasks[0].Tool != "" {
		t.Fatalf("a new turn continues the old one: %+v", reply.Tasks)
	}
	// Older phones are not told, terminals that are gone are forgotten.
	if reply, _ := h.read(account, first.Epoch, first.Seq, nil); reply.Tasks != nil || reply.TaskSeq == 0 {
		t.Fatal("state sent to a phone that did not ask")
	}
	h.keepTasks([]string{"c1", "c2"}, time.Now())
	if _, ready := read(); ready {
		t.Fatal("an open terminal was forgotten")
	}
	// Claude Desktop's sessions have no terminal. They stay while reported.
	s.observeMobileTask("desktop-x", uuid.NewString(), "/project", json.RawMessage(`{"busy":true,"approvals":1}`), true)
	h.keepTasks(nil, time.Now())
	if reply, ready := read(); !ready || len(reply.Tasks) != 1 || !reply.Tasks[0].Desktop || reply.Tasks[0].Status != "running" {
		t.Fatalf("Claude Desktop's session: %+v", reply.Tasks)
	}
	h.mu.Lock()
	h.tasks.seen["desktop-x"] = time.Now().Add(-time.Minute)
	h.mu.Unlock()
	h.keepTasks(nil, time.Now().Add(-5*time.Second))
	if _, ready := read(); ready {
		t.Fatal("a new guest stream had no time to report")
	}
	h.keepTasks(nil, time.Now().Add(-20*time.Second))
	if reply, ready := read(); !ready || reply.Tasks == nil || len(reply.Tasks) != 0 {
		t.Fatal("a closed terminal is still shown")
	}
	data, _ := json.Marshal(mobilelink.TaskEvents{Tasks: []mobilelink.TaskState{}})
	if !strings.Contains(string(data), `"tasks":[]`) {
		t.Fatal("an empty state must be sent", string(data))
	}
}

func TestOnlyFullyShownCallsAreDecidedFromANotification(t *testing.T) {
	for _, tc := range []struct {
		tool, input string
		detail      string
		complete    bool
	}{
		{"Bash", `{"command":"npm test","description":"run"}`, "npm test", true},
		{"Bash", `{"command":"npm test","dangerouslyDisableSandbox":true}`, "npm test", false},
		{"Bash", `{"command":"npm test\nrm -rf x"}`, "npm test rm -rf x", false},
		{"Bash", `{"command":"echo \u202egnp.exe"}`, "echo  gnp.exe", false},
		{"Bash", `{"command":"` + strings.Repeat("a", 201) + `"}`, strings.Repeat("a", 200) + "…", false},
		{"Bash", `{"command":"  "}`, "  ", false},
		{"Read", `{"file_path":"/etc/hosts"}`, "/etc/hosts", true},
		{"Edit", `{"file_path":"/a.go","old_string":"a","new_string":"b"}`, "/a.go", false},
		{"mcp__x__send", `{"url":"https://example.com","to":"all"}`, "https://example.com", false},
		{"mcp__x__send", `{"anything":1}`, "", false},
	} {
		got := describeApproval(mobileApproval{ID: "x", Tool: tc.tool, Input: json.RawMessage(tc.input)})
		if got.Detail != tc.detail || got.Complete != tc.complete || got.Tool != tc.tool {
			t.Errorf("%s %s: %+v", tc.tool, tc.input, got)
		}
	}
	if got := describeApproval(mobileApproval{ID: "x", Tool: "Bash", Preview: true, Input: json.RawMessage(`{"command":"ls"}`)}); got.Complete {
		t.Error("a shortened request counts as complete")
	}
}
