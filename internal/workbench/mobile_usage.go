package workbench

import (
	"net/http"
	"time"
)

// phoneUsageInterval spaces the checks that an open page on a phone can cause.
const phoneUsageInterval = 5 * time.Minute

// phoneUsage tells how full the limits of a plan are, not whose plan it is.
type phoneUsage struct {
	FiveHour *claudeWindow `json:"five_hour,omitempty"`
	SevenDay *claudeWindow `json:"seven_day,omitempty"`
	Checking bool          `json:"checking,omitempty"`
}

// mobileSessionUsage reports the limits of the account a session runs with.
func (s *Server) mobileSessionUsage(w http.ResponseWriter, r *http.Request) {
	view, _, ok := s.authorizedMobileSessionRecord(w, r)
	if !ok {
		return
	}
	s.replyPhoneUsage(w, func(list *claudeAccountList) *claudeAccount {
		switch {
		case view.accountSubject != "":
			return list.bySubject(view.accountSubject)
		case view.AccountID != "":
			return list.find(view.AccountID)
		case view.ClaudeDesktop || view.Origin == "desktop":
			return list.desktopOwner("default")
		}
		// Without a recorded account it uses the environment's own login.
		return list.bySubject(s.claudeAccounts.defaultReading.subject())
	})
}

// mobileChatUsage reports the limits of the account Claude Desktop uses. An
// unknown owner stays unknown: another account's numbers would mislead.
func (s *Server) mobileChatUsage(w http.ResponseWriter, r *http.Request) {
	s.replyPhoneUsage(w, func(list *claudeAccountList) *claudeAccount { return list.desktopOwner("default") })
}

// replyPhoneUsage answers from the saved reading and lets an old one be
// checked meanwhile. pick runs under the account manager's lock.
func (s *Server) replyPhoneUsage(w http.ResponseWriter, pick func(*claudeAccountList) *claudeAccount) {
	m := &s.claudeAccounts
	m.mu.Lock()
	list, err := s.loadClaudeAccounts()
	var account claudeAccount
	if err == nil {
		if a := pick(&list); a != nil {
			account = *a
		}
	}
	m.mu.Unlock()
	if err != nil {
		http.Error(w, "无法读取账号额度", http.StatusInternalServerError)
		return
	}
	var reply phoneUsage
	if q := account.Quota; q != nil {
		if validClaudeWindow(q.FiveHour) {
			reply.FiveHour = q.FiveHour
		}
		if validClaudeWindow(q.SevenDay) {
			reply.SevenDay = q.SevenDay
		}
	}
	reply.Checking = !list.Scheduling.ManualUsageOnly && s.checkPhoneUsage(account)
	jsonReply(w, reply)
}

// checkPhoneUsage starts a check of an old reading and reports whether it did.
// Simultaneous checks of one account share a single query.
func (s *Server) checkPhoneUsage(a claudeAccount) bool {
	if a.Email == "" || a.Status != "ready" || a.CodeUnlinked || s.usageAvailability() != nil ||
		time.Since(time.Unix(a.UsageCheckedAt, 0)) < phoneUsageInterval {
		return false
	}
	epoch, unlocked := s.account.access()
	if !unlocked {
		return false
	}
	ctx, finish, err := s.beginActivity(epoch)
	if err != nil {
		return false
	}
	go func() {
		defer finish()
		target := claudeUsageTarget{a.ID, a.guestID(), claudeIdentityHash(a.Email, a.Organization)}
		if a.Source == "default" { // its login can change outside Cage
			if reading, _, err := s.inspectClaudeDefault(ctx, false); err != nil || reading.subject() != target.subject {
				return
			}
		}
		_ = s.checkClaudeUsage(ctx, target, usagePanelOpen)
	}()
	return true
}
