package workbench

import (
	"context"
	"crypto/sha256"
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
func loginCallbackPort(query url.Values) string {
	redirects := query["redirect_uri"]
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

type terminalLoginWatch struct {
	request, port string
	attempt       [sha256.Size]byte
	ctx           context.Context
	cancel        context.CancelFunc
}

// Code's automatic and printed links share the OAuth state and PKCE
// challenge, but not the redirect URI. Retain only a digest for matching.
func loginAttempt(query url.Values, guest, account, browser string) [sha256.Size]byte {
	if len(query["state"]) != 1 || query.Get("state") == "" ||
		len(query["code_challenge"]) > 1 || len(query["redirect_uri"]) != 1 {
		return [sha256.Size]byte{}
	}
	values := url.Values{"state": query["state"], "code_challenge": query["code_challenge"]}
	return sha256.Sum256([]byte(guest + ":" + account + ":" + browser + ":" + values.Encode()))
}

// A nil watch means the caller should still open the page, but owns no
// observer to start or cancel if delivery fails.
func (t *terminalSession) beginLoginWatch(epoch context.Context, raw, guest, account, browser string) (string, *terminalLoginWatch) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", nil
	}
	query := u.Query()
	port := loginCallbackPort(query)
	attempt := loginAttempt(query, guest, account, browser)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.conversationEnded {
		return "", nil
	}
	if old := t.loginWatch; old != nil {
		if old.ctx.Err() == nil && attempt != [sha256.Size]byte{} && old.attempt == attempt &&
			(port == "" || port == old.port) {
			return old.request, nil
		}
		old.cancel()
		t.loginWatch = nil
	}
	t.loginReturn = ""
	request := randomToken()[:16]
	if port == "" || !validClaudeGuestID(guest) {
		return request, nil
	}
	ctx, cancel := context.WithTimeout(epoch, terminalLoginLifetime)
	t.loginWatch = &terminalLoginWatch{request: request, port: port, attempt: attempt, ctx: ctx, cancel: cancel}
	return request, t.loginWatch
}

// Capture the credential baseline while the browser is starting. Manual
// return still works for printed codes or an unavailable observer.
func (s *Server) trackTerminalLogin(t *terminalSession, raw, guest, account, browser string) (string, context.CancelFunc) {
	epoch, ok := s.account.access()
	if !ok {
		return "", nil
	}
	if guest == "" {
		guest = "default"
	}
	request, watch := t.beginLoginWatch(epoch, raw, guest, account, browser)
	if watch == nil {
		return request, nil
	}
	finishWatch := func() {
		watch.cancel()
		t.mu.Lock()
		if t.loginWatch == watch {
			t.loginWatch = nil
		}
		t.mu.Unlock()
	}
	ctx, done, err := s.beginActivity(watch.ctx)
	if err != nil {
		finishWatch()
		return request, nil
	}
	go func() {
		defer done()
		defer finishWatch()
		command := "exec /usr/bin/python3 -I -c " + shellescape.Quote(terminalLoginReturn) + " " + guest + " " + watch.port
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
	return request, finishWatch
}
