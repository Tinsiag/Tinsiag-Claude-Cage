package workbench

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestTerminalLoginLinkUsesPersistentBrowser(t *testing.T) {
	const address = "https://claude.com/cai/oauth/authorize?state=fixture&redirect_uri=https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback"
	s := testServer(t)
	s.ready = true
	terminal := newTerminalSession(nil)
	terminal.id = "1234567890abcdef"
	s.terminals.sessions = map[string]*terminalSession{terminal.id: terminal}
	links := captureBrowserLinks(t, s)
	w := request(s, "POST", "/api/terminals/"+terminal.id+"/login-link", s.origin, `{"url":"`+address+`"}`, true)
	if w.Code != 200 || len(links) != 1 || strings.Contains(w.Body.String(), "fixture") {
		t.Fatal(w.Code, w.Body.String())
	}
	got := <-links
	var result map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result["desktop_instance_id"] != got.display || !validClaudeID(got.display) || got.url != address || got.account != "" {
		t.Fatal("wrong browser or lost authorization parameters")
	}
	close(terminal.done)
}

func TestClaudeAuthorizationURL(t *testing.T) {
	for _, valid := range []string{
		"https://claude.ai/oauth/authorize?x=1",
		"https://claude.com/cai/oauth/authorize/?x=1",
	} {
		if !claudeAuthorizationURL(valid) {
			t.Fatalf("rejected %q", valid)
		}
	}
	for _, invalid := range []string{
		"https://example.org/cai/oauth/authorize?x=1",
		"https://claude.com/extra/cai/oauth/authorize?x=1",
		"https://claude.com/cai/oauth/authorize/next?x=1",
		"http://claude.ai/oauth/authorize?x=1",
		"https://claude.ai:90/oauth/authorize?x=1",
		"https://claude.ai@elsewhere.test/oauth/authorize?x=1",
		"https://claude.ai/redirect?x=1",
		"https://claude.ai/oauth/authorize",
	} {
		if claudeAuthorizationURL(invalid) {
			t.Fatalf("accepted %q", invalid)
		}
	}
}

func TestTerminalLoginOpenReturnsOnlyToItsSource(t *testing.T) {
	for _, kind := range []string{"shell", "claude"} {
		t.Run(kind, func(t *testing.T) {
			s := testServer(t)
			s.ready, s.credentials.Token = true, "fixture"
			terminal := newTerminalSession(nil)
			terminal.id, terminal.kind = "initiator", kind
			terminal.envID = strings.Repeat("c", 32)
			a := claudeAccount{ID: strings.Repeat("a", 24), Email: "one@example.com", BrowserProfile: true, BrowserInstanceID: strings.Repeat("b", 24)}
			if kind == "claude" {
				terminal.claudeAccountID = a.ID
				if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{a}}); err != nil {
					t.Fatal(err)
				}
			}
			s.terminals.sessions = map[string]*terminalSession{terminal.id: terminal}
			links := captureBrowserLinks(t, s)
			display := ""
			if kind == "claude" {
				display = a.BrowserInstanceID
			}
			address := "https://claude.com/cai/oauth/authorize?state=private&redirect_uri=https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback"
			s.browserControl = browserClientForTest(t, s, browserTransport(func(r *http.Request) (*http.Response, error) {
				body, _ := json.Marshal(map[string]string{"url": address, "terminal": terminal.envID, "account": display})
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
			}))
			open := func() map[string]string {
				w := request(s, "POST", "/api/browser/open-link", s.origin, `{"id":"link"}`, true)
				var result map[string]string
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), terminal.envID) {
					t.Fatal(w.Code, w.Body.String())
				}
				return result
			}
			result := open()
			if result["terminal_id"] != terminal.id || result["login_request"] == "" || result["desktop_instance_id"] != (<-links).display {
				t.Fatalf("no return to %s: %v", kind, result)
			}
			display = ""
			address = "https://claude.ai/"
			if open()["terminal_id"] != "" {
				t.Fatal("ordinary page claimed a terminal")
			}
		})
	}
}
