package cage

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/miekg/dns"
)

// Accept the tunnel but never answer its ClientHello. Only EOF at the proxy
// proves the caller has actually released the slot.
func stallTunnel(w http.ResponseWriter, closed chan struct{}) {
	c, b, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
	if _, err = io.Copy(io.Discard, b); err == nil {
		close(closed)
	}
}

func TestExitProbeFallbackReleasesUnfinishedHandshake(t *testing.T) {
	closed := make(chan struct{})
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			stallTunnel(w, closed)
			return
		}
		_, _ = io.WriteString(w, "8.8.8.8")
	}))
	defer p.Close()
	u, _ := url.Parse(p.URL)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u), DisableKeepAlives: true}, Timeout: exitProbeRequestTimeout}
	services := []exitProbeService{{endpoint: "https://primary.example/"}, {endpoint: "http://fallback.example/"}}
	ip, err := probeExitIPServices(t.Context(), client, services, 100*time.Millisecond, "")
	client.CloseIdleConnections()
	if err != nil || ip != "8.8.8.8" {
		t.Fatalf("fallback: %q, %v", ip, err)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("successful fallback left the first proxy tunnel open")
	}
}

func TestDNSColdBurstReleasesUnfinishedHandshake(t *testing.T) {
	resolver := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		q := new(dns.Msg)
		if q.Unpack(data) != nil || r.ProtoMajor != 2 {
			t.Error("invalid HTTP/2 DNS request")
			return
		}
		reply, _ := new(dns.Msg).SetReply(q).Pack()
		_, _ = w.Write(reply)
	}))
	resolver.EnableHTTP2 = true
	resolver.StartTLS()
	defer resolver.Close()
	healthy, _ := testProxy(t)
	var attempts atomic.Int32
	closed := make(chan struct{})
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			stallTunnel(w, closed)
			return
		}
		time.Sleep(100 * time.Millisecond)
		healthy.Config.Handler.ServeHTTP(w, r)
	}))
	defer p.Close()
	cfg := DefaultConfig()
	cfg.ProxyURL = p.URL
	cfg.DNSURL = resolver.URL
	e, err := NewEgress(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.client.CloseIdleConnections()
	e.client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: resolver.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}
	const count = 128
	results := make(chan error, count)
	for range count {
		go func() {
			_, err := e.ExchangeDNS(t.Context(), new(dns.Msg).SetQuestion("lookup.example.", dns.TypeA))
			results <- err
		}()
	}
	for range count {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if n := attempts.Load(); n > 2 {
		t.Errorf("%d successful HTTP/2 lookups opened %d proxy tunnels", count, n)
	}
	select {
	case <-closed:
	case <-time.After(dnsAttemptTimeout + time.Second):
		t.Fatal("unused TLS handshake outlived the DNS budget")
	}
}

func TestProxyRejectionStopsExitAndDNSRetries(t *testing.T) {
	for _, status := range []int{407, 429} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var hits atomic.Int32
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits.Add(1); w.WriteHeader(status) }))
			defer p.Close()
			cfg := DefaultConfig()
			cfg.ProxyURL = p.URL
			if _, err := ProbeExitIP(t.Context(), cfg); err == nil || hits.Load() != 1 {
				t.Errorf("exit probe: attempts=%d err=%v", hits.Load(), err)
			}
			hits.Store(0)
			cfg.DNS = NewDNSOptions([]string{"https://backup.example/dns-query"}, nil, false)
			if err := CheckSetupDNSTransport(t.Context(), cfg); err == nil || hits.Load() != 1 {
				t.Errorf("DNS: attempts=%d err=%v", hits.Load(), err)
			}
		})
	}
}

func TestSelectedProxyDenialDoesNotFanOutOrAffectAnotherRoute(t *testing.T) {
	for _, tc := range []struct{ group, reason, want string }{
		{"CAGE", "HTTP need auth", "node.handshake.rejected"},
		{"CAGE", "can not connect remote err code: 429", "node.handshake.rate-limit"},
		{"CAGE", "SOCKS need auth", "node.handshake.rejected"},
		{"CAGE", "rejected username/password", "node.handshake.rejected"},
		{"other", "HTTP need auth", ""},
		{"CAGE", "EOF", ""},
	} {
		t.Run(tc.group+"/"+tc.reason, func(t *testing.T) {
			store := useDiagnosticStore(t)
			log := managedproxy.CoreLogStream(store, t.TempDir(), "warn")
			defer log.Close()
			var hits atomic.Int32
			fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits.Add(1); _, _ = io.WriteString(w, "8.8.8.8") }))
			defer fallback.Close()
			// Fail the TLS handshake through the proxy after it logs the real upstream rejection.
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, b, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(3 * time.Second))
				_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
				_, _ = b.ReadByte()
				_, _ = io.WriteString(log, "[TCP] dial "+tc.group+" (match InUser/cage) 127.0.0.1:55555 --> ipv4.icanhazip.com:443 error: 203.0.113.1:80 connect error: "+tc.reason+"\n")
				if tc.reason == "HTTP need auth" {
					time.Sleep(500 * time.Millisecond)
				}
			}))
			defer proxy.Close()
			u, _ := url.Parse(proxy.URL)
			client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: func(r *http.Request) (*url.URL, error) {
				if r.URL.Scheme == "https" {
					return u, nil
				}
				return nil, nil
			}}}
			defer client.CloseIdleConnections()
			services := []exitProbeService{exitProbeServices[0], {endpoint: fallback.URL}}
			ip, err := probeExitIPServices(context.WithValue(t.Context(), selectedRouteProbe{}, true), client, services, 250*time.Millisecond, "")
			if tc.want != "" {
				if usererror.Code(err) != tc.want || hits.Load() != 0 {
					t.Fatalf("attempts after denial=%d, err=%v", hits.Load(), err)
				}
			} else if ip != "8.8.8.8" || err != nil {
				t.Fatalf("lost working fallback: ip=%s err=%v", ip, err)
			}
		})
	}
}

func TestSOCKSRejectionStopsExitRetries(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var hits atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			hits.Add(1)
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			// Reject all advertised authentication methods.
			var hello [2]byte
			if _, err := io.ReadFull(c, hello[:]); err == nil {
				_, _ = io.CopyN(io.Discard, c, int64(hello[1]))
				_, _ = c.Write([]byte{5, 255})
			}
			c.Close()
		}
	}()
	cfg := DefaultConfig()
	cfg.ProxyURL = "socks5://" + ln.Addr().String()
	if _, err := ProbeExitIP(t.Context(), cfg); err == nil || hits.Load() != 1 {
		t.Fatalf("SOCKS rejection: attempts=%d err=%v", hits.Load(), err)
	}
}
