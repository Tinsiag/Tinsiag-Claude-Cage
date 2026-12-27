package workbench

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/google/uuid"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// A session that Claude Desktop runs stays there. What a phone sends goes
// through Desktop's own window, so that both show the same conversation; see
// desktop_session.py. Where that is impossible the phone can still take the
// session over, as it does for one whose window is closed.

//go:embed desktop_session.py
var desktopSessionHelper string

const desktopSessionLimit = 45 * time.Second // one request, also after its phone is gone

type desktopSessionFile struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

type desktopSessionCommand struct {
	Op     string               `json:"op"` // send, now or stop
	CLIID  string               `json:"cli_id"`
	Config string               `json:"config"`
	Text   string               `json:"text"`
	Now    bool                 `json:"now,omitempty"`
	Files  []desktopSessionFile `json:"files,omitempty"`
}

type desktopSessionAnswer struct {
	Done   bool   `json:"done"`
	Queued bool   `json:"queued"` // Claude is at work and reads it at its next step
	Error  string `json:"error"`
}

// desktopSessionRun is one request. Its answer is valid once done is closed.
type desktopSessionRun struct {
	done   chan struct{}
	answer desktopSessionAnswer
}

type desktopSessions struct {
	mu sync.Mutex
	// runs keeps the outcome of recent requests: a phone that lost the reply
	// repeats the request, and nothing may be sent twice.
	runs  map[string]*desktopSessionRun
	order []string
	// run works the window in the environment. Tests replace it.
	run func(ctx context.Context, command []byte, answer func(desktopSessionAnswer)) error
}

// desktopSessionFailure is a reason the helper gave. Except for "unsent" the
// message is certain not to have gone out.
type desktopSessionFailure string

func (f desktopSessionFailure) Error() string {
	switch string(f) {
	case "closed":
		return "电脑上的 Claude Desktop 没有打开。消息没有发出。"
	case "component":
		return "请先在电脑的 Cage 中更新环境组件，再关闭并重新打开 Claude Desktop，手机才能把消息直接送进去。"
	case "gone":
		return "默认的 Claude Desktop 里没有这段会话，消息没有发出。"
	case "draft":
		return "电脑的 Claude Desktop 输入框里有未发送的内容，消息没有发出。请先在电脑上处理，或稍后再试。"
	case "split":
		return "Claude Desktop 正在并排显示几段会话，消息没有发出。请在电脑上只留一段，或稍后再试。"
	case "question":
		return "Claude Desktop 正在等你确认一项操作，暂时不能输入，消息没有发出。可以在电脑上处理，或转到手机上确认。"
	case "missing":
		return "没有在 Claude Desktop 的侧栏里找到这段会话，消息没有发出。"
	case "focus", "text":
		return "文字没有完整填入 Claude Desktop，已经撤回，消息没有发出，请重试。"
	case "files":
		return "附件没有添加到 Claude Desktop，消息没有发出，请重试。"
	case "unsent":
		return "未能确认消息已经发出。请先查看会话，再决定是否重新发送。"
	case "busy":
		return "电脑正在处理 Claude Desktop 的另一项操作，消息没有发出，请稍后重试。"
	}
	return "Claude Desktop 没有响应这次操作，消息没有发出，请重试。"
}

// A phone reads a session again after 409. 422 is a refusal of Desktop's: it
// keeps the message and offers to take the session over.
func (f desktopSessionFailure) status() int {
	if f == "gone" {
		return http.StatusConflict
	}
	return http.StatusUnprocessableEntity
}

// useDesktopWindow waits for its turn to work the window. Two requests that
// press buttons at the same time would disturb each other.
func (s *Server) useDesktopWindow(ctx context.Context) (release func(), ok bool) {
	for !s.desktopWindow.TryLock() {
		select {
		case <-ctx.Done():
			return nil, false
		case <-time.After(50 * time.Millisecond):
		}
	}
	return s.desktopWindow.Unlock, true
}

// runDesktopSession carries a request out once, whether or not its phone
// stays, and returns the run that holds its outcome.
func (s *Server) runDesktopSession(account context.Context, id string, command desktopSessionCommand) *desktopSessionRun {
	m := &s.desktopSessions
	m.mu.Lock()
	defer m.mu.Unlock()
	if run := m.runs[id]; run != nil {
		return run
	}
	if m.runs == nil {
		m.runs = map[string]*desktopSessionRun{}
	}
	run := &desktopSessionRun{done: make(chan struct{})}
	m.runs[id] = run
	m.order = append(m.order, id)
	if len(m.order) > chatAnswers {
		delete(m.runs, m.order[0])
		m.order = m.order[1:]
	}
	work := m.run
	if work == nil {
		work = s.workDesktopSession
	}
	data, _ := json.Marshal(command)
	ctx, cancel := context.WithTimeout(s.lifetimeContext(), desktopSessionLimit)
	stop := context.AfterFunc(account, cancel)
	go func() {
		defer cancel()
		defer stop()
		var once sync.Once
		settle := func(answer desktopSessionAnswer) {
			once.Do(func() { run.answer = answer; close(run.done) })
		}
		release, ok := s.useDesktopWindow(ctx)
		if !ok {
			settle(desktopSessionAnswer{Error: "busy"})
			return
		}
		defer release()
		// A hidden window reads and works, but takes no typed text. Without a
		// window the helper says what is missing.
		if hide, err := s.acquireDesktopView(); err == nil {
			defer hide()
		}
		if err := work(ctx, data, settle); err != nil {
			_ = diagnostics.New(s.profile).Record("warn", "desktop-session", "operation="+command.Op+" failure=helper_ended")
		}
		settle(desktopSessionAnswer{Error: "unsent"})
	}()
	return run
}

// workDesktopSession runs the helper. It answers as soon as the message is
// out and then puts the window back, which the next request waits for.
func (s *Server) workDesktopSession(ctx context.Context, command []byte, answer func(desktopSessionAnswer)) error {
	loader := fmt.Sprintf(`import os,sys
def part(size):
 data=b""
 while len(data)<size:
  piece=os.read(0,size-len(data))
  if not piece:sys.exit(1)
  data+=piece
 return data
names={"__name__":"desktop_chat"}
exec(compile(part(%d),"desktop_chat","exec"),names)
names["__name__"]="__main__"
exec(compile(part(%d),"desktop_session","exec"),names)
`, len(desktopChatHelper), len(desktopSessionHelper))
	cmd := s.link().Command(ctx, shellescape.QuoteCommand([]string{"/usr/bin/python3", "-I", "-c", loader}))
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = io.MultiReader(strings.NewReader(desktopChatHelper), strings.NewReader(desktopSessionHelper), strings.NewReader(string(command)+"\n"))
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	answered := false
	scanner := bufio.NewScanner(output)
	for scanner.Scan() {
		var reply desktopSessionAnswer
		if json.Unmarshal(scanner.Bytes(), &reply) == nil && (reply.Done || reply.Error != "") {
			answered = true
			answer(reply)
		}
	}
	err = cmd.Wait()
	if err == nil && !answered {
		err = errors.New("no answer")
	}
	return err
}

// desktopSession waits for a request's outcome and reports a refusal itself.
func (s *Server) desktopSession(w http.ResponseWriter, r *http.Request, id string, command desktopSessionCommand) (desktopSessionAnswer, bool) {
	s.account.mu.Lock()
	authorized, account := s.mobileAuthorized(r.Context()), s.account.epoch
	s.account.mu.Unlock()
	if !authorized {
		http.Error(w, errMobileLocked.Error(), http.StatusLocked)
		return desktopSessionAnswer{}, false
	}
	if !s.desktopSessionReady(r.Context()) {
		http.Error(w, "请在电脑启动 Cage，并确保网络检查已放行。", http.StatusUnprocessableEntity)
		return desktopSessionAnswer{}, false
	}
	if command.Config == "" {
		err := desktopSessionFailure("gone")
		http.Error(w, err.Error(), err.status())
		return desktopSessionAnswer{}, false
	}
	run := s.runDesktopSession(account, id, command)
	timeout := time.NewTimer(chatCommandWait)
	defer timeout.Stop()
	select {
	case <-run.done:
		if run.answer.Error != "" {
			err := desktopSessionFailure(run.answer.Error)
			message := err.Error()
			switch command.Op { // no message was to be sent
			case "stop":
				message = "没能停止 Claude Desktop 里的这次运行，请在电脑上停止。"
			case "now":
				message = "没能立即发送。Claude 完成当前步骤后仍会看到这条消息。"
			}
			http.Error(w, message, err.status())
			return desktopSessionAnswer{}, false
		}
		return run.answer, true
	case <-timeout.C:
		// Still under way: the phone asks again with the same number.
		http.Error(w, "电脑还在操作 Claude Desktop，请稍候。", http.StatusServiceUnavailable)
	case <-account.Done():
		http.Error(w, errMobileLocked.Error(), http.StatusLocked)
	case <-r.Context().Done():
	}
	return desktopSessionAnswer{}, false
}

func (s *Server) desktopSessionReady(ctx context.Context) bool {
	return s.desktopSessions.run != nil || s.phoneSurfaceNetwork(ctx) // tests have no environment
}

var attachmentTag = regexp.MustCompile(`\s*<attached_(image|file) path="([^"\n]*/cli-attachments/([0-9a-f-]{36})/([0-9a-f]{32})(?:\.(png|jpg)|/([^/"\n]+)))" />`)

// desktopAttachments takes the attachments of a message out of its text.
// Desktop receives them as its own instead of as names of files.
func desktopAttachments(text, cliID string) (string, []desktopSessionFile) {
	files := []desktopSessionFile{}
	text = attachmentTag.ReplaceAllStringFunc(text, func(tag string) string {
		match := attachmentTag.FindStringSubmatch(tag)
		if match[3] != cliID || strings.Contains(match[2], "/../") {
			return tag
		}
		name := match[6]
		if name == "" {
			name = fmt.Sprintf("image-%d.%s", len(files)+1, match[5])
		}
		files = append(files, desktopSessionFile{Path: match[2], Name: name})
		return ""
	})
	return strings.TrimSpace(text), files
}

type mobileMessageRequest struct {
	ID   string `json:"request_id"`
	Text string `json:"text"`
	// Note asks to hand the message to a working Claude at its next step.
	Note bool `json:"note"`
	// Now asks Claude to turn to it at once instead.
	Now bool `json:"now"`
	// Waiting names a message that is already with the computer: Now is to
	// apply to that one, nothing new is sent.
	Waiting string `json:"waiting"`
	// Desktop sends it in Claude Desktop, which runs the session.
	Desktop bool `json:"desktop"`
}

// sendInDesktop hands a message to the session that Claude Desktop runs.
func (s *Server) sendInDesktop(w http.ResponseWriter, r *http.Request, view mobileSession, input mobileMessageRequest) {
	command := desktopSessionCommand{Op: "send", CLIID: view.mediaCLI, Config: view.mediaConfig, Now: input.Now}
	command.Text, command.Files = desktopAttachments(input.Text, view.mediaCLI)
	if input.Waiting != "" {
		command.Op, command.Files = "now", nil
	}
	answer, ok := s.desktopSession(w, r, input.ID, command)
	if !ok {
		return
	}
	view.ClaudeDesktop, view.CanSend = true, new(bool)
	view.AcknowledgedRequestID, view.Held = input.ID, answer.Queued
	if input.Waiting == "" && !answer.Queued {
		view.Turns = append(view.Turns, mobileTurn{ID: input.ID, Prompt: input.Text, Status: "queued"})
	}
	jsonReply(w, view)
}

// stopInDesktop presses the stop button of the window.
func (s *Server) stopInDesktop(w http.ResponseWriter, r *http.Request, view mobileSession) {
	if _, ok := s.desktopSession(w, r, uuid.NewString(), desktopSessionCommand{Op: "stop", CLIID: view.mediaCLI, Config: view.mediaConfig}); !ok {
		return
	}
	jsonReply(w, view)
}
