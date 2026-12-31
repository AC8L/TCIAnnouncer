package announce

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AC8L/TCIAnnouncer/internal/target"
)

// fakeNet stands in for zeroconf, the resolver and the network interfaces. It
// keeps a log of what was registered and withdrawn.
type fakeNet struct {
	mu          sync.Mutex
	log         []string
	registerErr error
	resolveErr  error
	addrs       []netip.Addr
	sig         string

	ifaces   []ifaceAddr    // this computer's usable interfaces
	routed   *net.Interface // the way to any other address
	def      *net.Interface // the way of the default route
	routeErr error

	failRegisters int           // fail this many registrations
	failLookups   int           // fail this many lookups
	slow          string        // a lookup of this name waits for its context
	waiting       chan struct{} // told when such a lookup starts
	interval      time.Duration // of the ticker; 0: the real one
}

func (f *fakeNet) add(format string, args ...any) {
	f.log = append(f.log, fmt.Sprintf(format, args...))
}

func (f *fakeNet) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// take returns the log so far and empties it.
func (f *fakeNet) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	log := f.log
	f.log = nil
	return log
}

type fakeServer struct {
	net  *fakeNet
	what string
}

func (s fakeServer) Shutdown() { s.net.set(func() { s.net.add("shutdown %s", s.what) }) }

// The interfaces of the fake computer.
var (
	en0 = net.Interface{Index: 4, Name: "en0"}
	en1 = net.Interface{Index: 7, Name: "en1"}
)

func on(iface net.Interface, addr string) ifaceAddr {
	return ifaceAddr{iface, netip.MustParseAddr(addr)}
}

// newFakeNet is a computer on one network: en0, 192.168.1.5.
func newFakeNet() *fakeNet {
	return &fakeNet{sig: "one", ifaces: []ifaceAddr{on(en0, "192.168.1.5")}, routed: &en0, def: &en0}
}

// reg is how a registration reads in the log. No iface: all interfaces.
func reg(instance string, port int, ip string, iface ...net.Interface) string {
	on := "all"
	if len(iface) > 0 {
		on = ""
		for _, i := range iface {
			on += i.Name
		}
	}
	label := target.ProxyLabel(netip.MustParseAddr(ip))
	return fmt.Sprintf("register %s %d %s %s on %s", instance, port, label, ip, on)
}

func stop(entry string) string { return "shutdown " + entry }

func (f *fakeNet) route(ip net.IP) (*net.Interface, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	own := ip.IsLoopback()
	for _, i := range f.ifaces {
		own = own || i.addr.String() == ip.String()
	}
	if ip.String() == defaultRouteProbe {
		return f.def, own, f.routeErr
	}
	return f.routed, own, f.routeErr
}

func (f *fakeNet) server(what string) (shutdowner, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.registerErr != nil {
		return nil, f.registerErr
	}
	if f.failRegisters > 0 {
		f.failRegisters--
		return nil, errors.New("register failed")
	}
	f.add("%s", what)
	return fakeServer{f, what}, nil
}

func (f *fakeNet) deps() builtinDeps {
	return builtinDeps{
		register: func(instance string, port int, label string, ip netip.Addr, ifaces []net.Interface) (shutdowner, error) {
			on := ""
			for _, i := range ifaces {
				on += i.Name
			}
			if len(ifaces) == 0 {
				on = "all"
			}
			return f.server(fmt.Sprintf("register %s %d %s %s on %s", instance, port, label, ip, on))
		},
		route: f.route,
		interfaces: func() ([]ifaceAddr, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return slices.Clone(f.ifaces), nil
		},
		resolve: func(ctx context.Context, host string) ([]netip.Addr, error) {
			f.mu.Lock()
			if f.slow == host {
				f.mu.Unlock()
				f.waiting <- struct{}{}
				<-ctx.Done()
				return nil, ctx.Err()
			}
			defer f.mu.Unlock()
			if f.failLookups > 0 {
				f.failLookups--
				return nil, errors.New("lookup timed out")
			}
			return f.addrs, f.resolveErr
		},
		ifaceSig: func() string {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.sig
		},
		interval: f.interval,
	}
}

func newTestBuiltin(t *testing.T) (*builtin, *fakeNet) {
	t.Helper()
	f := newFakeNet()
	b := newBuiltin(f.deps())
	t.Cleanup(func() { b.Close() })
	return b, f
}

// publish publishes and returns the publication and its state reports.
func publish(t *testing.T, b *builtin, instance string, port int, host string) (Publication, <-chan State) {
	t.Helper()
	tg, err := target.Classify(host)
	if err != nil {
		t.Fatal(err)
	}
	states := make(chan State, 16)
	p, err := b.Publish(Service{Instance: instance, Port: port, Target: tg}, func(s State) { states <- s })
	if err != nil {
		t.Fatal(err)
	}
	return p, states
}

func next(t *testing.T, states <-chan State) State {
	t.Helper()
	select {
	case s := <-states:
		return s
	case <-time.After(2 * time.Second):
		t.Fatal("no state reported")
		return State{}
	}
}

func wantAnnounced(t *testing.T, states <-chan State, instance, host string) {
	t.Helper()
	want := State{Announced: true, Instance: instance, HostTarget: host}
	if got := next(t, states); got != want {
		t.Errorf("state = %+v, want %+v", got, want)
	}
}

func wantError(t *testing.T, states <-chan State, contains string) {
	t.Helper()
	s := next(t, states)
	if s.Announced || s.Err == nil || !strings.Contains(s.Err.Error(), contains) {
		t.Errorf("state = %+v, want an error containing %q", s, contains)
	}
}

func wantLog(t *testing.T, f *fakeNet, want ...string) {
	t.Helper()
	if got := f.take(); !slices.Equal(got, want) {
		t.Errorf("log = %q, want %q", got, want)
	}
}

func ticks(b *builtin, n int) {
	for range n {
		b.tick()
	}
}

func addrs(s ...string) []netip.Addr {
	var list []netip.Addr
	for _, a := range s {
		list = append(list, netip.MustParseAddr(a))
	}
	return list
}

const self = "tci-192-168-1-5.local" // the SRV target of a local service

func TestLocalRegisters(t *testing.T) {
	b, f := newTestBuiltin(t)
	_, states := publish(t, b, "A", 40001, "localhost")
	wantAnnounced(t, states, "A", self)
	ticks(b, 12) // nothing changes: nothing is registered again
	wantLog(t, f, reg("A", 40001, "192.168.1.5", en0))
}

func TestIPRegistersProxy(t *testing.T) {
	b, f := newTestBuiltin(t)
	_, states := publish(t, b, "A", 40001, "192.168.1.50")
	wantAnnounced(t, states, "A", "tci-192-168-1-50.local")
	wantLog(t, f, reg("A", 40001, "192.168.1.50", en0))
}

func TestIPTargetRegistersOnRoutedInterface(t *testing.T) {
	b, f := newTestBuiltin(t)
	f.ifaces = append(f.ifaces, on(en1, "10.0.0.5"))
	f.routed = &en1
	_, states := publish(t, b, "A", 40001, "10.0.0.20")
	wantAnnounced(t, states, "A", "tci-10-0-0-20.local")
	wantLog(t, f, reg("A", 40001, "10.0.0.20", en1))
}

func TestIPTargetFallsBackToAllInterfaces(t *testing.T) {
	for name, change := range map[string]func(*fakeNet){
		"no route":             func(f *fakeNet) { f.routed, f.routeErr = nil, errors.New("no route to host") },
		"interface not usable": func(f *fakeNet) { f.routed = nil },
	} {
		t.Run(name, func(t *testing.T) {
			b, f := newTestBuiltin(t)
			change(f)
			_, states := publish(t, b, "A", 40001, "192.168.1.50")
			wantAnnounced(t, states, "A", "tci-192-168-1-50.local")
			wantLog(t, f, reg("A", 40001, "192.168.1.50"))
		})
	}
}

func TestLocalRegistersPerInterface(t *testing.T) {
	b, f := newTestBuiltin(t)
	f.ifaces = append(f.ifaces, on(en1, "10.0.0.5"))
	_, states := publish(t, b, "A", 40001, "localhost")
	wantAnnounced(t, states, "A", self)
	wantLog(t, f, reg("A", 40001, "192.168.1.5", en0), reg("A", 40001, "10.0.0.5", en1))
}

// The status names the address others most likely use: the default route's.
func TestLocalTargetFollowsDefaultRoute(t *testing.T) {
	b, f := newTestBuiltin(t)
	f.ifaces = append(f.ifaces, on(en1, "10.0.0.5"))
	f.def = &en1
	_, states := publish(t, b, "A", 40001, "localhost")
	wantAnnounced(t, states, "A", "tci-10-0-0-5.local")
	f.take()

	f.set(func() { f.def = nil }) // no default route: the first
	ticks(b, 6)
	wantAnnounced(t, states, "A", self)
	wantLog(t, f)
}

func TestLocalWaitsWithoutNetwork(t *testing.T) {
	b, f := newTestBuiltin(t)
	ifaces := f.ifaces
	f.ifaces = nil
	_, states := publish(t, b, "A", 40001, "localhost")
	want := "No network yet. It will be announced when one appears."
	if s := next(t, states); s.Announced || s.Err == nil || s.Err.Error() != want {
		t.Errorf("state = %+v, want the error %q", s, want)
	}
	wantLog(t, f)

	f.set(func() { f.ifaces = ifaces })
	ticks(b, 1)
	wantLog(t, f, reg("A", 40001, "192.168.1.5", en0))
	wantAnnounced(t, states, "A", self)
}

func TestTickFollowsInterfaceChange(t *testing.T) {
	b, f := newTestBuiltin(t)
	f.ifaces = append(f.ifaces, on(en1, "10.0.0.5"))
	_, states := publish(t, b, "A", 40001, "192.168.9.9")
	wantAnnounced(t, states, "A", "tci-192-168-9-9.local")
	f.take()

	ticks(b, 6) // the same answer
	wantLog(t, f)

	f.set(func() { f.routed = &en1 })
	ticks(b, 6)
	wantLog(t, f,
		stop(reg("A", 40001, "192.168.9.9", en0)),
		reg("A", 40001, "192.168.9.9", en1))
	wantAnnounced(t, states, "A", "tci-192-168-9-9.local")
}

func TestInterfaceGoneClosesItsRegistration(t *testing.T) {
	b, f := newTestBuiltin(t)
	f.ifaces = append(f.ifaces, on(en1, "10.0.0.5"))
	_, states := publish(t, b, "A", 40001, "localhost")
	wantAnnounced(t, states, "A", self)
	f.take()

	f.set(func() { f.sig, f.ifaces = "two", f.ifaces[:1] })
	ticks(b, 1)
	wantLog(t, f, stop(reg("A", 40001, "10.0.0.5", en1)))
	wantAnnounced(t, states, "A", self)
}

// An address of this computer is announced like "localhost", also when it
// becomes one only after publishing.
func TestOwnIPTargetIsLocal(t *testing.T) {
	b, f := newTestBuiltin(t)
	_, states := publish(t, b, "A", 40001, "10.0.0.5")
	wantAnnounced(t, states, "A", "tci-10-0-0-5.local")
	wantLog(t, f, reg("A", 40001, "10.0.0.5", en0))

	f.set(func() { f.sig, f.ifaces = "two", append(f.ifaces, on(en1, "10.0.0.5")) })
	ticks(b, 1)
	wantLog(t, f,
		stop(reg("A", 40001, "10.0.0.5", en0)),
		reg("A", 40001, "192.168.1.5", en0), reg("A", 40001, "10.0.0.5", en1))
}

func TestHostnameResolvingToOwnAddressIsLocal(t *testing.T) {
	for name, resolved := range map[string][]netip.Addr{
		"its network address": addrs("192.168.1.5"),
		"only loopback":       addrs("127.0.1.1"),
		"IPv6 loopback":       addrs("::1"),
	} {
		t.Run(name, func(t *testing.T) {
			b, f := newTestBuiltin(t)
			f.addrs = resolved
			_, states := publish(t, b, "A", 40001, "flexpad")
			wantAnnounced(t, states, "A", self)
			wantLog(t, f, reg("A", 40001, "192.168.1.5", en0))
		})
	}
}

func TestHostnameResolvesToProxy(t *testing.T) {
	for name, c := range map[string]struct {
		resolved []netip.Addr
		label    string
		ip       string
	}{
		"first IPv4 wins":   {addrs("2001:db8::1", "192.168.1.60", "192.168.1.61"), "tci-192-168-1-60", "192.168.1.60"},
		"IPv6 when no IPv4": {addrs("2001:db8::1"), "tci-2001-db8--1", "2001:db8::1"},
		"IPv4 in IPv6 form": {addrs("::ffff:192.168.1.62"), "tci-192-168-1-62", "192.168.1.62"},
		"zone dropped":      {addrs("fe80::1%en0"), "tci-fe80--1", "fe80::1"},
		"loopback skipped":  {addrs("127.0.1.1", "192.168.1.63"), "tci-192-168-1-63", "192.168.1.63"},
	} {
		t.Run(name, func(t *testing.T) {
			b, f := newTestBuiltin(t)
			f.addrs = c.resolved
			_, states := publish(t, b, "A", 40001, "flexpad")
			wantAnnounced(t, states, "A", c.label+".local")
			wantLog(t, f, reg("A", 40001, c.ip, en0))
		})
	}
}

func TestHostnameUnresolvedRetries(t *testing.T) {
	for name, c := range map[string]struct {
		err   error
		addrs []netip.Addr
	}{
		"lookup fails": {err: errors.New("no such host")},
		"no address":   {},
		"unspecified":  {addrs: addrs("0.0.0.0")},
	} {
		t.Run(name, func(t *testing.T) {
			b, f := newTestBuiltin(t)
			f.resolveErr, f.addrs = c.err, c.addrs
			_, states := publish(t, b, "A", 40001, "flexpad")
			wantError(t, states, "flexpad.local")
			wantLog(t, f)

			f.set(func() { f.resolveErr, f.addrs = nil, addrs("192.168.1.60") })
			ticks(b, 1) // 10 s: too soon
			wantLog(t, f)
			ticks(b, 1)
			wantLog(t, f, reg("A", 40001, "192.168.1.60", en0))
			wantAnnounced(t, states, "A", "tci-192-168-1-60.local")
		})
	}
}

func TestHostnameReResolveOnChange(t *testing.T) {
	b, f := newTestBuiltin(t)
	f.addrs = addrs("192.168.1.60")
	_, states := publish(t, b, "A", 40001, "flexpad")
	wantAnnounced(t, states, "A", "tci-192-168-1-60.local")
	f.take()

	ticks(b, 6) // same address
	wantLog(t, f)

	f.set(func() { f.addrs = addrs("192.168.1.70") })
	ticks(b, 5) // too soon
	wantLog(t, f)
	ticks(b, 1)
	wantLog(t, f,
		stop(reg("A", 40001, "192.168.1.60", en0)),
		reg("A", 40001, "192.168.1.70", en0))
	wantAnnounced(t, states, "A", "tci-192-168-1-70.local")

	f.set(func() { f.resolveErr = errors.New("no such host") })
	ticks(b, 6)
	wantLog(t, f, stop(reg("A", 40001, "192.168.1.70", en0)))
	wantError(t, states, "flexpad.local")
}

// A change of interfaces is acted on at once, and only what depends on it is
// registered again.
func TestInterfaceChangeReRegistersWhatChanged(t *testing.T) {
	b, f := newTestBuiltin(t)
	f.routed = nil
	_, first := publish(t, b, "A", 40001, "localhost")
	wantAnnounced(t, first, "A", self)
	_, second := publish(t, b, "B", 50001, "192.168.1.50")
	wantAnnounced(t, second, "B", "tci-192-168-1-50.local")
	f.take()

	ticks(b, 1)
	wantLog(t, f)

	// The one on all interfaces has to learn of the new set.
	f.set(func() { f.sig = "two" })
	ticks(b, 1)
	wantLog(t, f, stop(reg("B", 50001, "192.168.1.50")), reg("B", 50001, "192.168.1.50"))
	wantAnnounced(t, second, "B", "tci-192-168-1-50.local")

	f.set(func() { f.sig, f.ifaces = "three", []ifaceAddr{on(en0, "192.168.1.6")} })
	ticks(b, 1)
	wantLog(t, f,
		stop(reg("A", 40001, "192.168.1.5", en0)), reg("A", 40001, "192.168.1.6", en0),
		stop(reg("B", 50001, "192.168.1.50")), reg("B", 50001, "192.168.1.50"))
	wantAnnounced(t, first, "A", "tci-192-168-1-6.local")
}

func TestRegisterErrorIsState(t *testing.T) {
	b, f := newTestBuiltin(t)
	f.registerErr = errors.New("no supported interface")
	_, states := publish(t, b, "A", 40001, "localhost")
	wantError(t, states, "no supported interface")

	ticks(b, 3)
	wantLog(t, f)

	f.set(func() { f.registerErr, f.sig = nil, "two" })
	ticks(b, 1)
	wantLog(t, f, reg("A", 40001, "192.168.1.5", en0))
	wantAnnounced(t, states, "A", self)
}

func TestCloseKeepsSharedLocalAddress(t *testing.T) {
	b, f := newTestBuiltin(t)
	first, a := publish(t, b, "A", 40001, "localhost")
	wantAnnounced(t, a, "A", self)
	_, c := publish(t, b, "C", 50001, "localhost")
	wantAnnounced(t, c, "C", self)
	f.take()

	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	wantLog(t, f,
		stop(reg("A", 40001, "192.168.1.5", en0)),
		stop(reg("C", 50001, "192.168.1.5", en0)),
		reg("C", 50001, "192.168.1.5", en0))
}

// Closing a registration sends a goodbye for its address record, so another
// announcement that uses the same record must be sent again.
func TestCloseKeepsSharedAddress(t *testing.T) {
	b, f := newTestBuiltin(t)
	first, a := publish(t, b, "A", 40001, "192.168.1.50")
	wantAnnounced(t, a, "A", "tci-192-168-1-50.local")
	_, other := publish(t, b, "B", 50001, "192.168.1.51")
	wantAnnounced(t, other, "B", "tci-192-168-1-51.local")
	_, c := publish(t, b, "C", 50001, "192.168.1.50")
	wantAnnounced(t, c, "C", "tci-192-168-1-50.local")
	f.take()

	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	wantLog(t, f,
		stop(reg("A", 40001, "192.168.1.50", en0)),
		stop(reg("C", 50001, "192.168.1.50", en0)),
		reg("C", 50001, "192.168.1.50", en0))
	wantAnnounced(t, c, "C", "tci-192-168-1-50.local")
}

// The other ways a registration is withdrawn send the same goodbye.
func TestLookupFailureKeepsSharedAddress(t *testing.T) {
	b, f := newTestBuiltin(t)
	f.addrs = addrs("192.168.1.60")
	_, first := publish(t, b, "A", 40001, "flexpad")
	wantAnnounced(t, first, "A", "tci-192-168-1-60.local")
	_, second := publish(t, b, "B", 50001, "flexpad")
	wantAnnounced(t, second, "B", "tci-192-168-1-60.local")
	f.take()

	ticks(b, 5)
	f.set(func() { f.failLookups = 1 }) // A's lookup fails, B's succeeds
	ticks(b, 1)
	wantLog(t, f,
		stop(reg("A", 40001, "192.168.1.60", en0)),
		stop(reg("B", 50001, "192.168.1.60", en0)),
		reg("B", 50001, "192.168.1.60", en0))
	wantError(t, first, "flexpad.local")
	wantAnnounced(t, second, "B", "tci-192-168-1-60.local")
}

func TestAddressChangeKeepsSharedAddress(t *testing.T) {
	b, f := newTestBuiltin(t)
	f.addrs = addrs("192.168.1.60")
	_, moving := publish(t, b, "A", 40001, "flexpad")
	wantAnnounced(t, moving, "A", "tci-192-168-1-60.local")
	_, fixed := publish(t, b, "B", 50001, "192.168.1.60")
	wantAnnounced(t, fixed, "B", "tci-192-168-1-60.local")
	f.take()

	f.set(func() { f.addrs = addrs("192.168.1.70") })
	ticks(b, 6)
	wantLog(t, f,
		stop(reg("A", 40001, "192.168.1.60", en0)),
		reg("A", 40001, "192.168.1.70", en0),
		stop(reg("B", 50001, "192.168.1.60", en0)),
		reg("B", 50001, "192.168.1.60", en0))
	wantAnnounced(t, moving, "A", "tci-192-168-1-70.local")
	wantAnnounced(t, fixed, "B", "tci-192-168-1-60.local")
}

func TestFailedReRegistrationKeepsSharedAddress(t *testing.T) {
	b, f := newTestBuiltin(t)
	f.routed = nil // on all interfaces: every change of them registers again
	_, first := publish(t, b, "A", 40001, "192.168.1.50")
	wantAnnounced(t, first, "A", "tci-192-168-1-50.local")
	_, second := publish(t, b, "B", 50001, "192.168.1.50")
	wantAnnounced(t, second, "B", "tci-192-168-1-50.local")
	f.take()

	f.set(func() { f.sig, f.failRegisters = "two", 1 })
	ticks(b, 1)
	wantLog(t, f,
		stop(reg("A", 40001, "192.168.1.50")),
		// sent again because A's goodbye withdrew the address
		stop(reg("B", 50001, "192.168.1.50")),
		reg("B", 50001, "192.168.1.50"),
		// and again for the interface change
		stop(reg("B", 50001, "192.168.1.50")),
		reg("B", 50001, "192.168.1.50"))
	wantError(t, first, "register failed")
}

// returns fails the test when f has not returned after a second.
func returns(t *testing.T, what string, f func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(time.Second):
		t.Fatalf("%s is waiting for an unrelated lookup", what)
	}
}

func TestCloseDoesNotWaitForOtherLookups(t *testing.T) {
	f := newFakeNet()
	f.slow, f.waiting = "slow.local", make(chan struct{}, 1)
	b := newBuiltin(f.deps())
	// Not deferred: after a failure here, Close would hang too.
	other, states := publish(t, b, "A", 40001, "localhost")
	wantAnnounced(t, states, "A", self)
	publish(t, b, "B", 50001, "slow")
	<-f.waiting

	returns(t, "Close of a publication", other.Close)
	returns(t, "Close of the backend", b.Close)
}

func TestBackendCloseEndsLookupOfTick(t *testing.T) {
	f := newFakeNet()
	f.interval, f.waiting = time.Millisecond, make(chan struct{}, 1)
	f.resolveErr = errors.New("no such host")
	b := newBuiltin(f.deps())
	_, states := publish(t, b, "A", 40001, "flexpad")
	wantError(t, states, "flexpad.local")

	f.set(func() { f.slow = "flexpad.local" })
	<-f.waiting // the ticker's retry
	returns(t, "Close of the backend", b.Close)
}

func TestCloseShutsDown(t *testing.T) {
	b, f := newTestBuiltin(t)
	first, a := publish(t, b, "A", 40001, "localhost")
	wantAnnounced(t, a, "A", self)
	_, second := publish(t, b, "B", 50001, "192.168.1.50")
	wantAnnounced(t, second, "B", "tci-192-168-1-50.local")
	f.take()

	for range 2 {
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
	}
	wantLog(t, f, stop(reg("A", 40001, "192.168.1.5", en0)))

	f.set(func() { f.routed = &en1 })
	ticks(b, 6)
	wantLog(t, f, stop(reg("B", 50001, "192.168.1.50", en0)), reg("B", 50001, "192.168.1.50", en1))

	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	wantLog(t, f, stop(reg("B", 50001, "192.168.1.50", en1)))
	select {
	case <-b.done:
	default:
		t.Error("the ticker goroutine is still running after Close")
	}
	ticks(b, 1)
	wantLog(t, f)
	if _, err := b.Publish(Service{Instance: "C", Port: 1}, func(State) {}); err == nil {
		t.Error("Publish on a closed backend did not fail")
	}
}

func TestOneInterfaceFailingDoesNotStopTheOthers(t *testing.T) {
	b, f := newTestBuiltin(t)
	f.ifaces = append(f.ifaces, on(en1, "10.0.0.5"))
	f.failRegisters = 1 // en0
	_, states := publish(t, b, "A", 40001, "localhost")
	wantAnnounced(t, states, "A", "tci-10-0-0-5.local")
	wantLog(t, f, reg("A", 40001, "10.0.0.5", en1))

	ticks(b, 6) // tried again; the one that works is left alone
	wantLog(t, f, reg("A", 40001, "192.168.1.5", en0))
	wantAnnounced(t, states, "A", self)
}
