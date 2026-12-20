package managedproxy

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"
)

func manualEgressLinks(ctx context.Context, ifaces []net.Interface) (manualLinks, error) {
	links := manualLinks{}
	needHardware := false
	for _, iface := range ifaces {
		suffix, utun := strings.CutPrefix(iface.Name, "utun")
		if !utun {
			needHardware = true
			continue
		}
		if suffix == "" || strings.Trim(suffix, "0123456789") != "" || iface.Flags&net.FlagPointToPoint == 0 || len(iface.HardwareAddr) != 0 {
			continue
		}
		if id := darwinTunnelIdentity(iface.Index); id != "" {
			links[iface.Name] = id
		}
	}
	if !needHardware {
		return links, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	hardware, err := runDarwinNetworksetup(ctx)
	if err != nil {
		return nil, errHostNICUnreadable
	}
	for name := range darwinHardwareNames(string(hardware)) {
		links[name] = ""
	}
	return links, nil
}

// utun numbers are reused. Bind to this link's lifetime, including the
// kernel's last state change. x/net/route omits that field.
func darwinTunnelIdentity(index int) string {
	data, err := syscall.RouteRIB(syscall.NET_RT_IFLIST, index)
	if err != nil {
		return ""
	}
	return darwinTunnelIdentityFromRIB(data, index)
}

func darwinTunnelIdentityFromRIB(data []byte, index int) string {
	// An index-specific NET_RT_IFLIST starts with the link header. Decode
	// just that header. Following address records may only be aligned to
	// four bytes and cannot safely be cast to Go routing message structs.
	var link syscall.IfMsghdr
	n, err := binary.Decode(data, binary.NativeEndian, &link)
	if err != nil || int(link.Msglen) < n || int(link.Msglen) > len(data) ||
		link.Version != syscall.RTM_VERSION || link.Type != syscall.RTM_IFINFO ||
		int(link.Index) != index || link.Flags&syscall.IFF_POINTOPOINT == 0 {
		return ""
	}
	changed := link.Data.Lastchange
	if changed.Sec <= 0 {
		return ""
	}
	return fmt.Sprintf("%d-%d-%d", index, changed.Sec, changed.Usec)
}
