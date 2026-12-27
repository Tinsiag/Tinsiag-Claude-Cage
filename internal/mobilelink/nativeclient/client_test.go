package nativeclient

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
	"github.com/Lee-xeo/Claude-Cage/internal/remotelink"
)

func TestResumeRebindsReclaimedLoopbackListener(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mobile.html"), []byte("<!doctype html><html>ok</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Client{}
	launchURL, err := c.StartUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	base := strings.SplitN(launchURL, "/link-bootstrap", 2)[0]
	resp, err := http.Get(base + "/link-bootstrap")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 before reclaim, got %d", resp.StatusCode)
	}

	// Simulate iOS reclaiming the listening socket while the app is suspended.
	c.mu.Lock()
	oldListener := c.listener
	c.mu.Unlock()
	if err := oldListener.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		cleared := c.listener == nil
		c.mu.Unlock()
		if cleared {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if !c.Resume() {
		t.Fatal("Resume failed to rebind reclaimed loopback listener")
	}

	resp, err = http.Get(base + "/link-bootstrap")
	if err != nil {
		t.Fatalf("loopback request failed after Resume: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after Resume, got %d", resp.StatusCode)
	}
}

func TestNativeUIRecoversLostCookieWithOneUseEntry(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mobile.html"), []byte("workspace"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Client{recoverLink: func(context.Context) (*mobilelink.Client, error) {
		return nil, net.ErrClosed // The remote computer is offline, the local UI must still work.
	}}
	defer c.Close()
	initial, err := c.StartUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	origin, _, _ := strings.Cut(initial, "/link-bootstrap#")
	request := func(req *http.Request, want int) []*http.Cookie {
		t.Helper()
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s returned %d, want %d", req.URL.Path, res.StatusCode, want)
		}
		return res.Cookies()
	}
	exchange := func(entry string, want int) *http.Cookie {
		t.Helper()
		u, err := url.Parse(entry)
		if err != nil || u.Fragment == "" || entry != origin+"/link-bootstrap#"+u.Fragment {
			t.Fatal("entry must keep the original loopback origin and a private fragment")
		}
		req, _ := http.NewRequest(http.MethodPost, origin+"/link-session", strings.NewReader(`{"token":"`+u.Fragment+`"}`))
		req.Header.Set("Origin", origin)
		cookies := request(req, want)
		if want == http.StatusNoContent {
			if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
				t.Fatal("missing private local session")
			}
			return cookies[0]
		}
		if len(cookies) != 0 {
			t.Fatal("invalid entry received a cookie")
		}
		return nil
	}
	load := func(cookie *http.Cookie, want int) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, origin+"/mobile.html", nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		request(req, want)
	}
	load(exchange(initial, http.StatusNoContent), http.StatusOK)
	c.Suspend()
	if c.RenewUI() != "" {
		t.Fatal("suspended client issued a new entry")
	}
	if !c.Resume() {
		t.Fatal("could not resume local listener")
	}
	load(nil, http.StatusUnauthorized)
	exchange(initial, http.StatusUnauthorized)
	stale, fresh := c.RenewUI(), c.RenewUI()
	exchange(stale, http.StatusUnauthorized)
	load(exchange(fresh, http.StatusNoContent), http.StatusOK)
	exchange(fresh, http.StatusUnauthorized)
	load(nil, http.StatusUnauthorized)
	c.Close()
	if c.RenewUI() != "" {
		t.Fatal("closed client issued a new entry")
	}
}

func TestSuspendBlocksRecoveryAndCancelsInFlightDial(t *testing.T) {
	lifetime, cancel := context.WithCancel(context.Background())
	defer cancel()

	dialStarted := make(chan struct{}, 1)
	dialCanceled := make(chan struct{}, 1)
	var dials atomic.Int32

	c := &Client{
		lifetime: lifetime,
		cancel:   cancel,
		recoverLink: func(ctx context.Context) (*mobilelink.Client, error) {
			n := dials.Add(1)
			if n == 1 {
				dialStarted <- struct{}{}
				<-ctx.Done()
				dialCanceled <- struct{}{}
				return nil, ctx.Err()
			}
			dialStarted <- struct{}{}
			return nil, errors.New("dial attempted after resume")
		},
	}

	errCh := make(chan error, 1)
	go func() {
		_, err := c.Do(context.Background(), http.MethodGet, "/api/mobile/cli/projects", nil)
		errCh <- err
	}()

	select {
	case <-dialStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight recovery did not start")
	}

	c.Suspend()

	select {
	case <-dialCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("Suspend did not cancel in-flight recovery")
	}
	if err := <-errCh; err == nil {
		t.Fatal("expected in-flight recovery to fail after Suspend")
	}

	// While suspended, new reads must fail immediately without calling recoverLink.
	if _, err := c.Do(context.Background(), http.MethodGet, "/api/mobile/cli/projects", nil); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("expected net.ErrClosed while suspended, got %v", err)
	}
	if got := dials.Load(); got != 1 {
		t.Fatalf("expected no recovery dial while suspended, got %d dials", got)
	}

	// Resume clears suspension and permits recovery again.
	if !c.Resume() {
		t.Fatal("Resume returned false with no UI listener")
	}
	select {
	case <-dialStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("Resume did not re-enable recovery")
	}
}

func TestResumeDoesNotWaitForSuspendedRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		var dials atomic.Int32
		c := &Client{recoverLink: func(ctx context.Context) (*mobilelink.Client, error) {
			if dials.Add(1) == 1 {
				<-ctx.Done()
				// The cancelled transport can still be unwinding when iOS resumes.
				<-release
				return nil, ctx.Err()
			}
			return nil, errors.New("relay offline")
		}}
		defer c.Close()
		go c.Do(context.Background(), http.MethodGet, "/api/mobile/cli/projects", nil)
		synctest.Wait()
		c.Suspend()
		time.Sleep(12 * time.Hour)
		start := time.Now()
		ok := c.Resume()
		synctest.Wait()
		if !ok || dials.Load() != 2 || time.Since(start) > time.Second {
			t.Fatalf("foreground failed to start a fresh lookup after %s, attempts=%d", time.Since(start), dials.Load())
		}
	})
}

func TestSlowComputerDoesNotBlockForegroundOrNextSuspend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var slowLookups, activeLookups atomic.Int32
		var canceled atomic.Bool
		slow := &Client{recoverLink: func(ctx context.Context) (*mobilelink.Client, error) {
			slowLookups.Add(1)
			<-ctx.Done()
			canceled.Store(true)
			return nil, ctx.Err()
		}}
		active := &Client{recoverLink: func(ctx context.Context) (*mobilelink.Client, error) {
			activeLookups.Add(1)
			return nil, errors.New("test lookup")
		}}
		// Both native shells restore their computers on a single serial queue.
		for _, c := range []*Client{slow, active} {
			c.Suspend()
			defer c.Close()
			defer c.Suspend()
		}
		start := time.Now()
		for _, c := range []*Client{slow, active} {
			if !c.Resume() {
				t.Fatal("local workspace was discarded")
			}
		}
		go slow.Do(t.Context(), http.MethodGet, "/api/mobile/cli/projects", nil)
		synctest.Wait()
		if elapsed := time.Since(start); elapsed > time.Second || activeLookups.Load() != 1 || slowLookups.Load() != 1 {
			t.Fatalf("foreground took %v, selected lookups=%d slow lookups=%d", elapsed, activeLookups.Load(), slowLookups.Load())
		}
		slow.Suspend()
		synctest.Wait()
		if !canceled.Load() {
			t.Fatal("backgrounding left the slow lookup running")
		}
	})
}

// silentConn is a connection whose network went away without a word.
type silentConn struct {
	net.Conn
	silent chan struct{}
	closed chan struct{}
}

func (c *silentConn) gone() bool {
	select {
	case <-c.silent:
		return true
	default:
		return false
	}
}

func (c *silentConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if c.gone() {
		<-c.closed
		return 0, net.ErrClosed
	}
	return n, err
}

func (c *silentConn) Write(p []byte) (int, error) {
	if c.gone() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

func (c *silentConn) Close() error {
	close(c.closed)
	return c.Conn.Close()
}

func TestNetworkChangeReplacesASilentLink(t *testing.T) {
	reads := make(chan struct{}, 4)
	var held atomic.Bool
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session" {
			http.SetCookie(w, &http.Cookie{Name: "cage_session_" + r.Host[strings.LastIndex(r.Host, ":")+1:], Value: "test"})
			return
		}
		reads <- struct{}{}
		if held.CompareAndSwap(false, true) {
			<-r.Context().Done() // A read that waits for a change.
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer control.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	backend, err := mobilelink.OpenWorkbench(ctx, control.URL, strings.Repeat("t", 40))
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	host, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	phone, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = mobilelink.ServeDirect(ctx, listener, mobilelink.DirectHost{
			Identity: func() (*remotelink.Identity, error) { return host, nil },
			Admit:    func(context.Context, netip.AddrPort, string) string { return "" },
			Serve: func(ctx context.Context, _ string, serve func(context.Context, *mobilelink.Workbench) error) {
				_ = serve(ctx, backend)
			},
		})
	}()
	var last *silentConn
	var links atomic.Int32
	c := &Client{lifetime: ctx, cancel: cancel, recoverLink: func(ctx context.Context) (*mobilelink.Client, error) {
		conn, err := net.Dial("tcp", listener.Addr().String())
		if err != nil {
			return nil, err
		}
		last = &silentConn{Conn: conn, silent: make(chan struct{}), closed: make(chan struct{})}
		links.Add(1)
		link, _, err := mobilelink.ConnectDirectOver(ctx, last, phone, host.Pin)
		return link, err
	}}
	defer c.Close()
	answer := make(chan error, 1)
	go func() {
		reply, err := c.Do(ctx, http.MethodGet, "/api/mobile/cli/projects", nil)
		if err == nil && reply.Status != http.StatusOK {
			err = errors.New(http.StatusText(reply.Status))
		}
		answer <- err
	}()
	<-reads
	c.NetworkChanged() // The link works: keep it.
	if links.Load() != 1 {
		t.Fatal("a working link was replaced")
	}
	close(last.silent)
	start := time.Now()
	c.NetworkChanged()
	select {
	case err := <-answer:
		if err != nil || links.Load() != 2 {
			t.Fatal(err, links.Load())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the waiting read did not move to a new link")
	}
	if waited := time.Since(start); waited > 2*networkCheck {
		t.Fatal("too slow", waited)
	}
}

func TestNetworkChangeRestartsAnAttemptUnderWay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var dials atomic.Int32
		offline := errors.New("relay offline")
		c := &Client{recoverLink: func(ctx context.Context) (*mobilelink.Client, error) {
			if dials.Add(1) == 1 {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return nil, offline
		}}
		defer c.Close()
		answer := make(chan error, 1)
		go func() {
			_, err := c.Do(context.Background(), http.MethodGet, "/api/mobile/cli/projects", nil)
			answer <- err
		}()
		synctest.Wait()
		c.NetworkChanged()
		if err := <-answer; !errors.Is(err, offline) || dials.Load() != 2 {
			t.Fatal(err, dials.Load())
		}
	})
}
