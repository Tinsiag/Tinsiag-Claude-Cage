package mobilelink

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/remotelink"
	"github.com/gorilla/websocket"
)

// DirectPort is where a computer waits for phones of its own Tailscale account.
const DirectPort = 47823

const (
	directPath         = "/v1/direct"
	directDeviceHeader = "X-Cage-Device-Pin"
	directHostHeader   = "X-Cage-Host-Pin"
	directReasonHeader = "X-Cage-Reason"
)

// Reasons a computer gives for refusing a direct connection.
const (
	DirectOtherAccount = "account"
	DirectNotPhone     = "device"
	DirectRemoved      = "removed"
	DirectConfirm      = "confirm"
	DirectLocked       = "locked"
	DirectFull         = "full"
	DirectBusy         = "busy"
)

// Errors of a direct connection. Their text is what the phone app tells apart.
var (
	ErrDirectAddress     = errors.New("tailscale-address")
	ErrDirectOffline     = retryableError{errors.New("tailscale-offline")}
	ErrDirectName        = retryableError{errors.New("tailscale-name")}
	ErrDirectUnreachable = retryableError{errors.New("tailscale-unreachable")}
	ErrDirectAccount     = errors.New("tailscale-account")
	ErrDirectDevice      = errors.New("tailscale-device")
	ErrDirectRemoved     = errors.New("tailscale-removed")
	ErrDirectConfirm     = errors.New("tailscale-confirm")
	ErrDirectLocked      = errors.New("tailscale-locked")
	ErrDirectFull        = errors.New("tailscale-full")
	ErrDirectBusy        = retryableError{errors.New("tailscale-busy")}
	ErrDirectIdentity    = errors.New("tailscale-identity")
)

var tailnetRanges = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
}

// TailnetAddress reports whether an address belongs to Tailscale's ranges.
// Mobile carriers use the same IPv4 range, so this alone proves nothing: the
// phone also checks its VPN and the computer asks Tailscale who is calling.
func TailnetAddress(address netip.Addr) bool {
	address = address.Unmap()
	if !address.IsValid() || address.Zone() != "" {
		return false
	}
	for _, prefix := range tailnetRanges {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

// DirectHost decides who may open a direct connection and serves it.
type DirectHost struct {
	Identity func() (*remotelink.Identity, error)
	// Admit returns "" to accept the device or one of the Direct reasons.
	Admit func(ctx context.Context, remote netip.AddrPort, pin string) string
	// Serve runs one authenticated connection until it ends.
	Serve func(ctx context.Context, pin string, serve func(context.Context, *Workbench) error)
}

// ServeDirect answers on one listener of the computer's own Tailscale address.
func ServeDirect(ctx context.Context, listener net.Listener, host DirectHost) error {
	upgrader := websocket.Upgrader{HandshakeTimeout: 10 * time.Second, CheckOrigin: func(r *http.Request) bool {
		// Only the phone app connects. A web page always sends its origin.
		return r.Header.Get("Origin") == ""
	}}
	pending := make(chan struct{}, 8)
	server := &http.Server{
		ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8 << 10, ErrorLog: log.New(io.Discard, "", 0),
		BaseContext: func(net.Listener) context.Context { return ctx },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			refuse := func(status int, reason string) {
				w.Header().Set(directReasonHeader, reason)
				http.Error(w, reason, status)
			}
			remote, err := netip.ParseAddrPort(r.RemoteAddr)
			if err != nil || r.Method != http.MethodGet || r.URL.Path != directPath || r.URL.RawQuery != "" || r.Header.Get("Origin") != "" {
				http.NotFound(w, r)
				return
			}
			pin := r.Header.Get(directDeviceHeader)
			if !remotelink.ValidPin(pin) {
				http.Error(w, "invalid device", http.StatusBadRequest)
				return
			}
			select {
			case pending <- struct{}{}:
			default:
				refuse(http.StatusServiceUnavailable, DirectBusy)
				return
			}
			waiting := true
			release := func() {
				if waiting {
					waiting = false
					<-pending
				}
			}
			defer release()
			if reason := host.Admit(r.Context(), netip.AddrPortFrom(remote.Addr().Unmap(), remote.Port()), pin); reason != "" {
				status := http.StatusForbidden
				if reason == DirectBusy {
					status = http.StatusServiceUnavailable
				}
				refuse(status, reason)
				return
			}
			identity, err := host.Identity()
			if err != nil {
				refuse(http.StatusServiceUnavailable, DirectBusy)
				return
			}
			ws, err := upgrader.Upgrade(w, r, http.Header{directHostHeader: {identity.Pin}})
			if err != nil {
				return
			}
			conn, err := remotelink.Server(ctx, ws, identity, pin)
			if err != nil {
				return
			}
			defer conn.NetConn().Close()
			release()
			host.Serve(ctx, pin, func(ctx context.Context, b *Workbench) error { return serveConnection(ctx, conn, b) })
		}),
	}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	err := server.Serve(listener)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// DirectTarget turns what the user typed, or an address saved earlier, into the
// host and port to look up. It does not decide whether the host is trusted.
func DirectTarget(value string) (host, port string, err error) {
	value = strings.TrimSuffix(strings.TrimSpace(value), ".")
	if address, parseErr := netip.ParseAddr(strings.Trim(value, "[]")); parseErr == nil {
		if !TailnetAddress(address) {
			return "", "", ErrDirectAddress
		}
		return address.Unmap().String(), strconv.Itoa(DirectPort), nil
	}
	host, port = value, strconv.Itoa(DirectPort)
	if strings.Contains(value, ":") {
		if host, port, err = net.SplitHostPort(value); err != nil {
			return "", "", ErrDirectAddress
		}
		number, convErr := strconv.Atoi(port)
		if convErr != nil || number < 1 || number > 65535 || strconv.Itoa(number) != port {
			return "", "", ErrDirectAddress
		}
		if address, parseErr := netip.ParseAddr(host); parseErr == nil {
			if !TailnetAddress(address) {
				return "", "", ErrDirectAddress
			}
			return address.Unmap().String(), port, nil
		}
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || len(host) > 253 {
		return "", "", ErrDirectAddress
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") ||
			strings.ContainsFunc(label, func(r rune) bool {
				return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-'
			}) {
			return "", "", ErrDirectAddress
		}
	}
	return host, port, nil
}

// DirectRoute picks the computer's address and this phone's own address for a
// connection. own lists the addresses of the phone's active VPN, separated by
// commas. Without one from Tailscale nothing is looked up or sent.
func DirectRoute(ctx context.Context, address, own string, lookup func(context.Context, string) ([]netip.Addr, error)) (target, local netip.AddrPort, err error) {
	host, port, err := DirectTarget(address)
	if err != nil {
		return target, local, err
	}
	var mine []netip.Addr
	for _, value := range strings.Split(own, ",") {
		if candidate, parseErr := netip.ParseAddr(strings.TrimSpace(value)); parseErr == nil && TailnetAddress(candidate) {
			mine = append(mine, candidate.Unmap())
		}
	}
	if len(mine) == 0 {
		return target, local, ErrDirectOffline
	}
	number, _ := strconv.ParseUint(port, 10, 16)
	var found []netip.Addr
	if fixed, parseErr := netip.ParseAddr(host); parseErr == nil {
		found = []netip.Addr{fixed}
	} else if found, err = lookup(ctx, host); err != nil {
		return target, local, ErrDirectName
	}
	for _, candidate := range found {
		candidate = candidate.Unmap()
		if !TailnetAddress(candidate) {
			continue
		}
		for _, source := range mine {
			if source.Is4() == candidate.Is4() {
				return netip.AddrPortFrom(candidate, uint16(number)), netip.AddrPortFrom(source, 0), nil
			}
		}
	}
	return target, local, ErrDirectName
}

// ConnectDirect opens a connection inside the tailnet. local is this phone's
// own Tailscale address, so nothing leaves through another network. Without
// expectedPin the computer is accepted as Tailscale delivered it and its pin is
// returned for later connections.
func ConnectDirect(ctx context.Context, target, local netip.AddrPort, identity *remotelink.Identity, expectedPin string) (*Client, string, error) {
	if !TailnetAddress(target.Addr()) || !TailnetAddress(local.Addr()) || identity == nil {
		return nil, "", ErrDirectAddress
	}
	dialer := net.Dialer{Timeout: 10 * time.Second, LocalAddr: net.TCPAddrFromAddrPort(local)}
	conn, err := dialer.DialContext(ctx, "tcp", target.String())
	if err != nil {
		return nil, "", ErrDirectUnreachable
	}
	return ConnectDirectOver(ctx, conn, identity, expectedPin)
}

// ConnectDirectOver introduces this phone on an open connection and takes
// ownership of it.
func ConnectDirectOver(ctx context.Context, stream net.Conn, identity *remotelink.Identity, expectedPin string) (*Client, string, error) {
	ws, reply, err := (&websocket.Dialer{
		HandshakeTimeout: 12 * time.Second,
		NetDialContext:   func(context.Context, string, string) (net.Conn, error) { return stream, nil },
	}).DialContext(ctx, (&url.URL{Scheme: "ws", Host: stream.RemoteAddr().String(), Path: directPath}).String(), http.Header{directDeviceHeader: {identity.Pin}})
	if err != nil {
		_ = stream.Close()
		if reply == nil {
			return nil, "", ErrDirectUnreachable
		}
		defer reply.Body.Close()
		switch reply.Header.Get(directReasonHeader) {
		case DirectOtherAccount:
			return nil, "", ErrDirectAccount
		case DirectNotPhone:
			return nil, "", ErrDirectDevice
		case DirectRemoved:
			return nil, "", ErrDirectRemoved
		case DirectConfirm:
			return nil, "", ErrDirectConfirm
		case DirectLocked:
			return nil, "", ErrDirectLocked
		case DirectFull:
			return nil, "", ErrDirectFull
		case DirectBusy:
			return nil, "", ErrDirectBusy
		}
		return nil, "", ErrDirectUnreachable
	}
	pin := reply.Header.Get(directHostHeader)
	if !remotelink.ValidPin(pin) || expectedPin != "" && pin != expectedPin {
		_ = ws.Close()
		return nil, "", ErrDirectIdentity
	}
	conn, err := remotelink.Client(ctx, ws, identity, pin)
	if err != nil {
		return nil, "", ErrDirectIdentity
	}
	client, err := newClient(conn)
	return client, pin, err
}
