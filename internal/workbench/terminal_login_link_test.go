package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The callback observer runs in Debian, but all three desktop hosts decide
// which link owns it. Exercise the printed-link API without starting SSH.
func TestTerminalLoginManualLinkKeepsCallback(t *testing.T) {
	s := testServer(t)
	s.ready = true
	a := claudeAccount{ID: strings.Repeat("a", 24), BrowserProfile: true, BrowserInstanceID: strings.Repeat("b", 24)}
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{a}}); err != nil {
		t.Fatal(err)
	}
	terminal := newTerminalSession(nil)
	terminal.id, terminal.kind = "source", "claude"
	terminal.claudeAccountID, terminal.physicalProfile = a.ID, a.guestID()
	s.terminals.sessions = map[string]*terminalSession{terminal.id: terminal}
	defer terminal.stopPTY()
	const base = "https://claude.com/cai/oauth/authorize?state=private-state&code_challenge=private-challenge&redirect_uri="
	const manual = base + "https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback"
	const auto = base + "http%3A%2F%2Flocalhost%3A45678%2Fcallback"
	first, watch := terminal.beginLoginWatch(t.Context(), auto, a.guestID(), a.ID, a.BrowserInstanceID)
	if watch == nil {
		t.Fatal("automatic login did not start")
	}
	open := func(address string) *httptest.ResponseRecorder {
		return request(s, "POST", "/api/terminals/source/login-link", s.origin, `{"url":"`+address+`"}`, true)
	}
	links := captureBrowserLinks(t, s)
	deliver := s.browserDelivery
	s.browserDelivery = func(context.Context, claudeAccount, browserLink) error { return context.Canceled }
	if open(manual).Code == 200 || watch.ctx.Err() != nil {
		t.Fatal("failed code page canceled the original login")
	}
	s.browserDelivery = deliver
	for _, address := range []string{manual, manual, auto} {
		w := open(address)
		var result map[string]string
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result["login_request"] != first ||
			strings.Contains(w.Body.String(), "private-") || watch.ctx.Err() != nil {
			t.Fatal("reopening the same login lost the automatic return or exposed OAuth parameters")
		}
		if len(links) != 1 || <-links != (browserDelivery{a.ID, a.BrowserInstanceID, address}) {
			t.Fatal("the original link did not reach its account browser")
		}
	}
	w := open(strings.Replace(manual, "private-state", "different", 1))
	var next map[string]string
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &next) != nil || next["login_request"] == "" ||
		next["login_request"] == first || watch.ctx.Err() == nil {
		t.Fatal("a new manual login must have its own return and retire the previous callback")
	}
}

func TestTerminalLoginReturnCannotFollowAnotherAttempt(t *testing.T) {
	const automatic = "https://claude.ai/oauth/authorize?state=one&code_challenge=test&redirect_uri=http://localhost:45123/callback"
	const printed = "https://claude.ai/oauth/authorize?state=one&code_challenge=test&redirect_uri=https://platform.claude.com/oauth/code/callback"
	for _, tc := range []struct{ name, link, profile, account, browser string }{
		{"other account", printed, "default", "other", "a"},
		{"other browser", printed, "default", "one", "b"},
		{"other profile", printed, strings.Repeat("c", 24), "one", "a"},
		{"other challenge", strings.Replace(printed, "challenge=test", "challenge=new", 1), "default", "one", "a"},
		{"ambiguous state", printed + "&state=two", "default", "one", "a"},
		{"other listener", strings.Replace(automatic, "45123", "45124", 1), "default", "one", "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := newTerminalSession(nil)
			defer session.stopPTY()
			first, watch := session.beginLoginWatch(t.Context(), automatic, "default", "one", "a")
			next, _ := session.beginLoginWatch(t.Context(), tc.link, tc.profile, tc.account, tc.browser)
			if first == next || next == "" || watch == nil || watch.ctx.Err() == nil {
				t.Fatal("the previous callback can still claim the new login")
			}
		})
	}
}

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
