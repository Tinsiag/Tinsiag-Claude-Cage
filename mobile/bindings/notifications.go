package cagemobile

import (
	"context"
	"net/http"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
)

// A separate handle for every monitoring period prevents stopping an old
// worker from cancelling its replacement or the foreground WebView.
type Notifications struct {
	ctx    context.Context
	cancel context.CancelFunc
	client *Client
	cursor mobilelink.NotificationCursor
}

type NotificationListener interface {
	OnTask(kind, sessionID, status string)
}

func (c *Client) Notifications() *Notifications {
	ctx, cancel := context.WithCancel(context.Background())
	return &Notifications{ctx: ctx, cancel: cancel, client: c}
}

// Poll is called serially on one background worker. Close may run concurrently.
func (n *Notifications) Poll(listener NotificationListener) (int, error) {
	ctx, cancel := context.WithTimeout(n.ctx, 35*time.Second)
	defer cancel()
	reply, err := n.client.native.Do(ctx, http.MethodGet, n.cursor.Path(), nil)
	if err != nil {
		return 0, err
	}
	events, err := n.cursor.Read(reply)
	if err != nil {
		return 0, err
	}
	for _, ev := range events {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		listener.OnTask(ev.Kind, ev.SessionID, ev.Status)
	}
	return reply.Status, nil
}

func (n *Notifications) Close() { n.cancel() }
