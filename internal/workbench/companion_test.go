package workbench

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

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

func TestCompanionPointerTellsOnlyWhereAndWhat(t *testing.T) {
	var hub companionHub
	observe := hub.observe(func(string) []string { return []string{"screen", "input"} })
	events, _, stop := hub.subscribe()
	defer stop()
	call := func(tool, phase, arguments string, result *mcp.CallToolResult) companionEvent {
		t.Helper()
		observe(hostbridge.CallEvent{Call: 1, Plugin: "desktop-control", Tool: tool, Phase: phase, Arguments: arguments, Result: result})
		return <-events
	}
	text := func(text string) *mcp.CallToolResult {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: []byte("picture")}, &mcp.TextContent{Text: text}}}
	}
	// Before any screenshot the companion has to work out the geometry itself.
	if p := call("click", "started", `{"x":10,"y":20}`, nil).Pointer; p == nil || p.Shot != nil || *p.X != 10 || p.Count != 1 || p.Button != "left" {
		t.Fatalf("first click %+v", p)
	}
	call("screenshot", "completed", `{"display":1}`, text("Display 1: 1568x882 pixels, showing the area of 3840x2160 at (-3840, -100) in desktop coordinates. Positions for the other tools on display 1 are pixels of this picture."))
	// A picture of a region or window changes no coordinates.
	call("screenshot", "completed", `{"region":{}}`, text("Display 1, region: the area at (0, 0) of 10x10 pixels of the latest full screenshot, shown at 10x10 pixels."))
	p := call("drag", "started", `{"from_x":1,"from_y":2,"to_x":3.5,"to_y":4,"display":1,"button":"right","secret":"s3cret"}`, nil).Pointer
	if p == nil || p.Shot == nil || *p.Shot != (pointerShot{Width: 1568, Height: 882, X: -3840, Y: -100, Wide: 3840, High: 2160}) || *p.ToX != 3.5 || p.Button != "right" {
		t.Fatalf("drag %+v", p)
	}
	if p := call("scroll", "completed", `{"x":1,"y":2,"down":-3}`, nil).Pointer; p == nil || p.Down != -3 || p.Shot != nil {
		t.Fatalf("scroll on another display %+v", p)
	}
	typed, _ := json.Marshal(call("type_text", "started", `{"text":"hunter2"}`, nil))
	if strings.Contains(string(typed), "hunter2") || !strings.Contains(string(typed), `"action":"type"`) {
		t.Fatalf("typed text left the host: %s", typed)
	}
	// Calls that never act, and arguments the plugin refuses, show nothing.
	for _, step := range [][2]string{{"refused", `{"x":1,"y":2}`}, {"denied", `{"x":1,"y":2}`}, {"requested", `{"x":1,"y":2}`},
		{"started", `{"x":"1","y":2}`}, {"started", `{"x":1}`}, {"started", `{"x":-1,"y":2}`}, {"started", `{"x":1,"y":2,"count":9}`}, {"started", `{"x":1,"y":2,"button":"x"}`}, {"started", `nope`}} {
		if p := call("click", step[0], step[1], nil).Pointer; p != nil {
			t.Fatalf("%v showed %+v", step, p)
		}
	}
	// The plugin's own page is not Claude, and another plugin's "click" means something else.
	observe(hostbridge.CallEvent{Call: 2, Plugin: "desktop-control", Tool: "click", Phase: "started", Arguments: `{"x":1,"y":2}`, FromView: true})
	observe(hostbridge.CallEvent{Call: 3, Plugin: "another", Tool: "click", Phase: "started", Arguments: `{"x":1,"y":2}`})
	if a, b := <-events, <-events; a.Pointer != nil || b.Pointer != nil {
		t.Fatalf("pointers %+v %+v", a.Pointer, b.Pointer)
	}
}

func TestCompanionStalledWindowStillGetsTheLastState(t *testing.T) {
	var hub companionHub
	events, _, stop := hub.subscribe()
	defer stop()
	for i := range 100 {
		hub.publish(companionEvent{Kind: "activity", TerminalID: "t1", Activity: json.RawMessage(`{"seq":` + strconv.Itoa(i) + `,"busy":true}`)})
	}
	hub.publish(companionEvent{Kind: "activity", TerminalID: "t1", Activity: json.RawMessage(`{"seq":100,"busy":false}`)})
	for len(events) > 0 {
		<-events
	}
	replay := hub.missed(events)
	if len(replay) != 2 || string(replay[1].Activity) != `{"seq":100,"busy":false}` {
		t.Fatalf("replay %+v", replay)
	}
	if again := hub.missed(events); again != nil {
		t.Fatalf("replayed twice: %+v", again)
	}
}

func TestCompanionDeliveryOutcomes(t *testing.T) {
	for _, step := range []struct {
		answer channelAnswer
		err    error
		want   string
	}{
		{channelAnswer{OK: true}, nil, "accepted"},
		{channelAnswer{OK: true, Held: true}, nil, "held"},
		{channelAnswer{Error: channelBusyMessage}, nil, "busy"},
		{channelAnswer{Error: "Claude 已暂停，请先继续对话"}, nil, "busy"},
		{channelAnswer{}, errors.New("电脑暂时无法连接运行环境"), "unavailable"},
		{channelAnswer{Error: "同一发送编号已用于另一条消息"}, nil, "failed"},
	} {
		if got, detail := step.answer.outcome(step.err); got != step.want || detail == "" {
			t.Fatalf("%+v %v: %s %q", step.answer, step.err, got, detail)
		}
	}
	// The wording is the channel's own: a change there must not turn "busy" into "failed".
	for _, message := range []string{channelBusyMessage, channelSwitchedMessage, "Claude 已暂停", "此会话正在切换账号", "等待中的补充消息"} {
		if !strings.Contains(cliChannelHelper, `"`+message) {
			t.Fatalf("cli_channel.py no longer says %q", message)
		}
	}
	s := testServer(t)
	w := httptest.NewRecorder()
	s.companionMessage(w, httptest.NewRequest(http.MethodPost, "/api/companion/messages", strings.NewReader(`{}`)))
	if w.Code != http.StatusForbidden {
		t.Fatalf("another client sent a note: %d", w.Code)
	}
}

// A note waits out a short environment operation instead of being refused.
func TestCompanionNoteWaitsForAShortOperation(t *testing.T) {
	s := testServer(t)
	s.op.Lock()
	go func() { time.Sleep(60 * time.Millisecond); s.op.Unlock() }()
	if !s.lockForCompanion(t.Context()) {
		t.Fatal("gave up on a short operation")
	}
	s.op.Unlock()
}
