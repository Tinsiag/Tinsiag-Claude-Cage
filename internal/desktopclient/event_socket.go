package desktopclient

import (
	"bytes"
	"context"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

// EventSocket lets a window take an event stream over a WebSocket as well. A
// browser opens at most six HTTP/1.1 connections to one host and an event
// stream keeps one for good; WebSockets are not counted. The messages carry
// the unchanged text of the stream, and a refused request keeps its HTTP
// status, so a client can fall back to the ordinary stream.
func EventSocket(serve http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
			serve(w, r)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stream := &eventSocket{response: w, request: r, cancel: cancel}
		defer stream.close()
		serve(stream, r.WithContext(ctx))
	}
}

// eventSocket is the response writer of one stream. Only its handler's
// goroutine uses it.
type eventSocket struct {
	response http.ResponseWriter
	request  *http.Request
	cancel   context.CancelFunc
	refused  bool
	failed   error
	pending  bytes.Buffer
	deadline time.Time
	ws       *websocket.Conn
	read     chan struct{}
}

func (s *eventSocket) Header() http.Header { return s.response.Header() }

func (s *eventSocket) WriteHeader(status int) {
	if s.ws == nil && status != http.StatusOK {
		s.refused = true
		s.response.WriteHeader(status)
	}
}

func (s *eventSocket) Write(b []byte) (int, error) {
	if s.refused {
		return s.response.Write(b)
	}
	return s.pending.Write(b)
}

func (s *eventSocket) SetWriteDeadline(deadline time.Time) error {
	s.deadline = deadline
	return nil
}

func (s *eventSocket) FlushError() error {
	if s.refused {
		return http.NewResponseController(s.response).Flush()
	}
	if s.ws == nil && s.failed == nil {
		s.open()
	}
	if s.failed != nil {
		return s.failed
	}
	if s.pending.Len() == 0 {
		return nil
	}
	_ = s.ws.SetWriteDeadline(s.deadline)
	s.failed = s.ws.WriteMessage(websocket.TextMessage, s.pending.Bytes())
	s.pending.Reset()
	return s.failed
}

func (s *eventSocket) open() {
	// The stream's headers describe an ordinary response.
	s.response.Header().Del("Content-Type")
	s.response.Header().Del("Connection")
	// The listener has compared the origin with its own already; the upgrader
	// compares it with the requested host again.
	upgrader := websocket.Upgrader{ReadBufferSize: 1024, WriteBufferSize: 16384}
	ws, err := upgrader.Upgrade(s.response, s.request, nil)
	if err != nil {
		s.failed = err
		return
	}
	s.ws, s.read = ws, make(chan struct{})
	ws.SetReadLimit(1024)
	// The server no longer watches an upgraded connection. A window sends
	// nothing, so reading ends when it leaves.
	go func() {
		defer close(s.read)
		defer s.cancel()
		for {
			if _, _, err := ws.NextReader(); err != nil {
				return
			}
		}
	}()
	// Ending the service also ends a write to a window that stopped reading.
	context.AfterFunc(s.request.Context(), func() { _ = ws.Close() })
}

func (s *eventSocket) close() {
	if s.ws == nil {
		return
	}
	_ = s.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, ""), time.Now().Add(time.Second))
	_ = s.ws.Close()
	<-s.read
}
