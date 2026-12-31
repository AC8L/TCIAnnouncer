// The Avahi backend: what to ask of avahi-daemon, and what to do when it
// reports a collision, a failure or a restart (design spec, section 5.1). It
// reaches the daemon only through avahiConn; the D-Bus side is in
// avahi_linux.go.

package announce

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sync"

	"github.com/AC8L/TCIAnnouncer/internal/target"
)

// maxCollisions is how many names in a row may be taken before giving up.
const maxCollisions = 10

type avahiConn interface {
	HostNameFqdn() (string, error)
	AlternativeServiceName(name string) (string, error)
	NewGroup() (avahiGroup, error)
	// Events delivers daemon-level events. It is closed when the connection
	// is lost for good.
	Events() <-chan avahiEvent
	Close() error
}

// avahiGroup is an entry group: records that are published and withdrawn
// together.
type avahiGroup interface {
	AddService(name, host string, port uint16) error // host "": this machine
	AddAddress(name string, ip netip.Addr) error
	Commit() error
	Reset() error
	Free() error
	States() <-chan avahiGroupState
}

type avahiEvent int

const (
	daemonUp      avahiEvent = iota // avahi-daemon appeared on the bus
	daemonDown                      // avahi-daemon left the bus
	serverBusy                      // the daemon is registering or changing its host name
	serverRunning                   // the daemon's host name is settled
)

// avahiGroupState is a StateChanged signal of an entry group.
type avahiGroupState struct {
	code int
	text string // what went wrong, with groupFailure
}

// The values are Avahi's own.
const (
	groupRegistering = 1
	groupEstablished = 2
	groupCollision   = 3
	groupFailure     = 4
)

var (
	// errAvahiCollision: the daemon itself already has that name, with other
	// data. (An identical record is no collision to Avahi.)
	errAvahiCollision = errors.New("name collision")

	errAvahiDown = errors.New("avahi-daemon is not running: this will be announced when it starts again")
	errAvahiLost = errors.New("the connection to avahi-daemon was lost: restart TCI Announcer")
)

type avahiBackend struct {
	c    avahiConn
	stop chan struct{} // closed by Close
	done chan struct{} // closed when every goroutine has ended
	wg   sync.WaitGroup

	mu     sync.Mutex // guards closed; never held while calling the daemon
	closed bool

	op    sync.Mutex // guards what follows and the publications; held while calling the daemon
	ended bool       // the connection is closed
	away  error      // why the daemon cannot be used now, nil when it can
	busy  bool       // the daemon left the running state
	pubs  []*avahiPub
	addrs map[netip.Addr]*avahiEntry // the proxy host records, shared by the publications
}

// avahiEntry is an entry group that is in use.
type avahiEntry struct {
	group       avahiGroup
	established bool
	dropped     bool
	stop        chan struct{} // closed when dropped
}

type avahiPub struct {
	b      *avahiBackend
	svc    Service
	states chan State // holds the latest state not yet handed to onState
	ctx    context.Context
	cancel context.CancelFunc

	// Guarded by b.op.
	service    *avahiEntry // nil: not published
	address    *avahiEntry // nil: needs no proxy host record, or not published
	name       string      // the instance name in use
	host       string      // the host given to the daemon, "" for this machine
	hostTarget string      // the SRV target that results
	collisions int         // in a row
	err        error
	reported   State
}

func newAvahiBackend(c avahiConn) Backend {
	b := &avahiBackend{
		c:     c,
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
		addrs: map[netip.Addr]*avahiEntry{},
	}
	b.wg.Go(b.watchDaemon)
	return b
}

func (b *avahiBackend) Name() string { return "avahi" }

func (b *avahiBackend) Publish(svc Service, onState func(State)) (Publication, error) {
	p := &avahiPub{b: b, svc: svc, states: make(chan State, 1)}
	p.ctx, p.cancel = context.WithCancel(context.Background())

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		p.cancel()
		return nil, errors.New("the announcer is shutting down")
	}
	b.wg.Go(func() { p.run(onState) })
	return p, nil
}

// run publishes the service, then hands over its states until it is closed.
func (p *avahiPub) run(onState func(State)) {
	b := p.b
	b.op.Lock()
	if b.ended || p.ctx.Err() != nil { // closed before it began
		b.op.Unlock()
		return
	}
	b.pubs = append(b.pubs, p)
	b.start(p)
	b.op.Unlock()

	for {
		select {
		case s := <-p.states:
			if p.ctx.Err() != nil {
				return
			}
			onState(s)
		case <-p.ctx.Done():
			return
		}
	}
}

// watchDaemon follows avahi-daemon as it goes, comes back and changes its host
// name.
func (b *avahiBackend) watchDaemon() {
	for {
		select {
		case e, ok := <-b.c.Events():
			b.op.Lock()
			switch {
			case b.ended:
			case !ok:
				b.away = errAvahiLost
				b.restart()
			default:
				b.daemonChanged(e)
			}
			b.op.Unlock()
			if !ok {
				return
			}
		case <-b.stop:
			return
		}
	}
}

// daemonChanged takes an event of the daemon. b.op is held.
func (b *avahiBackend) daemonChanged(e avahiEvent) {
	switch e {
	case daemonDown:
		b.away, b.busy = errAvahiDown, false
		b.restart()
	case daemonUp:
		b.away, b.busy = nil, false
		b.restart()
	case serverBusy:
		b.busy = true
	case serverRunning:
		// The host name may be another one now, and a service keeps the one
		// it was added with.
		if b.busy && b.away == nil {
			b.busy = false
			b.restart()
		}
	}
}

// restart drops every entry group and publishes everything again, or reports
// why that cannot be done now. b.op is held.
func (b *avahiBackend) restart() {
	for _, p := range b.pubs {
		b.withdraw(p)
	}
	for _, p := range b.pubs {
		b.start(p)
	}
}

// start publishes p from scratch. b.op is held.
func (b *avahiBackend) start(p *avahiPub) {
	p.name, p.collisions, p.err = p.svc.Instance, 0, nil
	if b.away != nil {
		b.fail(p, b.away)
		return
	}
	p.report()

	switch p.svc.Target.Kind {
	case target.Local:
		host, err := b.c.HostNameFqdn()
		if err != nil {
			b.fail(p, fmt.Errorf("avahi-daemon did not give this computer's name: %w", err))
			return
		}
		p.host, p.hostTarget = "", host
	case target.IP:
		p.host = target.ProxyLabel(p.svc.Target.IP) + ".local"
		p.hostTarget = p.host
		if err := b.useAddress(p); err != nil {
			b.fail(p, err)
			return
		}
	case target.Hostname:
		p.host, p.hostTarget = p.svc.Target.Host, p.svc.Target.Host
	}

	group, err := b.c.NewGroup()
	if err != nil {
		b.fail(p, refused(err))
		return
	}
	p.service = b.watch(group, func(s avahiGroupState) { b.serviceChanged(p, s) })
	b.addService(p)
}

// useAddress gives p the proxy host record for its IP, which it publishes
// unless another publication already did. b.op is held.
func (b *avahiBackend) useAddress(p *avahiPub) error {
	ip := p.svc.Target.IP
	if e := b.addrs[ip]; e != nil {
		p.address = e
		return nil
	}
	group, err := b.c.NewGroup()
	if err != nil {
		return refused(err)
	}
	if err = group.AddAddress(p.host, ip); err == nil {
		err = group.Commit()
	}
	if err != nil {
		group.Free()
		if errors.Is(err, errAvahiCollision) {
			return addressTaken(p.host)
		}
		return refused(err)
	}
	p.address = b.watch(group, func(s avahiGroupState) { b.addressChanged(ip, s) })
	b.addrs[ip] = p.address
	return nil
}

// addService adds the service under p.name, or under another name when that
// one is taken. b.op is held.
func (b *avahiBackend) addService(p *avahiPub) {
	for {
		err := p.service.group.AddService(p.name, p.host, uint16(p.svc.Port))
		if err == nil {
			err = p.service.group.Commit()
		}
		if err == nil {
			return
		}
		if !errors.Is(err, errAvahiCollision) {
			b.fail(p, refused(err))
			return
		}
		if !b.rename(p) {
			return
		}
	}
}

// rename empties the service group and picks the next name to try. It reports
// whether there is one. b.op is held.
func (b *avahiBackend) rename(p *avahiPub) bool {
	p.collisions++
	if p.collisions >= maxCollisions {
		b.fail(p, fmt.Errorf("the name %q and %d variations of it are already used on this network: choose another name", p.svc.Instance, maxCollisions-1))
		return false
	}
	err := p.service.group.Reset()
	if err == nil {
		p.name, err = b.c.AlternativeServiceName(p.name)
	}
	if err != nil {
		b.fail(p, refused(err))
		return false
	}
	return true
}

// serviceChanged takes a state of p's service group. b.op is held.
func (b *avahiBackend) serviceChanged(p *avahiPub, s avahiGroupState) {
	p.service.established = s.code == groupEstablished
	switch s.code {
	case groupEstablished:
		p.collisions = 0
		p.report()
	case groupCollision:
		p.report()
		if b.rename(p) {
			b.addService(p)
		}
	case groupFailure:
		b.fail(p, failed(s))
	}
}

// addressChanged takes a state of the group with the proxy host record for ip.
// b.op is held.
func (b *avahiBackend) addressChanged(ip netip.Addr, s avahiGroupState) {
	e := b.addrs[ip]
	e.established = s.code == groupEstablished
	var err error
	switch s.code {
	case groupCollision:
		err = addressTaken(target.ProxyLabel(ip) + ".local")
	case groupFailure:
		err = failed(s)
	}
	for _, p := range b.pubs {
		if p.address != e {
			continue
		}
		if err != nil {
			b.fail(p, err)
		} else {
			p.report()
		}
	}
}

// fail withdraws p and reports why. b.op is held.
func (b *avahiBackend) fail(p *avahiPub, err error) {
	b.withdraw(p)
	p.err = err
	p.report()
}

// withdraw frees p's service group, and the proxy host record if no other
// publication uses it. b.op is held.
func (b *avahiBackend) withdraw(p *avahiPub) error {
	var errs []error
	if p.service != nil {
		errs = append(errs, p.service.drop())
		p.service = nil
	}
	if e := p.address; e != nil {
		p.address = nil
		if !slices.ContainsFunc(b.pubs, func(q *avahiPub) bool { return q.address == e }) {
			delete(b.addrs, p.svc.Target.IP)
			errs = append(errs, e.drop())
		}
	}
	return errors.Join(errs...)
}

// watch hands the states of group to changed, with b.op held, until the entry
// is dropped. b.op is held.
func (b *avahiBackend) watch(group avahiGroup, changed func(avahiGroupState)) *avahiEntry {
	e := &avahiEntry{group: group, stop: make(chan struct{})}
	b.wg.Go(func() {
		for {
			select {
			case s := <-group.States():
				b.op.Lock()
				if !e.dropped {
					changed(s)
				}
				b.op.Unlock()
			case <-e.stop:
				return
			}
		}
	})
	return e
}

func (e *avahiEntry) drop() error {
	e.dropped = true
	close(e.stop)
	return e.group.Free()
}

// report leaves p's state for run to hand over, in place of any state still
// waiting, if it is news. b.op is held, so there is one sender.
func (p *avahiPub) report() {
	var s State
	switch {
	case p.err != nil:
		s.Err = p.err
	case p.service != nil && p.service.established && (p.address == nil || p.address.established):
		s = State{Announced: true, Instance: p.name, HostTarget: p.hostTarget}
	}
	if s == p.reported {
		return
	}
	p.reported = s
	select {
	case <-p.states:
	default:
	}
	p.states <- s
}

// Close withdraws the service.
func (p *avahiPub) Close() error {
	p.cancel()
	b := p.b
	b.op.Lock()
	defer b.op.Unlock()
	b.pubs = slices.DeleteFunc(b.pubs, func(q *avahiPub) bool { return q == p })
	return b.withdraw(p)
}

// Close withdraws every service and closes the connection.
func (b *avahiBackend) Close() error {
	b.mu.Lock()
	closed := b.closed
	b.closed = true
	b.mu.Unlock()
	if closed {
		return nil
	}
	close(b.stop)

	b.op.Lock()
	defer b.op.Unlock()
	b.ended = true
	var errs []error
	for _, p := range b.pubs {
		p.cancel()
		errs = append(errs, b.withdraw(p))
	}
	b.pubs = nil
	errs = append(errs, b.c.Close())

	// Not waited for here: an onState may be waiting for the caller of Close.
	go func() {
		b.wg.Wait()
		close(b.done)
	}()
	return errors.Join(errs...)
}

func refused(err error) error {
	return fmt.Errorf("avahi-daemon did not accept the announcement: %w", err)
}

func failed(s avahiGroupState) error {
	return fmt.Errorf("avahi-daemon could not announce this: %s", s.text)
}

func addressTaken(host string) error {
	return fmt.Errorf("the name %s is already used on this network for another address: stop the program that announces it", host)
}
