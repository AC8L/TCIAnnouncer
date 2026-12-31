package announce

import (
	"net"
	"testing"
)

func TestRouteForLoopbackIsOwn(t *testing.T) {
	_, own, err := routeFor(net.ParseIP("127.0.0.1"))
	if err != nil || !own {
		t.Errorf("own = %v, err = %v, want own", own, err)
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
	_, own, err := routeFor(net.IP(list[0].addr.AsSlice()))
	if err != nil || !own {
		t.Errorf("routeFor(%s): own = %v, err = %v, want own", list[0].addr, own, err)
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
