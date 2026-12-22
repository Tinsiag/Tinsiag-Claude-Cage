package managedproxy

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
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
		if id := darwinTunnelIdentity(iface); id != "" {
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

// XNU updates ifi_lastchange when utun records traffic. The creation
// generation instead survives traffic and changes on interface reuse.
// It is a boot-local counter, so keep the boot session in the local identity.
func darwinTunnelIdentity(iface net.Interface) string {
	generation := darwinInterfaceGeneration(iface.Name)
	if generation == 0 {
		return ""
	}
	boot, err := unix.Sysctl("kern.bootsessionuuid")
	if err != nil || boot == "" {
		return ""
	}
	return fmt.Sprintf("%s-%d-%d", boot, iface.Index, generation)
}

func darwinInterfaceGeneration(name string) uint64 {
	// XNU bsd/sys/sockio.h (sockio_private.h on newer systems):
	// SIOCGIFGENERATIONID = _IOWR('i', 217, struct ifreq). Both macOS
	// architectures use a 16-byte name and a 16-byte union.
	const getGeneration = 0xc02069d9
	var req struct {
		name       [unix.IFNAMSIZ]byte
		generation uint64
		_          uint64
	}
	if len(name) >= len(req.name) {
		return 0
	}
	copy(req.name[:], name)
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err != nil {
		return 0
	}
	defer unix.Close(fd)
	unix.CloseOnExec(fd)
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), getGeneration, uintptr(unsafe.Pointer(&req)))
	if errno != 0 {
		return 0
	}
	return req.generation
}
