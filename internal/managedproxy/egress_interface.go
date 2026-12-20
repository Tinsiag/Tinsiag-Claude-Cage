package managedproxy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// egressInterfacePreferenceFile is the profile preference file. The proxy
// core is started from the workbench and from `cage proxy-start`, so both
// read the same setting instead of keeping a second copy.
const egressInterfacePreferenceFile = "workbench.json"

const maxEgressInterfaceName = 256

var (
	errEgressPreferenceUnreadable = errors.New("无法读取出口网卡设置，外网保持关闭")
	errEgressPreferenceInvalid    = errors.New("出口网卡设置无效，外网保持关闭")
	errEgressNameInvalid          = errors.New("出口网卡名称无效。请从列表中选择，或改回自动")
	errHostNICUnreadable          = errors.New("无法读取主机网卡，外网保持关闭")

	// automaticInterface chooses the uplink when the setting is automatic.
	// Tests replace it; production stays on PhysicalInterface.
	automaticInterface = PhysicalInterface

	listManualLinks = manualEgressLinks
)

// A present key with an empty value is a regular uplink. Tunnels also
// require their OS identity, so a reused device name cannot opt one in.
type manualLinks map[string]string

// HostNIC is one host interface the egress setting can offer.
type HostNIC struct {
	Name       string `json:"name"`
	Up         bool   `json:"up"`
	IPv4       bool   `json:"ipv4"`
	Selection  string `json:"selection"`
	TunnelIPv4 string `json:"tunnel_ipv4,omitempty"`
}

type egressNICFailure int

const (
	egressNICOK egressNICFailure = iota
	egressNICMissing
	egressNICDisabled
	egressNICNoIPv4
	egressNICUnusable
)

// Physical interfaces keep their original names. A slash cannot appear
// in an interface name, and older versions reject it instead of binding
// a tunnel using only its name.
func NormalizeEgressInterface(selected string) (string, error) {
	if selected == "" {
		return "", nil
	}
	name, id, tunnel := strings.Cut(selected, "/")
	if !validEgressName(name) {
		return "", errEgressNameInvalid
	}
	if tunnel {
		if len(id) != 32 {
			return "", errEgressNameInvalid
		}
		if _, err := hex.DecodeString(id); err != nil {
			return "", errEgressNameInvalid
		}
	}
	return selected, nil
}

func validEgressName(name string) bool {
	return name != "" && strings.TrimSpace(name) == name && len(name) <= maxEgressInterfaceName &&
		name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00\r\n")
}

// TunnelSelection distinguishes selections that must recheck identity
// before reuse, even when the named interface is still up.
func TunnelSelection(selected string) bool {
	return strings.Contains(selected, "/")
}

// ChooseEgressInterface applies one egress NIC setting. An empty selection
// uses automatic. Any other name must exist, be up, and have a routable
// IPv4 address. A failed manual choice is returned as an error and is never
// replaced with another NIC.
func ChooseEgressInterface(ctx context.Context, selected string, automatic func(context.Context) (string, error)) (string, error) {
	if selected == "" {
		return automatic(ctx)
	}
	nic, err := ManualEgressNIC(ctx, selected)
	return nic.Name, err
}

// EgressInterface is the interface the proxy core must bind for profile.
func EgressInterface(ctx context.Context, profile string) (string, error) {
	selected, err := readEgressInterfacePreference(profile)
	if err != nil {
		return "", err
	}
	return ChooseEgressInterface(ctx, selected, automaticInterface)
}

// ManualEgressNIC resolves the current OS spelling and verifies the
// selection against the same snapshot format offered in the picker.
func ManualEgressNIC(ctx context.Context, selected string) (HostNIC, error) {
	if _, err := NormalizeEgressInterface(selected); err != nil || selected == "" {
		return HostNIC{}, errEgressNameInvalid
	}
	name, _, _ := strings.Cut(selected, "/")
	ifaces, err := listNetInterfaces()
	if err != nil {
		return HostNIC{}, errHostNICUnreadable
	}
	iface, found := matchHostInterface(name, ifaces, runtime.GOOS == "windows")
	if !found {
		return HostNIC{}, egressNICError(name, egressNICMissing)
	}
	kind, address := classifyHostNIC(iface)
	if kind != egressNICOK {
		return HostNIC{}, egressNICError(iface.Name, kind)
	}
	links, err := listManualLinks(ctx, []net.Interface{iface})
	if err != nil {
		return HostNIC{}, err
	}
	id, ok := links[iface.Name]
	nic := hostNIC(iface, address, id)
	if !ok || nic.Selection != iface.Name+selected[len(name):] {
		return HostNIC{}, egressNICError(iface.Name, egressNICUnusable)
	}
	return nic, nil
}

func hostNIC(iface net.Interface, address, tunnelID string) HostNIC {
	nic := HostNIC{Name: iface.Name, Selection: iface.Name, IPv4: address != "",
		Up: iface.Flags&net.FlagUp != 0 && iface.Flags&net.FlagRunning != 0}
	if tunnelID != "" {
		sum := sha256.Sum256([]byte(tunnelID + "\x00" + address))
		nic.Selection += "/" + hex.EncodeToString(sum[:16])
		nic.TunnelIPv4 = address
	}
	return nic
}

// ListHostNICs offers the same links that a manual binding accepts.
func ListHostNICs(ctx context.Context) ([]HostNIC, error) {
	ifaces, err := listNetInterfaces()
	if err != nil {
		return nil, errHostNICUnreadable
	}
	links, err := listManualLinks(ctx, ifaces)
	if err != nil {
		return nil, err
	}
	out := []HostNIC{}
	for _, iface := range ifaces {
		id, ok := links[iface.Name]
		if !ok || !validEgressName(iface.Name) || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		nic := hostNIC(iface, routableIPv4(iface), id)
		if id != "" && (!nic.Up || !nic.IPv4) {
			continue
		}
		out = append(out, nic)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func readEgressInterfacePreference(profile string) (string, error) {
	data, err := os.ReadFile(filepath.Join(profile, egressInterfacePreferenceFile))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil || len(data) > 1<<20 {
		return "", errEgressPreferenceUnreadable
	}
	var prefs struct {
		EgressInterface string `json:"egress_interface"`
	}
	if json.Unmarshal(data, &prefs) != nil {
		return "", errEgressPreferenceInvalid
	}
	return NormalizeEgressInterface(prefs.EgressInterface)
}

func matchHostInterface(name string, ifaces []net.Interface, foldCase bool) (net.Interface, bool) {
	var folded []net.Interface
	for _, iface := range ifaces {
		if iface.Name == name {
			return iface, true
		}
		if foldCase && strings.EqualFold(iface.Name, name) {
			folded = append(folded, iface)
		}
	}
	if len(folded) == 1 {
		return folded[0], true
	}
	return net.Interface{}, false
}

func classifyHostNIC(iface net.Interface) (egressNICFailure, string) {
	if iface.Flags&net.FlagLoopback != 0 {
		return egressNICUnusable, ""
	}
	if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagRunning == 0 {
		return egressNICDisabled, ""
	}
	address := routableIPv4(iface)
	if address == "" {
		return egressNICNoIPv4, ""
	}
	return egressNICOK, address
}

func routableIPv4(iface net.Interface) string {
	addresses, err := netInterfaceAddrs(iface)
	if err != nil {
		return ""
	}
	for _, address := range addresses {
		ip, _, err := net.ParseCIDR(address.String())
		if err == nil && ip.To4() != nil && !ip.IsLinkLocalUnicast() && !ip.IsLoopback() && !ip.IsUnspecified() {
			return ip.String()
		}
	}
	return ""
}

func egressNICError(name string, kind egressNICFailure) error {
	switch kind {
	case egressNICMissing:
		return fmt.Errorf("所选出口网卡（%s）不存在，外网保持关闭。请在设置中重新选择或改回自动；Cage 不会改用其他网卡", name)
	case egressNICDisabled:
		return fmt.Errorf("所选出口网卡（%s）未启用，外网保持关闭。请启用该网卡，或在设置中重新选择或改回自动；Cage 不会改用其他网卡", name)
	case egressNICNoIPv4:
		return fmt.Errorf("所选出口网卡（%s）没有可用的 IPv4 地址，外网保持关闭。请为该网卡配置 IPv4，或在设置中重新选择或改回自动；Cage 不会改用其他网卡", name)
	default:
		return fmt.Errorf("所选出口网卡（%s）不能作为出口，外网保持关闭。请在设置中重新选择或改回自动；Cage 不会改用其他网卡", name)
	}
}
