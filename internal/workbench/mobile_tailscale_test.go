package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktopclient"
	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
	"github.com/Lee-xeo/Claude-Cage/internal/remotelink"
)

// fakeTailnet stands in for the computer's Tailscale app and its network.
type fakeTailnet struct {
	mu      sync.Mutex
	status  string
	whois   string
	remote  string
	guest   bool
	missing bool
	address chan string
	asked   []string
}

type tailnetListener struct {
	net.Listener
	f *fakeTailnet
}

type tailnetConn struct {
	net.Conn
	remote net.Addr
}

func (c tailnetConn) RemoteAddr() net.Addr { return c.remote }

func (l tailnetListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.f.mu.Lock()
	defer l.f.mu.Unlock()
	return tailnetConn{conn, net.TCPAddrFromAddrPort(netip.MustParseAddrPort(l.f.remote))}, nil
}

const tailnetSelf = `{"BackendState":"Running","Self":{"HostName":"PC","DNSName":"pc.tail1.ts.net.","UserID":7,"TailscaleIPs":["100.64.0.1"]}}`

func tailnetPeer(id string, user, sharer int, system, tags string) string {
	return fmt.Sprintf(`{"Node":{"StableID":%q,"Name":"phone.tail1.ts.net.","ComputedName":"phone","User":%d,"Sharer":%d,"Tags":%s,"Hostinfo":{"OS":%q}},"UserProfile":{"ID":%d,"LoginName":"private@example.com"}}`, id, user, sharer, tags, system, user)
}

func (f *fakeTailnet) attach(s *Server) {
	d := &s.phones.direct
	d.run = func(_ context.Context, args ...string) ([]byte, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.asked = append(f.asked, strings.Join(args, " "))
		if f.missing {
			return nil, errNoTailscale
		}
		if args[0] == "whois" {
			if f.whois == "" {
				return nil, errors.New("peer not found")
			}
			return []byte(f.whois), nil
		}
		return []byte(f.status), nil
	}
	d.interfaces = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("100.64.0.1")} }
	d.guestNode = func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.guest }
	d.listen = func(address netip.Addr) (net.Listener, error) {
		if address.String() != "100.64.0.1" {
			return nil, errors.New("unexpected address")
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		f.address <- listener.Addr().String()
		return tailnetListener{listener, f}, nil
	}
}

func (f *fakeTailnet) set(change func()) { f.mu.Lock(); defer f.mu.Unlock(); change() }

func TestPhoneOfTheSameTailscaleAccountNeedsNoCode(t *testing.T) {
	s, _ := grantedToolUpdateServer(t)
	resumeRememberedPhoneHost(t, s)
	serve := func(s *Server) {
		server := httptest.NewUnstartedServer(s.handler())
		s.origin = "http://" + server.Listener.Addr().String()
		server.Start()
		t.Cleanup(server.Close)
		t.Cleanup(s.stopPhone)
	}
	serve(s)
	fake := &fakeTailnet{status: tailnetSelf, remote: "100.64.0.9:40000", whois: tailnetPeer("node-phone", 7, 0, "android", "null"), address: make(chan string, 8)}
	fake.attach(s)
	manage := func(s *Server, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, s.origin+"/api/mobile-pair"+path, strings.NewReader(body))
		r.Header.Set("Origin", s.origin)
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.session})
		r.AddCookie(&http.Cookie{Name: s.cookieName() + "-desktop", Value: desktopclient.TrustedViewProof(s.token)})
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		return w
	}
	type view struct {
		Devices []struct {
			ID        string
			Tailscale bool
			Device    *mobilelink.DeviceInfo
		}
		Tailscale struct {
			Enabled bool
			State   string
			Name    string
			Waiting []struct {
				ID      string
				Removed bool
			}
		}
	}
	state := func(s *Server) (v view) {
		t.Helper()
		w := manage(s, "GET", "", "{}")
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatalf("status: %d %s", w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), "private@example.com") || strings.Contains(w.Body.String(), "sha256:") {
			t.Fatal("status exposes the account or a device key")
		}
		return v
	}
	for _, path := range []string{"/tailscale", "/tailscale/allow"} {
		for name, change := range map[string]func(*http.Request){
			"agent": func(r *http.Request) { r.Header.Set(desktopclient.JobInitiatorHeader, desktopclient.JobInitiatorAgent) },
			"browser": func(r *http.Request) {
				r.Header.Del("Cookie")
				r.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.session})
			},
		} {
			r := httptest.NewRequest("POST", s.origin+"/api/mobile-pair"+path, strings.NewReader(`{"enabled":true,"id":"x"}`))
			r.Header.Set("Origin", s.origin)
			r.Header.Set("Content-Type", "application/json")
			r.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.session})
			r.AddCookie(&http.Cookie{Name: s.cookieName() + "-desktop", Value: desktopclient.TrustedViewProof(s.token)})
			change(r)
			w := httptest.NewRecorder()
			s.handler().ServeHTTP(w, r)
			if w.Code != http.StatusForbidden && w.Code != http.StatusLocked {
				t.Fatalf("%s may change %s: %d", name, path, w.Code)
			}
		}
	}
	if v := state(s); v.Tailscale.Enabled || v.Tailscale.State != tailscaleOff {
		t.Fatalf("on without being asked: %+v", v.Tailscale)
	}
	if w := manage(s, "POST", "/tailscale", `{"enabled":true}`); w.Code != 200 {
		t.Fatalf("enable: %d %s", w.Code, w.Body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var address string
	select {
	case address = <-fake.address:
	case <-ctx.Done():
		t.Fatal("not listening")
	}
	newPhone := func() *remotelink.Identity {
		identity, err := remotelink.NewIdentity()
		if err != nil {
			t.Fatal(err)
		}
		return identity
	}
	connect := func(phone *remotelink.Identity, pin string) (*mobilelink.Client, string, error) {
		stream, err := net.Dial("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		client, host, err := mobilelink.ConnectDirectOver(ctx, stream, phone, pin)
		if client != nil {
			t.Cleanup(func() { client.Close() })
		}
		return client, host, err
	}
	read := func(client *mobilelink.Client) int {
		reply, err := client.Do(ctx, "GET", "/api/mobile/cli/projects", nil)
		if err != nil {
			return 0
		}
		return reply.Status
	}

	// Everything that is not one of the user's own phones stays out.
	good := fake.whois
	for name, refusal := range map[string]struct {
		change func()
		want   error
	}{
		"another account":  {func() { fake.whois = tailnetPeer("other", 8, 0, "android", "null") }, mobilelink.ErrDirectAccount},
		"shared device":    {func() { fake.whois = tailnetPeer("other", 7, 9, "android", "null") }, mobilelink.ErrDirectAccount},
		"tagged device":    {func() { fake.whois = tailnetPeer("other", 7, 0, "android", `["tag:server"]`) }, mobilelink.ErrDirectAccount},
		"unknown device":   {func() { fake.whois = "" }, mobilelink.ErrDirectAccount},
		"not a phone":      {func() { fake.whois = tailnetPeer("other", 7, 0, "linux", "null") }, mobilelink.ErrDirectDevice},
		"this computer":    {func() { fake.remote = "100.64.0.1:40000" }, mobilelink.ErrDirectDevice},
		"another network":  {func() { fake.remote = "192.168.1.5:40000" }, mobilelink.ErrDirectAccount},
		"signed out":       {func() { fake.status = `{"BackendState":"NeedsLogin"}` }, mobilelink.ErrDirectBusy},
		"tagged computer":  {func() { fake.status = strings.Replace(tailnetSelf, `"UserID":7`, `"UserID":7,"Tags":["tag:x"]`, 1) }, mobilelink.ErrDirectDevice},
		"broken tailscale": {func() { fake.status = `{` }, mobilelink.ErrDirectBusy},
	} {
		fake.set(refusal.change)
		if _, _, err := connect(newPhone(), ""); !errors.Is(err, refusal.want) {
			t.Fatalf("%s: got %v, want %v", name, err, refusal.want)
		}
		fake.set(func() { fake.whois, fake.status, fake.remote = good, tailnetSelf, "100.64.0.9:40000" })
	}
	if v := state(s); len(v.Devices) != 0 || len(v.Tailscale.Waiting) != 0 {
		t.Fatalf("a refused device was kept: %+v", v)
	}

	phone := newPhone()
	client, hostPin, err := connect(phone, "")
	if err != nil {
		t.Fatal(err)
	}
	if status := read(client); status != 200 {
		t.Fatalf("projects: %d", status)
	}
	v := state(s)
	if len(v.Devices) != 1 || !v.Devices[0].Tailscale || v.Devices[0].Device == nil || v.Devices[0].Device.Model != "phone" || v.Tailscale.Name != "pc.tail1.ts.net" || v.Tailscale.State != tailscaleReady {
		t.Fatalf("connected phone: %+v", v)
	}
	// Reconnecting replaces the earlier connection of the same phone.
	again, samePin, err := connect(phone, hostPin)
	if err != nil || samePin != hostPin || read(again) != 200 {
		t.Fatalf("reconnect: %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); !client.Disconnected() && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if !client.Disconnected() {
		t.Fatal("the earlier connection stayed open")
	}
	if _, _, err := connect(phone, newPhone().Pin); !errors.Is(err, mobilelink.ErrDirectIdentity) {
		t.Fatalf("a different computer key was accepted: %v", err)
	}

	// The computer keeps its key and the phone after a restart.
	s.stopPhone()
	restarted, _ := grantedToolUpdateServer(t)
	restarted.profile, restarted.account = s.profile, s.account
	serve(restarted)
	fake.attach(restarted)
	restarted.restoreTailscale()
	select {
	case address = <-fake.address:
	case <-ctx.Done():
		t.Fatal("not listening after a restart")
	}
	s = restarted
	client, _, err = connect(phone, hostPin)
	if err != nil || read(client) != 200 {
		t.Fatalf("after a restart: %v", err)
	}

	// Removing it ends the connection and lasts, also with a new key.
	v = state(s)
	if len(v.Devices) != 1 {
		t.Fatalf("devices: %+v", v)
	}
	if w := manage(s, "DELETE", "", fmt.Sprintf(`{"id":%q}`, v.Devices[0].ID)); w.Code != 200 {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if status := read(client); status == 200 {
		t.Fatal("a removed phone can still read")
	}
	for _, identity := range []*remotelink.Identity{phone, newPhone()} {
		if _, _, err := connect(identity, ""); !errors.Is(err, mobilelink.ErrDirectRemoved) {
			t.Fatalf("removed phone: %v", err)
		}
	}
	v = state(s)
	if len(v.Tailscale.Waiting) != 1 || !v.Tailscale.Waiting[0].Removed {
		t.Fatalf("removed phone is not listed: %+v", v.Tailscale)
	}
	if w := manage(s, "POST", "/tailscale/allow", fmt.Sprintf(`{"id":%q}`, v.Tailscale.Waiting[0].ID)); w.Code != 200 {
		t.Fatalf("allow: %d %s", w.Code, w.Body)
	}
	if client, _, err = connect(phone, hostPin); err != nil || read(client) != 200 {
		t.Fatalf("allowed phone: %v", err)
	}

	// With a node inside the VM a new phone needs one confirmation here.
	fake.set(func() { fake.guest, fake.whois = true, tailnetPeer("node-second", 7, 0, "iOS", "null") })
	second := newPhone()
	for range 2 {
		if _, _, err := connect(second, ""); !errors.Is(err, mobilelink.ErrDirectConfirm) {
			t.Fatalf("unconfirmed device: %v", err)
		}
	}
	v = state(s)
	if len(v.Devices) != 1 || len(v.Tailscale.Waiting) != 1 || v.Tailscale.Waiting[0].Removed {
		t.Fatalf("waiting device: %+v", v)
	}
	if w := manage(s, "POST", "/tailscale/allow", fmt.Sprintf(`{"id":%q}`, v.Tailscale.Waiting[0].ID)); w.Code != 200 {
		t.Fatalf("allow: %d %s", w.Code, w.Body)
	}
	if _, _, err := connect(second, hostPin); err != nil {
		t.Fatalf("confirmed device: %v", err)
	}

	// Turning it off ends every connection and closes the port.
	if w := manage(s, "POST", "/tailscale", `{"enabled":false}`); w.Code != 200 {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
	if status := read(client); status == 200 {
		t.Fatal("still connected after turning it off")
	}
	if stream, err := net.DialTimeout("tcp", address, time.Second); err == nil {
		stream.Close()
		t.Fatal("the port is still open")
	}
	if info, err := os.Stat(s.tailscaleFile()); err != nil || info.Size() == 0 {
		t.Fatal("phones were forgotten")
	}
}

func TestTailscaleStateSaysWhatIsMissing(t *testing.T) {
	s, _ := grantedToolUpdateServer(t)
	for name, test := range map[string]struct {
		fake *fakeTailnet
		want string
	}{
		"not installed": {&fakeTailnet{missing: true}, tailscaleMissing},
		"signed out":    {&fakeTailnet{status: `{"BackendState":"NeedsLogin"}`}, tailscaleStopped},
		"tagged":        {&fakeTailnet{status: strings.Replace(tailnetSelf, `"UserID":7`, `"UserID":7,"Tags":["tag:x"]`, 1)}, tailscaleTagged},
		"other address": {&fakeTailnet{status: strings.Replace(tailnetSelf, "100.64.0.1", "100.64.0.2", 1)}, tailscaleFailed},
	} {
		test.fake.address = make(chan string, 1)
		test.fake.attach(s)
		state, _, listeners := s.openTailscale(context.Background(), s.phones.direct.interfaces())
		if state != test.want || len(listeners) != 0 {
			t.Errorf("%s: got %s with %d listeners, want %s", name, state, len(listeners), test.want)
		}
	}
}
