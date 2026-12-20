package workbench

import (
	"context"
	_ "embed"
	"net/url"
	"strconv"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
)

//go:embed terminal-login-return.py
var terminalLoginReturn string

func (m *terminalManager) loginSource(envID string) *terminalSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.sessions {
		if t.envID == envID {
			return t
		}
	}
	return nil
}

// A printed fallback can require manual entry. Only Code's loopback flow
// has a per-attempt listener we can associate with credential publication.
func loginCallbackPort(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	redirects := u.Query()["redirect_uri"]
	if len(redirects) != 1 {
		return ""
	}
	callback, err := url.Parse(redirects[0])
	if err != nil || callback.Scheme != "http" || callback.User != nil || callback.Path != "/callback" {
		return ""
	}
	switch callback.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		port, err := strconv.ParseUint(callback.Port(), 10, 16)
		if err == nil && port != 0 {
			return strconv.Itoa(int(port))
		}
	}
	return ""
}

const terminalLoginLifetime = 15 * time.Minute

// Capture the credential baseline while the browser is starting. Manual
// return still works for printed codes or an unavailable observer.
func (s *Server) trackTerminalLogin(t *terminalSession, raw, guest, account string) (string, context.CancelFunc) {
	request := randomToken()[:16]
	epoch, ok := s.account.access()
	if !ok {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(epoch, terminalLoginLifetime)
	t.mu.Lock()
	if t.stopLoginWatch != nil {
		t.stopLoginWatch()
	}
	t.stopLoginWatch = cancel
	t.loginReturn = ""
	closed := t.closed || t.conversationEnded
	t.mu.Unlock()
	if closed {
		cancel()
		return "", nil
	}
	if guest == "" {
		guest = "default"
	}
	port := loginCallbackPort(raw)
	if port == "" || !validClaudeGuestID(guest) {
		cancel()
		return request, nil
	}
	ctx, done, err := s.beginActivity(ctx)
	if err != nil {
		cancel()
		return request, nil
	}
	go func() {
		defer done()
		defer cancel()
		command := "exec /usr/bin/python3 -I -c " + shellescape.Quote(terminalLoginReturn) + " " + guest + " " + port
		cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", command)
		in, err := cmd.StdinPipe()
		if err != nil {
			return
		}
		defer in.Close()
		signal, err := cmd.Output()
		if err != nil || strings.TrimSpace(string(signal)) != "changed" || ctx.Err() != nil {
			return
		}
		check, finish := context.WithTimeout(ctx, 20*time.Second)
		defer finish()
		status, err := s.probeCodeLogin(check, guest, account)
		if err != nil || status.subject() == "" {
			return
		}
		if account != "" {
			current, err := s.accountForRoute(account)
			if err != nil || current.subject() != "" && current.subject() != status.subject() {
				return
			}
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		if ctx.Err() == nil && !t.closed && !t.conversationEnded {
			t.loginReturn = request
		}
	}()
	return request, cancel
}
