package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestHostCLIPhoneLaunch(t *testing.T) {
	id, prefix := uuid.NewString(), []string{"claude"}
	for _, test := range []struct {
		args  []string
		end   int
		known string
		fresh bool
	}{
		{nil, 0, "", true},
		{[]string{"fix the login page"}, 1, "", true},
		{[]string{"--model", "opus", "--", "-p"}, 2, "", true},
		{[]string{"--resume", id}, 2, id, false},
		{[]string{"-r=" + id, "--fork-session"}, 2, id, false},
		{[]string{"--session-id", id, "hello"}, 3, id, false},
		{[]string{"--resume"}, 1, "", false},
		{[]string{"-c", "--add-dir=/work/other"}, 2, "", false},
	} {
		launch := hostCLIPhoneLaunch(test.args, test.args, prefix)
		if launch == nil {
			t.Fatalf("%q does not reach the phone", test.args)
		}
		split := launch["arguments"].([][]string)
		if !slices.Equal(split[0], test.args[:test.end]) || !slices.Equal(split[1], test.args[test.end:]) || launch["fresh"] != test.fresh {
			t.Errorf("%q: %v", test.args, launch)
		}
		session := launch["session_id"].(string)
		if !validCLIUUID(session) || test.known != "" && session != test.known || test.known == "" && session == id {
			t.Errorf("%q: session %s", test.args, session)
		}
	}
	// Anything Cage does not know to leave room for the connection runs as typed.
	for _, args := range [][]string{{"-p", "hi"}, {"--print"}, {"mcp", "list"}, {"auth", "login"}, {"--version"}, {"--bare"}, {"--settings", "a.json"},
		{"--mcp-config", "a.json"}, {"--strict-mcp-config"}, {"--channels", "plugin:a"}, {"--worktree", "a"}, {"--output-format", "json"}, {"--unheard-of"}} {
		if launch := hostCLIPhoneLaunch(args, args, prefix); launch != nil {
			t.Errorf("%q changed: %v", args, launch)
		}
	}
}

func TestHostCLIStaysAsTypedWithoutAPhone(t *testing.T) {
	s, _, project := metadataFixture(t)
	if script, connection := s.connectHostCLI(context.Background(), nil, nil, []string{"claude"}, project); script != "" || connection != "" {
		t.Fatalf("no phone is paired: %q %q", script, connection)
	}
}

// What the phone offers for a session must not end the computer's own Claude.
func TestPhoneLeavesTheComputersTerminalRunning(t *testing.T) {
	s, id, _ := metadataFixture(t)
	s.ready = true
	record, err := s.mobileCLI.record(s.profile, id)
	if err != nil {
		t.Fatal(err)
	}
	record.GuestConfig = "/home/cage/.claude" // A guest call would fail this test.
	terminal := s.terminals.get(record.TerminalID)
	if terminal == nil {
		t.Fatal("fixture has no terminal")
	}
	terminal.mu.Lock()
	terminal.closed, terminal.conversationEnded, terminal.hostInput, terminal.sharedID = false, false, true, id
	terminal.mu.Unlock()
	epoch, ok := s.account.access()
	if !ok {
		t.Fatal("fixture is locked")
	}
	ctx := context.WithValue(context.Background(), accountEpochKey{}, epoch)
	if restarted, err := s.changeSessionOptions(ctx, id, sessionOptions{Model: "opus"}); restarted || !errors.Is(err, errHostCLIOwnsSession) {
		t.Fatal(restarted, err)
	}
	if record.Options != (sessionOptions{}) {
		t.Fatal("the refused choice was kept")
	}
	s.mobileCLI.mu.Lock()
	s.mobileCLI.running = map[string]bool{id: true}
	s.mobileCLI.mu.Unlock()
	if w := request(s, "POST", "/api/mobile/cli/sessions/"+id+"/archive", s.origin, "{}", true); w.Code == http.StatusOK || record.Archived {
		t.Fatal("archived a session of the computer's terminal", w.Code)
	}
	if terminal.ended() || !s.hostCLIRuns(record) {
		t.Fatal("the computer's terminal was closed")
	}
	// Once its window is gone the session is an ordinary one of Cage.
	terminal.mu.Lock()
	terminal.hostInput = false
	terminal.mu.Unlock()
	if s.hostCLIRuns(record) {
		t.Fatal("a detached terminal stays protected")
	}
}

// The user still answers every question but the one about Cage's connection.
func TestHostCLIAnswersOnlyItsOwnChannelQuestion(t *testing.T) {
	s, _, _ := metadataFixture(t)
	connection := uuid.NewString()
	warning := "WARNING: Loading development channels\r\nChannels: server:%s\r\n❯ 1. I am using this for local development\r\n  2. Exit\r\n"
	for _, test := range []struct{ name, screen, want string }{
		{"own", fmt.Sprintf(warning, connection), "\r"},
		{"another channel", fmt.Sprintf(warning, uuid.NewString()), ""},
		{"folder trust", "/work\r\nQuick safety check: Is this a project you created or one you trust?\r\n❯ 1. Yes, I trust this folder\r\n  2. No, exit\r\n", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			terminal := newTerminalSession(nil)
			terminal.history = []byte(test.screen)
			s.acceptHostCLIChannel(terminal, connection)
			defer close(terminal.done)
			select {
			case keys := <-terminal.inputs:
				if keys != test.want {
					t.Fatalf("typed %q", keys)
				}
			case <-time.After(2 * time.Second):
				if test.want != "" {
					t.Fatal("the question was not answered")
				}
			}
		})
	}
}
