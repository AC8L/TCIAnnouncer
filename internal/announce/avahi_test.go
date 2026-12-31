package announce

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/AC8L/TCIAnnouncer/internal/target"
)

// fakeAvahi stands in for avahi-daemon. It keeps a log of the calls, and hands
// every group that is committed to the test.
type fakeAvahi struct {
	events  chan avahiEvent
	commits chan *fakeGroup

	mu          sync.Mutex
	log         []string
	host        string
	groups      int
	serviceErrs []error // what the next AddService calls return
	addressErr  error
	groupErr    error
}

type fakeGroup struct {
	f      *fakeAvahi
	id     int
	states chan avahiGroupState
}

func (f *fakeAvahi) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fakeAvahi) add(format string, args ...any) {
	f.set(func() { f.log = append(f.log, fmt.Sprintf(format, args...)) })
}

func (f *fakeAvahi) HostNameFqdn() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.host, nil
}

// AlternativeServiceName makes "A" into "A #2", and "A #2" into "A #3".
func (f *fakeAvahi) AlternativeServiceName(name string) (string, error) {
	f.add("alternative %s", name)
	var base string
	var n int
	if _, err := fmt.Sscanf(name, "%s #%d", &base, &n); err != nil {
		return name + " #2", nil
	}
	return fmt.Sprintf("%s #%d", base, n+1), nil
}

func (f *fakeAvahi) NewGroup() (avahiGroup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.groupErr != nil {
		return nil, f.groupErr
	}
	f.groups++
	return &fakeGroup{f: f, id: f.groups, states: make(chan avahiGroupState, 4)}, nil
}

func (f *fakeAvahi) Events() <-chan avahiEvent { return f.events }

func (f *fakeAvahi) Close() error {
	f.add("close")
	return nil
}

func (g *fakeGroup) AddService(name, host string, port uint16) error {
	g.f.add("%d service %s %q %d", g.id, name, host, port)
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	if len(g.f.serviceErrs) == 0 {
		return nil
	}
	err := g.f.serviceErrs[0]
	g.f.serviceErrs = g.f.serviceErrs[1:]
	return err
}

func (g *fakeGroup) AddAddress(name string, ip netip.Addr) error {
	g.f.add("%d address %s %s", g.id, name, ip)
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	return g.f.addressErr
}

func (g *fakeGroup) Commit() error {
	g.f.add("%d commit", g.id)
	g.f.commits <- g
	return nil
}

func (g *fakeGroup) Reset() error {
	g.f.add("%d reset", g.id)
	return nil
}

func (g *fakeGroup) Free() error {
	g.f.add("%d free", g.id)
	return nil
}

func (g *fakeGroup) States() <-chan avahiGroupState { return g.states }

func (g *fakeGroup) send(code int) { g.states <- avahiGroupState{code: code} }

// committed returns the next group that was committed.
func (f *fakeAvahi) committed(t *testing.T) *fakeGroup {
	t.Helper()
	select {
	case g := <-f.commits:
		return g
	case <-time.After(2 * time.Second):
		t.Fatal("no group was committed")
		return nil
	}
}

// wantCalls checks the calls since the last time.
func (f *fakeAvahi) wantCalls(t *testing.T, want ...string) {
	t.Helper()
	var got []string
	f.set(func() { got, f.log = f.log, nil })
	if !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
}

func newTestAvahi(t *testing.T) (Backend, *fakeAvahi) {
	t.Helper()
	f := &fakeAvahi{events: make(chan avahiEvent), commits: make(chan *fakeGroup, 32), host: "pi.local"}
	b := newAvahiBackend(f)
	t.Cleanup(func() {
		b.Close()
		waitDone(t, b)
	})
	return b, f
}

// waitDone waits until the backend has no goroutine left.
func waitDone(t *testing.T, b Backend) {
	t.Helper()
	select {
	case <-b.(*avahiBackend).done:
	case <-time.After(2 * time.Second):
		t.Error("the backend left a goroutine behind")
	}
}

func publishAvahi(t *testing.T, b Backend, instance string, port int, host string) (Publication, <-chan State) {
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

func wantNoState(t *testing.T, states <-chan State) {
	t.Helper()
	select {
	case s := <-states:
		t.Errorf("unexpected state %+v", s)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestAvahiLocal(t *testing.T) {
	b, f := newTestAvahi(t)
	if b.Name() != "avahi" {
		t.Errorf("name = %q", b.Name())
	}
	_, states := publishAvahi(t, b, "A", 40001, "localhost")
	g := f.committed(t)
	f.wantCalls(t, `1 service A "" 40001`, "1 commit")
	g.send(groupRegistering)
	g.send(groupEstablished)
	wantAnnounced(t, states, "A", "pi.local")
}

func TestAvahiIP(t *testing.T) {
	b, f := newTestAvahi(t)
	_, states := publishAvahi(t, b, "A", 40001, "192.168.1.50")
	address, service := f.committed(t), f.committed(t)
	f.wantCalls(t,
		"1 address tci-192-168-1-50.local 192.168.1.50", "1 commit",
		`2 service A "tci-192-168-1-50.local" 40001`, "2 commit")

	// Without its address the service is of no use to a client.
	service.send(groupEstablished)
	wantNoState(t, states)
	address.send(groupEstablished)
	wantAnnounced(t, states, "A", "tci-192-168-1-50.local")
}

func TestAvahiHostname(t *testing.T) {
	b, f := newTestAvahi(t)
	_, states := publishAvahi(t, b, "A", 40001, "radio.example.com")
	g := f.committed(t)
	f.wantCalls(t, `1 service A "radio.example.com" 40001`, "1 commit")
	g.send(groupEstablished)
	wantAnnounced(t, states, "A", "radio.example.com")
}

func TestAvahiSharedAddress(t *testing.T) {
	b, f := newTestAvahi(t)
	p1, states1 := publishAvahi(t, b, "A", 40001, "192.168.1.50")
	address, service1 := f.committed(t), f.committed(t)
	address.send(groupEstablished)
	service1.send(groupEstablished)
	wantAnnounced(t, states1, "A", "tci-192-168-1-50.local")
	f.wantCalls(t,
		"1 address tci-192-168-1-50.local 192.168.1.50", "1 commit",
		`2 service A "tci-192-168-1-50.local" 40001`, "2 commit")

	p2, states2 := publishAvahi(t, b, "B", 40002, "192.168.1.50")
	f.committed(t).send(groupEstablished)
	wantAnnounced(t, states2, "B", "tci-192-168-1-50.local")
	f.wantCalls(t, `3 service B "tci-192-168-1-50.local" 40002`, "3 commit")

	p1.Close()
	f.wantCalls(t, "2 free")
	p1.Close()
	f.wantCalls(t)
	p2.Close()
	f.wantCalls(t, "3 free", "1 free")
}

func TestAvahiAddressRefused(t *testing.T) {
	b, f := newTestAvahi(t)
	f.set(func() { f.addressErr = errAvahiCollision })
	_, states := publishAvahi(t, b, "A", 40001, "192.168.1.50")
	wantError(t, states, "tci-192-168-1-50.local")
	f.wantCalls(t, "1 address tci-192-168-1-50.local 192.168.1.50", "1 free")

	// The next announcement for that address tries again.
	f.set(func() { f.addressErr = nil })
	publishAvahi(t, b, "B", 40002, "192.168.1.50")
	f.committed(t)
	f.committed(t)
}

func TestAvahiAddressFailsLater(t *testing.T) {
	b, f := newTestAvahi(t)
	_, states := publishAvahi(t, b, "A", 40001, "192.168.1.50")
	address, service := f.committed(t), f.committed(t)
	address.send(groupEstablished)
	service.send(groupEstablished)
	wantAnnounced(t, states, "A", "tci-192-168-1-50.local")
	address.states <- avahiGroupState{code: groupFailure, text: "x"}
	wantError(t, states, "x")
}

func TestAvahiCollisionByState(t *testing.T) {
	b, f := newTestAvahi(t)
	_, states := publishAvahi(t, b, "A", 40001, "localhost")
	f.committed(t).send(groupCollision)
	f.committed(t).send(groupEstablished)
	wantAnnounced(t, states, "A #2", "pi.local")
	f.wantCalls(t, `1 service A "" 40001`, "1 commit",
		"1 reset", "alternative A", `1 service A #2 "" 40001`, "1 commit")
}

func TestAvahiCollisionByError(t *testing.T) {
	b, f := newTestAvahi(t)
	f.set(func() { f.serviceErrs = []error{errAvahiCollision} })
	_, states := publishAvahi(t, b, "A", 40001, "localhost")
	f.committed(t).send(groupEstablished)
	wantAnnounced(t, states, "A #2", "pi.local")
	f.wantCalls(t, `1 service A "" 40001`,
		"1 reset", "alternative A", `1 service A #2 "" 40001`, "1 commit")
}

func TestAvahiCollisionGivesUp(t *testing.T) {
	b, f := newTestAvahi(t)
	_, states := publishAvahi(t, b, "A", 40001, "localhost")
	for range 10 {
		f.committed(t).send(groupCollision)
	}
	wantError(t, states, "name")
	if n := len(f.commits); n != 0 {
		t.Errorf("%d more attempts after giving up", n)
	}
}

func TestAvahiFailureState(t *testing.T) {
	b, f := newTestAvahi(t)
	_, states := publishAvahi(t, b, "A", 40001, "localhost")
	f.committed(t).states <- avahiGroupState{code: groupFailure, text: "x"}
	wantError(t, states, "x")
}

func TestAvahiCallFails(t *testing.T) {
	b, f := newTestAvahi(t)
	f.set(func() { f.groupErr = errors.New("too many objects") })
	_, states := publishAvahi(t, b, "A", 40001, "localhost")
	wantError(t, states, "too many objects")
}

func TestAvahiDaemonRestart(t *testing.T) {
	b, f := newTestAvahi(t)
	_, states1 := publishAvahi(t, b, "A", 40001, "192.168.1.50")
	f.committed(t).send(groupEstablished)
	f.committed(t).send(groupEstablished)
	wantAnnounced(t, states1, "A", "tci-192-168-1-50.local")
	_, states2 := publishAvahi(t, b, "B", 40002, "localhost")
	f.committed(t).send(groupEstablished)
	wantAnnounced(t, states2, "B", "pi.local")

	f.events <- daemonDown
	wantError(t, states1, "avahi-daemon")
	wantError(t, states2, "avahi-daemon")
	f.set(func() { f.log = nil })

	// One that is published meanwhile waits for the daemon too.
	_, states3 := publishAvahi(t, b, "C", 40003, "192.168.1.50")
	wantError(t, states3, "avahi-daemon")
	f.wantCalls(t)

	f.events <- daemonUp
	for range 4 { // one address, three services
		f.committed(t).send(groupEstablished)
	}
	for _, w := range []struct {
		states <-chan State
		name   string
		host   string
	}{
		{states1, "A", "tci-192-168-1-50.local"},
		{states2, "B", "pi.local"},
		{states3, "C", "tci-192-168-1-50.local"},
	} {
		s := next(t, w.states)
		if s == (State{}) { // "starting", unless the next state overtook it
			s = next(t, w.states)
		}
		if want := (State{Announced: true, Instance: w.name, HostTarget: w.host}); s != want {
			t.Errorf("state = %+v, want %+v", s, want)
		}
	}
	f.wantCalls(t,
		"4 address tci-192-168-1-50.local 192.168.1.50", "4 commit",
		`5 service A "tci-192-168-1-50.local" 40001`, "5 commit",
		`6 service B "" 40002`, "6 commit",
		`7 service C "tci-192-168-1-50.local" 40003`, "7 commit")
}

func TestAvahiConnectionLost(t *testing.T) {
	b, f := newTestAvahi(t)
	_, states := publishAvahi(t, b, "A", 40001, "localhost")
	f.committed(t).send(groupEstablished)
	wantAnnounced(t, states, "A", "pi.local")
	close(f.events)
	const lost = "the connection to avahi-daemon was lost: restart TCI Announcer"
	wantError(t, states, lost)

	_, later := publishAvahi(t, b, "B", 40002, "localhost")
	wantError(t, later, lost)
}

// Avahi renames this host when another one on the network has its name.
func TestAvahiHostRename(t *testing.T) {
	b, f := newTestAvahi(t)
	_, states := publishAvahi(t, b, "A", 40001, "localhost")
	f.committed(t).send(groupEstablished)
	wantAnnounced(t, states, "A", "pi.local")

	// Running without having left that state is no news.
	f.events <- serverRunning
	f.events <- serverBusy
	wantNoState(t, states)
	f.wantCalls(t, `1 service A "" 40001`, "1 commit")

	f.set(func() { f.host = "pi-2.local" })
	f.events <- serverRunning
	g := f.committed(t)
	f.wantCalls(t, "1 free", `2 service A "" 40001`, "2 commit")
	if s := next(t, states); s != (State{}) {
		t.Errorf("state = %+v, want none while it is published again", s)
	}
	g.send(groupEstablished)
	wantAnnounced(t, states, "A", "pi-2.local")

	f.events <- serverRunning
	wantNoState(t, states)
	f.wantCalls(t)
}

func TestAvahiServerRunsWhileDown(t *testing.T) {
	b, f := newTestAvahi(t)
	_, states := publishAvahi(t, b, "A", 40001, "localhost")
	f.committed(t)
	f.events <- serverBusy
	f.events <- daemonDown
	wantError(t, states, "avahi-daemon is not running")
	f.wantCalls(t, `1 service A "" 40001`, "1 commit", "1 free")
	f.events <- serverRunning
	wantNoState(t, states)
	f.wantCalls(t)
}

func TestAvahiNoStateAfterClose(t *testing.T) {
	b, f := newTestAvahi(t)
	p, states := publishAvahi(t, b, "A", 40001, "localhost")
	g := f.committed(t)
	p.Close()
	g.send(groupEstablished)
	wantNoState(t, states)
}

// Close may come before the publication's goroutine got to work.
func TestAvahiCloseRightAfterPublish(t *testing.T) {
	for range 200 {
		b, _ := newTestAvahi(t)
		publishAvahi(t, b, "A", 40001, "localhost")
		b.Close()
		waitDone(t, b)
		if t.Failed() {
			return
		}
	}
}

func TestAvahiClose(t *testing.T) {
	b, f := newTestAvahi(t)
	publishAvahi(t, b, "A", 40001, "192.168.1.50")
	f.committed(t)
	f.committed(t)
	publishAvahi(t, b, "B", 40002, "localhost")
	f.committed(t)
	f.wantCalls(t,
		"1 address tci-192-168-1-50.local 192.168.1.50", "1 commit",
		`2 service A "tci-192-168-1-50.local" 40001`, "2 commit",
		`3 service B "" 40002`, "3 commit")

	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	f.wantCalls(t, "2 free", "1 free", "3 free", "close")
	waitDone(t, b)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	f.wantCalls(t)

	if _, err := b.Publish(Service{Instance: "C", Port: 1}, func(State) {}); err == nil {
		t.Error("Publish after Close did not fail")
	}
}
