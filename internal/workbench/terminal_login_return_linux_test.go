package workbench

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run the Debian observer over SSH with real loopback sockets, including
// two shells sharing a profile. The browser and CLI status are fixtures.
func TestTerminalLoginCallbackOnLinux(t *testing.T) {
	s := testServer(t)
	s.ready = true
	home := t.TempDir()
	browsers := captureBrowserLinks(t, s)
	s.claudeAccounts.probe = func(_ context.Context, guest string) (claudeGuestSnapshot, error) {
		return claudeGuestSnapshot{LoggedIn: true, Email: "same@example.org"}, nil
	}
	mobileTestSSHRewrite(t, s, home, []string{"HOME=" + home, "PATH=/usr/bin:/bin"}, func(command string) string {
		if strings.Contains(command, "fixture-secret") {
			t.Error("authorization was put in SSH arguments")
		}
		return strings.Replace(command, "while waiting and", "Path(port).touch()\nwhile waiting and", 1)
	})
	t.Cleanup(func() { s.beginClose(); s.activities.Wait() })
	s.terminals.sessions = map[string]*terminalSession{}
	const authorize = "https://claude.com/cai/oauth/authorize?state=fixture-secret&code_challenge=sample&redirect_uri="
	open := func(id, callback string) string {
		t.Helper()
		address := authorize + url.QueryEscape(callback)
		w := request(s, "POST", "/api/terminals/"+id+"/login-link", s.origin, `{"url":"`+address+`"}`, true)
		var result map[string]string
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result["terminal_id"] != id || result["login_request"] == "" || (<-browsers).url != address {
			t.Fatal(w.Code, w.Body.String())
		}
		return result["login_request"]
	}
	start := func(id, kind, profile string) (*terminalSession, net.Listener, string) {
		session := newTerminalSession(nil)
		session.kind, session.id, session.physicalProfile = kind, id, profile
		s.terminals.sessions[id] = session
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { listener.Close() })
		requestID := open(id, "http://"+listener.Addr().String()+"/callback")
		_, port, _ := net.SplitHostPort(listener.Addr().String())
		waitLogin := time.Now().Add(6 * time.Second)
		for {
			if _, err := os.Stat(filepath.Join(home, port)); err == nil {
				break
			}
			if time.Now().After(waitLogin) {
				t.Fatal("observer did not attach")
			}
			time.Sleep(15 * time.Millisecond)
		}
		return session, listener, requestID
	}
	write := func(dir, body string) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	complete := func(tn *terminalSession, l net.Listener, req, dir string) {
		client, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		peer, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		peer.Close()
		client.Close()
		l.Close()
		write(dir, "renewed-"+req)
		deadline := time.Now().Add(6 * time.Second)
		for tn.summary()["login_return"] != req {
			if time.Now().After(deadline) {
				t.Fatal("login did not return to", tn.id)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	def := filepath.Join(home, ".claude")
	write(def, "existing")
	a, first, one := start("first", "shell", "")
	b, second, two := start("second", "shell", "")
	// Code prints a second URL for manual entry while the first tab can
	// still complete the loopback callback. Either terminal may use it.
	const manual = "https://platform.claude.com/oauth/code/callback"
	if open(a.id, manual) != one {
		t.Error("opening the printed code link replaced the shell's pending login")
	}
	complete(b, second, two, def)
	if a.summary()["login_return"] != "" {
		t.Fatal("another shell captured the authorization")
	}
	complete(a, first, one, def)
	profile := strings.Repeat("e", 24)
	c, third, three := start("managed", "claude", profile)
	if open(c.id, manual) != three {
		t.Error("opening the printed code link replaced the Claude terminal's pending login")
	}
	complete(c, third, three, filepath.Join(home, ".local/share/workbench/claude-accounts", profile, "config"))
	cancelled, unused, _ := start("cancelled", "shell", "")
	unused.Close()
	write(def, "unrelated-refresh")
	d, _, _ := start("closed", "shell", "")
	d.stopPTY()
	done := make(chan struct{})
	go func() { s.activities.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("observer survived terminal closure")
	}
	if cancelled.summary()["login_return"] != "" {
		t.Fatal("credential refresh after cancellation captured focus")
	}
	if d.summary()["login_return"] != "" {
		t.Fatal("closed terminal captured focus")
	}
}
