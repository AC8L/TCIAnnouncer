package announce

import (
	"net"
	"net/netip"
	"slices"
	"testing"
)

func TestRouteForLoopbackIsOwn(t *testing.T) {
	iface, own, err := routeFor(net.ParseIP("127.0.0.1"))
	if err != nil || !own || iface != nil {
		t.Errorf("iface = %v, own = %v, err = %v, want own and no interface", iface, own, err)
	}
}

func TestRouteForOwnAddressIsOwn(t *testing.T) {
	list, err := localInterfaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 {
		t.Skip("this computer has no usable network interface")
	}
	iface, own, err := routeFor(net.IP(list[0].addr.AsSlice()))
	if err != nil || !own {
		t.Errorf("routeFor(%s): own = %v, err = %v, want own", list[0].addr, own, err)
	}
	if iface == nil || iface.Index != list[0].iface.Index {
		t.Errorf("routeFor(%s): interface = %+v, want %s", list[0].addr, iface, list[0].iface.Name)
	}
}

func TestUsableInterface(t *testing.T) {
	const good = net.FlagUp | net.FlagMulticast
	for name, c := range map[string]struct {
		flags net.Flags
		want  bool
	}{
		"up and multicast": {good, true},
		"with broadcast":   {good | net.FlagBroadcast, true},
		"loopback":         {good | net.FlagLoopback, false},
		"point to point":   {good | net.FlagPointToPoint, false},
		"down":             {net.FlagMulticast, false},
		"no multicast":     {net.FlagUp, false},
	} {
		if got := usable(c.flags); got != c.want {
			t.Errorf("%s: usable = %v, want %v", name, got, c.want)
		}
	}
}

func TestEveryIPv4AddressIsListed(t *testing.T) {
	iface := net.Interface{Index: 4, Name: "en0"}
	got := ipv4Entries(iface, []netip.Addr{
		netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("fe80::1"), netip.MustParseAddr("10.0.0.2"),
	})
	var list []string
	for _, e := range got {
		list = append(list, e.iface.Name+" "+e.addr.String())
	}
	if want := []string{"en0 10.0.0.1", "en0 10.0.0.2"}; !slices.Equal(list, want) {
		t.Errorf("entries = %q, want %q", list, want)
	}
}

// linkLocals returns this computer's link-local IPv6 addresses, each with the
// interface it is on.
func linkLocals(t *testing.T) []ifaceAddr {
	t.Helper()
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	var list []ifaceAddr
	for _, i := range ifaces {
		for _, a := range addressesOf(i) {
			if a.Is6() && a.IsLinkLocalUnicast() {
				list = append(list, ifaceAddr{i, a})
			}
		}
	}
	return list
}

// Without its zone a link-local address does not say which machine it is: a
// remote server at fe80::1 is not this computer, whose loopback has it too.
func TestLinkLocalWithoutZoneIsNotOwn(t *testing.T) {
	list := []netip.Addr{netip.MustParseAddr("fe80::1")}
	for _, l := range linkLocals(t) {
		list = append(list, l.addr)
	}
	for _, ip := range list {
		iface, own, err := routeFor(net.IP(ip.AsSlice()))
		if err != nil || own || iface != nil {
			t.Errorf("routeFor(%s): iface = %v, own = %v, err = %v, want none, false, nil", ip, iface, own, err)
		}
		if ownAddress(ip) {
			t.Errorf("ownAddress(%s) = true", ip)
		}
	}
}

func TestZoneRoute(t *testing.T) {
	if iface, own := zoneRoute(netip.MustParseAddr("fe80::1%no-such-interface")); iface != nil || own {
		t.Errorf("unknown zone: iface = %v, own = %v", iface, own)
	}
	for _, l := range linkLocals(t) {
		iface, own := zoneRoute(l.addr.WithZone(l.iface.Name))
		if !own {
			t.Errorf("%s on %s: not own", l.addr, l.iface.Name)
		}
		if got, want := iface != nil, usable(l.iface.Flags); got != want {
			t.Errorf("%s on %s: interface = %v, want one: %v", l.addr, l.iface.Name, iface, want)
		} else if want && iface.Index != l.iface.Index {
			t.Errorf("%s on %s: interface = %s", l.addr, l.iface.Name, iface.Name)
		}
		if _, own := zoneRoute(netip.MustParseAddr("fe80::dead:beef").WithZone(l.iface.Name)); own {
			t.Errorf("another address on %s is own", l.iface.Name)
		}
	}
}
