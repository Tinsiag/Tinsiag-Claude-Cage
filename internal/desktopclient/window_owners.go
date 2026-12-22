package desktopclient

import (
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
)

// Registration and agreeing to exit must be mutually exclusive. A session
// renewal from another build can arrive while a new window is registering.
type windowOwners struct {
	mu      sync.Mutex
	pids    map[int]bool
	closing bool
}

func (o *windowOwners) register(pid int) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closing {
		return false
	}
	if o.pids == nil {
		o.pids = make(map[int]bool)
	}
	o.prune()
	o.pids[pid] = true
	return true
}

func (o *windowOwners) prune() {
	for pid := range o.pids {
		if !ValidWindowOwner(pid) {
			delete(o.pids, pid)
		}
	}
}

func (o *windowOwners) handoff(update bool) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.prune()
	if o.closing || (!update && len(o.pids) != 0) {
		return false
	}
	o.closing = true
	return true
}

// Record the initiating window before publishing the listener. It may be
// killed before its first HTTP registration can complete.
func (s *State) TrackInitialWindow() {
	if pid, _ := strconv.Atoi(os.Getenv("CAGE_DESKTOP_OWNER_PID")); pid > 1 {
		s.windows.register(pid)
	}
}

func (s *Endpoint) registerDesktopOwner(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Token string `json:"token"`
		PID   int    `json:"pid"`
	}
	if !ReadJSON(w, r, &input) {
		return
	}
	if !EqualSecret(input.Token, s.Token) || !ValidWindowOwner(input.PID) {
		http.Error(w, "桌面窗口身份无效", http.StatusForbidden)
		return
	}
	if !s.windows.register(input.PID) {
		http.Error(w, "桌面入口正在退出", http.StatusConflict)
		return
	}
	JSONReply(w, map[string]bool{"ok": true})
}

// Only the full gateway retires automatically with its last native window.
// A client-only listener remains available for later connections.
func (s *Endpoint) WatchDesktopOwners(done <-chan struct{}) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			o := &s.windows
			o.mu.Lock()
			hadOwners := len(o.pids) > 0
			o.prune()
			exit := !o.closing && hadOwners && len(o.pids) == 0
			if exit {
				o.closing = true
			}
			o.mu.Unlock()
			if exit {
				s.Shutdown()
				return
			}
		}
	}
}
