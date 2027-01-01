package workbench

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"al.essio.dev/pkg/shellescape"
	"github.com/google/uuid"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// Claude Desktop's Chat keeps no history on this computer. A follower in the
// environment reads what its window shows and works its controls for a paired
// phone; see desktop_chat.py. Reports use the form of the session follower.

//go:embed desktop_chat.py
var desktopChatHelper string

const (
	chatCommandWait = 35 * time.Second // below the link's response timeout
	chatTextLimit   = 32 << 10
	chatAnswers     = 64
)

type desktopChatEntry struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type desktopChatHeader struct {
	// Page is chat, new, or other while the window shows something else.
	Page    string `json:"page"`
	Chat    string `json:"chat"`
	Title   string `json:"title"`
	Busy    bool   `json:"busy"`
	CanSend bool   `json:"can_send"`
	Draft   bool   `json:"draft,omitempty"`
	Model   string `json:"model,omitempty"`
	Earlier bool   `json:"earlier,omitempty"`
	Choice  bool   `json:"choice,omitempty"`
}

type desktopChatReport struct {
	desktopChatHeader
	Turns  []mobileTurn        `json:"turns"`
	Order  []string            `json:"order"`
	Chats  *[]desktopChatEntry `json:"chats,omitempty"`
	Ping   bool                `json:"ping,omitempty"`
	Done   string              `json:"done,omitempty"`
	Error  string              `json:"error,omitempty"`
	Models []string            `json:"models,omitempty"`
	// Efforts are the thinking efforts of the current model, if it has any.
	Efforts []string `json:"efforts,omitempty"`
	Fail    string   `json:"fail,omitempty"`
}

type desktopChatReply struct {
	desktopChatHeader
	Live  liveCursor          `json:"live"`
	Turns []mobileTurn        `json:"turns"`
	Order []string            `json:"order"`
	Chats *[]desktopChatEntry `json:"chats,omitempty"`
}

type desktopChatCommand struct {
	ID    string `json:"id"`
	Op    string `json:"op"`
	Chat  string `json:"chat,omitempty"`
	Text  string `json:"text,omitempty"`
	Model string `json:"model,omitempty"`
	// Effort is one of the choices that came with the models.
	Effort string `json:"effort,omitempty"`
	// Now stops the reply under way and sends the message in its place.
	Now bool `json:"now,omitempty"`
	// Attached names files that were uploaded for this message.
	Attached []string             `json:"attached,omitempty"`
	Files    []desktopSessionFile `json:"files,omitempty"` // for the helper, never from a phone
	// Upload is one piece of a file, see receiveAttachment.
	Upload *mobileDesktopUploadRequest `json:"upload,omitempty"`
	Media  *mediaChunkRequest          `json:"media,omitempty"`
	// Again marks a repeated request with the epoch the phone saw first.
	Again string `json:"again,omitempty"`
}

// The chat helper keeps cleaned phone pictures in this temporary folder.
// Only references in the currently displayed conversation are readable.
const chatAttachments = "c4a7c4a7-0000-4000-8000-000000000000"

var chatImage = regexp.MustCompile(`^a\.` + chatAttachments + `\.[0-9a-f]{32}\.(png|jpg)$`)

var chatEffort = regexp.MustCompile(`^[A-Za-z][\w-]{0,31}$`)

var chatKey = regexp.MustCompile(`^(?:[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}|t[0-9a-f]{20})?$`)

func (c desktopChatCommand) valid() bool {
	if c.Op != "model" && c.Model != "" || c.Op != "effort" && c.Effort != "" {
		return false
	}
	if !mobileID(c.ID) || !chatKey.MatchString(c.Chat) || c.Again != "" && !mobileID(c.Again) || c.Files != nil {
		return false
	}
	if c.Op != "send" && (len(c.Attached) > 0 || c.Now) || c.Op != "attach" && c.Upload != nil || c.Op != "media" && c.Media != nil || len(c.Attached) > maxMobileAttachments {
		return false
	}
	switch c.Op {
	case "models":
		return c.Text == ""
	case "model":
		return c.Text == "" && len(c.Model) <= 240 && strings.Join(strings.Fields(c.Model), " ") == c.Model && c.Model != "" && !strings.ContainsRune(c.Model, 0)
	case "effort":
		return c.Text == "" && chatEffort.MatchString(c.Effort)
	case "send":
		return (strings.TrimSpace(c.Text) != "" || len(c.Attached) > 0) && len(c.Text) <= chatTextLimit && utf8.ValidString(c.Text) && !strings.ContainsRune(c.Text, 0)
	case "attach":
		return c.Upload != nil && c.Chat == "" && c.Text == ""
	case "media":
		m := c.Media
		return c.Chat != "" && c.Text == "" && c.Again == "" && m != nil && m.Reference == "" && chatImage.MatchString(m.Image) &&
			m.Offset >= 0 && m.Offset < maxImageBytes && (m.Offset == 0 || !m.Thumbnail && m.Version != "")
	case "open":
		return validCLIUUID(c.Chat) && c.Text == ""
	case "new", "stop", "earlier", "list", "start":
		return c.Chat == "" && c.Text == ""
	}
	return false
}

type chatOutcome struct {
	failure         string
	models, efforts []string
}

// choosesModel tells whether the command only works the model menu.
func (c desktopChatCommand) choosesModel() bool {
	return c.Op == "models" || c.Op == "model" || c.Op == "effort"
}

// desktopChat is the follower of the one window all paired phones share.
type desktopChat struct {
	cancel   context.CancelFunc
	commands chan []byte

	mu       sync.Mutex
	epoch    string
	seq      uint64
	header   desktopChatHeader
	turns    []mobileTurn
	chats    *[]desktopChatEntry
	chatsSeq uint64
	err      error
	changed  chan struct{}
	waiting  int
	idle     *time.Timer
	pending  map[string]chan chatOutcome
	models   []string
	efforts  []string
}

type desktopChats struct {
	mu      sync.Mutex
	current *desktopChat
	// answers keeps the outcome of recent commands: a phone that lost the
	// reply repeats the request, and nothing may be sent twice.
	answers map[string]chan chatOutcome
	order   []string
	// stream runs the follower in the environment. Tests replace it.
	stream func(ctx context.Context, commands <-chan []byte, line func([]byte) error) error
}

// chatFailure is a reason the follower gave for ending or refusing.
type chatFailure string

func (f chatFailure) Error() string {
	switch string(f) {
	case "model_button":
		return "找不到 Claude Desktop 输入框旁的模型按钮。"
	case "model_menu":
		return "未能读取可选模型，请在电脑上检查模型菜单。"
	case "model_missing":
		return "该模型不在当前可选列表中，请重新打开模型菜单。"
	case "model_unconfirmed":
		return "未能确认模型已切换，请检查电脑上的模型按钮。"
	case "effort_missing":
		return "当前模型没有这个思考强度，请重新打开菜单。"
	case "effort_unconfirmed":
		return "未能确认思考强度已切换，请检查电脑上的模型按钮。"
	case "model_busy":
		return "等当前回复结束再切换。"
	case "model_changed":
		return "电脑上已切换聊天，请重新打开模型菜单。"
	case "closed":
		return "电脑上的 Claude Desktop 没有打开。"
	case "component":
		return "请先在电脑的 Cage 中更新环境组件，再关闭并重新打开 Claude Desktop，手机才能读取聊天文字。"
	case "draft":
		return "电脑的输入框里有未发送的内容，请先在电脑上处理。消息没有发出。"
	case "busy":
		return "Claude 还在回复，请等它结束或先停止。消息没有发出。"
	case "changed":
		return "电脑上已切换到另一段聊天，请确认后再发送。消息没有发出。"
	case "focus":
		return "电脑暂时无法输入文字，消息没有发出，请重试。"
	case "text":
		return "文字没有完整填入，消息没有发出。内容留在电脑的输入框里，请在电脑上检查。"
	case "unsent":
		return "未能确认消息已经发出。请先查看聊天，再决定是否重新发送。"
	case "missing":
		return "这段聊天不在电脑侧栏的最近列表里，请先在电脑上打开它。"
	case "earlier":
		return "没有读到更早的消息，请重试。"
	case "files":
		return "附件没有添加到 Claude Desktop，消息没有发出，请重试。"
	}
	return "Claude Desktop 没有响应这次操作，请重试，或从「更多」打开画面查看。"
}

func (f chatFailure) status() int {
	if f == "closed" {
		return http.StatusPreconditionFailed
	}
	return http.StatusConflict
}

func (c *desktopChat) signalLocked() {
	if c.changed != nil {
		close(c.changed)
		c.changed = nil
	}
}

func (c *desktopChat) merge(line []byte) error {
	var report desktopChatReport
	if err := json.Unmarshal(line, &report); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case report.Fail != "":
		return chatFailure(report.Fail)
	case report.Ping:
		return nil
	case report.Done != "":
		if reply := c.pending[report.Done]; reply != nil {
			delete(c.pending, report.Done)
			if report.Models != nil {
				c.models, c.efforts = report.Models, report.Efforts
			}
			reply <- chatOutcome{report.Error, report.Models, report.Efforts}
		}
		return nil
	}
	next := c.seq + 1
	turns, err := mergeTurns(c.turns, report.Turns, report.Order, next)
	if err != nil {
		return err
	}
	if c.header.Chat != report.Chat || c.header.Page != report.Page || c.header.Model != report.Model || report.Busy {
		c.models, c.efforts = nil, nil
	}
	c.header, c.turns, c.seq = report.desktopChatHeader, turns, next
	if report.Chats != nil {
		c.chats, c.chatsSeq = report.Chats, next
	}
	c.signalLocked()
	return nil
}

func (c *desktopChat) read(after liveCursor) (*desktopChatReply, <-chan struct{}, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return nil, nil, c.err
	}
	at := liveCursor{Epoch: c.epoch, Seq: c.seq}
	if c.seq == 0 || after == at {
		if c.changed == nil {
			c.changed = make(chan struct{})
		}
		return nil, c.changed, nil
	}
	seq := after.Seq
	if after.Epoch != at.Epoch {
		seq = 0
	}
	reply := &desktopChatReply{desktopChatHeader: c.header, Live: at}
	reply.Order, reply.Turns = liveTurns(c.turns, seq)
	if c.chatsSeq > seq {
		reply.Chats = c.chats
	}
	return reply, nil, nil
}

func (c *desktopChat) enter() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waiting++
	if c.idle != nil {
		c.idle.Stop()
		c.idle = nil
	}
}

func (c *desktopChat) leave() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waiting--
	if c.waiting == 0 {
		c.idle = time.AfterFunc(liveIdle, c.cancel)
	}
}

// desktopChat returns the running follower or starts one.
func (s *Server) desktopChat(account context.Context) *desktopChat {
	m := &s.desktopChats
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current != nil {
		return m.current
	}
	ctx, cancel := context.WithCancel(s.lifetimeContext())
	c := &desktopChat{cancel: cancel, commands: make(chan []byte, 8), epoch: uuid.NewString(), pending: map[string]chan chatOutcome{}}
	m.current = c
	stream := m.stream
	if stream == nil {
		stream = s.streamDesktopChat
	}
	stop := context.AfterFunc(account, cancel)
	go func() {
		defer stop()
		defer cancel()
		// A hidden window reads and works, but takes no typed text.
		release, err := s.acquireDesktopView()
		if err == nil {
			err = stream(ctx, c.commands, c.merge)
			release()
		}
		var failure chatFailure
		switch {
		case ctx.Err() != nil || errors.Is(err, errLiveGap):
			err = errLiveRestart
		case !errors.As(err, &failure):
			_ = diagnostics.New(s.profile).Record("warn", "desktop-chat", "chat follower ended")
			err = errors.New("电脑暂时无法读取 Claude Desktop 的聊天。")
		}
		m.mu.Lock()
		if m.current == c {
			m.current = nil
		}
		m.mu.Unlock()
		c.mu.Lock()
		defer c.mu.Unlock()
		c.err = err
		for id, reply := range c.pending {
			delete(c.pending, id)
			reply <- chatOutcome{failure: "unsent"}
		}
		c.signalLocked()
	}()
	return c
}

// streamDesktopChat sends the helper ahead of the commands on one input.
func (s *Server) streamDesktopChat(ctx context.Context, commands <-chan []byte, line func([]byte) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	loader := fmt.Sprintf(`import os,sys
b=b""
while len(b)<%d:
 p=os.read(0,%d-len(b))
 if not p:sys.exit(1)
 b+=p
exec(compile(b,"desktop_chat","exec"),{"__name__":"__main__"})
`, len(desktopChatHelper), len(desktopChatHelper))
	cmd := s.link().Command(ctx, shellescape.QuoteCommand([]string{"/usr/bin/python3", "-I", "-c", loader}))
	cmd.WaitDelay = 2 * time.Second
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	written := make(chan struct{})
	go func() {
		defer close(written)
		defer input.Close() // The follower leaves when its input ends.
		if _, err := input.Write([]byte(desktopChatHelper)); err != nil {
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case command := <-commands:
				if _, err := input.Write(append(command, '\n')); err != nil {
					return
				}
			}
		}
	}()
	scanner := bufio.NewScanner(output)
	scanner.Buffer(make([]byte, 64<<10), liveLine)
	for err == nil && scanner.Scan() {
		err = line(scanner.Bytes())
	}
	if err == nil {
		err = scanner.Err()
	}
	cancel()
	<-written
	ended := cmd.Wait()
	if err == nil {
		err = ended
	}
	if err == nil {
		err = errors.New("chat follower ended")
	}
	return err
}

// chatPhone checks what every chat request needs and returns the unlock
// period and the phone's connection.
func (s *Server) chatPhone(w http.ResponseWriter, r *http.Request) (account, room context.Context, ok bool) {
	s.account.mu.Lock()
	authorized := s.mobileAuthorized(r.Context())
	account = s.account.epoch
	s.account.mu.Unlock()
	if !authorized {
		http.Error(w, errMobileLocked.Error(), http.StatusLocked)
		return nil, nil, false
	}
	room = s.pairedPhoneRoom(r)
	if room == nil || room.Err() != nil {
		http.Error(w, "请通过电脑 Cage 的二维码或配对码连接这台主机，再打开聊天。", http.StatusForbidden)
		return nil, nil, false
	}
	if !s.phoneSurfaceReady(r.Context()) {
		http.Error(w, "请在电脑启动 Cage，并确保网络检查已放行。", http.StatusConflict)
		return nil, nil, false
	}
	return account, room, true
}

func (s *Server) phoneSurfaceReady(ctx context.Context) bool {
	if s.desktopChats.stream != nil { // tests have no environment
		return true
	}
	return s.phoneSurfaceNetwork(ctx)
}

func chatError(w http.ResponseWriter, err error) {
	status := http.StatusServiceUnavailable
	var failure chatFailure
	if errors.As(err, &failure) {
		status = failure.status()
	}
	http.Error(w, err.Error(), status)
}

// opening reports a start of Claude Desktop that is under way.
func (s *Server) desktopOpening() bool {
	job := s.jobs.snapshot()
	return job.Running && job.Kind == "claude-desktop-start"
}

func (s *Server) mobileChatLive(w http.ResponseWriter, r *http.Request) {
	after, ok := liveQuery(r)
	if !ok {
		http.Error(w, "会话版本无效", http.StatusBadRequest)
		return
	}
	account, room, ok := s.chatPhone(w, r)
	if !ok {
		return
	}
	if s.desktopOpening() {
		http.Error(w, "正在打开电脑上的 Claude Desktop", http.StatusTooEarly)
		return
	}
	hold := liveWait
	if r.URL.Query().Get("live") == "now" {
		hold = 0
	}
	timeout := time.NewTimer(hold)
	defer timeout.Stop()
	ctx := r.Context()
	c := s.desktopChat(account)
	for {
		reply, changed, err := c.read(after)
		if errors.Is(err, errLiveRestart) && ctx.Err() == nil && account.Err() == nil && s.lifetimeContext().Err() == nil {
			// The ended follower makes room for its successor right away.
			select {
			case <-ctx.Done():
			case <-time.After(20 * time.Millisecond):
			}
			c = s.desktopChat(account)
			continue
		}
		if errors.Is(err, chatFailure("closed")) {
			if job := s.jobs.snapshot(); job.Kind == "claude-desktop-start" && !job.Running && job.Error != "" {
				http.Error(w, "电脑上的 Claude Desktop 未能启动，请在电脑上查看操作详情", http.StatusPreconditionFailed)
				return
			}
		}
		if err != nil {
			chatError(w, err)
			return
		}
		if reply != nil {
			jsonReply(w, reply)
			c.enter() // Restart the idle time between two polls.
			c.leave()
			return
		}
		c.enter()
		expired := false
		select {
		case <-changed:
		case <-timeout.C:
			expired = true
		case <-account.Done():
		case <-room.Done():
		case <-ctx.Done():
		case <-s.lifetimeContext().Done():
		}
		c.leave()
		switch {
		case account.Err() != nil:
			http.Error(w, errMobileLocked.Error(), http.StatusLocked)
			return
		case room.Err() != nil:
			http.Error(w, "手机配对已失效", http.StatusForbidden)
			return
		case ctx.Err() != nil || s.lifetimeContext().Err() != nil:
			return
		case expired && after == (liveCursor{}):
			http.Error(w, "电脑读取 Claude Desktop 超时，请重试。", http.StatusServiceUnavailable)
			return
		case expired:
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
}

func (s *Server) mobileChatCommand(w http.ResponseWriter, r *http.Request) {
	var command desktopChatCommand
	if !readJSON(w, r, &command, 72<<10) {
		return
	}
	if !command.valid() {
		http.Error(w, "聊天操作无效", http.StatusBadRequest)
		return
	}
	account, room, ok := s.chatPhone(w, r)
	if !ok {
		return
	}
	if command.Op == "start" {
		s.startDesktopForChat(w)
		return
	}
	if command.Op == "attach" {
		s.receiveAttachment(w, r, *command.Upload, "chat", chatAttachments)
		return
	}
	if command.Op == "media" {
		s.mobileChatImage(w, r, account, room, command.Chat, *command.Media)
		return
	}
	for _, path := range command.Attached {
		_, files := desktopAttachments(`<attached_file path="`+path+`" />`, chatAttachments)
		if len(files) != 1 {
			http.Error(w, "附件已失效，请重新添加", http.StatusBadRequest)
			return
		}
		if len(command.Attached) > 1 && strings.HasPrefix(files[0].Name, "image-1.") {
			files[0].Name = fmt.Sprintf("image-%d%s", len(command.Files)+1, path[strings.LastIndex(path, "."):])
		}
		command.Files = append(command.Files, files[0])
	}
	command.Attached = nil
	timeout := time.NewTimer(chatCommandWait)
	defer timeout.Stop()
	turn, cancel := context.WithTimeout(r.Context(), chatCommandWait)
	defer cancel()
	release, ok := s.useDesktopWindow(turn)
	if !ok {
		chatError(w, chatFailure("page"))
		return
	}
	defer release()
	outcome := s.runChatCommand(account, command)
	select {
	case result := <-outcome:
		outcome <- result // for a repeated request
		if result.failure != "" {
			if result.failure == "unsent" && command.choosesModel() {
				chatError(w, chatFailure("model_unconfirmed"))
				return
			}
			chatError(w, chatFailure(result.failure))
			return
		}
		if command.Op == "models" {
			jsonReply(w, map[string]any{"ok": true, "models": result.models, "efforts": result.efforts})
			return
		}
		jsonReply(w, map[string]bool{"ok": true})
	case <-timeout.C:
		if command.choosesModel() {
			chatError(w, chatFailure("model_unconfirmed"))
			return
		}
		chatError(w, chatFailure("unsent"))
	case <-account.Done():
		http.Error(w, errMobileLocked.Error(), http.StatusLocked)
	case <-room.Done():
		http.Error(w, "手机配对已失效", http.StatusForbidden)
	case <-r.Context().Done():
	}
}

// A read must neither start a new follower nor operate the Desktop window.
func (m *desktopChats) showingImage(chat, image string) *desktopChat {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.current
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil || c.header.Page != "chat" || c.header.Chat != chat || !turnsHaveMessageImage(c.turns, image) {
		return nil
	}
	return c
}

func (s *Server) mobileChatImage(w http.ResponseWriter, r *http.Request, account, room context.Context, chat string, in mediaChunkRequest) {
	current := s.desktopChats.showingImage(chat, in.Image)
	if current == nil {
		http.Error(w, "此图片没有出现在当前聊天中。", http.StatusForbidden)
		return
	}
	if in.Version != "" && in.Version != in.Image {
		http.Error(w, "文件已变化，请重新加载预览。", http.StatusConflict)
		return
	}
	part, mime, ok := s.loadMessageImage(w, r.Context(), mobileSession{mediaCLI: chatAttachments}, in)
	if !ok || r.Context().Err() != nil {
		return
	}
	switch {
	case account.Err() != nil:
		http.Error(w, errMobileLocked.Error(), http.StatusLocked)
	case room.Err() != nil:
		http.Error(w, "手机配对已失效", http.StatusForbidden)
	case s.desktopChats.showingImage(chat, in.Image) != current:
		http.Error(w, "聊天已切换，请重新加载预览。", http.StatusConflict)
	default:
		jsonReply(w, map[string]any{"mime": mime, "size": part.Size, "version": in.Image, "data": part.Data})
	}
}

// runChatCommand passes a command on once and returns where its outcome
// arrives. The outcome stays there for repetitions of the same request.
func (s *Server) runChatCommand(account context.Context, command desktopChatCommand) chan chatOutcome {
	c := s.desktopChat(account)
	m := &s.desktopChats
	m.mu.Lock()
	defer m.mu.Unlock()
	if outcome := m.answers[command.ID]; outcome != nil {
		return outcome
	}
	if m.answers == nil {
		m.answers = map[string]chan chatOutcome{}
	}
	outcome := make(chan chatOutcome, 1)
	m.answers[command.ID] = outcome
	m.order = append(m.order, command.ID)
	if len(m.order) > chatAnswers {
		delete(m.answers, m.order[0])
		m.order = m.order[1:]
	}
	// After a restart nobody knows whether the first try was carried out.
	if command.Op == "send" && command.Again != "" && command.Again != c.epoch {
		outcome <- chatOutcome{failure: "unsent"}
		return outcome
	}
	command.Again = ""
	data, _ := json.Marshal(command)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		var failure chatFailure
		if !errors.As(c.err, &failure) {
			failure = "page"
		}
		outcome <- chatOutcome{failure: string(failure)}
		return outcome
	}
	if command.Op == "model" || command.Op == "effort" {
		if failure := c.checkModel(command); failure != "" {
			outcome <- chatOutcome{failure: failure}
			return outcome
		}
	}
	select {
	case c.commands <- data:
		c.pending[command.ID] = outcome
	default:
		outcome <- chatOutcome{failure: "page"}
	}
	return outcome
}

func (c *desktopChat) checkModel(command desktopChatCommand) string {
	if c.header.Chat != command.Chat || c.header.Page == "other" {
		return "model_changed"
	}
	if c.header.Busy {
		return "model_busy"
	}
	if command.Op == "effort" {
		if !slices.Contains(c.efforts, command.Effort) {
			return "effort_missing"
		}
		return ""
	}
	if !slices.Contains(c.models, command.Model) {
		return "model_missing"
	}
	return ""
}

// startDesktopForChat opens Claude Desktop as the picture mode does.
func (s *Server) startDesktopForChat(w http.ResponseWriter) {
	if !s.hasDefaultDesktop() {
		http.Error(w, "请在电脑的「Claude 账号管理」中选择「恢复默认 Desktop」，然后从手机重试", http.StatusConflict)
		return
	}
	if !s.desktopOpening() {
		if _, err := s.submitJob("claude-desktop-start", s.startClaudeDesktop); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
	}
	jsonReply(w, map[string]bool{"ok": true})
}
