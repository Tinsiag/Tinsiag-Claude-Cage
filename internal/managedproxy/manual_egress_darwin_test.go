package managedproxy

import (
	"encoding/binary"
	"syscall"
	"testing"
)

func TestDarwinTunnelIdentityWithAddressRecords(t *testing.T) {
	// NET_RT_IFLIST on macOS can place RTM_NEWADDR at byte 132, a valid
	// four-byte boundary but not an eight-byte boundary for Go pointers.
	const addressOffset = 132
	info := syscall.IfMsghdr{
		Msglen: addressOffset, Version: syscall.RTM_VERSION, Type: syscall.RTM_IFINFO,
		Flags: syscall.IFF_POINTOPOINT, Index: 8,
		Data: syscall.IfData{Lastchange: syscall.Timeval32{Sec: 1460, Usec: 320}},
	}
	addr := syscall.IfaMsghdr{Msglen: 80, Version: syscall.RTM_VERSION, Type: syscall.RTM_NEWADDR, Index: 8}
	data := make([]byte, addressOffset+int(addr.Msglen))
	if _, err := binary.Encode(data, binary.NativeEndian, info); err != nil {
		t.Fatal(err)
	}
	if _, err := binary.Encode(data[addressOffset:], binary.NativeEndian, addr); err != nil {
		t.Fatal(err)
	}
	if got := darwinTunnelIdentityFromRIB(data, 8); got != "8-1460-320" {
		t.Fatalf("tunnel with assigned address got identity %q", got)
	}
	if got := darwinTunnelIdentityFromRIB(data, 9); got != "" {
		t.Fatalf("accepted another interface's identity %q", got)
	}
	if got := darwinTunnelIdentityFromRIB(data[:syscall.SizeofIfMsghdr], 8); got != "" {
		t.Fatalf("accepted incomplete link information %q", got)
	}
}
