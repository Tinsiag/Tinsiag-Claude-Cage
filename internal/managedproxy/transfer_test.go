package managedproxy

import (
	"encoding/json"
	"reflect"
	"testing"
)

func transferStore(t *testing.T) Store {
	t.Helper()
	s, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Import("机场", "https://example.com/sub?token=1", []byte(`proxies:
  - {name: entry-1, type: ss, server: 198.51.100.1, port: 8080, cipher: aes-128-gcm, password: a}
  - {name: entry-2, type: trojan, server: 198.51.100.2, port: 443, password: b}
  - {name: exit, type: socks5, server: 203.0.113.10, port: 1080, dialer-proxy: 自动}
  - {name: tunnel, type: wireguard, server: 203.0.113.11, port: 51820, ip: 10.0.0.2, udp: true, private-key: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=, public-key: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=}
proxy-groups:
  - {name: 自动, type: fallback, proxies: [entry-1, entry-2]}
`), "", 24, "1 GB"); err != nil {
		t.Fatal(err)
	}
	if len(s.Sources[0].Nodes) != 4 || len(s.Sources[0].Relays) != 1 {
		t.Fatalf("unexpected test nodes: %+v", s.Sources[0])
	}
	s.Selected, s.Revision = s.Sources[0].Nodes[2].ID, Token()
	return s
}

func transferred(t *testing.T, s Store) (Store, int) {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	out, dropped, err := Transferred(data)
	if err != nil {
		t.Fatal(err)
	}
	return out, dropped
}

func TestTransferredKeepsOwnSources(t *testing.T) {
	s := transferStore(t)
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	want, err := parseStore(data, false)
	if err != nil {
		t.Fatal(err)
	}
	got, dropped := transferred(t, s)
	if dropped != 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("dropped %d\n got %+v\nwant %+v", dropped, got, want)
	}
	if _, err := got.Route(); err != nil {
		t.Fatal(err)
	}
}

func TestTransferredDropsUnsafeNodes(t *testing.T) {
	const entry1, entry2, exit, tunnel = 0, 1, 2, 3
	for name, tc := range map[string]struct {
		change  func(*Store)
		dropped int
		routed  bool
	}{
		"local file":           {func(s *Store) { s.Sources[0].Nodes[tunnel].Config["ca"] = "/etc/passwd" }, 1, true},
		"local file, nested":   {func(s *Store) { s.Sources[0].Nodes[tunnel].Config["x"] = []any{map[string]any{"Private_Key": "a"}} }, 1, true},
		"interface":            {func(s *Store) { s.Sources[0].Nodes[exit].Config["interface-name"] = "eth0" }, 1, false},
		"key file":             {func(s *Store) { s.Sources[0].Nodes[tunnel].Config["private-key"] = "/root/.ssh/id" }, 1, true},
		"direct dialer":        {func(s *Store) { s.Sources[0].Nodes[exit].Config["dialer-proxy"] = "DIRECT" }, 1, false},
		"dialer of other case": {func(s *Store) { s.Sources[0].Nodes[entry1].Config["Dialer_Proxy"] = "DIRECT" }, 2, false},
		"relay member":         {func(s *Store) { s.Sources[0].Nodes[entry2].Config["type"] = "direct" }, 2, false},
		"other protocol": {func(s *Store) {
			s.Sources[0].Nodes[tunnel].Type, s.Sources[0].Nodes[tunnel].Config["type"] = "direct", "direct"
		}, 1, true},
		"name of the core": {func(s *Store) {
			s.Sources[0].Nodes[tunnel].ID, s.Sources[0].Nodes[tunnel].Config["name"] = "DIRECT", "DIRECT"
		}, 1, true},
		"other name": {func(s *Store) { s.Sources[0].Nodes[tunnel].Config["name"] = "CAGE" }, 1, true},
		"relay strategy": {func(s *Store) {
			for _, relay := range s.Sources[0].Relays {
				relay.Strategy = "load-balance"
			}
		}, 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := transferStore(t)
			tc.change(&s)
			got, dropped := transferred(t, s)
			if dropped != tc.dropped || len(got.Sources[0].Nodes) != 4-tc.dropped {
				t.Fatalf("dropped %d, left %+v", dropped, got.Sources[0].Nodes)
			}
			if (got.Selected != "") != tc.routed {
				t.Fatalf("selected %q", got.Selected)
			}
		})
	}
}

func TestTransferredKeepsLoginAndNodeDNS(t *testing.T) {
	s := transferStore(t)
	const address = "https://user:pass%3A1@example.com/sub"
	s.Sources[0].URL, s.Sources[0].ManualNodeDNS = address, []string{"https://dns.example.com/dns-query"}
	got, dropped := transferred(t, s)
	if src := got.Sources[0]; dropped != 0 || src.URL != address || !reflect.DeepEqual(src.ManualNodeDNS, s.Sources[0].ManualNodeDNS) {
		t.Fatalf("dropped %d, source %+v", dropped, src)
	}
}

func TestTransferredChecksSourceSettings(t *testing.T) {
	s := transferStore(t)
	s.Sources[0].URL, s.Sources[0].Interval, s.Sources[0].NodeDNS = "http://127.0.0.1/", 1000, []string{"https://127.0.0.1/dns-query"}
	s.Sources[0].ManualNodeDNS = []string{"https://192.168.1.1/dns-query"}
	s.Sources[0].Nodes[0].Config["udp"] = true
	got, dropped := transferred(t, s)
	src := got.Sources[0]
	if dropped != 0 || src.URL != "" || src.Interval != 0 || src.NodeDNS != nil || src.ManualNodeDNS != nil || src.Nodes[0].Config["udp"] != false || src.Nodes[3].Config["udp"] != true {
		t.Fatalf("dropped %d, source %+v", dropped, src)
	}
	s.Auth = "not the credential of a Cage"
	data, _ := json.Marshal(s)
	if _, _, err := Transferred(data); err == nil {
		t.Fatal("accepted an invalid credential")
	}
}
