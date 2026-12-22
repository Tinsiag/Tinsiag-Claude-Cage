package workbench

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktopclient"
)

// bridgeHarness is the pet's end of a bridge.
type bridgeHarness struct {
	t        *testing.T
	in       *io.PipeWriter
	messages chan map[string]any
	done     chan error
}

func startBridge(t *testing.T, connect func(context.Context) (*desktopclient.Controller, error)) *bridgeHarness {
	t.Helper()
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	h := &bridgeHarness{t: t, in: inWrite, messages: make(chan map[string]any, 32), done: make(chan error, 1)}
	b := &companionBridge{enc: json.NewEncoder(outWrite), connect: connect}
	go func() {
		h.done <- b.run(context.Background(), inRead)
		outWrite.Close()
	}()
	go func() {
		defer close(h.messages)
		lines := bufio.NewScanner(outRead)
		for lines.Scan() {
			var message map[string]any
			if err := json.Unmarshal(lines.Bytes(), &message); err != nil {
				t.Errorf("not a JSON line: %q", lines.Text())
				return
			}
			h.messages <- message
		}
	}()
	t.Cleanup(func() { inWrite.Close() })
	return h
}

func (h *bridgeHarness) next(operation string) map[string]any {
	h.t.Helper()
	select {
	case message := <-h.messages:
		if message["operation"] != operation {
			h.t.Fatalf("got %v, want %q", message, operation)
		}
		return message
	case <-time.After(5 * time.Second):
		h.t.Fatalf("no %q message", operation)
		return nil
	}
}

func (h *bridgeHarness) ask(line string) map[string]any {
	h.t.Helper()
	if _, err := io.WriteString(h.in, line+"\n"); err != nil {
		h.t.Fatal(err)
	}
	return h.next("reply")
}

func (h *bridgeHarness) end() {
	h.t.Helper()
	h.in.Close()
	select {
	case err := <-h.done:
		if err != nil {
			h.t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		h.t.Fatal("the bridge outlived its input")
	}
}

func TestCompanionBridgeForwardsEventsAndRequests(t *testing.T) {
	held := make(chan map[string]any, 4)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/companion/events", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, ": connected\n\nevent: companion\ndata: {\"kind\":\"activity\",\"terminal_id\":\"t1\"}\n\n")
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("POST /api/companion/messages", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["text"] == "refused" {
			http.Error(w, "no", http.StatusBadRequest)
			return
		}
		jsonReply(w, companionDelivery{Outcome: "accepted", Detail: in["session_id"] + "/" + in["request_id"]})
	})
	mux.HandleFunc("POST /api/companion/desktop-control", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		held <- in
		if in["state"] == "bad" {
			http.Error(w, "unknown state", http.StatusBadRequest)
			return
		}
		jsonReply(w, companionEvent{Kind: "desktop-control", State: "running", Hold: true, Rev: 7, HoldSeq: 3})
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	h := startBridge(t, func(context.Context) (*desktopclient.Controller, error) {
		return &desktopclient.Controller{Origin: server.URL, ConnectionID: "local", HTTP: &http.Client{Timeout: 5 * time.Second}}, nil
	})
	h.next("ready")
	if m := h.next("connection"); m["connected"] != true {
		t.Fatalf("connection: %v", m)
	}
	if event, _ := h.next("event")["event"].(map[string]any); event["terminal_id"] != "t1" {
		t.Fatalf("event: %v", event)
	}

	reply := h.ask(`{"id":"1","type":"send","session_id":"s","request_id":"r","text":"hi"}`)
	result, _ := reply["result"].(map[string]any)
	if reply["id"] != "1" || result["outcome"] != "accepted" || result["detail"] != "s/r" || result["page_ms"] == nil || result["timing"] == nil {
		t.Fatalf("send: %v", reply)
	}
	if result, _ = h.ask(`{"id":"2","type":"send","text":"refused"}`)["result"].(map[string]any); result["outcome"] != "failed" {
		t.Fatalf("a refused note must not be sent again: %v", result)
	}
	if result, _ = h.ask(`{"id":"3","type":"hold","hold":true,"owner":"pet","seq":3}`)["result"].(map[string]any); result["hold_seq"] != 3.0 || result["kind"] != "desktop-control" {
		t.Fatalf("hold: %v", result)
	}
	if in := <-held; in["owner"] != "pet" || in["seq"] != 3.0 || in["hold"] != true || in["state"] != nil {
		t.Fatalf("hold request: %v", in)
	}
	if reply = h.ask(`{"id":"4","type":"control","state":"bad"}`); reply["error"] != "unknown state" || reply["result"] != nil {
		t.Fatalf("control: %v", reply)
	}
	<-held

	// The release of a hold is often the last thing a leaving pet sends.
	if _, err := io.WriteString(h.in, `{"id":"5","type":"hold","hold":false,"owner":"pet","seq":4}`+"\n"); err != nil {
		t.Fatal(err)
	}
	h.end()
	select {
	case in := <-held:
		if in["hold"] != false || in["seq"] != 4.0 {
			t.Fatalf("last request: %v", in)
		}
	default:
		t.Fatal("the last request was dropped")
	}
}

func TestCompanionBridgeWithoutService(t *testing.T) {
	h := startBridge(t, func(context.Context) (*desktopclient.Controller, error) {
		return nil, errors.New("not running")
	})
	h.next("ready")
	if m := h.next("connection"); m["connected"] != false {
		t.Fatalf("connection: %v", m)
	}
	if result, _ := h.ask(`{"id":"1","type":"send","text":"hi"}`)["result"].(map[string]any); result["outcome"] != "unavailable" {
		t.Fatalf("send: %v", result)
	}
	if reply := h.ask(`{"id":"2","type":"control","state":"paused"}`); reply["error"] == nil {
		t.Fatalf("control: %v", reply)
	}
	h.end()
}

func TestCLIPet(t *testing.T) {
	for _, c := range []struct {
		action string
		tty    bool
		args   []string
		want   bool
	}{
		{"run", true, nil, true},
		{"run", true, []string{"-c"}, true},
		{"run", true, []string{"mcp is a word in this prompt"}, true},
		{"run-by-name", true, nil, true},
		{"run", false, []string{"-p", "hi"}, false},
		{"run", true, []string{"mcp", "list"}, false},
		{"run", true, []string{"auth", "status"}, false},
		{"start", true, nil, false},
	} {
		if got := cliShowsPet(c.action, c.tty, c.args); got != c.want {
			t.Errorf("cliShowsPet(%q, %v, %q) = %v", c.action, c.tty, c.args, got)
		}
	}

	profile := t.TempDir()
	if cliPetEnabled(profile) {
		t.Error("no settings: the pet was never turned on")
	}
	if err := os.MkdirAll(filepath.Join(profile, "companion"), 0o700); err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]bool{`{"Enabled": true, "PetId": "x"}`: true, `{"Enabled": false}`: false, `{`: false} {
		if err := os.WriteFile(filepath.Join(profile, "companion", "settings.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := cliPetEnabled(profile); got != want {
			t.Errorf("%s: enabled = %v", text, got)
		}
	}
}
