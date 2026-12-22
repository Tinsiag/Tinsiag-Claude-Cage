package workbench

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktopclient"
)

// The desktop pet normally reaches Cage through the workbench page, which
// holds the session credentials (ui/src/companion-bridge.mjs). A pet started
// by `cage claude` has no page. This bridge takes the page's place: it speaks
// the same messages as JSON lines on its standard streams and keeps the
// credentials to itself. It never starts the control service.

const (
	companionBridgeRetry = 3 * time.Second
	// How long the last requests, such as the release of an input hold, may
	// take after the pet has gone.
	companionBridgeDrain = 3 * time.Second
	companionBridgeLine  = 1 << 20
)

type companionBridge struct {
	connect func(context.Context) (*desktopclient.Controller, error)

	out sync.Mutex
	enc *json.Encoder

	mu      sync.Mutex
	current *desktopclient.Controller
}

// companionCommand is one request from the pet; see ShellBridge in
// desktop/windows.companion/CompanionProtocol.cs.
type companionCommand struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	SessionID string `json:"session_id"`
	RequestID string `json:"request_id"`
	Text      string `json:"text"`
	State     string `json:"state"`
	Hold      bool   `json:"hold"`
	Owner     string `json:"owner"`
	Seq       int64  `json:"seq"`
}

// CompanionBridge connects a pet without a workbench page to the running
// control service, until its input ends.
func CompanionBridge(ctx context.Context, config string, in io.Reader, out io.Writer) error {
	b := &companionBridge{enc: json.NewEncoder(out), connect: func(ctx context.Context) (*desktopclient.Controller, error) {
		return connectHostCage(ctx, config, false)
	}}
	return b.run(ctx, in)
}

func (b *companionBridge) run(ctx context.Context, in io.Reader) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	b.write(map[string]any{"operation": "ready"})
	ended := make(chan error, 1)
	go func() {
		ended <- b.commands(ctx, in)
		cancel()
	}()
	for ctx.Err() == nil {
		_ = b.follow(ctx)
		if ctx.Err() != nil {
			break
		}
		b.write(map[string]any{"operation": "connection", "connected": false})
		select {
		case <-ctx.Done():
		case <-time.After(companionBridgeRetry):
		}
	}
	select {
	case err := <-ended:
		return err
	default:
		return ctx.Err()
	}
}

func (b *companionBridge) write(message any) {
	b.out.Lock()
	defer b.out.Unlock()
	_ = b.enc.Encode(message) // a pet that is gone also ends the input
}

func (b *companionBridge) controller() *desktopclient.Controller {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.current
}

func (b *companionBridge) use(c *desktopclient.Controller) {
	b.mu.Lock()
	b.current = c
	b.mu.Unlock()
}

// follow forwards the event stream of one connection until it ends.
func (b *companionBridge) follow(ctx context.Context) error {
	c, err := b.connect(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Origin+"/api/companion/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set(desktopclient.ConnectionHeader, c.ConnectionID)
	stream := *c.HTTP
	stream.Timeout = 0 // the stream stays open; its context ends it
	res, err := stream.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("companion events: HTTP %d", res.StatusCode)
	}
	b.use(c)
	defer b.use(nil)
	b.write(map[string]any{"operation": "connection", "connected": true})
	lines := bufio.NewScanner(res.Body)
	lines.Buffer(nil, companionBridgeLine)
	for lines.Scan() {
		data, found := strings.CutPrefix(lines.Text(), "data: ")
		if found && json.Valid([]byte(data)) {
			b.write(map[string]any{"operation": "event", "event": json.RawMessage(data)})
		}
	}
	return lines.Err()
}

// commands runs the pet's requests until its input ends. Each has its own
// goroutine: an input hold must not wait for a note on its way.
func (b *companionBridge) commands(ctx context.Context, in io.Reader) error {
	var running sync.WaitGroup
	lines := bufio.NewScanner(in)
	lines.Buffer(nil, companionBridgeLine)
	for lines.Scan() {
		var command companionCommand
		if json.Unmarshal(lines.Bytes(), &command) != nil || command.ID == "" {
			continue
		}
		running.Add(1)
		go func() {
			defer running.Done()
			result, err := b.perform(ctx, command)
			reply := map[string]any{"operation": "reply", "id": command.ID, "result": result}
			if err != nil {
				delete(reply, "result")
				reply["error"] = err.Error()
			}
			b.write(reply)
		}()
	}
	done := make(chan struct{})
	go func() { running.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(companionBridgeDrain):
	}
	return lines.Err()
}

var errCompanionOffline = errors.New("正在连接 Cage")

func (b *companionBridge) perform(ctx context.Context, command companionCommand) (any, error) {
	switch command.Type {
	case "send":
		return b.send(ctx, command), nil
	case "control":
		return b.control(ctx, map[string]any{"state": command.State})
	case "hold":
		return b.control(ctx, map[string]any{"hold": command.Hold, "owner": command.Owner, "seq": command.Seq})
	case "open":
		return map[string]bool{"ok": true}, nil // the pet itself opens the Cage window
	}
	return nil, errors.New("unknown companion command")
}

type companionBridgeDelivery struct {
	companionDelivery
	Page float64 `json:"page_ms"`
}

func (b *companionBridge) send(ctx context.Context, command companionCommand) (answer companionBridgeDelivery) {
	started := time.Now()
	defer func() { answer.Page = milliseconds(started) }()
	// The session drops a repeated request id, so the pet may send an
	// unavailable note again.
	answer.Outcome = "unavailable"
	c := b.controller()
	if c == nil {
		answer.Detail = errCompanionOffline.Error()
		return
	}
	var delivery companionDelivery
	code, reason, err := c.CallReason(ctx, http.MethodPost, "/api/companion/messages",
		map[string]string{"session_id": command.SessionID, "request_id": command.RequestID, "text": command.Text}, &delivery)
	switch {
	case err != nil:
		answer.Detail = err.Error()
	case code == http.StatusOK:
		answer.companionDelivery = delivery
	default:
		answer.Detail = reason
		// Refused as it is: sending it again would not help.
		if code == http.StatusBadRequest || code == http.StatusForbidden || code == http.StatusRequestEntityTooLarge {
			answer.Outcome = "failed"
		}
	}
	return
}

func (b *companionBridge) control(ctx context.Context, input any) (any, error) {
	c := b.controller()
	if c == nil {
		return nil, errCompanionOffline
	}
	var event companionEvent
	if err := cliCall(ctx, c, http.MethodPost, "/api/companion/desktop-control", input, &event); err != nil {
		return nil, err
	}
	return event, nil
}
