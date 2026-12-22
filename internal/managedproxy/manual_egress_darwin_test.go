package managedproxy

import (
	"net"
	"testing"
	"time"
)

// A typical user takes at least a second between opening the picker and
// saving. Reading a live tunnel must not require it to stop carrying traffic.
func TestDarwinManualTunnelSurvivesPickerDelay(t *testing.T) {
	nics, err := ListHostNICs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, nic := range nics {
		if nic.TunnelIPv4 == "" {
			continue
		}
		generation := darwinInterfaceGeneration(nic.Name)
		time.Sleep(1100 * time.Millisecond)
		current, err := ManualEgressNIC(t.Context(), nic.Selection)
		link, linkErr := net.InterfaceByName(nic.Name)
		if linkErr != nil || generation != darwinInterfaceGeneration(nic.Name) ||
			link.Flags&net.FlagRunning == 0 || routableIPv4(*link) != nic.TunnelIPv4 {
			t.Skip("the tunnel was reconfigured during this check")
		}
		if err != nil || current.Name != nic.Name {
			t.Fatalf("the selected tunnel is no longer accepted: %v", err)
		}
		return
	}
	t.Skip("no live IPv4 utun on this Mac")
}

// Also exercise the macOS ioctl on CI machines with no configured VPN.
func TestDarwinInterfaceGeneration(t *testing.T) {
	first := darwinInterfaceGeneration("lo0")
	if first == 0 || first != darwinInterfaceGeneration("lo0") {
		t.Fatal("cannot identify the same live interface twice")
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, iface := range ifaces {
		if iface.Name != "lo0" && darwinInterfaceGeneration(iface.Name) == first {
			t.Fatal("two live interfaces returned the same creation generation")
		}
	}
}
