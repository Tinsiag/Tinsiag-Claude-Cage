package desktopclient

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestEventSocketCarriesTheStream(t *testing.T) {
	events := make(chan string)
	left := make(chan struct{}, 2)
	server := httptest.NewServer(EventSocket(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("refuse") {
			http.Error(w, "not for this window", http.StatusForbidden)
			return
		}
		controller := http.NewResponseController(w)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Connection", "keep-alive")
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, _ = w.Write([]byte(": connected\n\n"))
		if controller.Flush() != nil {
			return
		}
		for {
			select {
			case <-r.Context().Done():
				left <- struct{}{}
				return
			case event, ok := <-events:
				if !ok {
					return
				}
				_, _ = w.Write([]byte("event: one\n"))
				_, _ = w.Write([]byte("data: " + event + "\n\n"))
				if controller.Flush() != nil {
					return
				}
			}
		}
	}))
	defer server.Close()
	address := "ws" + strings.TrimPrefix(server.URL, "http")
	own := http.Header{"Origin": {server.URL}}
	dial := func() *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.DefaultDialer.Dial(address, own)
		if err != nil {
			t.Fatal(err)
		}
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		return ws
	}
	read := func(ws *websocket.Conn, want string) {
		t.Helper()
		if _, got, err := ws.ReadMessage(); err != nil || string(got) != want {
			t.Fatalf("message %q, %v; want %q", got, err, want)
		}
	}

	ws := dial()
	read(ws, ": connected\n\n")
	events <- "first"
	read(ws, "event: one\ndata: first\n\n")
	// The handler learns that the window has gone.
	_ = ws.Close()
	select {
	case <-left:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream outlived its window")
	}

	// A refusal keeps its status, for the client to act on.
	if _, response, err := websocket.DefaultDialer.Dial(address+"?refuse=1", own); err == nil || response == nil || response.StatusCode != http.StatusForbidden {
		t.Fatalf("refused stream answered %v, %v", response, err)
	}
	// Another page cannot read the events.
	if _, response, err := websocket.DefaultDialer.Dial(address, http.Header{"Origin": {"http://elsewhere.example"}}); err == nil || response == nil || response.StatusCode != http.StatusForbidden {
		t.Fatalf("another origin was answered %v, %v", response, err)
	}

	// The ordinary stream is unchanged.
	response, err := http.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if got := response.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("content type %q", got)
	}
	reader := bufio.NewReader(response.Body)
	if line, err := reader.ReadString('\n'); err != nil || line != ": connected\n" {
		t.Fatalf("%q, %v", line, err)
	}

	// A handler that ends closes the socket.
	ended := dial()
	defer ended.Close()
	read(ended, ": connected\n\n")
	close(events)
	if _, _, err := ended.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseGoingAway) {
		t.Fatalf("closed with %v", err)
	}
	_, _ = io.Copy(io.Discard, reader)
}
