package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
)

func TestPhoneUsageShowsTheAccountInUse(t *testing.T) {
	s, list := usageServer(t, 2)
	now := time.Now().Unix()
	first, second := &list.Accounts[0], &list.Accounts[1]
	first.DesktopInstanceID = "default"
	first.Quota = &claudeQuota{ObservedAt: now, FiveHour: &claudeWindow{UsedPercentage: 12, ResetsAt: now + 600, ObservedAt: now}, SevenDay: &claudeWindow{UsedPercentage: 34, ResetsAt: now + 6000, ObservedAt: now}}
	first.UsageCheckedAt = now
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	s.claudeAccounts.usageProbe = func(_ context.Context, id, _ string) (claudeGuestSnapshot, error) {
		calls.Add(1)
		if id != second.ID {
			t.Errorf("checked the account %s", id)
		}
		seen := time.Now().Unix()
		return claudeGuestSnapshot{LoggedIn: true, Email: id + "@example.org", UsageStatus: "reported",
			Quota: &claudeQuota{ObservedAt: seen, FiveHour: &claudeWindow{UsedPercentage: 56, ResetsAt: seen + 60}}}, nil
	}
	workspace := t.TempDir()
	if err := s.rememberSharedProject(workspace); err != nil {
		t.Fatal(err)
	}
	session := func(account claudeSelection) string {
		id := uuid.NewString()
		record := &mobileRecord{CLIID: uuid.NewString(), Account: account}
		record.ID, record.Workspace, record.Turns = id, workspace, []mobileTurn{}
		if err := writePrivate(mobileRecordPath(s.profile, id), record); err != nil {
			t.Fatal(err)
		}
		return "/api/mobile/cli/sessions/" + id + "/usage"
	}
	read := func(path string) phoneUsage {
		t.Helper()
		w := request(s, http.MethodGet, path, s.origin, "", true)
		var reply phoneUsage
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), "example.org") {
			t.Fatalf("the reply names the account: %s", w.Body)
		}
		return reply
	}
	subject := func(a *claudeAccount) string { return claudeIdentityHash(a.Email, a.Organization) }

	// The chat belongs to the Desktop's account. A fresh reading causes no check.
	if got := read(mobilelink.UsagePath); got.Checking || got.FiveHour == nil || got.FiveHour.UsedPercentage != 12 || got.SevenDay.UsedPercentage != 34 {
		t.Fatalf("chat usage: %+v", got)
	}
	if got := read(session(claudeSelection{ID: first.ID, Subject: subject(first)})); got.FiveHour == nil || got.FiveHour.UsedPercentage != 12 {
		t.Fatalf("session usage: %+v", got)
	}
	// A login that changed since must not lend its numbers to the session.
	if got := read(session(claudeSelection{ID: first.ID, Subject: strings.Repeat("0", 64)})); got.FiveHour != nil || got.Checking {
		t.Fatalf("usage of a replaced login: %+v", got)
	}
	if calls.Load() != 0 {
		t.Fatal("a fresh reading was checked again")
	}

	// An account without a reading is checked once, in the background.
	path := session(claudeSelection{ID: second.ID, Subject: subject(second)})
	if got := read(path); !got.Checking || got.FiveHour != nil {
		t.Fatalf("first usage: %+v", got)
	}
	deadline := time.Now().Add(5 * time.Second)
	for got := read(path); got.FiveHour == nil || got.FiveHour.UsedPercentage != 56; got = read(path) {
		if time.Now().After(deadline) {
			t.Fatalf("no reading arrived: %+v", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := read(path); got.Checking || calls.Load() != 1 {
		t.Fatalf("checked %d times: %+v", calls.Load(), got)
	}
}

func TestPhoneUsageLeavesManualChecksToTheUser(t *testing.T) {
	s, list := usageServer(t, 1)
	list.Accounts[0].DesktopInstanceID = "default"
	list.Scheduling.ManualUsageOnly = true
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	s.claudeAccounts.usageProbe = func(context.Context, string, string) (claudeGuestSnapshot, error) {
		t.Error("the phone started a check")
		return claudeGuestSnapshot{}, nil
	}
	w := request(s, http.MethodGet, mobilelink.UsagePath, s.origin, "", true)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "{}" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
