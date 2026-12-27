package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestDesktopSessionHelper(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	if output, err := exec.Command(python, "-I", "desktop_session_test.py").CombinedOutput(); err != nil {
		t.Fatalf("desktop session helper: %v\n%s", err, output)
	}
}

type desktopSessionFixture struct {
	*liveFixture
	cli      string
	commands []desktopSessionCommand
	answer   desktopSessionAnswer
	hold     chan struct{} // closed: answer at once
	shown    atomic.Int32
	put      atomic.Bool // the window is back to what it showed
}

func newDesktopSessionFixture(t *testing.T) *desktopSessionFixture {
	t.Helper()
	f := &desktopSessionFixture{liveFixture: newLiveFixture(t), answer: desktopSessionAnswer{Done: true}, hold: make(chan struct{})}
	close(f.hold)
	id := f.url[len("/api/mobile/cli/sessions/"):]
	record, err := f.s.mobileCLI.record(f.s.profile, id)
	if err != nil {
		t.Fatal(err)
	}
	record.GuestConfig, f.cli = "/home/cage/.claude", record.CLIID
	if err := writePrivate(mobileRecordPath(f.s.profile, id), record); err != nil {
		t.Fatal(err)
	}
	f.s.desktopDisplayUpdate = func(show bool) error {
		if show {
			f.shown.Add(1)
		}
		return nil
	}
	f.s.desktopSessions.run = func(ctx context.Context, data []byte, answer func(desktopSessionAnswer)) error {
		var command desktopSessionCommand
		if err := json.Unmarshal(data, &command); err != nil {
			return err
		}
		f.commands = append(f.commands, command)
		f.put.Store(false)
		select {
		case <-f.hold:
		case <-ctx.Done():
			return ctx.Err()
		}
		if f.answer == (desktopSessionAnswer{}) {
			return errors.New("helper ended")
		}
		answer(f.answer)
		time.Sleep(30 * time.Millisecond)
		f.put.Store(true)
		return nil
	}
	return f
}

func (f *desktopSessionFixture) send(values map[string]any) (int, mobileSession, string) {
	body := map[string]any{"request_id": uuid.NewString(), "text": "你好", "desktop": true}
	for key, value := range values {
		body[key] = value
	}
	data, _ := json.Marshal(body)
	w := request(f.s, "POST", f.url+"/messages", f.s.origin, string(data), true)
	var view mobileSession
	_ = json.Unmarshal(w.Body.Bytes(), &view)
	return w.Code, view, w.Body.String()
}

func TestMessageGoesThroughDesktopOnce(t *testing.T) {
	f := newDesktopSessionFixture(t)
	id := uuid.NewString()
	for range 2 { // the phone lost the first reply
		code, view, body := f.send(map[string]any{"request_id": id})
		if code != 200 || view.AcknowledgedRequestID != id || view.Held || !view.ClaudeDesktop || view.CanSend == nil || *view.CanSend {
			t.Fatal(code, body)
		}
		if n := len(view.Turns); n != 1 || view.Turns[0].ID != id || view.Turns[0].Prompt != "你好" || view.Turns[0].Status != "queued" {
			t.Fatalf("%+v", view.Turns)
		}
	}
	if len(f.commands) != 1 || f.commands[0].Op != "send" || f.commands[0].CLIID != f.cli || f.commands[0].Config != "/home/cage/.claude" || f.commands[0].Text != "你好" || f.commands[0].Now {
		t.Fatalf("%+v", f.commands)
	}
	if f.shown.Load() == 0 {
		t.Fatal("a hidden window takes no text")
	}
	// Claude is at work: the message joins the turn, no new one begins.
	f.answer.Queued = true
	code, view, body := f.send(map[string]any{"now": true})
	if code != 200 || !view.Held || len(view.Turns) != 0 || len(f.commands) != 2 || !f.commands[1].Now {
		t.Fatal(code, body, f.commands)
	}
	if !f.put.Load() {
		// The next request waits until the window is back.
		if code, _, body := f.send(nil); code != 200 || len(f.commands) != 3 {
			t.Fatal(code, body)
		}
	}
	// One that waits in Desktop already is only hurried.
	if code, view, body := f.send(map[string]any{"waiting": "q1.0", "now": true, "text": "等着的那条"}); code != 200 || len(view.Turns) != 0 || f.commands[len(f.commands)-1].Op != "now" || f.commands[len(f.commands)-1].Text != "等着的那条" {
		t.Fatal(code, body)
	}
}

func TestDesktopRefusalKeepsTheMessageWithThePhone(t *testing.T) {
	f := newDesktopSessionFixture(t)
	for reason, status := range map[string]int{"draft": 422, "missing": 422, "split": 422, "closed": 422, "text": 422, "unsent": 422, "gone": 409} {
		f.answer = desktopSessionAnswer{Error: reason}
		id := uuid.NewString()
		for range 2 {
			if code, _, body := f.send(map[string]any{"request_id": id}); code != status || strings.TrimSpace(body) != desktopSessionFailure(reason).Error() {
				t.Fatal(reason, code, body)
			}
		}
	}
	if len(f.commands) != 7 {
		t.Fatal("a refused request was repeated", len(f.commands))
	}
	f.answer = desktopSessionAnswer{Error: "draft"}
	if code, _, body := f.send(map[string]any{"waiting": "q1.0", "now": true}); code != 422 || !strings.Contains(body, "仍会看到") {
		t.Fatal("a message that waits was reported as not sent", code, body)
	}
	f.commands = f.commands[:7]
	f.answer = desktopSessionAnswer{} // the helper ended without a word
	if code, _, body := f.send(nil); code != 422 || strings.TrimSpace(body) != desktopSessionFailure("unsent").Error() {
		t.Fatal(code, body)
	}
	for name, values := range map[string]map[string]any{"empty": {"text": " "}, "number": {"request_id": "1"}, "too long": {"text": strings.Repeat("a", mobilePromptLimit+1)}, "control": {"text": "a\x00b"}} {
		if code, _, _ := f.send(values); code != http.StatusBadRequest {
			t.Error(name, code)
		}
	}
	f.s.account.lock()
	if code, _, _ := f.send(nil); code == 200 || len(f.commands) != 8 {
		t.Fatal("a locked computer took a message", code)
	}
}

func TestDesktopRequestOutlivesItsPhone(t *testing.T) {
	f := newDesktopSessionFixture(t)
	f.hold = make(chan struct{})
	account := f.s.account.epoch
	id := uuid.NewString()
	run := f.s.runDesktopSession(account, id, desktopSessionCommand{Op: "send", CLIID: f.cli, Config: "/c", Text: "x"})
	select {
	case <-run.done:
		t.Fatal("answered before the window did")
	case <-time.After(50 * time.Millisecond):
	}
	if f.s.runDesktopSession(account, id, desktopSessionCommand{Op: "send"}) != run {
		t.Fatal("a repeated request began a second time")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer cancel()
	if _, ok := f.s.useDesktopWindow(ctx); ok {
		t.Fatal("two requests worked the window at once")
	}
	close(f.hold)
	<-run.done
	if !run.answer.Done {
		t.Fatal(run.answer)
	}
}

func TestAttachmentsBecomeFilesOfDesktop(t *testing.T) {
	cli, folder := uuid.NewString(), strings.Repeat("a", 32)
	base := "/home/cage/.local/share/workbench/cli-attachments/" + cli + "/" + folder
	text, files := desktopAttachments("看这些\n\n<attached_image path=\""+base+".jpg\" />\n\n<attached_file path=\""+base+"/报告 1.pdf\" />", cli)
	if text != "看这些" || len(files) != 2 || files[0] != (desktopSessionFile{base + ".jpg", "image-1.jpg"}) || files[1] != (desktopSessionFile{base + "/报告 1.pdf", "报告 1.pdf"}) {
		t.Fatalf("%q %+v", text, files)
	}
	for _, foreign := range []string{
		"<attached_file path=\"/etc/passwd\" />",
		"<attached_image path=\"" + strings.Replace(base, cli, uuid.NewString(), 1) + ".png\" />",
		"<attached_file path=\"/x/../cli-attachments/" + cli + "/" + folder + "/a\" />",
	} {
		if text, files := desktopAttachments(foreign, cli); text != foreign || len(files) != 0 {
			t.Errorf("%q became %q %+v", foreign, text, files)
		}
	}
}
