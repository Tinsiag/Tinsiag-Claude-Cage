package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
)

const testChat = "11111111-1111-4111-8111-111111111111"

func TestDesktopChatModel(t *testing.T) {
	command := desktopChatCommand{ID: uuid.NewString(), Op: "model", Chat: testChat, Model: "Example 7.1"}
	if !command.valid() || !(desktopChatCommand{ID: command.ID, Op: "models"}).valid() {
		t.Fatal("valid model commands refused")
	}
	for _, value := range []string{"", " ", "Example\n7", "Example\x00", strings.Repeat("a", 241)} {
		bad := command
		bad.Model = value
		if bad.valid() {
			t.Fatalf("accepted %q", value)
		}
	}
	for _, op := range []string{"models", "stop", "send"} {
		bad := command
		bad.Op, bad.Chat = op, ""
		if op == "send" {
			bad.Text = "message"
		}
		if bad.valid() {
			t.Fatalf("accepted model on %s", op)
		}
	}
	window := desktopChat{header: desktopChatHeader{Page: "chat", Chat: testChat}, models: []string{command.Model}}
	if window.checkModel(command) != "" {
		t.Fatal("listed model refused")
	}
	command.Model = ".*"
	if window.checkModel(command) != "model_missing" {
		t.Fatal("unlisted model accepted")
	}
	window.header.Busy = true
	if window.checkModel(command) != "model_busy" {
		t.Fatal("busy chat accepted")
	}
	command.Chat = ""
	if window.checkModel(command) != "model_changed" {
		t.Fatal("changed chat accepted")
	}
	for reason, detail := range map[chatFailure]string{"model_button": "模型按钮", "model_menu": "模型菜单", "model_missing": "列表", "model_busy": "等当前回复结束", "model_unconfirmed": "未能确认", "model_changed": "切换聊天"} {
		if !strings.Contains(reason.Error(), detail) || reason.status() != http.StatusConflict {
			t.Errorf("%s: %s", string(reason), reason.Error())
		}
	}
}

func TestDesktopChatEffort(t *testing.T) {
	command := desktopChatCommand{ID: uuid.NewString(), Op: "effort", Chat: testChat, Effort: "Medium"}
	if !command.valid() {
		t.Fatal("valid effort refused")
	}
	for _, value := range []string{"", " ", "Medium ", "a b", "Low\n", "3x", strings.Repeat("a", 33)} {
		bad := command
		bad.Effort = value
		if bad.valid() {
			t.Fatalf("accepted %q", value)
		}
	}
	for _, op := range []string{"models", "model", "stop", "send"} {
		bad := command
		bad.Op = op
		if op == "model" {
			bad.Model = "Example 7.1"
		} else if op == "send" {
			bad.Text = "message"
		}
		if bad.valid() {
			t.Fatalf("accepted effort on %s", op)
		}
	}
	window := desktopChat{header: desktopChatHeader{Page: "chat", Chat: testChat}, models: []string{"Example 7.1"}, efforts: []string{"Low", "Medium"}}
	if got := window.checkModel(command); got != "" {
		t.Fatalf("listed effort refused: %s", got)
	}
	command.Effort = "Max"
	if got := window.checkModel(command); got != "effort_missing" {
		t.Fatalf("unlisted effort: %q", got)
	}
	// Another model can have other efforts, so the list goes with the model.
	if err := window.merge([]byte(`{"page":"chat","chat":"` + testChat + `","model":"Other 6 Low","turns":[],"order":[]}`)); err != nil {
		t.Fatal(err)
	}
	command.Effort = "Medium"
	if got := window.checkModel(command); got != "effort_missing" {
		t.Fatalf("effort of the previous model: %q", got)
	}
	for _, reason := range []chatFailure{"effort_missing", "effort_unconfirmed"} {
		if !strings.Contains(reason.Error(), "思考强度") || reason.status() != http.StatusConflict {
			t.Errorf("%s: %s", string(reason), reason.Error())
		}
	}
}

func TestDesktopChatHelper(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	if output, err := exec.Command(python, "-I", "desktop_chat_test.py").CombinedOutput(); err != nil {
		t.Fatalf("desktop chat helper: %v\n%s", err, output)
	}
}

type chatFixture struct {
	s        *Server
	reports  chan string
	commands chan desktopChatCommand
	started  chan struct{}
	stopped  chan struct{}
	shown    chan bool
	drop     context.CancelFunc
}

func newChatFixture(t *testing.T) *chatFixture {
	t.Helper()
	s := testServer(t)
	room, drop := context.WithCancel(t.Context())
	s.phones.slots = []*phoneSlot{{roomCtx: room, roomProof: "paired"}}
	f := &chatFixture{s: s, reports: make(chan string, 8), commands: make(chan desktopChatCommand, 8), started: make(chan struct{}, 8), stopped: make(chan struct{}, 8), shown: make(chan bool, 8), drop: drop}
	s.desktopDisplayUpdate = func(show bool) error { f.shown <- show; return nil }
	s.desktopChats.stream = func(ctx context.Context, commands <-chan []byte, line func([]byte) error) error {
		f.started <- struct{}{}
		defer func() { f.stopped <- struct{}{} }()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case report := <-f.reports:
				if err := line([]byte(report)); err != nil {
					return err
				}
			case data := <-commands:
				var command desktopChatCommand
				if err := json.Unmarshal(data, &command); err != nil {
					return err
				}
				f.commands <- command
			}
		}
	}
	return f
}

func (f *chatFixture) do(method, query, body, proof string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, f.s.origin+mobilelink.ChatPath+query, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", f.s.origin)
	r.AddCookie(&http.Cookie{Name: f.s.cookieName(), Value: f.s.session})
	r.Header.Set(mobilelink.PhoneRoomHeader, proof)
	w := httptest.NewRecorder()
	f.s.handler().ServeHTTP(w, r)
	return w
}

func (f *chatFixture) get(query string) *httptest.ResponseRecorder {
	return f.do("GET", query, "", "paired")
}

func (f *chatFixture) send(command desktopChatCommand) *httptest.ResponseRecorder {
	data, _ := json.Marshal(command)
	return f.do("POST", "", string(data), "paired")
}

func (f *chatFixture) next(t *testing.T) desktopChatCommand {
	t.Helper()
	select {
	case command := <-f.commands:
		return command
	case <-time.After(5 * time.Second):
		t.Fatal("the helper got no command")
		return desktopChatCommand{}
	}
}

func chatLine(turns, extra string) string {
	return `{"page":"chat","chat":"` + testChat + `","title":"测试","busy":true,"can_send":true,"turns":[` + turns + `],"order":["a"]` + extra + `}`
}

func TestDesktopChatWaitsAndSendsChanges(t *testing.T) {
	f := newChatFixture(t)
	f.reports <- chatLine(`{"id":"a","prompt":"问","status":"running","items":[{"type":"text","text":"一"}]}`, `,"chats":[{"id":"`+testChat+`","title":"测试"}]`)
	var reply desktopChatReply
	w := f.get("?live=1")
	if err := json.Unmarshal(w.Body.Bytes(), &reply); w.Code != 200 || err != nil {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	if reply.Title != "测试" || reply.Chats == nil || len(*reply.Chats) != 1 || len(reply.Turns) != 1 || len(reply.Turns[0].Items) != 1 {
		t.Fatalf("unexpected first view: %s", w.Body.String())
	}
	if !<-f.shown {
		t.Fatal("the window must be shown while a phone follows it")
	}
	query := "&after=" + strconv.FormatUint(reply.Live.Seq, 10) + "&epoch=" + reply.Live.Epoch
	if w = f.get("?live=now" + query); w.Code != 204 {
		t.Fatal("a reconnecting phone must not wait", w.Code)
	}
	waiting := make(chan *httptest.ResponseRecorder, 1)
	go func() { waiting <- f.get("?live=1" + query) }()
	f.reports <- `{"ping":true}`
	select {
	case w = <-waiting:
		t.Fatal("answered without a change", w.Code, w.Body.String())
	case <-time.After(150 * time.Millisecond):
	}
	f.reports <- chatLine(`{"id":"a","prompt":"问","status":"running","items_from":1,"items":[{"type":"text","text":"二"}]}`, "")
	select {
	case w = <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("a change did not wake the phone")
	}
	reply = desktopChatReply{}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || reply.Chats != nil || len(reply.Turns) != 1 || reply.Turns[0].ItemsFrom != 1 || len(reply.Turns[0].Items) != 1 {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	if len(f.started) != 1 {
		t.Fatal("each poll must not start a follower", len(f.started))
	}
	// The phone's pairing ends the wait; the lock ends the follower.
	go func() {
		waiting <- f.get("?live=1&after=" + strconv.FormatUint(reply.Live.Seq, 10) + "&epoch=" + reply.Live.Epoch)
	}()
	time.Sleep(100 * time.Millisecond)
	f.drop()
	select {
	case w = <-waiting:
		if w.Code != http.StatusForbidden {
			t.Fatal("an ended pairing got an answer", w.Code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("an ended pairing did not end the wait")
	}
	f.s.account.lock()
	waitFor(t, f.stopped, "the follower to end with the lock")
	select {
	case show := <-f.shown:
		if show {
			t.Fatal("the window must be hidden again")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the window stayed visible")
	}
}

func TestDesktopChatCommandsRunOnce(t *testing.T) {
	f := newChatFixture(t)
	command := desktopChatCommand{ID: uuid.NewString(), Op: "send", Chat: testChat, Text: "你好\n`x`"}
	replies := make(chan *httptest.ResponseRecorder, 3)
	for range 2 { // The phone repeats a request whose reply it lost.
		go func() { replies <- f.send(command) }()
	}
	if got := f.next(t); !reflect.DeepEqual(got, command) {
		t.Fatalf("the helper got %+v", got)
	}
	f.reports <- `{"done":"` + command.ID + `"}`
	for range 2 {
		if w := <-replies; w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if w := f.send(command); w.Code != 200 || len(f.commands) != 0 {
		t.Fatal("a repeated request ran again", w.Code, len(f.commands))
	}
	for failure, want := range map[string]int{"changed": 409, "draft": 409, "unknown": 409} {
		next := desktopChatCommand{ID: uuid.NewString(), Op: "send", Chat: testChat, Text: "x"}
		go func() { replies <- f.send(next) }()
		f.next(t)
		f.reports <- `{"done":"` + next.ID + `","error":"` + failure + `"}`
		if w := <-replies; w.Code != want || strings.TrimSpace(w.Body.String()) != chatFailure(failure).Error() {
			t.Fatal(failure, w.Code, w.Body.String())
		}
	}
	// A follower that ends leaves the outcome open and is never asked again.
	last := desktopChatCommand{ID: uuid.NewString(), Op: "send", Chat: testChat, Text: "last"}
	go func() { replies <- f.send(last) }()
	f.next(t)
	f.reports <- `{"fail":"closed"}`
	if w := <-replies; w.Code != 409 || !strings.Contains(w.Body.String(), "未能确认") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.send(last); w.Code != 409 || len(f.commands) != 0 {
		t.Fatal("an uncertain message was sent again", w.Code)
	}
	// Repeated after a restart of the host: the first try may have arrived.
	again := desktopChatCommand{ID: uuid.NewString(), Op: "send", Chat: testChat, Text: "x", Again: uuid.NewString()}
	if w := f.send(again); w.Code != 409 || !strings.Contains(w.Body.String(), "未能确认") || len(f.commands) != 0 {
		t.Fatal("a message that may have arrived was sent again", w.Code, w.Body.String())
	}
	again.ID = uuid.NewString()
	f.reports <- chatLine(`{"id":"a","prompt":"问","status":"running","items":[]}`, "")
	var reply desktopChatReply
	if err := json.Unmarshal(f.get("?live=1").Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	again.Again = reply.Live.Epoch
	go func() { replies <- f.send(again) }()
	f.next(t)
	f.reports <- `{"done":"` + again.ID + `"}`
	if w := <-replies; w.Code != 200 {
		t.Fatal("a message that never arrived was refused", w.Code, w.Body.String())
	}
}

func TestDesktopChatReportsWhyItCannotRead(t *testing.T) {
	for failure, want := range map[string]int{"closed": http.StatusPreconditionFailed, "component": http.StatusConflict} {
		f := newChatFixture(t)
		answer := make(chan *httptest.ResponseRecorder, 1)
		go func() { answer <- f.get("?live=1") }()
		waitFor(t, f.started, "the follower")
		time.Sleep(20 * time.Millisecond) // The phone waits when the reason arrives.
		f.reports <- `{"fail":"` + failure + `"}`
		if w := <-answer; w.Code != want || strings.TrimSpace(w.Body.String()) != chatFailure(failure).Error() {
			t.Fatal(failure, w.Code, w.Body.String())
		}
	}
}

func TestDesktopChatRequestsAreChecked(t *testing.T) {
	f := newChatFixture(t)
	id := uuid.NewString()
	for _, command := range []desktopChatCommand{
		{ID: "x", Op: "new"}, {ID: id, Op: "eval"}, {ID: id, Op: "send", Text: "  "}, {ID: id, Op: "send", Text: strings.Repeat("x", chatTextLimit+1)},
		{ID: id, Op: "send", Text: "a\x00"}, {ID: id, Op: "send", Chat: "../x", Text: "a"}, {ID: id, Op: "open"}, {ID: id, Op: "open", Chat: "t" + strings.Repeat("a", 20)},
		{ID: id, Op: "stop", Text: "x"}, {ID: id, Op: "new", Chat: testChat}, {ID: id, Op: "new", Again: "x"},
	} {
		if w := f.send(command); w.Code != 400 {
			t.Errorf("%s %q %.20q: %d", command.Op, command.Chat, command.Text, w.Code)
		}
	}
	for _, proof := range []string{"", "other"} {
		if w := f.do("GET", "?live=1", "", proof); w.Code != http.StatusForbidden {
			t.Error("a client that is not a paired phone read the chat", w.Code)
		}
	}
	if w := f.get("?live=1&after=1"); w.Code != 400 {
		t.Error("invalid cursor accepted", w.Code)
	}
	if len(f.started) != 0 {
		t.Error("an invalid request started a follower")
	}
}

func TestDesktopChatImageScope(t *testing.T) {
	key := "a." + chatAttachments + "." + strings.Repeat("b", 32) + ".png"
	command := desktopChatCommand{ID: uuid.NewString(), Op: "media", Chat: testChat, Media: &mediaChunkRequest{Image: key, Thumbnail: true}}
	if !command.valid() {
		t.Fatal("valid thumbnail refused")
	}
	for _, bad := range []mediaChunkRequest{
		{Image: "../../project.png"}, {Image: strings.Replace(key, chatAttachments, testChat, 1)},
		{Image: key, Reference: "other.png"}, {Image: key, Offset: -1},
		{Image: key, Offset: 1}, {Image: key, Offset: 1, Version: key, Thumbnail: true},
	} {
		command.Media = &bad
		if command.valid() {
			t.Errorf("invalid media request accepted: %+v", bad)
		}
	}
	c := &desktopChat{}
	m := &desktopChats{current: c}
	if err := c.merge([]byte(chatLine(`{"id":"a","prompt_images":["`+key+`"]}`, ""))); err != nil {
		t.Fatal(err)
	}
	if m.showingImage(testChat, key) != c || m.showingImage(uuid.NewString(), key) != nil || m.showingImage(testChat, key+"x") != nil {
		t.Fatal("image was not scoped to the displayed chat and message")
	}
	if err := c.merge([]byte(chatLine(`{"id":"a","prompt":"edited"}`, ""))); err != nil || m.showingImage(testChat, key) != nil {
		t.Fatal("removed picture remained readable", err)
	}
}

func TestDesktopChatImageRequiresPairedPhoneAndCurrentMessage(t *testing.T) {
	f := newChatFixture(t)
	key := "a." + chatAttachments + "." + strings.Repeat("b", 32) + ".jpg"
	command := desktopChatCommand{ID: uuid.NewString(), Op: "media", Chat: testChat, Media: &mediaChunkRequest{Image: key}}
	data, _ := json.Marshal(command)
	if w := f.do("POST", "", string(data), ""); w.Code != http.StatusForbidden {
		t.Fatal("unpaired request", w.Code)
	}
	if w := f.send(command); w.Code != http.StatusForbidden || len(f.started) != 0 {
		t.Fatal("an image read started the desktop", w.Code)
	}
	f.reports <- chatLine(`{"id":"a","prompt_images":["`+key+`"]}`, "")
	if w := f.get("?live=1"); w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	command.Media.Version = "stale"
	if w := f.send(command); w.Code != http.StatusConflict || len(f.commands) != 0 {
		t.Fatal("stale read went to the window", w.Code)
	}
	command.Chat = uuid.NewString()
	if w := f.send(command); w.Code != http.StatusForbidden {
		t.Fatal("another chat could read the picture", w.Code)
	}
}

func TestDesktopChatTakesFilesWithAMessage(t *testing.T) {
	f := newChatFixture(t)
	upload := func(piece mobileDesktopUploadRequest) (int, string) {
		w := f.send(desktopChatCommand{ID: uuid.NewString(), Op: "attach", Upload: &piece})
		var reply struct {
			ID string `json:"upload_id"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &reply)
		return w.Code, reply.ID
	}
	code, id := upload(mobileDesktopUploadRequest{Op: "start", Size: 3, Name: "a.txt"})
	if code != 200 || !mobileID(id) {
		t.Fatal(code, id)
	}
	if code, _ = upload(mobileDesktopUploadRequest{Op: "chunk", UploadID: id, Data: "YWJj"}); code != 200 {
		t.Fatal(code)
	}
	if code, _ = upload(mobileDesktopUploadRequest{Op: "cancel", UploadID: id}); code != 200 || len(f.s.mobileAttachments.uploads) != 0 {
		t.Fatal(code)
	}
	base := "/home/cage/.local/share/workbench/cli-attachments/" + chatAttachments + "/" + strings.Repeat("b", 32)
	replies := make(chan *httptest.ResponseRecorder, 1)
	command := desktopChatCommand{ID: uuid.NewString(), Op: "send", Chat: testChat, Now: true, Attached: []string{base + ".jpg", base + "/报告.pdf", base + ".png"}}
	go func() { replies <- f.send(command) }()
	got := f.next(t)
	want := []desktopSessionFile{{base + ".jpg", "image-1.jpg"}, {base + "/报告.pdf", "报告.pdf"}, {base + ".png", "image-3.png"}}
	if !got.Now || got.Attached != nil || !reflect.DeepEqual(got.Files, want) {
		t.Fatalf("%+v", got)
	}
	f.reports <- `{"done":"` + command.ID + `"}`
	if w := <-replies; w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	for name, command := range map[string]desktopChatCommand{
		"foreign folder": {Op: "send", Chat: testChat, Text: "x", Attached: []string{strings.Replace(base, chatAttachments, testChat, 1) + ".png"}},
		"any path":       {Op: "send", Chat: testChat, Text: "x", Attached: []string{"/etc/passwd"}},
		"a second tag":   {Op: "send", Chat: testChat, Text: "x", Attached: []string{base + `.png" /><attached_file path="` + base + ".png"}},
		"chosen names":   {Op: "send", Chat: testChat, Text: "x", Files: []desktopSessionFile{{"/etc/passwd", "a"}}},
		"empty":          {Op: "send", Chat: testChat},
		"open with file": {Op: "open", Chat: testChat, Attached: []string{base + ".png"}},
		"no piece":       {Op: "attach"},
	} {
		command.ID = uuid.NewString()
		if w := f.send(command); w.Code != 400 || len(f.commands) != 0 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
}
