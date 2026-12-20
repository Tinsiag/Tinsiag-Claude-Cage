package managedproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const windowsHardwareInterface = 1 << 0 // MIB_IF_ROW2.InterfaceAndOperStatusFlags.HardwareInterface

var errNoWindowsInterface = errors.New("未找到可用的物理 IPv4 网卡。请连接以太网或 Wi-Fi；仅有虚拟网卡的 Windows 虚拟机和云主机暂不可用。Cage 外网保持关闭")

func windowsPhysicalInterface(ctx context.Context) (string, error) {
	// IP Helper calls are synchronous. Check the deadline between calls and
	// reject late results when a call returns.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	adapters, err := windowsPhysicalAdapters(ctx)
	if err != nil {
		return "", fmt.Errorf("无法读取 Windows 物理网卡信息；Cage 外网保持关闭: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("Windows 物理网卡查询超时；Cage 外网保持关闭: %w", err)
	}
	if len(adapters) == 0 {
		return "", errNoWindowsInterface
	}
	var table *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(windows.AF_INET, &table); err != nil {
		return "", fmt.Errorf("无法读取 Windows IPv4 路由；Cage 外网保持关闭: %w", err)
	}
	if table == nil {
		return "", errNoWindowsInterface
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("Windows IPv4 路由查询超时；Cage 外网保持关闭: %w", err)
	}
	name := selectWindowsPhysicalInterface(adapters, table.Rows())
	if name == "" {
		return "", errNoWindowsInterface
	}
	return name, nil
}

func windowsPhysicalAdapters(ctx context.Context) (map[uint32]windowsPhysicalAdapter, error) {
	size := uint32(15000) // Recommended initial buffer for GetAdaptersAddresses.
	flags := uint32(windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_DNS_SERVER)
	var buffer []byte
	var first *windows.IpAdapterAddresses
	for attempts := 0; ; attempts++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		buffer = make([]byte, size)
		first = (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0]))
		// AF_UNSPEC also lists hardware adapters whose IPv4 binding moved to a
		// Hyper-V external switch; IPv4 eligibility is checked per adapter.
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, first, &size)
		if errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) && size > uint32(len(buffer)) && attempts < 3 {
			continue
		}
		if errors.Is(err, windows.ERROR_NO_DATA) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		break
	}

	var list []windowsAdapterInfo
	for adapter := first; adapter != nil; adapter = adapter.Next {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if adapter.IfIndex == 0 || adapter.OperStatus != windows.IfOperStatusUp {
			continue
		}
		row := windows.MibIfRow2{InterfaceIndex: adapter.IfIndex}
		// WithoutStatistics avoids asking the driver for counters that we do not need.
		if err := windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &row); err != nil ||
			row.OperStatus != windows.IfOperStatusUp {
			continue
		}
		info := windowsAdapterInfo{
			index:    adapter.IfIndex,
			metric:   adapter.Ipv4Metric,
			hardware: row.InterfaceAndOperStatusFlags&windowsHardwareInterface != 0,
			ipv4:     hasPreferredWindowsIPv4(adapter.FirstUnicastAddress),
		}
		if n := min(int(adapter.PhysicalAddressLength), len(adapter.PhysicalAddress)); n > 0 {
			info.mac = append([]byte(nil), adapter.PhysicalAddress[:n]...)
		}
		if adapter.FriendlyName != nil {
			info.name = windows.UTF16PtrToString(adapter.FriendlyName)
		}
		if adapter.Description != nil {
			info.description = windows.UTF16PtrToString(adapter.Description)
		}
		list = append(list, info)
	}
	runtime.KeepAlive(buffer)
	return windowsUplinkAdapters(list), nil
}

func hasPreferredWindowsIPv4(first *windows.IpAdapterUnicastAddress) bool {
	for address := first; address != nil; address = address.Next {
		if address.DadState != windows.IpDadStatePreferred || address.Address.Sockaddr == nil {
			continue
		}
		ip := address.Address.IP()
		if ip.To4() != nil && !ip.IsLinkLocalUnicast() && !ip.IsLoopback() && !ip.IsUnspecified() {
			return true
		}
	}
	return false
}

func selectWindowsPhysicalInterface(adapters map[uint32]windowsPhysicalAdapter, routes []windows.MibIpForwardRow2) string {
	// windowsUplinkAdapters kept only what counts as physical on this machine
	// and carries IPv4.
	candidates := map[uint32]*uplink{}
	for index, adapter := range adapters {
		candidates[index] = &uplink{Name: adapter.name, Physical: true, IPv4: true, Order: index}
	}
	for _, route := range routes {
		c := candidates[route.InterfaceIndex]
		if c == nil || route.DestinationPrefix.Prefix.Family != windows.AF_INET || route.DestinationPrefix.PrefixLength != 0 ||
			route.NextHop.Family != windows.AF_INET || route.Loopback != 0 {
			continue
		}
		nextHop := (*windows.RawSockaddrInet4)(unsafe.Pointer(&route.NextHop))
		if nextHop.Addr == [4]byte{} {
			continue
		}
		metric := uint64(route.Metric) + uint64(adapters[route.InterfaceIndex].metric)
		if !c.Routed || metric < c.Metric {
			c.Routed, c.Metric = true, metric
		}
	}
	name, _ := bestUplink(candidates)
	return name
}

// Only the manual picker and validation use this list. Automatic selection
// still goes through windowsPhysicalAdapters and the IPv4 route table.
func manualEgressLinks(ctx context.Context, ifaces []net.Interface) (manualLinks, error) {
	names := manualLinks{}
	for _, iface := range ifaces {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		row := windows.MibIfRow2{InterfaceIndex: uint32(iface.Index)}
		if windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &row) == nil &&
			windowsManualEgress(iface, &row) {
			if row.InterfaceAndOperStatusFlags&windowsHardwareInterface != 0 {
				names[iface.Name] = ""
			} else if row.InterfaceGuid != (windows.GUID{}) {
				names[iface.Name] = row.InterfaceGuid.String()
			}
		}
	}
	return names, nil
}

func windowsManualEgress(iface net.Interface, row *windows.MibIfRow2) bool {
	// An index can be reused between net.Interfaces and GetIfEntry2Ex.
	// Never authorize the old name using the replacement adapter's row.
	if windows.UTF16ToString(row.Alias[:]) != iface.Name {
		return false
	}
	// Keep disabled entries visible, but reject a link that went down
	// after the snapshot used by requireEgressInterface.
	if iface.Flags&net.FlagRunning != 0 && row.OperStatus != windows.IfOperStatusUp {
		return false
	}
	if row.InterfaceAndOperStatusFlags&windowsHardwareInterface != 0 {
		return true
	}
	// IF_TYPE_PROP_VIRTUAL also covers unrelated virtual devices. Match
	// the driver description (Windows may append " #2"), not the user alias.
	const ifTypePropVirtual = 53
	if row.Type != ifTypePropVirtual || row.PhysicalAddressLength != 0 {
		return false
	}
	base := windowsAdapterBase(windows.UTF16ToString(row.Description[:]))
	return base == "sing-tun Tunnel" || base == "Wintun Userspace Tunnel"
}
