package managedproxy

import (
	"encoding/hex"
	"errors"
	"net/url"
	"slices"
	"strings"
)

// Transferred reads the proxy sources saved by another Cage. The core runs on
// this computer, outside the environment, so the import boundaries of Parse
// hold for them too: a node that names a local file or interface, or that
// dials through anything but its own source, is left out and counted, with
// the nodes that depend on it. A route that loses a hop is cleared, never
// shortened.
func Transferred(data []byte) (_ Store, dropped int, err error) {
	s, err := parseStore(data, false)
	if err != nil {
		return Store{}, 0, err
	}
	if raw, err := hex.DecodeString(s.Auth); err != nil || len(raw) != 24 {
		return Store{}, 0, errors.New("Cage 代理配置无效，请恢复私有配置备份")
	}
	for i := range s.Sources {
		src := &s.Sources[i]
		if !transferredURL(src.URL) {
			src.URL = ""
		}
		if src.Interval < 0 || src.Interval > 168 {
			src.Interval = 0
		}
		if _, err := validateSourceDNS(src.NodeDNS); err != nil {
			src.NodeDNS = nil
		}
		dropped += src.keepTransferable()
	}
	for key, policy := range s.ExitPolicies {
		if policy.Validate() != nil {
			delete(s.ExitPolicies, key)
		}
	}
	if dropped > 0 && s.Selected != "" {
		if _, err := s.Route(); err != nil && !errors.Is(err, ErrLocalProxyNode) {
			s.clearRoute()
		}
	}
	return s, dropped, nil
}

func transferredURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

// keepTransferable removes the nodes and relays Parse would not have made,
// and returns how many nodes went.
func (src *Source) keepTransferable() int {
	before := len(src.Nodes)
	types, nodes := importedNodeTypes(), map[string]bool{}
	src.Nodes = slices.DeleteFunc(src.Nodes, func(n Node) bool {
		if nodes[n.ID] || !types[n.Type] || !n.transferable() {
			return true
		}
		nodes[n.ID] = true
		return false
	})
	for changed := true; changed; {
		changed = false
		for id, relay := range src.Relays {
			if relay == nil || !validImportedID(id, "relay-") || !validRelayStrategy(relay.Strategy) || len(relay.NodeIDs) == 0 ||
				slices.ContainsFunc(relay.NodeIDs, func(id string) bool { return !nodes[id] }) {
				delete(src.Relays, id)
				changed = true
			}
		}
		src.Nodes = slices.DeleteFunc(src.Nodes, func(n Node) bool {
			via, chained := n.Config["dialer-proxy"]
			target, _ := via.(string)
			if !chained || target == pendingDialer || nodes[target] || src.Relays[target] != nil {
				return false
			}
			delete(nodes, n.ID)
			changed = true
			return true
		})
	}
	return before - len(src.Nodes)
}

// transferable holds a stored node to the checks made when it was imported.
func (n Node) transferable() bool {
	config := n.Config
	if !validImportedID(n.ID, "") || config == nil || len(n.Name) > 240 ||
		normalizeImportKeys(config, "name", "type", "server", "port", "udp", "dialer-proxy") != nil ||
		config["name"] != n.ID || config["type"] != n.Type || len(nodeServers(config)) == 0 {
		return false
	}
	if n.Type != "wireguard" || config["udp"] != true {
		config["udp"] = false
	}
	if n.Type == "ssh" && sshPrivateKeyPath(config) || normalizeWireGuardPrivateKey(n.Type, config) != nil {
		return false
	}
	return !unsafeOption(withoutProtocolPrivateKey(n.Type, config))
}

// validImportedID reports an ID made from a hash. The core also has names of
// its own, such as DIRECT, which a node must not take.
func validImportedID(id, prefix string) bool {
	digest, ok := strings.CutPrefix(id, prefix)
	raw, err := hex.DecodeString(digest)
	return ok && err == nil && len(raw) == 12 && strings.ToLower(digest) == digest
}
