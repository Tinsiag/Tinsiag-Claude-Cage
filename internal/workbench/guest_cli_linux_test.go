package workbench

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run the actual shell dispatcher, watch, SSH transport and profile helper.
// Only the vendor executable and final browser delivery are fixtures.
func TestGuestCLIShell(t *testing.T) {
	s := testServer(t)
	s.ready = true
	home := t.TempDir()
	tools := filepath.Join(home, "tools")
	for _, dir := range []string{tools, filepath.Join(home, ".local/bin")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	source := func(name string) string {
		data, err := os.ReadFile(filepath.Join("../cage", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	helper := filepath.Join(home, "claude-account")
	write(helper, source("claude-account.py"))
	write(filepath.Join(home, "client_runtime.py"), source("client_runtime.py"))
	opener := filepath.Join(home, "opener")
	write(opener, "#!/bin/sh\nprintf '%s|%s' \"$TERM_SESSION_ID\" \"$*\"\n")
	write(filepath.Join(tools, "dispatch"), strings.NewReplacer("/usr/local/libexec/claude-account", helper, "/usr/local/lib/desktop-auth-browser.py", opener).Replace(source("terminal-cli.py")))
	if err := os.Symlink("dispatch", filepath.Join(tools, "claude")); err != nil {
		t.Fatal(err)
	}
	a := claudeAccount{ID: strings.Repeat("a", 24), Name: "work", Source: "managed", Email: "work@example.test", Status: "ready", BrowserProfile: true, BrowserInstanceID: strings.Repeat("c", 24)}
	b := claudeAccount{ID: strings.Repeat("b", 24), Name: "personal", Source: "managed", Email: "personal@example.test", Status: "ready", BrowserProfile: true, BrowserInstanceID: strings.Repeat("d", 24)}
	for _, a := range []claudeAccount{a, b} {
		root := filepath.Join(home, ".local/share/workbench/claude-accounts", a.ID, "config")
		if err := os.MkdirAll(root, 0700); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(root, "owner"), a.Email)
	}
	write(filepath.Join(home, ".local/bin/claude"), `#!/bin/sh
owner=$(cat "$CLAUDE_CONFIG_DIR/owner") || exit 43
if [ "$1 $2" = "auth status" ]; then
 printf '{"configDirectory":"%s","loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"%s"}' "$CLAUDE_CONFIG_DIR" "$owner"
 exit 0
fi
[ -z "$ACCOUNT_SUBJECT$ACCOUNT_BROWSER$LOGIN_OWNER$WORKBENCH_TERMINAL" ] || exit 42
case "$PATH" in *"$HOME/tools"*) exit 41;; esac
if bash -c 'type cage' >/dev/null 2>&1; then exit 40; fi
if [ "$1 $2" = "auth login" ]; then exec "$BROWSER" 'https://claude.com/cai/oauth/authorize?state=fixture'; fi
if [ "$1" = hold ]; then touch "$HOME/ready"; exec sleep 30; fi
printf '%s|%s|%s|%s' "$owner" "$PWD" "$*" "$(cat)"
`)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{a, b}}); err != nil {
		t.Fatal(err)
	}
	session := newTerminalSession(nil)
	session.envID, session.kind, session.id, session.workspace = strings.Repeat("f", 32), "shell", "shell", home
	s.terminals.sessions = map[string]*terminalSession{"shell": session}
	mobileTestSSHRewrite(t, s, home, []string{"HOME=" + home, "PATH=/usr/bin:/bin"}, func(cmd string) string { return cmd })
	s.refreshShellLoginWatch()
	t.Cleanup(func() { s.beginClose(); s.activities.Wait() })
	command := func(args ...string) *exec.Cmd {
		command := args[0]
		if command == "cage" {
			command = "dispatch"
		}
		cmd := exec.CommandContext(t.Context(), filepath.Join(tools, command), args[1:]...)
		cmd.Env = []string{"TERM_SESSION_ID=" + session.envID, "WORKBENCH_TERMINAL=1", "HOME=" + home, "PATH=" + tools + ":" + home + "/.local/bin:/usr/bin:/bin"}
		cmd.Dir = home
		cmd.Stdin = strings.NewReader("input")
		return cmd
	}
	run := func(want string, args ...string) {
		t.Helper()
		out, err := command(args...).CombinedOutput()
		if err != nil || !strings.Contains(string(out), want) {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	// Exercise the user-visible function, including login PATH precedence.
	profile := filepath.Join(tools, "profile")
	write(profile, strings.ReplaceAll(source("terminal-profile.sh"), "/usr/local/libexec/terminal-tools", tools))
	write(filepath.Join(home, ".profile"), "export PATH=\"$HOME/.local/bin:/usr/bin:/bin\"\n")
	login := exec.CommandContext(t.Context(), "bash", "--rcfile", profile, "-ic", "cage account list && cage personal -p check && claude -p check")
	login.Dir = home
	login.Env = command("claude").Env
	if output, err := login.CombinedOutput(); err != nil || !strings.Contains(string(output), "[CLI]") || !strings.Contains(string(output), "work@example.test|") || !strings.Contains(string(output), "personal@example.test|") {
		t.Fatalf("shell profile: %s %v", output, err)
	}
	run("work@example.test|"+home+"|-p one two|input", "claude", "-p", "one two")
	run("personal@example.test|"+home+"|-p 23|input", "cage", "personal", "-p", "23")
	run("work@example.test", "cage", "claude", "-p", "first")
	hold := command("cage", "personal", "hold")
	if err := hold.Start(); err != nil {
		t.Fatal(err)
	}
	defer hold.Process.Kill()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(home, "ready")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("named process did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	run("[CLI]", "cage", "account", "list")
	run("已保存", "cage", "account", "use", "work")
	links := captureBrowserLinks(t, s)
	_, err := s.openBrowserLink(context.Background(), browserLink{Terminal: session.envID, Account: b.BrowserInstanceID, URL: "https://claude.com/cai/oauth/authorize?state=fixture"})
	if err != nil || (<-links).account != b.ID {
		t.Fatal("named command lost its browser", err)
	}
	if _, err = s.openBrowserLink(context.Background(), browserLink{Terminal: session.envID, Account: a.BrowserInstanceID, URL: "https://claude.com/cai/oauth/authorize?state=fixture"}); err == nil {
		t.Fatal("unrelated browser accepted")
	}
	hold.Process.Kill()
	hold.Wait()
	deadline = time.Now().Add(4 * time.Second)
	for s.activeAccountRuns()[b.ID] != 0 {
		if time.Now().After(deadline) {
			t.Fatal("stale CLI reservation")
		}
		time.Sleep(10 * time.Millisecond)
	}
	run("已保存", "cage", "account", "rename", "personal", "private")
	run("已保存", "cage", "account", "use", "private")
	run("personal@example.test", "claude", "-p", "second")
	run("work@example.test", "cage", "account", "run", "01", "--", "-p", "other")
	run(session.envID+"|--account-id "+b.BrowserInstanceID+" https://claude.com/cai/oauth/authorize?state=fixture", "cage", "login")
	if selected, err := s.cliDefaultAccount(t.Context(), ""); err != nil || selected.ID != b.ID {
		t.Fatal("host has different default", err)
	}
	if err := command("cage", "unknown", "-p", "test").Run(); err == nil {
		t.Fatal("unknown name reached Claude")
	}
}
