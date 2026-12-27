package workbench

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode"
)

var cliStartupEscape = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
var cliOwnedChannel = regexp.MustCompile(`Channels:server:([A-Za-z0-9_-]+?)(?:[❯›>]?1\.|Iamusingthisforlocaldevelopment)`)

func cliStartupText(data []byte) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, cliStartupEscape.ReplaceAllString(string(data), ""))
}

var cliTrustQuestion = regexp.MustCompile(`(?i)quicksafetycheck:isthisaprojectyoucreatedoroneyoutrust\?`)

// cliDialog is a question Claude Code asks before a session starts. Its texts
// have no spaces, see cliStartupText.
type cliDialog struct {
	name        string
	want, other string // the option to choose and the one next to it
	screen      string // what the terminal shows from the question on
	left        bool   // another screen followed, so it was answered already
}

// Cage already owns this locally generated channel and the user has granted
// access to this project and its added folders. Only their startup dialogs
// can be completed here. Tool approvals, external MCP servers and login
// dialogs remain untouched. The history of a terminal keeps every question,
// so the one asked last counts.
func cliStartupDialog(text, workspace, channel string, added []string) cliDialog {
	var latest cliDialog
	last := -1
	consider := func(at int, dialog cliDialog) {
		if at <= last {
			return
		}
		option := strings.LastIndex(text[at:], dialog.want)
		if option < 0 {
			return
		}
		last, latest = at, dialog
		latest.screen = text[at:]
		// The next screen begins with a rule or with Claude Code's banner.
		latest.left = strings.ContainsAny(latest.screen[option:], "─▛")
	}
	if at := strings.LastIndex(text, "WARNING:Loadingdevelopmentchannels"); at >= 0 {
		if match := cliOwnedChannel.FindStringSubmatch(text[at:]); len(match) == 2 && match[1] == channel {
			consider(at, cliDialog{name: "channel", want: "Iamusingthisforlocaldevelopment", other: "Exit"})
		}
	}
	if workspace != "" && strings.Contains(text, cliStartupText([]byte(workspace))) {
		for _, found := range cliTrustQuestion.FindAllStringIndex(text, -1) {
			consider(found[0], cliDialog{name: "project", want: "Yes,Itrustthisfolder", other: "No,exit"})
		}
	}
	// Each folder of the project beyond the first is asked about in turn.
	for _, folder := range added {
		consider(strings.LastIndex(text, "Addinganewdirectory:"+cliStartupText([]byte(folder))+"Thissessionhasn'tworkedherebefore"),
			cliDialog{name: "folder:" + folder, want: "Yes,addit", other: "No,startwithoutit"})
	}
	return latest
}

// keys chooses the wanted option, starting from the one the cursor is on.
func (d cliDialog) keys() string {
	cursor := func(option string) int {
		found := -1
		for _, mark := range []string{"❯", "›"} {
			for _, number := range []string{"", "1.", "2."} {
				found = max(found, strings.LastIndex(d.screen, mark+number+option))
			}
		}
		return found
	}
	want, other := strings.LastIndex(d.screen, d.want), strings.LastIndex(d.screen, d.other)
	switch {
	case cursor(d.want) > cursor(d.other):
		return "\r"
	case cursor(d.other) < 0 && (other < 0 || want < other): // The first option is the default.
		return "\r"
	case other > want:
		return "\x1b[A\r"
	default:
		return "\x1b[B\r"
	}
}

var (
	cliScreenSpace = regexp.MustCompile(`\x1b\[\d*[CG]`)
	cliScreenLine  = regexp.MustCompile(`\r?\n|\x1b\[[\d;]*[HfBEd]`)
)

// cliStartupScreen is the last screen of a terminal as readable text, for a
// user who is away from the computer.
func cliStartupScreen(data []byte) string {
	text := cliScreenLine.ReplaceAllString(cliScreenSpace.ReplaceAllString(string(data), " "), "\n")
	text = cliStartupEscape.ReplaceAllString(text, "")
	if at := strings.LastIndex(text, "────"); at >= 0 {
		text = text[at:]
	}
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || r == '─' {
				return ' '
			}
			return r
		}, line)), " ")
		if line != "" && (len(lines) == 0 || lines[len(lines)-1] != line) {
			lines = append(lines, line)
		}
	}
	shown := []rune(strings.Join(lines[max(0, len(lines)-14):], "\n"))
	return strings.TrimSpace(string(shown[:min(len(shown), 600)]))
}

// The reason a phone shows when a session never became ready.
func cliStartupNotice(history []byte) string {
	if strings.Contains(cliStartupText(history), "ClaudeCodev") {
		return "Claude Code 已启动，但会话通道没有连上。请在电脑上关闭这个终端，再次连接时会接着原来的历史运行。"
	}
	screen := cliStartupScreen(history)
	if screen == "" {
		return "Claude Code 还没有启动。请稍后再次连接，或在电脑上查看这个终端。"
	}
	return "Claude Code 停在启动画面，需要在电脑的终端里确认后才能继续：\n" + screen
}

const (
	cliStartupPatience   = 45 * time.Second
	cliReconnectPatience = 15 * time.Second
)

// retryCLIConnection answers a phone that waits for a session whose start
// ended without a connection: first with the reason, and when the user asks
// again by looking at the terminal once more.
func (s *Server) retryCLIConnection(terminal *terminalSession, id string) string {
	terminal.mu.Lock()
	pending, notice := terminal.cliStartupPendingLocked(), terminal.cliStartupNotice
	terminal.cliStartupNotice = ""
	terminal.mu.Unlock()
	if !pending && notice == "" {
		s.prepareCLIConnection(terminal, id, true)
	}
	return notice
}

// prepareCLIConnection answers the start-up questions of a session and waits
// for its connection. again looks at a terminal whose user may have answered
// some of them meanwhile.
func (s *Server) prepareCLIConnection(terminal *terminalSession, id string, again bool) {
	patience := cliStartupPatience
	if again {
		patience = cliReconnectPatience
	}
	terminal.mu.Lock()
	terminal.cliStartupDone, terminal.cliStartupNotice = make(chan struct{}), ""
	terminal.mu.Unlock()
	s.activities.Add(1)
	go func() {
		defer s.activities.Done()
		defer terminal.finishCLIStartup()
		ctx, cancel := context.WithCancel(s.lifetimeContext())
		defer cancel()
		s.mobileCLI.mu.Lock()
		record, err := s.mobileCLI.record(s.profile, id)
		s.mobileCLI.mu.Unlock()
		if err != nil {
			return
		}
		// Without the list its dialogs stay for the user to answer.
		added, _ := s.projectAdditionalDirectories(record.Workspace)
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		seen := map[string]time.Time{}
		completed := map[string]bool{}
		nextCheck := time.Now()
		deadline := nextCheck.Add(patience)
		paused := false
		for {
			select {
			case <-ctx.Done():
				return
			case <-terminal.done:
				return
			case <-ticker.C:
			}
			if !paused && time.Now().After(deadline) {
				terminal.mu.Lock()
				terminal.cliStartupNotice = cliStartupNotice(terminal.history)
				terminal.mu.Unlock()
				return
			}
			if time.Now().After(nextCheck) {
				var current terminalConversation
				if err := s.runCLIChannel(ctx, "view", map[string]string{"cli_id": record.CLIID, "config": record.GuestConfig, "connection": record.Connection}, &current); err != nil {
					paused = false
					nextCheck = time.Now().Add(time.Second)
					continue
				}
				if paused {
					// Time deliberately spent suspended is outside the startup
					// budget. A phone can finish connecting even after a long pause.
					deadline = time.Now().Add(patience)
				}
				paused = current.Paused
				if current.Paused {
					nextCheck = time.Now().Add(time.Second)
					continue
				}
				if current.ChannelReady || current.CanSend {
					var response struct {
						OK bool `json:"ok"`
					}
					if err := s.runCLIChannel(ctx, "rpc", resumeChannelRequest(record), &response); err != nil || !response.OK {
						continue
					}
					if !isClientMountPath(record.Workspace) {
						s.serveCodexChannel(terminal, record, s.codexWindow())
					}
					return
				}
				if current.Active || current.ConnectionNotice != "" {
					return
				}
				nextCheck = time.Now().Add(time.Second)
			}
			if paused {
				continue
			}
			terminal.mu.Lock()
			text := cliStartupText(terminal.history)
			terminal.mu.Unlock()
			dialog := cliStartupDialog(text, record.GuestWorkspace, record.Connection, added)
			if dialog.name == "" || completed[dialog.name] || again && dialog.left {
				continue
			}
			if seen[dialog.name].IsZero() {
				seen[dialog.name] = time.Now()
				continue
			}
			// The CLI ignores keys during a dialog's opening guard interval.
			if time.Since(seen[dialog.name]) < time.Second {
				continue
			}
			if err := terminal.enqueueInput(ctx, dialog.keys()); err != nil {
				return
			}
			completed[dialog.name] = true
			deadline = time.Now().Add(cliStartupPatience)
		}
	}()
}
