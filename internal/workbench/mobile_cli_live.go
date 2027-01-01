package workbench

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/google/uuid"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// The live view sends a phone the text of a conversation as it is written.
// One process in the environment follows each session a phone has open and
// reports what changed. The phone waits on a long poll; it names the last
// state it holds and receives the turns, and within them the steps, that
// changed since.

const (
	liveWait     = 25 * time.Second // below the link's response timeout
	liveIdle     = 40 * time.Second // a follower outlives a short disconnect
	liveSessions = 6
	liveLine     = 16 << 20
	liveRefresh  = 10 * time.Second
)

// mobileFeatures tells a phone which newer operations this computer answers.
// An older phone ignores them, an older computer sends none.
var mobileFeatures = []string{"live", "steer", "attachments", "options", "chat", "now", "desktop-send", "files", "usage", "takeover"}

type liveCursor struct {
	Epoch string `json:"epoch"`
	Seq   uint64 `json:"seq"`
}

type liveReply struct {
	mobileSession
	Live         liveCursor `json:"live"`
	Order        []string   `json:"order"`
	ExternalBusy bool       `json:"external_busy,omitempty"`
	// ExternalWaiting: Claude Desktop asks something only it can take an answer to.
	ExternalWaiting bool `json:"external_waiting,omitempty"`
	// Current is what the conversation last ran with, Options what the user
	// chose on a phone for the next start.
	Current sessionOptions `json:"current,omitzero"`
	Options sessionOptions `json:"options,omitzero"`
}

// liveConversation is the current state of one followed session. Every change
// gets a number; turns and steps remember the number of their last change.
type liveConversation struct {
	cliID, config string
	cancel        context.CancelFunc

	mu      sync.Mutex
	epoch   string
	seq     uint64
	current terminalConversation
	err     error
	changed chan struct{}
	waiting int
	idle    *time.Timer
	polled  time.Time
}

type liveConversations struct {
	mu       sync.Mutex
	sessions map[string]*liveConversation
	// stream runs the guest follower and calls line for each answer. Tests
	// replace it.
	stream func(ctx context.Context, request []byte, line func([]byte) error) error
}

func (l *liveConversation) signalLocked() {
	if l.changed != nil {
		close(l.changed)
		l.changed = nil
	}
}

var (
	errLiveGap = errors.New("live view is missing earlier steps")
	// errLiveRestart ends a follower that was replaced, idle or out of step.
	// The next read starts another one, whose first answer is complete.
	errLiveRestart = errors.New("live view restarts")
)

// merge applies one report of the guest follower.
func (l *liveConversation) merge(delta terminalConversation) (urgent bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	next := l.seq + 1
	turns, err := mergeTurns(l.current.Turns, delta.Turns, delta.Order, next)
	if err != nil {
		return false, err
	}
	before := l.current
	delta.Turns, delta.Order = turns, nil
	l.current, l.seq = delta, next
	l.signalLocked()
	return before.liveFacts() != delta.liveFacts(), nil
}

// mergeTurns applies the changed turns of a report and numbers what changed.
func mergeTurns(current, changed []mobileTurn, order []string, next uint64) ([]mobileTurn, error) {
	known := make(map[string]mobileTurn, len(current))
	for _, turn := range current {
		known[turn.ID] = turn
	}
	for _, turn := range changed {
		before, from := known[turn.ID], turn.ItemsFrom
		if from < 0 || from > len(before.Items) {
			return nil, errLiveGap
		}
		// Replies under way still read the previous slices.
		turn.Items = append(slices.Clone(before.Items[:from]), turn.Items...)
		turn.itemSeq = slices.Clone(before.itemSeq[:from])
		for len(turn.itemSeq) < len(turn.Items) {
			turn.itemSeq = append(turn.itemSeq, next)
		}
		turn.ItemsFrom, turn.seq = 0, next
		known[turn.ID] = turn
	}
	turns := make([]mobileTurn, 0, len(order))
	for _, id := range order {
		turn, ok := known[id]
		if !ok {
			return nil, errLiveGap
		}
		turns = append(turns, turn)
	}
	return turns, nil
}

// liveFacts are the parts of a session that its saved record, the session
// list and notifications depend on; streamed text is not one of them.
func (c terminalConversation) liveFacts() string {
	status, approval := "", ""
	if n := len(c.Turns); n > 0 {
		status = c.Turns[n-1].ID + c.Turns[n-1].Status
		if c.Turns[n-1].Approval != nil {
			approval = c.Turns[n-1].Approval.ID
		}
	}
	data, _ := json.Marshal([]any{status, approval, c.Connection, c.Title, c.CanSend, c.Running, c.Paused, c.Active, c.AccountFailure, c.HasHistory})
	return string(data)
}

// read returns the state after a phone's cursor and, when it has seen
// everything, a channel that closes on the next change.
func (l *liveConversation) read(after liveCursor) (terminalConversation, liveCursor, <-chan struct{}, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return terminalConversation{}, liveCursor{}, nil, l.err
	}
	at := liveCursor{Epoch: l.epoch, Seq: l.seq}
	if l.seq == 0 || after == at {
		if l.changed == nil {
			l.changed = make(chan struct{})
		}
		return terminalConversation{}, at, l.changed, nil
	}
	return l.current, at, nil, nil
}

// liveTurns keeps what changed after seq; zero repeats everything. Turns with
// steps leave out the text and tools that older phones read instead.
func liveTurns(turns []mobileTurn, after uint64) (order []string, changed []mobileTurn) {
	order, changed = make([]string, 0, len(turns)), []mobileTurn{}
	for _, turn := range turns {
		order = append(order, turn.ID)
		if after > 0 && turn.seq <= after {
			continue
		}
		if after > 0 {
			from := 0
			for from < len(turn.Items) && turn.itemSeq[from] <= after {
				from++
			}
			turn.Items, turn.ItemsFrom = turn.Items[from:], from
		}
		if len(turn.itemSeq) > 0 {
			turn.Text, turn.Tools = "", nil
		}
		changed = append(changed, turn)
	}
	return order, changed
}

// liveConversation returns the follower of a session and starts it when the
// first phone opens it, or when the session continues as another CLI session.
func (s *Server) liveConversation(account context.Context, id string, record *mobileRecord) *liveConversation {
	m := &s.liveConversations
	m.mu.Lock()
	defer m.mu.Unlock()
	if l := m.sessions[id]; l != nil {
		if l.cliID == record.CLIID && (l.config == record.GuestConfig || l.config == "") {
			return l
		}
		l.cancel()
		delete(m.sessions, id)
	}
	if m.sessions == nil {
		m.sessions = map[string]*liveConversation{}
	}
	if len(m.sessions) >= liveSessions {
		oldest := ""
		for other, l := range m.sessions {
			l.mu.Lock()
			if l.waiting == 0 && (oldest == "" || l.polled.Before(m.sessions[oldest].polled)) {
				oldest = other
			}
			l.mu.Unlock()
		}
		if oldest != "" {
			m.sessions[oldest].cancel()
			delete(m.sessions, oldest)
		}
	}
	ctx, cancel := context.WithCancel(s.lifetimeContext())
	l := &liveConversation{cliID: record.CLIID, config: record.GuestConfig, cancel: cancel, epoch: uuid.NewString()}
	m.sessions[id] = l
	request, _ := json.Marshal(map[string]any{"cli_id": record.CLIID, "config": record.GuestConfig, "connection": record.Connection, "account": record.Account.GuestID})
	stream := m.stream
	if stream == nil {
		stream = s.streamConversation
	}
	stop := context.AfterFunc(account, cancel)
	wake := make(chan bool, 1)
	go s.refreshFollowed(ctx, id, wake)
	go func() {
		defer stop()
		defer cancel()
		err := stream(ctx, request, func(line []byte) error {
			var delta terminalConversation
			if err := json.Unmarshal(line, &delta); err != nil {
				return err
			}
			if delta.Ping {
				return nil
			}
			urgent, err := l.merge(delta)
			if err != nil {
				return err
			}
			select {
			case wake <- urgent:
			default:
				if urgent { // Replace a pending routine refresh.
					select {
					case <-wake:
					default:
					}
					select {
					case wake <- true:
					default:
					}
				}
			}
			return nil
		})
		switch {
		case ctx.Err() != nil || errors.Is(err, errLiveGap):
			err = errLiveRestart
		default:
			_ = diagnostics.New(s.profile).Record("warn", "cli-live", "session follower ended")
			if err == nil {
				err = errors.New("电脑未能读取会话状态，聊天记录已保留。")
			}
		}
		m.mu.Lock()
		if m.sessions[id] == l {
			delete(m.sessions, id)
		}
		m.mu.Unlock()
		l.mu.Lock()
		l.err = err
		l.signalLocked()
		l.mu.Unlock()
	}()
	return l
}

// refreshFollowed brings the saved record up to date through the ordinary
// view, which also serves the session list, images and older phones.
func (s *Server) refreshFollowed(ctx context.Context, id string, wake <-chan bool) {
	var last time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case urgent := <-wake:
			for wait := liveRefresh - time.Since(last); !urgent && wait > 0; wait = liveRefresh - time.Since(last) {
				select {
				case <-ctx.Done():
					return
				case urgent = <-wake:
				case <-time.After(wait):
				}
			}
		}
		_, _ = s.terminalConversationView(ctx, id)
		last = time.Now()
	}
}

// streamConversation runs the follower on a connection of its own: it stays
// for minutes and must not hold up the shared one.
func (s *Server) streamConversation(ctx context.Context, request []byte, line func([]byte) error) error {
	script := "exec 3>&1 1>&2; exec /bin/bash -lc " + shellescape.Quote("exec 1>&3 3>&-; exec "+cliChannelCommand("follow", "-"))
	for attempt := 0; ; attempt++ {
		run, cancel := context.WithCancel(ctx)
		cmd := s.link().Command(run, "exec /bin/bash -c "+shellescape.Quote(script))
		cmd.WaitDelay = 2 * time.Second
		input, err := cmd.StdinPipe()
		if err != nil {
			cancel()
			return err
		}
		output, err := cmd.StdoutPipe()
		if err == nil {
			err = cmd.Start()
		}
		if err != nil {
			cancel()
			return err
		}
		_, err = io.Copy(input, bytes.NewReader(append(request, '\n')))
		scanner := bufio.NewScanner(output)
		scanner.Buffer(make([]byte, 64<<10), liveLine)
		answered := false
		for err == nil && scanner.Scan() {
			answered = true
			err = line(scanner.Bytes())
		}
		if err == nil {
			err = scanner.Err()
		}
		// The follower leaves when its input ends.
		_ = input.Close()
		if err != nil {
			cancel()
		}
		ended := cmd.Wait()
		cancel()
		if attempt == 0 && !answered && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == cliChannelMissing {
			if err := s.installCLIChannel(ctx); err != nil {
				return err
			}
			continue
		}
		if err == nil && ended != nil {
			err = errors.New("电脑暂时无法连接运行环境，聊天记录已保留。")
		}
		return err
	}
}

func (l *liveConversation) enter() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.waiting++
	if l.idle != nil {
		l.idle.Stop()
		l.idle = nil
	}
}

func (l *liveConversation) leave() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.waiting--
	l.polled = time.Now()
	if l.waiting == 0 {
		l.idle = time.AfterFunc(liveIdle, l.cancel)
	}
}

func liveQuery(r *http.Request) (liveCursor, bool) {
	q := r.URL.Query()
	raw, epoch := q.Get("after"), q.Get("epoch")
	if raw == "" {
		return liveCursor{}, epoch == ""
	}
	seq, err := strconv.ParseUint(raw, 10, 64)
	return liveCursor{Epoch: epoch, Seq: seq}, err == nil && mobileID(epoch)
}

func (s *Server) mobileSessionLive(w http.ResponseWriter, r *http.Request) {
	after, ok := liveQuery(r)
	if !ok {
		http.Error(w, "会话版本无效", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	s.account.mu.Lock()
	authorized, account := s.mobileAuthorized(ctx), s.account.epoch
	s.account.mu.Unlock()
	if !authorized {
		http.Error(w, errMobileLocked.Error(), http.StatusLocked)
		return
	}
	var gone <-chan struct{}
	room := s.pairedPhoneRoom(r)
	if room != nil {
		gone = room.Done()
	}
	hold := liveWait
	if r.URL.Query().Get("live") == "now" {
		hold = 0 // After a lost connection the phone asks whether it is back.
	}
	timeout := time.NewTimer(hold)
	defer timeout.Stop()
	for {
		view, terminal, ok := s.authorizedMobileSessionRecord(w, r)
		if !ok {
			return
		}
		if view.Archived {
			http.Error(w, "此会话已归档，请先在设置中的已归档会话撤销归档", http.StatusGone)
			return
		}
		m := &s.mobileCLI
		m.mu.Lock()
		record, err := m.record(s.profile, view.ID)
		m.mu.Unlock()
		if err != nil {
			http.Error(w, "无法读取主机上的 CLI 会话记录", http.StatusInternalServerError)
			return
		}
		var changed <-chan struct{}
		var tick <-chan time.Time
		var l *liveConversation
		if terminal {
			l = s.liveConversation(account, view.ID, record)
			current, at, wait, err := l.read(after)
			if errors.Is(err, errLiveRestart) && ctx.Err() == nil && account.Err() == nil && s.lifetimeContext().Err() == nil {
				continue
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
			if wait == nil {
				jsonReply(w, liveSession(view, record, current, at, after))
				return
			}
			changed = wait
		} else {
			// A phone-only session lives in this process. Its record's revision
			// and generation serve as the cursor.
			at := liveCursor{Epoch: view.Generation, Seq: view.Revision}
			if at != after {
				order, turns := liveTurns(view.Turns, 0)
				view.Turns = turns
				jsonReply(w, liveReply{mobileSession: view, Live: at, Order: order})
				return
			}
			tick = time.After(500 * time.Millisecond)
		}
		if l != nil {
			l.enter()
		}
		expired := false
		select {
		case <-changed:
		case <-tick:
		case <-timeout.C:
			expired = true
		case <-account.Done():
		case <-gone:
		case <-ctx.Done():
		case <-s.lifetimeContext().Done():
		}
		if l != nil {
			l.leave()
		}
		switch {
		// Locking also ends the request's context: tell the phone why.
		case account.Err() != nil:
			http.Error(w, errMobileLocked.Error(), http.StatusLocked)
			return
		case room != nil && room.Err() != nil:
			http.Error(w, "手机配对已失效", http.StatusForbidden)
			return
		case ctx.Err() != nil || s.lifetimeContext().Err() != nil:
			return
		case expired && after == (liveCursor{}):
			http.Error(w, "电脑读取运行环境超时，暂时无法获取会话状态。", http.StatusServiceUnavailable)
			return
		case expired:
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
}

// liveSession combines the host's record (names, account, switch) with the
// state just reported by the environment.
func liveSession(view mobileSession, record *mobileRecord, current terminalConversation, at, after liveCursor) liveReply {
	if record.CustomTitle == "" && current.Title != "" {
		view.Title = current.Title
	}
	view.CanSend, view.ConnectionNotice, view.HistoryTruncated = &current.CanSend, current.ConnectionNotice, current.HistoryTruncated
	view.Running, view.Paused, view.Active, view.AccountFailure = current.Running, current.Paused, current.Active, current.AccountFailure
	view.ClaudeDesktop, view.Origin = current.ClaudeDesktop, current.Origin
	seq := after.Seq
	if after.Epoch != at.Epoch {
		seq = 0
	}
	order, turns := liveTurns(adoptedMobileTurns(record.LegacyTurns, current.Turns), seq)
	view.Turns = turns
	return liveReply{mobileSession: view, Live: at, Order: order, ExternalBusy: current.ExternalBusy, ExternalWaiting: current.ExternalWaiting,
		Current: sessionOptions{Model: current.Model, Effort: current.Effort, PermissionMode: current.PermissionMode}, Options: record.Options}
}

var stepReference = regexp.MustCompile(`^[tf]\.\d{1,15}\.\d{1,5}\.[0-9a-f]{24}(-\d{1,15}\.\d{1,5}\.[0-9a-f]{24})?$`)

// mobileSessionDetail returns one step's command, output and file changes.
// They are read when the user opens the step and are not stored here.
func (s *Server) mobileSessionDetail(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Reference string `json:"reference"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	view, terminal, ok := s.authorizedMobileSessionRecord(w, r)
	if !ok {
		return
	}
	if !terminal || view.Archived || !stepReference.MatchString(input.Reference) {
		http.Error(w, "这一步的记录已经变化，请重新读取会话。", http.StatusNotFound)
		return
	}
	var detail map[string]json.RawMessage
	if err := s.runCLIChannel(r.Context(), "step", map[string]any{"cli_id": view.mediaCLI, "config": view.mediaConfig, "reference": input.Reference}, &detail); err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	// The session can be archived or continue elsewhere during the read.
	current, _, ok := s.authorizedMobileSessionRecord(w, r)
	if !ok {
		return
	}
	if len(detail) == 0 || current.mediaCLI != view.mediaCLI || current.mediaConfig != view.mediaConfig {
		http.Error(w, "这一步的记录已经变化，请重新读取会话。", http.StatusNotFound)
		return
	}
	jsonReply(w, detail)
}
