package workbench

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestGlobalCodeDefault(t *testing.T) {
	s := testServer(t)
	a := claudeAccount{ID: strings.Repeat("a", 24), Name: "work", Source: "managed", Email: "work@example.test", Status: "ready", BrowserProfile: true, BrowserInstanceID: strings.Repeat("c", 24)}
	b := claudeAccount{ID: strings.Repeat("b", 24), Name: "home", Source: "managed", Email: "home@example.test", Status: "ready", Enabled: true, BrowserProfile: true, BrowserInstanceID: strings.Repeat("d", 24)}
	save := func(l claudeAccountList) {
		t.Helper()
		if err := s.saveClaudeAccounts(l); err != nil {
			t.Fatal(err)
		}
	}
	save(claudeAccountList{Accounts: []claudeAccount{a}})
	list, _ := s.cliAccountRoster()
	list.Accounts = append([]claudeAccount{b}, list.Accounts...)
	save(list)
	check := func(want string) {
		t.Helper()
		got, err := s.cliDefaultAccount(context.Background(), "")
		terminal, te := s.selectTerminalClaudeAccount("claude", "", false, "")
		if err != nil || te != nil || got.ID != want || terminal.ID != want {
			t.Fatalf("default = %q %v, terminal = %q %v, want %q", got.ID, err, terminal.ID, te, want)
		}
	}
	check(a.ID)
	if browser, err := s.browserForLink(""); err != nil || browser.BrowserInstanceID != a.BrowserInstanceID {
		t.Errorf("unscoped browser followed roster order: %s %v", browser.BrowserInstanceID, err)
	}
	set := func(id string) {
		t.Helper()
		w := request(s, "POST", "/api/claude-accounts", s.origin, `{"action":"default","id":"`+id+`"}`, true)
		var panel struct {
			Default string `json:"default_account"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &panel) != nil || panel.Default != id {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	set(b.ID)
	check(b.ID)
	list, _ = s.cliAccountRoster()
	list.find(b.ID).Status = "expired"
	save(list)
	if _, err := s.cliDefaultAccount(t.Context(), ""); err == nil {
		t.Fatal("expired default switched identities")
	}
	set(a.ID)
	check(a.ID)
	set("auto")
}

func TestGlobalDefaultRemovedBeforeLastAccount(t *testing.T) {
	s := testServer(t)
	a := claudeAccount{ID: strings.Repeat("a", 24), Email: "work@example.test", Source: "managed", Status: "ready"}
	b := claudeAccount{ID: strings.Repeat("b", 24), Email: "home@example.test", Source: "managed", Status: "ready"}
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{a, b}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.deleteClaudeAccount(t.Context(), a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.cliDefaultAccount(t.Context(), ""); err == nil || !strings.Contains(err.Error(), "cage account use") {
		t.Errorf("must prompt for a new selection: %v", err)
	}
	if _, err := s.deleteClaudeAccount(t.Context(), b.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.cliDefaultAccount(t.Context(), ""); err != nil || got.ID != "" {
		t.Fatalf("stale default blocked fresh login: %v %v", got, err)
	}
}

func TestGlobalDefaultMigratesHostChoiceOnce(t *testing.T) {
	a := claudeAccount{ID: strings.Repeat("a", 24), Name: "work", Email: "work@example.test", Source: "managed", Status: "ready"}
	b := claudeAccount{ID: strings.Repeat("b", 24), Name: "personal", Email: "personal@example.test", Source: "managed", Status: "ready"}
	for _, choice := range []string{b.ID, "auto"} {
		t.Run(choice, func(t *testing.T) {
			s := testServer(t)
			legacy := choice
			if choice == "auto" {
				legacy = ""
			}
			if err := writePrivate(filepath.Join(s.profile, "host-cli-account.json"), map[string]string{"id": legacy}); err != nil {
				t.Fatal(err)
			}
			if err := writePrivate(filepath.Join(s.profile, "claude-accounts.json"), map[string]any{"accounts": []claudeAccount{a, b}}); err != nil {
				t.Fatal(err)
			}
			list, err := s.cliAccountRoster()
			if err != nil || list.DefaultAccount != choice {
				t.Fatal(list.DefaultAccount, err)
			}
			epoch, _ := s.account.access()
			ctx := context.WithValue(t.Context(), accountEpochKey{}, epoch)
			if err := s.setDefaultAccount(ctx, a.ID); err != nil {
				t.Fatal(err)
			}
			if id, err := s.cliPinnedAccount(); err != nil || id != a.ID {
				t.Fatal("old setting replaced new default", err)
			}
			if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{}}); err != nil {
				t.Fatal(err)
			}
			if id, err := s.cliPinnedAccount(); err != nil || id != "" {
				t.Fatal("old setting reappeared after removing all accounts", err)
			}
		})
	}
}

func TestGuestCLILoginUsesConfirmedDesktop(t *testing.T) {
	s := testServer(t)
	s.ready = true
	a := claudeAccount{ID: strings.Repeat("a", 24), Email: "one@example.test", Source: "managed", CodeUnlinked: true, DesktopStatus: "ready", BrowserProfile: true, BrowserInstanceID: strings.Repeat("e", 24)}
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{a}}); err != nil {
		t.Fatal(err)
	}
	session := newTerminalSession(nil)
	session.envID, session.kind, session.id = strings.Repeat("a", 32), "shell", "t"
	s.terminals.sessions = map[string]*terminalSession{"t": session}
	epoch, _ := s.account.access()
	ctx := context.WithValue(t.Context(), accountEpochKey{}, epoch)
	var reply guestCLIReply
	req := guestCLIRequest{Session: session.envID, Args: []string{"login"}}
	use, err := s.guestCLI(ctx, req, &reply)
	if err != nil || use == nil || !reply.Login || reply.Profile != a.ID || reply.Display != a.BrowserInstanceID {
		t.Fatal(reply, err)
	}
	s.claudeAccounts.probe = func(_ context.Context, guest string) (claudeGuestSnapshot, error) {
		if guest != a.ID {
			t.Fatalf("authorized the wrong profile %q", guest)
		}
		return claudeGuestSnapshot{LoggedIn: true, Email: a.Email}, nil
	}
	s.finishGuestCLI(ctx, use)
	if got, err := s.cliDefaultAccount(ctx, ""); err != nil || got.ID != a.ID || got.GuestID != a.ID {
		t.Fatalf("next launch lost Desktop login: %+v %v", got, err)
	}
	session.stopPTY()
	if _, err = s.guestCLI(ctx, req, &reply); err == nil {
		t.Fatal("closed session could start authorization")
	}
}
