package mobilelink

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/remotelink"
)

func TestDirectTargetAcceptsOnlyTailnetNames(t *testing.T) {
	for input, want := range map[string]string{
		"my-pc":                        "my-pc 47823",
		" My-PC.tail1234.ts.net. ":     "my-pc.tail1234.ts.net 47823",
		"100.101.102.103":              "100.101.102.103 47823",
		"100.101.102.103:5000":         "100.101.102.103 5000",
		"fd7a:115c:a1e0::1234":         "fd7a:115c:a1e0::1234 47823",
		"[fd7a:115c:a1e0::1234]:47823": "fd7a:115c:a1e0::1234 47823",
		"my-pc.tail1234.ts.net:47823":  "my-pc.tail1234.ts.net 47823",
		"":                             "",
		"192.168.1.2":                  "",
		"100.128.0.1":                  "",
		"8.8.8.8:47823":                "",
		"::1":                          "",
		"https://my-pc":                "",
		"my pc":                        "",
		"user@my-pc":                   "",
		"my-pc/path":                   "",
		"my-pc:0":                      "",
		"my-pc:70000":                  "",
		"-pc":                          "",
		"a..b":                         "",
	} {
		host, port, err := DirectTarget(input)
		got := ""
		if err == nil {
			got = host + " " + port
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", input, got, want)
		}
	}
}

func TestDirectRouteNeedsTailscaleOnThisPhone(t *testing.T) {
	names := map[string][]netip.Addr{
		"my-pc":   {netip.MustParseAddr("192.168.1.2"), netip.MustParseAddr("fd7a:115c:a1e0::1"), netip.MustParseAddr("100.64.0.1")},
		"outside": {netip.MustParseAddr("203.0.113.5")},
	}
	for _, test := range []struct {
		address, own, want string
		err                error
	}{
		{"my-pc", "10.0.0.2,100.64.0.9", "100.64.0.1:47823 100.64.0.9:0", nil},
		{"my-pc", "fd7a:115c:a1e0::9", "[fd7a:115c:a1e0::1]:47823 [fd7a:115c:a1e0::9]:0", nil},
		{"100.64.0.1", "100.64.0.9", "100.64.0.1:47823 100.64.0.9:0", nil},
		{"my-pc", "10.0.0.2", "", ErrDirectOffline},
		{"my-pc", "", "", ErrDirectOffline},
		{"outside", "100.64.0.9", "", ErrDirectName},
		{"nobody", "100.64.0.9", "", ErrDirectName},
		{"192.168.1.2", "100.64.0.9", "", ErrDirectAddress},
	} {
		target, local, err := DirectRoute(context.Background(), test.address, test.own, func(_ context.Context, name string) ([]netip.Addr, error) {
			if test.err == ErrDirectOffline {
				t.Fatal("looked up a name without Tailscale")
			}
			if found := names[name]; found != nil {
				return found, nil
			}
			return nil, errors.New("no such host")
		})
		got := ""
		if err == nil {
			got = target.String() + " " + local.String()
		}
		if got != test.want || !errors.Is(err, test.err) {
			t.Errorf("%s from %q: got %q, %v", test.address, test.own, got, err)
		}
	}
}

func TestConnectDirectStaysInsideTheTailnet(t *testing.T) {
	identity, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	inside, outside := netip.MustParseAddrPort("100.64.0.1:47823"), netip.MustParseAddrPort("192.168.1.2:47823")
	for _, pair := range [][2]netip.AddrPort{{outside, inside}, {inside, outside}, {inside, {}}, {{}, inside}} {
		if _, _, err := ConnectDirect(context.Background(), pair[0], pair[1], identity, ""); !errors.Is(err, ErrDirectAddress) {
			t.Fatalf("%v from %v: %v", pair[0], pair[1], err)
		}
	}
}

// lostConn drops everything in both directions once the network is gone.
type lostConn struct {
	net.Conn
	gone atomic.Bool
}

func (c *lostConn) Read(p []byte) (int, error) {
	for {
		if n, err := c.Conn.Read(p); err != nil || !c.gone.Load() {
			return n, err
		}
	}
}

func (c *lostConn) Write(p []byte) (int, error) {
	if c.gone.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

func TestComputerLetsASilentPhoneGo(t *testing.T) {
	identity, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		near, far := net.Pipe()
		host := tls.Server(near, &tls.Config{Certificates: []tls.Certificate{identity.Certificate}, NextProtos: []string{"h2"}})
		network := &lostConn{Conn: far}
		phone := tls.Client(network, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h2"}})
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			if err := host.HandshakeContext(t.Context()); err != nil {
				t.Error(err)
				return
			}
			_ = serveConnection(t.Context(), host, &Workbench{})
		}()
		if err := phone.HandshakeContext(t.Context()); err != nil {
			t.Fatal(err)
		}
		client, err := newClient(phone)
		if err != nil {
			t.Fatal(err)
		}
		// A phone that only waits still answers.
		time.Sleep(2 * time.Minute)
		if client.Alive(t.Context()) != nil || client.Disconnected() {
			t.Fatal("a quiet phone was disconnected")
		}
		// From here on nothing reaches the computer.
		start := time.Now()
		network.gone.Store(true)
		<-ended
		if waited := time.Since(start); waited > phoneSilence+phoneAnswer+time.Second {
			t.Fatal("the room stayed taken for", waited)
		}
		_ = client.Close()
	})
}
