package workbench

import (
	"encoding/json"
	"errors"
	"testing"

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
	for _, step := range []struct {
		state string
		hold  bool
		want  error
	}{
		{desktopPaused, false, errDesktopPaused},
		{desktopTakenOver, false, errDesktopTakenOver},
		{desktopRunning, true, errDesktopHold},
		{desktopRunning, false, nil},
	} {
		hold := step.hold
		if _, err := hub.setControl(step.state, &hold); err != nil {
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
	if _, err := hub.setControl("sleeping", nil); err == nil {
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
	paused := false
	if _, err := hub.setControl(desktopPaused, &paused); err != nil {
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
