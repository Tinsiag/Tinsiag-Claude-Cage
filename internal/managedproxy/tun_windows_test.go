package managedproxy

import (
	"net"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsManualEgress(t *testing.T) {
	for _, tc := range []struct {
		description    string
		kind, mac      uint32
		hardware, want bool
	}{
		{"Ethernet", 6, 6, true, true},
		{"sing-tun Tunnel", 53, 0, false, true},
		{"sing-tun Tunnel #2", 53, 0, false, true},
		{"Wintun Userspace Tunnel #12", 53, 0, false, true},
		{"sing-tun Tunnel #", 53, 0, false, false},
		{"sing-tun Tunnel #2 #3", 53, 0, false, false},
		{"Wintun Userspace Tunnel #2 extra", 53, 0, false, false},
		{"sing-tun Tunnel #x", 53, 0, false, false},
		{"sing-tun Tunnel", 6, 0, false, false},
		{"sing-tun Tunnel", 53, 6, false, false},
		{"Other virtual adapter", 53, 0, false, false},
		{"Hyper-V Virtual Ethernet Adapter", 6, 6, false, false},
	} {
		row := windows.MibIfRow2{Type: tc.kind, PhysicalAddressLength: tc.mac}
		if tc.hardware {
			row.InterfaceAndOperStatusFlags = windowsHardwareInterface
		}
		copy(row.Alias[:], windows.StringToUTF16("throne-tun"))
		copy(row.Description[:], windows.StringToUTF16(tc.description))
		if got := windowsManualEgress(net.Interface{Name: "throne-tun"}, &row); got != tc.want {
			t.Errorf("%+v: got %t", tc, got)
		}
	}
}

func TestWindowsManualEgressRejectsStaleSnapshot(t *testing.T) {
	iface := net.Interface{Name: "Tunnel", Flags: net.FlagUp | net.FlagRunning}
	row := windows.MibIfRow2{Type: 53, OperStatus: windows.IfOperStatusUp}
	copy(row.Description[:], windows.StringToUTF16("sing-tun Tunnel"))
	copy(row.Alias[:], windows.StringToUTF16("Replacement"))
	if windowsManualEgress(iface, &row) {
		t.Fatal("reused index accepted")
	}
	copy(row.Alias[:], windows.StringToUTF16(iface.Name))
	if !windowsManualEgress(iface, &row) {
		t.Fatal("current tunnel rejected")
	}
	row.OperStatus = windows.IfOperStatusDown
	if windowsManualEgress(iface, &row) {
		t.Fatal("stale running state accepted")
	}
	iface.Flags = 0
	if !windowsManualEgress(iface, &row) {
		t.Fatal("disabled adapter should remain visible in the picker")
	}
}
