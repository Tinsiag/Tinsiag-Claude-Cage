// Package cagemobile exposes the native signing and foreground connection API
// to generated Java and Objective-C code. gomobile's generated module must be
// able to import this public package; the implementation stays internal.
package cagemobile

import (
	"context"
	"encoding/json"
	"net"
	"strconv"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink/nativeclient"
)

func DefaultRelay() string { return mobilelink.OfficialRelay }

type DeviceSigner interface {
	PublicKeyDER() ([]byte, error)
	SignSHA256(digest []byte) ([]byte, error)
}

func Fingerprint(device DeviceSigner) (string, error) { return nativeclient.Fingerprint(device) }

type Client struct{ native *nativeclient.Client }

func Open(relayOrigin, roomID, clientToken, trustedHostPin string, device DeviceSigner) (*Client, error) {
	client, err := nativeclient.Open(relayOrigin, roomID, clientToken, trustedHostPin, device)
	if err != nil {
		return nil, err
	}
	return &Client{native: client}, nil
}

func OpenSaved(relayOrigin, lookupToken, trustedHostPin string, device DeviceSigner) (*Client, error) {
	client, err := nativeclient.OpenSaved(relayOrigin, lookupToken, trustedHostPin, device)
	if err != nil {
		return nil, err
	}
	return &Client{native: client}, nil
}

// OpenTailscale connects to a computer of the same Tailscale account without a
// pairing code. An empty trustedHostPin accepts the computer Tailscale reached;
// HostPin then returns the key to remember. Errors read "tailscale-…".
func OpenTailscale(address, own, trustedHostPin string, device DeviceSigner) (*Client, error) {
	client, err := nativeclient.OpenTailscale(address, own, trustedHostPin, device)
	if err != nil {
		return nil, err
	}
	return &Client{native: client}, nil
}

func (c *Client) HostPin() string { return c.native.HostPin() }

// TailscaleAddress returns the canonical form of a computer's Tailscale name or
// IP address, or an error if it cannot be one.
func TailscaleAddress(value string) (string, error) {
	host, port, err := mobilelink.DirectTarget(value)
	if err != nil {
		return "", err
	}
	if port == strconv.Itoa(mobilelink.DirectPort) {
		return host, nil
	}
	return net.JoinHostPort(host, port), nil
}

func (c *Client) StartUI(directory string) (string, error) { return c.native.StartUI(directory) }
func (c *Client) RenewUI() string                          { return c.native.RenewUI() }
func (c *Client) NetworkChanged()                          { c.native.NetworkChanged() }
func (c *Client) Suspend()                                 { c.native.Suspend() }
func (c *Client) Resume() bool                             { return c.native.Resume() }
func (c *Client) Close() error                             { return c.native.Close() }

// ReportDevice is optional metadata for the desktop pairing card. An older host
// can refuse the operation without preventing the phone from opening its UI.
func (c *Client) ReportDevice(platform, model string) {
	body, _ := json.Marshal(mobilelink.DeviceInfo{Platform: platform, Model: mobilelink.DeviceModel(platform, model)})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = c.native.Do(ctx, "POST", "/api/mobile/device", body)
}

// Decide answers one pending tool request, StopTask ends what a session runs
// now. Both return the computer's HTTP status; 200 means it took effect.
func (c *Client) Decide(sessionID, turnID, approvalID string, allow bool) (int, error) {
	return c.act(sessionID, "approval", map[string]any{"request_id": turnID, "approval_id": approvalID, "allow": allow})
}

func (c *Client) StopTask(sessionID string) (int, error) {
	return c.act(sessionID, "stop", map[string]any{"task": true})
}

func (c *Client) act(sessionID, operation string, input map[string]any) (int, error) {
	body, err := json.Marshal(input)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	reply, err := c.native.Do(ctx, "POST", "/api/mobile/cli/sessions/"+sessionID+"/"+operation, body)
	if err != nil {
		return 0, err
	}
	return reply.Status, nil
}

func Pair(code, relay string, device DeviceSigner) (string, error) {
	pin, err := Fingerprint(device)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	return mobilelink.RedeemPair(ctx, code, relay, pin)
}
