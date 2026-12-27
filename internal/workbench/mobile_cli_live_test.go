package workbench

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func liveItem(kind, text string) json.RawMessage {
	data, _ := json.Marshal(map[string]string{"type": kind, "text": text})
	return data
}

func liveReport(status string, from int, items ...json.RawMessage) terminalConversation {
	return terminalConversation{Order: []string{"a", "b"}, Turns: []mobileTurn{{ID: "b", Prompt: "two", Text: "older phones", Status: status, Items: items, ItemsFrom: from}}}
}

func TestLiveMergeRepeatsOnlyWhatAPhoneMissed(t *testing.T) {
	l := &liveConversation{epoch: uuid.NewString()}
	first := liveReport("running", 0, liveItem("thinking", "1"), liveItem("text", "2"))
	first.Turns = append([]mobileTurn{{ID: "a", Prompt: "one", Status: "completed", Items: []json.RawMessage{liveItem("text", "0")}}}, first.Turns...)
	if urgent, err := l.merge(first); err != nil || !urgent {
		t.Fatal(urgent, err)
	}
	earlier := l.current
	if urgent, err := l.merge(liveReport("running", 1, liveItem("text", "2 and more"), liveItem("tool", "3"))); err != nil || urgent {
		t.Fatal("streamed text must not rewrite the saved record at once", urgent, err)
	}
	if string(earlier.Turns[1].Items[1]) != string(liveItem("text", "2")) {
		t.Fatal("a reply under way was changed")
	}
	if urgent, err := l.merge(liveReport("completed", 3, liveItem("text", "4"))); err != nil || !urgent {
		t.Fatal(urgent, err)
	}
	for _, tc := range []struct {
		after          uint64
		turns, from, n int
	}{{0, 2, 0, 4}, {1, 1, 1, 3}, {2, 1, 3, 1}, {3, 0, 0, 0}} {
		order, turns := liveTurns(l.current.Turns, tc.after)
		if len(order) != 2 || len(turns) != tc.turns {
			t.Fatalf("after %d: %d turns", tc.after, len(turns))
		}
		if tc.turns > 0 {
			last := turns[len(turns)-1]
			if last.ItemsFrom != tc.from || len(last.Items) != tc.n || last.Text != "" {
				t.Fatalf("after %d: from %d with %d steps, text %q", tc.after, last.ItemsFrom, len(last.Items), last.Text)
			}
		}
	}
	// A turn that lost its last step tells the phone where to cut.
	if _, err := l.merge(liveReport("completed", 3)); err != nil {
		t.Fatal(err)
	}
	if _, turns := liveTurns(l.current.Turns, 3); len(turns) != 1 || turns[0].ItemsFrom != 3 || len(turns[0].Items) != 0 {
		t.Fatalf("removed step not reported: %+v", turns)
	}
	if _, err := l.merge(liveReport("completed", 9)); err != errLiveGap {
		t.Fatal("a gap was accepted", err)
	}
	if _, err := l.merge(terminalConversation{Order: []string{"unknown"}}); err != errLiveGap {
		t.Fatal("an unknown turn was accepted", err)
	}
}

type liveFixture struct {
	s       *Server
	url     string
	reports chan terminalConversation
	started chan struct{}
	stopped chan struct{}
}

func newLiveFixture(t *testing.T) *liveFixture {
	t.Helper()
	s := testServer(t)
	project, _ := filepath.EvalSymlinks(t.TempDir())
	if err := writePrivate(filepath.Join(s.profile, "environment.json"), map[string]string{"directory": project}); err != nil {
		t.Fatal(err)
	}
	if err := s.rememberSharedProject(project); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	if _, err := s.mobileCLI.create(s.profile, project, id); err != nil {
		t.Fatal(err)
	}
	record, err := s.mobileCLI.record(s.profile, id)
	if err != nil {
		t.Fatal(err)
	}
	record.Terminal, record.CustomTitle = true, "我的名字"
	if err := writePrivate(mobileRecordPath(s.profile, id), record); err != nil {
		t.Fatal(err)
	}
	f := &liveFixture{s: s, url: "/api/mobile/cli/sessions/" + id, reports: make(chan terminalConversation, 8), started: make(chan struct{}, 8), stopped: make(chan struct{}, 8)}
	s.liveConversations.stream = func(ctx context.Context, _ []byte, line func([]byte) error) error {
		f.started <- struct{}{}
		defer func() { f.stopped <- struct{}{} }()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case report := <-f.reports:
				data, _ := json.Marshal(report)
				if err := line(data); err != nil {
					return err
				}
			}
		}
	}
	return f
}

func (f *liveFixture) get(query string) *httptest.ResponseRecorder {
	return request(f.s, "GET", f.url+query, "", "", true)
}

func waitFor(t *testing.T, signal <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for " + what)
	}
}

func TestLiveSessionWaitsAndSendsChanges(t *testing.T) {
	f := newLiveFixture(t)
	first := liveReport("running", 0, liveItem("thinking", "想"))
	first.Order, first.Title, first.ClaudeDesktop = []string{"b"}, "记录里的名字", true
	f.reports <- first
	var reply liveReply
	w := f.get("?live=1")
	if err := json.Unmarshal(w.Body.Bytes(), &reply); w.Code != 200 || err != nil {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	if reply.Title != "我的名字" || !reply.ClaudeDesktop || reply.CanSend == nil || *reply.CanSend || len(reply.Turns) != 1 || len(reply.Turns[0].Items) != 1 {
		t.Fatalf("unexpected first view: %s", w.Body.String())
	}
	query := func() string {
		data, _ := json.Marshal(reply.Live.Seq)
		return "?live=1&after=" + string(data) + "&epoch=" + reply.Live.Epoch
	}
	sent := time.Now()
	if w = f.get(strings.Replace(query(), "live=1", "live=now", 1)); w.Code != 204 || time.Since(sent) > 2*time.Second {
		t.Fatal("a reconnecting phone must not wait for a change", w.Code, time.Since(sent))
	}
	waiting := make(chan *httptest.ResponseRecorder, 1)
	go func() { waiting <- f.get(query()) }()
	select {
	case early := <-waiting:
		t.Fatal("answered without a change", early.Code, early.Body.String())
	case <-time.After(150 * time.Millisecond):
	}
	next := liveReport("running", 1, liveItem("text", "答"))
	next.Order = []string{"b"}
	sent = time.Now()
	f.reports <- next
	select {
	case w = <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("a change did not wake the phone")
	}
	t.Log("change reached the phone's request after", time.Since(sent))
	reply = liveReply{}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || len(reply.Turns) != 1 || reply.Turns[0].ItemsFrom != 1 || !strings.Contains(string(reply.Turns[0].Items[0]), "答") {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	if len(f.started) != 1 {
		t.Fatal("each poll must not start a follower", len(f.started))
	}
	// A phone that kept the cursor of an earlier follower gets everything.
	if w = f.get("?live=1&after=9&epoch=" + uuid.NewString()); w.Code != 200 || !strings.Contains(w.Body.String(), "想") {
		t.Fatal("an unknown cursor must return the whole view", w.Code, w.Body.String())
	}
	for _, bad := range []string{"?live=1&after=1", "?live=1&after=x&epoch=" + reply.Live.Epoch} {
		if w = f.get(bad); w.Code != 400 {
			t.Fatal("invalid cursor accepted", bad, w.Code)
		}
	}
}

func TestLiveSessionRestartsAfterAGapAndEndsWithTheLock(t *testing.T) {
	f := newLiveFixture(t)
	whole := liveReport("running", 0, liveItem("text", "一"))
	whole.Order = []string{"b"}
	gap := liveReport("running", 7, liveItem("text", "缺"))
	gap.Order = []string{"b"}
	f.reports <- gap
	f.reports <- whole
	if w := f.get("?live=1"); w.Code != 200 || !strings.Contains(w.Body.String(), "一") {
		t.Fatal(w.Code, w.Body.String())
	}
	waitFor(t, f.started, "the first follower")
	waitFor(t, f.started, "the follower after a gap")
	waitFor(t, f.stopped, "the first follower to end")
	var reply liveReply
	if err := json.Unmarshal(f.get("?live=1").Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	waiting := make(chan int, 1)
	go func() {
		waiting <- f.get("?live=1&after=1&epoch=" + reply.Live.Epoch).Code
	}()
	time.Sleep(100 * time.Millisecond)
	f.s.account.lock()
	select {
	case code := <-waiting:
		if code != 423 {
			t.Fatal("a locked host answered", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("locking did not end the wait")
	}
	waitFor(t, f.stopped, "the follower to end with the lock")
}

func TestLiveStepReferencesAreChecked(t *testing.T) {
	hash := strings.Repeat("a", 24)
	for reference, want := range map[string]bool{
		"t.0.0." + hash: true, "f.12.3." + hash + "-99.0." + hash: true,
		"": false, "x.0.0." + hash: false, "t.0.0." + hash + "-": false, "t.-1.0." + hash: false, "t.0.0." + hash + "\n": false, "t.0.0.../../etc": false,
	} {
		if stepReference.MatchString(reference) != want {
			t.Errorf("%q", reference)
		}
	}
}
