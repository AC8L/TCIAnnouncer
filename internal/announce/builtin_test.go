package announce

import (
	"context"
	"errors"
	"fmt"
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
		register: func(instance string, port int) (shutdowner, error) {
			return f.server(fmt.Sprintf("register %s %d", instance, port))
		},
		registerProxy: func(instance string, port int, label string, ip netip.Addr) (shutdowner, error) {
			return f.server(fmt.Sprintf("proxy %s %d %s %s", instance, port, label, ip))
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
		hostname: func() string { return "Mac.lan" },
		interval: f.interval,
	}
}

func newTestBuiltin(t *testing.T) (*builtin, *fakeNet) {
	t.Helper()
	f := &fakeNet{sig: "one"}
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

func TestLocalRegisters(t *testing.T) {
	b, f := newTestBuiltin(t)
	_, states := publish(t, b, "A", 40001, "localhost")
	wantAnnounced(t, states, "A", "mac.local")
	ticks(b, 12) // nothing changes: nothing is registered again
	wantLog(t, f, "register A 40001")
}

func TestIPRegistersProxy(t *testing.T) {
	b, f := newTestBuiltin(t)
	_, states := publish(t, b, "A", 40001, "192.168.1.50")
	wantAnnounced(t, states, "A", "tci-192-168-1-50.local")
	wantLog(t, f, "proxy A 40001 tci-192-168-1-50 192.168.1.50")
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
			wantLog(t, f, "proxy A 40001 "+c.label+" "+c.ip)
		})
	}
}

func TestHostnameUnresolvedRetries(t *testing.T) {
	for name, c := range map[string]struct {
		err   error
		addrs []netip.Addr
	}{
		"lookup fails":  {err: errors.New("no such host")},
		"no address":    {},
		"only loopback": {addrs: addrs("127.0.1.1")},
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
			wantLog(t, f, "proxy A 40001 tci-192-168-1-60 192.168.1.60")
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
		"shutdown proxy A 40001 tci-192-168-1-60 192.168.1.60",
		"proxy A 40001 tci-192-168-1-70 192.168.1.70")
	wantAnnounced(t, states, "A", "tci-192-168-1-70.local")

	f.set(func() { f.resolveErr = errors.New("no such host") })
	ticks(b, 6)
	wantLog(t, f, "shutdown proxy A 40001 tci-192-168-1-70 192.168.1.70")
	wantError(t, states, "flexpad.local")
}

func TestInterfaceChangeReRegistersAll(t *testing.T) {
	b, f := newTestBuiltin(t)
	_, first := publish(t, b, "A", 40001, "localhost")
	wantAnnounced(t, first, "A", "mac.local")
	_, second := publish(t, b, "B", 50001, "192.168.1.50")
	wantAnnounced(t, second, "B", "tci-192-168-1-50.local")
	f.take()

	ticks(b, 1)
	wantLog(t, f)

	f.set(func() { f.sig = "two" })
	ticks(b, 1)
	wantLog(t, f,
		"shutdown register A 40001", "register A 40001",
		"shutdown proxy B 50001 tci-192-168-1-50 192.168.1.50", "proxy B 50001 tci-192-168-1-50 192.168.1.50")
	wantAnnounced(t, first, "A", "mac.local")
	wantAnnounced(t, second, "B", "tci-192-168-1-50.local")

	ticks(b, 1)
	wantLog(t, f)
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
	wantLog(t, f, "register A 40001")
	wantAnnounced(t, states, "A", "mac.local")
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
		"shutdown proxy A 40001 tci-192-168-1-50 192.168.1.50",
		"shutdown proxy C 50001 tci-192-168-1-50 192.168.1.50",
		"proxy C 50001 tci-192-168-1-50 192.168.1.50")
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
		"shutdown proxy A 40001 tci-192-168-1-60 192.168.1.60",
		"shutdown proxy B 50001 tci-192-168-1-60 192.168.1.60",
		"proxy B 50001 tci-192-168-1-60 192.168.1.60")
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
		"shutdown proxy A 40001 tci-192-168-1-60 192.168.1.60",
		"proxy A 40001 tci-192-168-1-70 192.168.1.70",
		"shutdown proxy B 50001 tci-192-168-1-60 192.168.1.60",
		"proxy B 50001 tci-192-168-1-60 192.168.1.60")
	wantAnnounced(t, moving, "A", "tci-192-168-1-70.local")
	wantAnnounced(t, fixed, "B", "tci-192-168-1-60.local")
}

func TestFailedReRegistrationKeepsSharedAddress(t *testing.T) {
	b, f := newTestBuiltin(t)
	_, first := publish(t, b, "A", 40001, "192.168.1.50")
	wantAnnounced(t, first, "A", "tci-192-168-1-50.local")
	_, second := publish(t, b, "B", 50001, "192.168.1.50")
	wantAnnounced(t, second, "B", "tci-192-168-1-50.local")
	f.take()

	f.set(func() { f.sig, f.failRegisters = "two", 1 })
	ticks(b, 1)
	wantLog(t, f,
		"shutdown proxy A 40001 tci-192-168-1-50 192.168.1.50",
		// sent again because A's goodbye withdrew the address
		"shutdown proxy B 50001 tci-192-168-1-50 192.168.1.50",
		"proxy B 50001 tci-192-168-1-50 192.168.1.50",
		// and again for the interface change
		"shutdown proxy B 50001 tci-192-168-1-50 192.168.1.50",
		"proxy B 50001 tci-192-168-1-50 192.168.1.50")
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
	f := &fakeNet{sig: "one", slow: "slow.local", waiting: make(chan struct{}, 1)}
	b := newBuiltin(f.deps())
	// Not deferred: after a failure here, Close would hang too.
	other, states := publish(t, b, "A", 40001, "localhost")
	wantAnnounced(t, states, "A", "mac.local")
	publish(t, b, "B", 50001, "slow")
	<-f.waiting

	returns(t, "Close of a publication", other.Close)
	returns(t, "Close of the backend", b.Close)
}

func TestBackendCloseEndsLookupOfTick(t *testing.T) {
	f := &fakeNet{sig: "one", interval: time.Millisecond, waiting: make(chan struct{}, 1)}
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
	wantAnnounced(t, a, "A", "mac.local")
	_, second := publish(t, b, "B", 50001, "192.168.1.50")
	wantAnnounced(t, second, "B", "tci-192-168-1-50.local")
	f.take()

	for range 2 {
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
	}
	wantLog(t, f, "shutdown register A 40001")

	f.set(func() { f.sig = "two" })
	ticks(b, 1)
	wantLog(t, f, "shutdown proxy B 50001 tci-192-168-1-50 192.168.1.50", "proxy B 50001 tci-192-168-1-50 192.168.1.50")

	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	wantLog(t, f, "shutdown proxy B 50001 tci-192-168-1-50 192.168.1.50")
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
