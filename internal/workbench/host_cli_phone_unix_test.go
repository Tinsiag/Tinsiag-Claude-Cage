//go:build !windows

package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/Lee-xeo/Claude-Cage/internal/desktopclient"
)

func TestPhoneAsksBeforeMovingATerminalSession(t *testing.T) {
	s, id, project := metadataFixture(t)
	home, _ := filepath.EvalSymlinks(t.TempDir())
	mobileTestSSH(t, s, home, []string{"HOME=" + home, "PATH=/usr/bin:/bin:/usr/local/bin"})
	helper := filepath.Join(home, ".local/share/workbench/cli-channel-code", cliChannelDigest()+".py")
	if err := os.MkdirAll(filepath.Dir(helper), 0700); err != nil {
		t.Fatal(err)
	}
	asked := filepath.Join(home, "asked")
	code := fmt.Sprintf(`import json,sys
q=json.load(sys.stdin)
if sys.argv[1]=="handoff":
    open(%q,"a").write(json.dumps(q["takeover"])+"\n")
    print(json.dumps(dict(running=True,terminal=True)))
else:
    print(json.dumps(dict(workspace=%q,connection="",cli_id=q["cli_id"],running=True,external_running=True,has_history=True)))
`, asked, guestPath(project))
	if err := os.WriteFile(helper, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	s.ready = true
	record, err := s.mobileCLI.record(s.profile, id)
	if err != nil {
		t.Fatal(err)
	}
	record.Resume, record.TerminalID = true, ""
	if err := writePrivate(mobileRecordPath(s.profile, id), record); err != nil {
		t.Fatal(err)
	}
	for body, offered := range map[string]bool{`{"automatic":true}`: true, `{"automatic":true,"takeover":true}`: false} {
		w := request(s, "POST", "/api/mobile/cli/sessions/"+id+"/open", s.origin, body, true)
		var view mobileSession
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil || !view.ConnectionWaiting || view.ComputerTerminal != offered || view.ConnectionNotice == "" {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body.String())
		}
		data, _ := os.ReadFile(asked)
		if lines := strings.Fields(string(data)); len(lines) == 0 || (lines[len(lines)-1] == "true") == offered {
			t.Fatalf("%s reached the computer as %q", body, data)
		}
	}
}

// The genuine Claude Code, started with `claude` in a terminal of the
// computer: the phone writes to it, and it goes on running there.
func TestHostCLIConversationReachesPhone(t *testing.T) {
	binary, flags := os.Getenv("CAGE_TEST_CLAUDE_CLI"), os.Getenv("CAGE_TEST_CHANNEL_FEATURES")
	if !filepath.IsAbs(binary) || !filepath.IsAbs(flags) {
		t.Skip("set CAGE_TEST_CLAUDE_CLI and CAGE_TEST_CHANNEL_FEATURES to absolute paths")
	}
	features, err := os.ReadFile(flags)
	if err != nil {
		t.Fatal(err)
	}
	s := agentTestController(t)
	s.ready = true
	s.phones.slots = []*phoneSlot{{}}
	s.claudeAccounts.probe = func(context.Context, string) (claudeGuestSnapshot, error) {
		return claudeGuestSnapshot{LoggedIn: true, Email: "fixture@example.test"}, nil
	}
	home, _ := filepath.EvalSymlinks(t.TempDir())
	project, _ := filepath.EvalSymlinks(t.TempDir())
	s.projectShares = map[string]*projectShare{project: {}}
	bin := filepath.Join(home, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(binary, filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".bash_profile"), []byte("export PATH="+shellescape.Quote(bin)+":/usr/bin:/bin\n"), 0600); err != nil {
		t.Fatal(err)
	}
	key, config := "sk-ant-local-channel-test", filepath.Join(home, ".claude")
	if err := writePrivate(filepath.Join(config, ".claude.json"), map[string]any{"hasCompletedOnboarding": true, "theme": "dark",
		"cachedGrowthBookFeatures": json.RawMessage(features), "cachedGrowthBookFeaturesAt": time.Now().UnixMilli(),
		"customApiKeyResponses": map[string]any{"approved": []string{key[len(key)-20:]}, "rejected": []string{}},
		"projects":              map[string]any{guestPath(project): map[string]bool{"hasTrustDialogAccepted": true}}}); err != nil {
		t.Fatal(err)
	}
	model := mobileTestModel(t, new(atomic.Bool))
	t.Cleanup(model.Close)
	mobileTestSSH(t, s, home, []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin", "CLAUDE_CONFIG_DIR=" + config,
		"ANTHROPIC_API_KEY=" + key, "ANTHROPIC_BASE_URL=" + model.URL, "DISABLE_AUTOUPDATER=1", "TERM=xterm-256color",
		"HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1", "NO_PROXY=127.0.0.1,localhost"})
	t.Cleanup(s.terminals.closeAll)

	c, err := desktopclient.AgentConnect(t.Context(), s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	u, _ := url.Parse(c.Origin)
	headers := http.Header{"Origin": {c.Origin}, hostCLIHeader: {hostCLIProof(c.Record.Token)}}
	for _, cookie := range c.HTTP.Jar.Cookies(u) {
		headers.Add("Cookie", cookie.String())
	}
	native, _, err := websocket.DefaultDialer.DialContext(t.Context(), "ws"+strings.TrimPrefix(c.Origin, "http")+"/api/host-cli", headers)
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	if err := native.WriteJSON(hostCLIRequest{Action: "run", Directory: project, Args: []string{"--model", "sonnet", "--permission-mode", "manual"}, TTY: true, Cols: 100, Rows: 30}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var screen []byte
	var ended error
	go func() {
		for {
			_, data, err := native.ReadMessage()
			mu.Lock()
			screen, ended = append(screen, data...), err
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	shown := func() string {
		mu.Lock()
		defer mu.Unlock()
		return cliStartupText(screen)
	}
	path, deadline := "", time.Now().Add(60*time.Second)
	var view mobileSession
	until := func(what string, done func() bool) {
		t.Helper()
		for time.Now().Before(deadline) {
			if strings.Contains(shown(), "Channelsarenotcurrentlyavailable") {
				t.Fatal("CAGE_TEST_CHANNEL_FEATURES does not turn on channels for this Claude Code")
			}
			if path == "" {
				var catalog struct {
					Sessions []mobileSummary `json:"sessions"`
				}
				list := request(s, "GET", "/api/mobile/cli/sessions", s.origin, "", true)
				if json.Unmarshal(list.Body.Bytes(), &catalog) == nil && len(catalog.Sessions) == 1 {
					path = "/api/mobile/cli/sessions/" + catalog.Sessions[0].ID
				}
			} else if w := request(s, "GET", path, s.origin, "", true); w.Code == 200 {
				view = mobileSession{}
				if json.Unmarshal(w.Body.Bytes(), &view) == nil && done() {
					return
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		text := shown()
		t.Fatalf("%s: %+v\n%s", what, view, text[max(0, len(text)-3000):])
	}
	post := func(action string, body map[string]any) {
		t.Helper()
		data, _ := json.Marshal(body)
		if w := request(s, "POST", path+action, s.origin, string(data), true); w.Code != 200 {
			t.Fatal(action, w.Code, w.Body.String())
		}
	}
	until("the phone cannot write to the computer's terminal", func() bool { return view.CanSend != nil && *view.CanSend })
	terminal := s.terminals.get(s.terminals.snapshot()[0]["id"].(string))

	post("/messages", map[string]any{"request_id": uuid.NewString(), "text": "initial mobile prompt"})
	until("no approval", func() bool { return len(view.Turns) == 1 && view.Turns[0].Approval != nil })
	post("/approval", map[string]any{"request_id": view.Turns[0].ID, "approval_id": view.Turns[0].Approval.ID, "allow": true})
	until("no answer", func() bool { return len(view.Turns) == 1 && view.Turns[0].Status == "completed" })
	post("/open", map[string]any{"automatic": true}) // as a phone does before it sends
	post("/messages", map[string]any{"request_id": uuid.NewString(), "text": "follow-up"})
	until("no second answer", func() bool { return len(view.Turns) == 2 && view.Turns[1].Text == "isolated continuation" })

	if !strings.Contains(shown(), "isolatedcontinuation") {
		t.Error("the computer's terminal does not show the answer")
	}
	mu.Lock()
	defer mu.Unlock()
	if ended != nil || len(s.terminals.snapshot()) != 1 || !terminal.hostControlled() {
		t.Fatalf("the computer's Claude Code did not go on: %v", ended)
	}
}
