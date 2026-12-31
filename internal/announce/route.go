// What this computer's network looks like, asked of the system.

package announce

import (
	"net"
	"net/netip"
	"slices"
	"strconv"
)

// ifaceAddr is a network interface and one of its IPv4 addresses.
type ifaceAddr struct {
	iface net.Interface
	addr  netip.Addr
}

// ownAddress says whether ip is an address of this computer.
var ownAddress = func(ip netip.Addr) bool {
	_, own, _ := routeFor(ip.AsSlice())
	return own
}

// usable says whether announcements can be made on an interface with these
// flags: it is up, does multicast, and leads to a network with other machines.
func usable(flags net.Flags) bool {
	const need = net.FlagUp | net.FlagMulticast
	return flags&need == need && flags&(net.FlagLoopback|net.FlagPointToPoint) == 0
}

// localInterfaces returns every usable interface's IPv4 addresses, one entry
// for each.
func localInterfaces() ([]ifaceAddr, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var list []ifaceAddr
	for _, iface := range ifaces {
		if !usable(iface.Flags) {
			continue
		}
		list = append(list, ipv4Entries(iface, addressesOf(iface))...)
	}
	return list, nil
}

// ipv4Entries pairs iface with each IPv4 address among addrs.
func ipv4Entries(iface net.Interface, addrs []netip.Addr) []ifaceAddr {
	var list []ifaceAddr
	for _, ip := range addrs {
		if ip.Is4() {
			list = append(list, ifaceAddr{iface, ip})
		}
	}
	return list
}

func addressesOf(iface net.Interface) []netip.Addr {
	addrs, _ := iface.Addrs() // an interface that has just gone has none
	var list []netip.Addr
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(n.IP); ok {
				list = append(list, ip.Unmap())
			}
		}
	}
	return list
}

// routeFor says which interface the system reaches ip through, and whether ip
// is an address of this computer. Nothing is sent: connecting a UDP socket
// only picks the local address. iface is nil, without an error, when that
// interface cannot be announced on, and for a link-local IPv6 address: without
// a zone it names no interface, and it is never taken for this computer's own.
func routeFor(ip net.IP) (iface *net.Interface, own bool, err error) {
	target, ok := netip.AddrFromSlice(ip)
	if !ok {
		return nil, false, &net.AddrError{Err: "not an IP address", Addr: ip.String()}
	}
	target = target.Unmap()
	if target.Is6() && target.IsLinkLocalUnicast() {
		return nil, false, nil
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, target.IsLoopback(), err
	}
	own = target.IsLoopback()
	for _, i := range ifaces {
		for _, a := range addressesOf(i) {
			own = own || a == target
		}
	}

	conn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: ip, Port: 9})
	if err != nil {
		if own {
			return nil, true, nil
		}
		return nil, false, err
	}
	defer conn.Close()
	local := conn.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap().WithZone("")
	for _, i := range ifaces {
		for _, a := range addressesOf(i) {
			if a == local && usable(i.Flags) {
				return &i, own, nil
			}
		}
	}
	return nil, own, nil
}

// zoneRoute is routeFor for a link-local address whose zone, as the system gave
// it, names the interface. iface is nil when that cannot be announced on.
func zoneRoute(ip netip.Addr) (iface *net.Interface, own bool) {
	i, err := net.InterfaceByName(ip.Zone())
	if err != nil {
		index, convErr := strconv.Atoi(ip.Zone())
		if convErr != nil {
			return nil, false
		}
		if i, err = net.InterfaceByIndex(index); err != nil {
			return nil, false
		}
	}
	own = slices.Contains(addressesOf(*i), ip.WithZone(""))
	if !usable(i.Flags) {
		return nil, own
	}
	return i, own
}
