package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
)

// The phone would have to end the Claude Code of the user's own terminal.
var errHostCLIOwnsSession = errors.New("这段会话正在电脑的终端里运行，请在电脑上操作")

// Options that leave room for the phone's connection. With any other one the
// command runs exactly as it was typed.
var hostCLIPhoneOptions = []string{"--add-dir", "--resume", "-r", "--continue", "-c", "--fork-session", "--session-id", "--model", "--fallback-model",
	"--effort", "--name", "-n", "--permission-mode", "--allowedTools", "--allowed-tools", "--disallowedTools", "--disallowed-tools",
	"--append-system-prompt", "--append-system-prompt-file", "--agent", "--verbose", "--debug", "-d", "--ide", "--chrome", "--no-chrome",
	"--dangerously-skip-permissions", "--allow-dangerously-skip-permissions"}

// hostCLIPhoneLaunch describes a conversation the user starts with `claude` in
// a terminal of the computer, so that a paired phone can read it and write to
// it while it runs there. It is nil when the command is anything else.
func hostCLIPhoneLaunch(typed, args, prefix []string) map[string]any {
	if cliGlobal(typed) || cliSubcommand(typed) {
		return nil
	}
	session, known, fits := "", false, true
	end := walkCLIArgs(args, func(opt cliArg) {
		switch opt.key {
		case "--resume", "-r", "--session-id":
			known = true
			if validCLIUUID(opt.value) {
				session = opt.value
			}
		case "--continue", "-c":
			known = true
		}
		fits = fits && slices.Contains(hostCLIPhoneOptions, opt.key)
	})
	if !fits {
		return nil
	}
	launch := map[string]any{"id": uuid.NewString(), "prefix": prefix, "arguments": [][]string{args[:end], args[end:]}}
	if session == "" {
		// Claude Code reports the conversation once the user has chosen it.
		session = uuid.NewString()
	}
	launch["session_id"], launch["fresh"] = session, !known
	return launch
}

func (p *mobilePairing) paired() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.slots) > 0
}

// connectHostCLI returns the guest command of such a conversation and the
// name of its connection, or nothing if it has to run without the phone.
func (s *Server) connectHostCLI(ctx context.Context, typed, args, prefix []string, dir string) (string, string) {
	s.mu.Lock()
	official := claudeTerminalCommand(s.preferences) == "claude"
	s.mu.Unlock()
	if !official || isClientMountPath(dir) || !s.phones.paired() {
		return "", ""
	}
	launch := hostCLIPhoneLaunch(typed, args, prefix)
	if launch == nil || s.installCLIChannel(ctx) != nil {
		return "", ""
	}
	data, err := json.Marshal(launch)
	if err != nil {
		return "", ""
	}
	return cliChannelCommand("own", string(data)), launch["id"].(string)
}

// Claude Code asks about the connection Cage has just made for this terminal.
// Every other question on the screen is the user's.
func (s *Server) acceptHostCLIChannel(terminal *terminalSession, connection string) {
	s.activities.Add(1)
	go func() {
		defer s.activities.Done()
		ctx := s.lifetimeContext()
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		var seen time.Time
		for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); {
			select {
			case <-ctx.Done():
				return
			case <-terminal.done:
				return
			case <-ticker.C:
			}
			terminal.mu.Lock()
			text := cliStartupText(terminal.history)
			terminal.mu.Unlock()
			dialog := cliStartupDialog(text, "", connection, nil)
			switch {
			case dialog.name == "":
			case dialog.left:
				return
			case seen.IsZero():
				seen = time.Now()
			case time.Since(seen) >= time.Second: // Keys are ignored at first.
				_ = terminal.enqueueInput(ctx, dialog.keys())
				return
			}
		}
	}()
}

// hostControlled tells whether the user's own terminal still runs the session.
func (t *terminalSession) hostControlled() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.hostInput && !t.closed && !t.conversationEnded
}

// hostCLIRuns protects that session from actions that would end it.
func (s *Server) hostCLIRuns(record *mobileRecord) bool {
	terminal := s.recordTerminal(record)
	return terminal != nil && terminal.hostControlled()
}
