package workbench

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktopclient"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

func TestCompanionGateStopsOnlyDesktopPluginsCalledByTheModel(t *testing.T) {
	var hub companionHub
	permissions := func(name string) []string {
		switch name {
		case "desktop-control":
			return []string{"screen", "input"}
		case "files":
			return []string{"files"}
		}
		return nil
	}
	gate := hub.gate(permissions)
	desktop := hostbridge.ToolRequest{Plugin: "desktop-control", Tool: "click"}
	if err := gate(desktop); err != nil {
		t.Fatalf("running: %v", err)
	}
	for i, step := range []struct {
		state string
		hold  bool
		want  error
	}{
		{desktopPaused, false, errDesktopPaused},
		{desktopTakenOver, false, errDesktopTakenOver},
		{desktopRunning, true, errDesktopHold},
		{desktopRunning, false, nil},
	} {
		if _, err := hub.setState(step.state); err != nil {
			t.Fatal(err)
		}
		if _, err := hub.setHold("pet", int64(i+1), step.hold); err != nil {
			t.Fatal(err)
		}
		if err := gate(desktop); !errors.Is(err, step.want) {
			t.Fatalf("%s hold=%v: got %v, want %v", step.state, step.hold, err, step.want)
		}
		// A plugin that neither sees the screen nor uses input, and a plugin's
		// own page, are never stopped.
		if err := gate(hostbridge.ToolRequest{Plugin: "files", Tool: "read"}); err != nil {
			t.Fatalf("files plugin stopped: %v", err)
		}
		if err := gate(hostbridge.ToolRequest{Plugin: "desktop-control", Tool: "screenshot", FromView: true}); err != nil {
			t.Fatalf("page call stopped: %v", err)
		}
	}
	if _, err := hub.setState("sleeping"); err == nil {
		t.Fatal("an unknown state was accepted")
	}
}

func TestCompanionHubReplaysStateAndPublishesDesktopCalls(t *testing.T) {
	var hub companionHub
	activity := json.RawMessage(`{"seq":3,"busy":true}`)
	hub.publish(companionEvent{Kind: "activity", TerminalID: "t1", Activity: activity})
	hub.publish(companionEvent{Kind: "activity", TerminalID: "t1", Activity: json.RawMessage(`{"seq":4,"busy":false}`)})
	hub.publish(companionEvent{Kind: "activity", TerminalID: "t2", Activity: activity})
	hub.forget("t2")
	if _, err := hub.setState(desktopPaused); err != nil {
		t.Fatal(err)
	}
	events, replay, stop := hub.subscribe()
	defer stop()
	if len(replay) != 2 || replay[0].Kind != "desktop-control" || replay[0].State != desktopPaused {
		t.Fatalf("replay %+v", replay)
	}
	if replay[1].TerminalID != "t1" || string(replay[1].Activity) != `{"seq":4,"busy":false}` {
		t.Fatalf("replayed %+v, want only the newest state of open terminals", replay[1])
	}
	observe := hub.observe(func(name string) []string {
		if name == "desktop-control" {
			return []string{"screen", "input"}
		}
		return nil
	})
	observe(hostbridge.CallEvent{Call: 7, Plugin: "other", Tool: "x", Phase: hostbridge.CallStarted})
	observe(hostbridge.CallEvent{Call: 8, Plugin: "desktop-control", Tool: "click", Phase: hostbridge.CallStarted})
	select {
	case event := <-events:
		if event.Kind != "desktop" || event.Call != 8 || event.Tool != "click" || event.Phase != "started" {
			t.Fatalf("event %+v", event)
		}
	default:
		t.Fatal("no desktop event")
	}
	select {
	case event := <-events:
		t.Fatalf("unexpected %+v", event)
	default:
	}
}

// holdHub is a hub on a clock the test moves, with its gate for desktop tools.
func holdHub() (*companionHub, func(time.Duration), func() error) {
	now := time.Unix(1_800_000_000, 0)
	hub := &companionHub{now: func() time.Time { return now }}
	gate := hub.gate(func(string) []string { return []string{"screen", "input"} })
	return hub, func(d time.Duration) { now = now.Add(d) }, func() error {
		return gate(hostbridge.ToolRequest{Plugin: "desktop-control", Tool: "screenshot"})
	}
}

func mustHold(t *testing.T, hub *companionHub, owner string, seq int64, hold bool) companionEvent {
	t.Helper()
	event, err := hub.setHold(owner, seq, hold)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func TestCompanionReleasingAHoldKeepsPauseAndTakeover(t *testing.T) {
	for state, want := range map[string]error{desktopPaused: errDesktopPaused, desktopTakenOver: errDesktopTakenOver} {
		hub, _, gate := holdHub()
		mustHold(t, hub, "pet", 1, true)
		if _, err := hub.setState(state); err != nil {
			t.Fatal(err)
		}
		event := mustHold(t, hub, "pet", 2, false)
		if event.State != state || event.Hold {
			t.Fatalf("released hold left %+v", event)
		}
		if err := gate(); !errors.Is(err, want) {
			t.Fatalf("%s after release: %v", state, err)
		}
	}
	// Resuming does not end the hold of a user who is still typing.
	hub, _, gate := holdHub()
	mustHold(t, hub, "pet", 1, true)
	if _, err := hub.setState(desktopRunning); err != nil {
		t.Fatal(err)
	}
	if err := gate(); !errors.Is(err, errDesktopHold) {
		t.Fatalf("resume while typing: %v", err)
	}
}

func TestCompanionHoldIgnoresOvertakenRequests(t *testing.T) {
	hub, _, gate := holdHub()
	// Opened (1), sent (2); the release arrives first.
	mustHold(t, hub, "pet", 2, false)
	if event := mustHold(t, hub, "pet", 1, true); event.Hold || event.HoldSeq != 2 {
		t.Fatalf("a late hold came back: %+v", event)
	}
	if err := gate(); err != nil {
		t.Fatal(err)
	}
	// Typing again (4); the release of before (3) arrives late.
	mustHold(t, hub, "pet", 4, true)
	mustHold(t, hub, "pet", 3, false)
	if err := gate(); !errors.Is(err, errDesktopHold) {
		t.Fatalf("a late release ended a newer hold: %v", err)
	}
	for _, bad := range []struct {
		owner string
		seq   int64
	}{{"", 1}, {"pet", 0}, {strings.Repeat("x", 65), 1}} {
		if _, err := hub.setHold(bad.owner, bad.seq, true); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestCompanionHoldEndsWithoutItsOwner(t *testing.T) {
	hub, advance, gate := holdHub()
	mustHold(t, hub, "pet", 1, true)
	advance(companionHoldLease - time.Second)
	mustHold(t, hub, "pet", 2, true) // renewed while the user types
	advance(companionHoldLease - time.Second)
	if err := gate(); !errors.Is(err, errDesktopHold) {
		t.Fatalf("a renewed hold ended: %v", err)
	}
	// The pet's program is gone; a new one starts and never inherits the hold.
	mustHold(t, hub, "next", 1, false)
	if err := gate(); !errors.Is(err, errDesktopHold) {
		t.Fatalf("another owner released it: %v", err)
	}
	advance(2 * time.Second)
	if err := gate(); err != nil {
		t.Fatalf("a hold without its owner stayed: %v", err)
	}
	mustHold(t, hub, "pet", 1, true)
	if err := gate(); err != nil {
		t.Fatalf("an old request revived it: %v", err)
	}
}

func TestCompanionWindowsHearHoldChangesInOrder(t *testing.T) {
	hub, _, _ := holdHub()
	events, replay, stop := hub.subscribe()
	defer stop()
	mustHold(t, hub, "pet", 1, true)
	mustHold(t, hub, "pet", 2, true) // a renewal is not news
	mustHold(t, hub, "pet", 3, false)
	last := replay[0].Rev
	for _, want := range []bool{true, false} {
		event := <-events
		if event.Hold != want || event.Rev <= last {
			t.Fatalf("event %+v after rev %d, want hold=%v", event, last, want)
		}
		last = event.Rev
	}
	if len(events) != 0 {
		t.Fatal("a renewal was published")
	}
	if last >= 1<<53 {
		t.Fatal("the page cannot represent this revision exactly")
	}
}

func TestCompanionHoldOverHTTPReachesTheGate(t *testing.T) {
	s := testServer(t)
	gate := s.companion.gate(func(string) []string { return []string{"screen", "input"} })
	post := func(body string, trusted bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, s.origin+"/api/companion/desktop-control", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if trusted {
			r.AddCookie(&http.Cookie{Name: s.cookieName() + "-desktop", Value: desktopclient.TrustedViewProof(s.token)})
		}
		w := httptest.NewRecorder()
		s.companionDesktopControl(w, r)
		return w
	}
	for _, step := range []struct {
		body string
		code int
		want error
	}{
		{`{"hold":true,"owner":"pet","seq":1}`, http.StatusOK, errDesktopHold},
		{`{"state":"paused"}`, http.StatusOK, errDesktopPaused},
		{`{"hold":false,"owner":"pet","seq":2}`, http.StatusOK, errDesktopPaused}, // sending a note never resumes
		{`{"state":"running"}`, http.StatusOK, nil},
		{`{"hold":true}`, http.StatusBadRequest, nil},
		{`{"state":"paused","hold":false,"owner":"pet","seq":3}`, http.StatusBadRequest, nil},
		{`{}`, http.StatusBadRequest, nil},
	} {
		w := post(step.body, true)
		if w.Code != step.code {
			t.Fatalf("%s: %d %s", step.body, w.Code, w.Body)
		}
		if err := gate(hostbridge.ToolRequest{Plugin: "desktop-control", Tool: "screenshot"}); !errors.Is(err, step.want) {
			t.Fatalf("after %s: %v, want %v", step.body, err, step.want)
		}
	}
	if w := post(`{"state":"running"}`, false); w.Code != http.StatusForbidden {
		t.Fatalf("another client changed desktop control: %d", w.Code)
	}
}
