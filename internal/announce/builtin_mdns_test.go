package announce

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/libp2p/zeroconf/v2"

	"github.com/AC8L/TCIAnnouncer/internal/target"
)

func needMDNS(t *testing.T) {
	t.Helper()
	if os.Getenv("TCIA_MDNS_TEST") != "1" {
		t.Skip("set TCIA_MDNS_TEST=1 to use multicast on this network")
	}
}

func randomInstance() string {
	var b [6]byte
	rand.Read(b[:])
	return "tcia-test-" + hex.EncodeToString(b[:])
}

// browse looks for instance for up to 5 s. The network has other services.
func browse(t *testing.T, instance string) *zeroconf.ServiceEntry {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	entries := make(chan *zeroconf.ServiceEntry)
	failed := make(chan error, 1)
	go func() { failed <- zeroconf.Browse(ctx, ServiceType, "local.", entries) }()

	var found *zeroconf.ServiceEntry
	for e := range entries { // closed when Browse ends
		if e.Instance == instance && found == nil {
			found = e
			cancel()
		}
	}
	if err := <-failed; err != nil && found == nil && ctx.Err() == nil {
		t.Fatal(err)
	}
	if found == nil {
		t.Fatalf("%q was not seen on the network", instance)
	}
	return found
}

func TestBuiltinMDNSProxy(t *testing.T) {
	needMDNS(t)
	b := NewBuiltin()
	defer b.Close()

	instance := randomInstance()
	states := make(chan State, 16)
	ip := netip.MustParseAddr("192.0.2.10")
	p, err := b.Publish(Service{Instance: instance, Port: 40001, Target: target.Target{Kind: target.IP, IP: ip}},
		func(s State) { states <- s })
	if err != nil {
		t.Fatal(err)
	}
	wantAnnounced(t, states, instance, "tci-192-0-2-10.local")

	e := browse(t, instance)
	if e.Port != 40001 || e.HostName != "tci-192-0-2-10.local." {
		t.Errorf("found port %d on %q, want 40001 on tci-192-0-2-10.local.", e.Port, e.HostName)
	}
	if len(e.AddrIPv4) != 1 || e.AddrIPv4[0].String() != "192.0.2.10" {
		t.Errorf("found IPv4 %v, want 192.0.2.10", e.AddrIPv4)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
}

// A local service is published under the program's own host name, with the
// addresses of the interface the question came in on.
func TestBuiltinMDNSLocal(t *testing.T) {
	needMDNS(t)
	list, err := localInterfaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 {
		t.Skip("this computer has no usable network interface")
	}
	b := NewBuiltin()
	defer b.Close()

	instance := randomInstance()
	states := make(chan State, 16)
	if _, err := b.Publish(Service{Instance: instance, Port: 40001}, func(s State) { states <- s }); err != nil {
		t.Fatal(err)
	}
	host := machineLabel(machineName()) + ".local"
	wantAnnounced(t, states, instance, host)

	e := browse(t, instance)
	if e.HostName != host+"." {
		t.Errorf("host = %q, want %q", e.HostName, host+".")
	}
	own := func(ip net.IP) bool {
		return slices.ContainsFunc(list, func(i ifaceAddr) bool { return i.addr.String() == ip.String() })
	}
	if !slices.ContainsFunc(e.AddrIPv4, own) {
		t.Errorf("found IPv4 %v, want one of %v", e.AddrIPv4, list)
	}
}
