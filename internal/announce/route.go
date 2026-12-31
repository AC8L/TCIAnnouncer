// What this computer's network looks like, asked of the system.

package announce

import (
	"net"
	"net/netip"
)

// ifaceAddr is a network interface and its IPv4 address.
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

// localInterfaces returns every usable interface that has an IPv4 address,
// with that address (its first, when it has several).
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
		for _, ip := range addressesOf(iface) {
			if ip.Is4() {
				list = append(list, ifaceAddr{iface, ip})
				break
			}
		}
	}
	return list, nil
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
// interface cannot be announced on.
func routeFor(ip net.IP) (iface *net.Interface, own bool, err error) {
	target, ok := netip.AddrFromSlice(ip)
	if !ok {
		return nil, false, &net.AddrError{Err: "not an IP address", Addr: ip.String()}
	}
	target = target.Unmap()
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
