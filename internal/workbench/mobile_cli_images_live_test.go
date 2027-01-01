package workbench

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

func TestMobileLiveMessageImageAuthorization(t *testing.T) {
	s := &Server{}
	v := mobileSession{
		mobileSummary:     mobileSummary{ID: uuid.NewString()},
		TerminalAvailable: true, mediaCLI: uuid.NewString(), mediaConfig: "/account",
		Turns: []mobileTurn{{PromptImages: []string{"saved"}}},
	}
	phone := "a." + v.mediaCLI + ".0123456789abcdef0123456789abcdef.png"
	other := "a." + uuid.NewString() + ".0123456789abcdef0123456789abcdef.png"
	l := &liveConversation{cliID: v.mediaCLI, config: v.mediaConfig}
	s.liveConversations.sessions = map[string]*liveConversation{v.ID: l}
	report := terminalConversation{
		CLIID: v.mediaCLI, Config: v.mediaConfig, Order: []string{"turn"},
		Turns: []mobileTurn{{
			ID: "turn", PromptImages: []string{"prompt", other}, Images: []string{"reply"},
			Items: []json.RawMessage{
				json.RawMessage(`{"type":"user","text":"in-text","images":["supplement"]}`),
				json.RawMessage(`{"type":"tool","detail":"in-detail","images":["tool-result"]}`),
				json.RawMessage(`{"type":"text","text":"reply","images":["not-shown"]}`),
			},
		}},
	}
	merge := func() {
		t.Helper()
		if _, err := l.merge(report); err != nil {
			t.Fatal(err)
		}
	}
	merge()
	check := func(view mobileSession, key string, want bool) {
		t.Helper()
		if got := s.hasMessageImage(view, key); got != want {
			t.Errorf("image %q: allowed = %v, want %v", key, got, want)
		}
	}
	for _, key := range []string{"saved", phone, "prompt", "reply", "supplement", "tool-result"} {
		check(v, key, true)
	}
	for _, key := range []string{"missing", "in-text", "in-detail", "not-shown", "tool-resul", "supple", other} {
		check(v, key, false)
	}
	// The second check after reading must see a removed item, a replacement
	// follower or an archived session, even if the first check succeeded.
	report.Turns[0].Items = nil
	merge()
	check(v, "supplement", false)
	check(v, "tool-result", false)
	next := v
	next.ID = uuid.NewString()
	check(next, "reply", false)
	next = v
	next.mediaCLI = uuid.NewString()
	check(next, "reply", false)
	next = v
	next.mediaConfig = "/another-account"
	check(next, "reply", false)
	next = v
	next.Archived = true
	check(next, "reply", false)
	check(next, "saved", false)
	check(next, phone, false)
	next = v
	next.TerminalAvailable = false
	check(next, "reply", false)
	delete(s.liveConversations.sessions, v.ID)
	check(v, "prompt", false)
	check(v, "saved", true)
}
