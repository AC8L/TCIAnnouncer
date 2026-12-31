// The built-in responder: github.com/libp2p/zeroconf/v2 (design spec, section
// 5.1). It reads the network interfaces only when a service is registered, and
// puts ".local" on the end of any host name, so this backend watches the
// interfaces and resolves host names itself.
//
// Each registration is a proxy host record tci-<ip>.local, never this
// computer's own host name, which belongs to the system's responder (section 3,
// "Interfaces"). A remote server is registered on the interface the system
// reaches it through; a server on this computer once on each interface, with
// that interface's address.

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
	"time"

	"github.com/libp2p/zeroconf/v2"

	"github.com/AC8L/TCIAnnouncer/internal/target"
)

const (
	tickEvery      = 10 * time.Second
	retryTicks     = 2 // an unresolved name: 20 s, the first step past 15 s
	refreshTicks   = 6 // everything else: 60 s
	resolveTimeout = 5 * time.Second
	recordTTL      = 120 // seconds
)

// defaultRouteProbe is an address reserved for documentation: the way to it is
// the default route's.
const defaultRouteProbe = "192.0.2.1"

var errNoNetwork = errors.New("No network yet. It will be announced when one appears.")

type shutdowner interface{ Shutdown() }

// builtinDeps is what the backend needs from the outside world.
type builtinDeps struct {
	// register publishes a proxy host record and its service on ifaces; on all
	// interfaces when there are none.
	register   func(instance string, port int, hostLabel string, ip netip.Addr, ifaces []net.Interface) (shutdowner, error)
	route      func(ip net.IP) (iface *net.Interface, own bool, err error) // routeFor
	interfaces func() ([]ifaceAddr, error)                                 // localInterfaces
	resolve    func(ctx context.Context, host string) ([]netip.Addr, error)
	ifaceSig   func() string // changes when the interface addresses change
	interval   time.Duration // between ticks; 0: tickEvery
}

// record is what one registration publishes, and where. A registration stays
// as long as its record is wanted.
type record struct {
	host  string     // the SRV target, "tci-<ip>.local"
	ip    netip.Addr // the address in the proxy record
	iface int        // the index of its only interface; 0: all interfaces
	name  string     // that interface's name
	sig   string     // the addresses there; a change needs a new announcement
}

// plan is a record to publish.
type plan struct {
	record
	ifaces []net.Interface // empty: all
}

// goodbye is a withdrawn address record: clients on that interface (0: on all)
// have dropped the address of host.
type goodbye struct {
	host  string
	iface int
}

// drops says whether g withdrew the address that r announced.
func (g goodbye) drops(r record) bool {
	return g.host == r.host && (g.iface == 0 || r.iface == 0 || g.iface == r.iface)
}

// registration is a plan that was carried out.
type registration struct {
	plan
	server shutdowner
}

func newPlan(ip netip.Addr, iface *net.Interface, sig string) plan {
	p := plan{record: record{host: target.ProxyLabel(ip) + ".local", ip: ip, sig: sig}}
	if iface != nil {
		p.iface, p.name, p.ifaces = iface.Index, iface.Name, []net.Interface{*iface}
	}
	return p
}

type builtin struct {
	d    builtinDeps
	stop chan struct{}
	done chan struct{} // closed when the ticker goroutine has ended

	mu     sync.Mutex // guards pubs and closed; never held while taking a pub's mu
	pubs   []*builtinPub
	closed bool
}

type builtinPub struct {
	b      *builtin
	svc    Service
	states chan State // holds the latest state not yet handed to onState
	ctx    context.Context
	cancel context.CancelFunc

	// mu guards what follows. It is held while registering, never during a
	// lookup, and no other publication's mu is taken while it is held.
	mu      sync.Mutex
	started bool
	busy    bool // an attempt is under way
	closed  bool
	regs    []registration
	primary string // the SRV target to report, of those in regs
	waiting bool   // there was no network to announce on
	sig     string // the interfaces at the last attempt
	ticks   int    // ticks since the last attempt
}

// NewBuiltin returns the built-in mDNS responder.
func NewBuiltin() Backend {
	return newBuiltin(builtinDeps{
		register:   zeroconfRegister,
		route:      routeFor,
		interfaces: localInterfaces,
		resolve:    lookupHost,
		ifaceSig:   interfaceSignature,
	})
}

func newBuiltin(d builtinDeps) *builtin {
	b := &builtin{d: d, stop: make(chan struct{}), done: make(chan struct{})}
	every := d.interval
	if every == 0 {
		every = tickEvery
	}
	go func() {
		defer close(b.done)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				b.tick()
			case <-b.stop:
				return
			}
		}
	}()
	return b
}

func (b *builtin) Name() string { return "builtin" }

func (b *builtin) Publish(svc Service, onState func(State)) (Publication, error) {
	p := &builtinPub{b: b, svc: svc, states: make(chan State, 1)}
	p.ctx, p.cancel = context.WithCancel(context.Background())

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		p.cancel()
		return nil, errors.New("the announcer is shutting down")
	}
	b.pubs = append(b.pubs, p)
	go p.run(onState)
	return p, nil
}

// run registers the service, then hands over its states until it is closed.
func (p *builtinPub) run(onState func(State)) {
	sig := p.b.d.ifaceSig()
	p.mu.Lock()
	first := !p.closed
	if first {
		p.started = true
		p.begin(sig)
	}
	p.mu.Unlock()
	if first {
		p.attempt(sig)
	}

	for {
		select {
		case s := <-p.states:
			onState(s)
		case <-p.ctx.Done():
			return
		}
	}
}

// tick is one 10 s step: the interface check and the timers.
func (b *builtin) tick() {
	sig := b.d.ifaceSig()
	for _, p := range b.list() {
		p.tick(sig)
	}
}

func (b *builtin) list() []*builtinPub {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.pubs)
}

func (p *builtinPub) tick(sig string) {
	if p.due(sig) {
		p.attempt(sig)
	}
}

// due counts a tick and says whether it is time for an attempt.
func (p *builtinPub) due(sig string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.started || p.busy || p.closed || p.ctx.Err() != nil {
		return false
	}
	p.ticks++
	timer := refreshTicks
	switch {
	case p.waiting:
		timer = 1
	case len(p.regs) == 0 && p.svc.Target.Kind == target.Hostname:
		timer = retryTicks
	}
	if sig == p.sig && p.ticks < timer {
		return false
	}
	p.begin(sig)
	return true
}

// begin marks the start of an attempt. p.mu is held.
func (p *builtinPub) begin(sig string) {
	p.busy, p.sig, p.ticks = true, sig, 0
}

// attempt brings the registrations up to date after begin: it finds what should
// be published where, and registers the difference. p.mu is not held: a lookup
// takes seconds.
func (p *builtinPub) attempt(sig string) {
	plans, primary, err := p.plans(sig)
	p.b.resend(p.apply(plans, primary, err))
}

// plans says what this publication should have registered now, and which of
// those SRV targets to report.
func (p *builtinPub) plans(sig string) (plans []plan, primary string, err error) {
	ip := p.svc.Target.IP
	switch p.svc.Target.Kind {
	case target.Local:
		return p.b.localPlans()
	case target.Hostname:
		if ip, err = p.resolve(); err != nil {
			return nil, "", err
		}
	}
	iface, own, err := p.b.d.route(ip.AsSlice())
	switch {
	case own:
		return p.b.localPlans()
	case err != nil || iface == nil:
		one := newPlan(ip, nil, sig)
		return []plan{one}, one.host, nil
	}
	var at string
	list, _ := p.b.d.interfaces()
	for _, i := range list {
		if i.iface.Index == iface.Index {
			at = i.addr.String()
		}
	}
	one := newPlan(ip, iface, at)
	return []plan{one}, one.host, nil
}

// localPlans is one registration for each interface, with its own address.
func (b *builtin) localPlans() (plans []plan, primary string, err error) {
	list, err := b.d.interfaces()
	if err != nil {
		return nil, "", fmt.Errorf("cannot read the network interfaces: %w", err)
	}
	if len(list) == 0 {
		return nil, "", errNoNetwork
	}
	def, _, _ := b.d.route(net.ParseIP(defaultRouteProbe))
	for _, i := range list {
		one := newPlan(i.addr, &i.iface, i.addr.String())
		if primary == "" || def != nil && def.Index == i.iface.Index {
			primary = one.host
		}
		plans = append(plans, one)
	}
	return plans, primary, nil
}

// apply ends an attempt: it withdraws the registrations no longer wanted and
// adds the missing ones. It returns the address records it has withdrawn and
// not announced there again.
func (p *builtinPub) apply(plans []plan, primary string, err error) (gone []goodbye) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.busy = false
	if p.closed || p.ctx.Err() != nil { // closing: a lookup was cut short
		return nil
	}
	p.waiting = errors.Is(err, errNoNetwork)

	var kept, stale []registration
	for _, r := range p.regs {
		if slices.ContainsFunc(plans, func(w plan) bool { return w.record == r.record }) {
			kept = append(kept, r)
		} else {
			stale = append(stale, r)
		}
	}
	for _, r := range stale {
		r.server.Shutdown()
	}
	before := p.primary
	p.regs, p.primary = kept, primary

	var opened []record
	var failed error
	for _, w := range plans {
		if slices.ContainsFunc(kept, func(r registration) bool { return r.record == w.record }) {
			continue
		}
		if e := p.open(w); e != nil {
			failed = e
		} else {
			opened = append(opened, w.record)
		}
	}
	for _, r := range stale {
		again := func(o record) bool { return o.host == r.host && (o.iface == r.iface || o.iface == 0) }
		if !slices.ContainsFunc(opened, again) {
			gone = append(gone, goodbye{r.host, r.iface})
		}
	}

	switch {
	case err != nil:
		p.report(State{Err: err})
	case len(stale) > 0 || len(opened) > 0 || failed != nil || primary != before:
		p.reportRegs(failed)
	}
	return gone
}

// open carries w out. p.mu is held.
func (p *builtinPub) open(w plan) error {
	server, err := p.b.d.register(p.svc.Instance, p.svc.Port, target.ProxyLabel(w.ip), w.ip, w.ifaces)
	if err != nil {
		return fmt.Errorf("cannot announce on this network, check that this computer is connected: %w", err)
	}
	p.regs = append(p.regs, registration{w, server})
	return nil
}

// reportRegs reports what is registered; with nothing registered, why: failed.
// p.mu is held.
func (p *builtinPub) reportRegs(failed error) {
	if len(p.regs) == 0 {
		p.report(State{Err: failed})
		return
	}
	host := p.regs[0].host
	if slices.ContainsFunc(p.regs, func(r registration) bool { return r.host == p.primary }) {
		host = p.primary
	}
	p.report(State{Announced: true, Instance: p.svc.Instance, HostTarget: host})
}

// resend registers again every registration that lost its address to one of
// the goodbyes. A goodbye withdraws the address record along with the service,
// so it has to follow every withdrawal of a record that others may share. No mu
// is held.
func (b *builtin) resend(gone []goodbye) {
	for ; len(gone) > 0; gone = gone[1:] {
		for _, q := range b.list() {
			gone = append(gone, q.reopen(gone[0])...)
		}
	}
}

// reopen withdraws and registers again what q has that g dropped. It returns
// the goodbyes of the registrations that were lost doing so.
func (q *builtinPub) reopen(g goodbye) (lost []goodbye) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return nil
	}
	var again []plan
	q.regs = slices.DeleteFunc(q.regs, func(r registration) bool {
		if !g.drops(r.record) {
			return false
		}
		// q's own PTR and SRV vanish from clients for about a second. That is
		// known: the library can only send an address with a new
		// registration, and registering before the old goodbye would let that
		// goodbye withdraw the service and address again.
		r.server.Shutdown()
		again = append(again, r.plan)
		return true
	})
	var failed error
	for _, w := range again {
		if err := q.open(w); err != nil {
			failed, lost = err, append(lost, goodbye{w.host, w.iface})
		}
	}
	if len(again) > 0 {
		q.reportRegs(failed)
	}
	return lost
}

// withdraw shuts every registration down and returns their goodbyes. p.mu is
// held.
func (p *builtinPub) withdraw() (gone []goodbye) {
	for _, r := range p.regs {
		r.server.Shutdown()
		gone = append(gone, goodbye{r.host, r.iface})
	}
	p.regs = nil
	return gone
}

// resolve returns the address to publish for a host name: its first IPv4
// address, or its first IPv6 address when it has no IPv4.
func (p *builtinPub) resolve() (netip.Addr, error) {
	name := p.svc.Target.Host
	found, err := p.b.d.resolve(p.ctx, name)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("cannot find the address of %s, check the name or enter an IP address (will try again): %w", name, err)
	}
	var v6, loopback netip.Addr
	for _, ip := range found {
		ip = ip.Unmap().WithZone("")
		switch {
		case ip.IsUnspecified():
		case ip.IsLoopback():
			loopback = ip
		case ip.Is4():
			return ip, nil
		case !v6.IsValid():
			v6 = ip
		}
	}
	switch {
	case v6.IsValid():
		return v6, nil
	case loopback.IsValid(): // the name is this computer's
		return loopback, nil
	}
	return netip.Addr{}, fmt.Errorf("%s has no address other machines can reach: enter an IP address", name)
}

// report leaves s for run to hand over, in place of any state still waiting.
// p.mu is held, so there is one sender.
func (p *builtinPub) report(s State) {
	select {
	case <-p.states:
	default:
	}
	p.states <- s
}

// Close withdraws the service.
func (p *builtinPub) Close() error {
	gone := p.shut()

	b := p.b
	b.mu.Lock()
	b.pubs = slices.DeleteFunc(b.pubs, func(q *builtinPub) bool { return q == p })
	b.mu.Unlock()

	b.resend(gone)
	return nil
}

// shut ends the publication for good and returns the goodbyes of what it had
// registered.
func (p *builtinPub) shut() []goodbye {
	p.cancel() // also ends a lookup in progress
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	return p.withdraw()
}

// Close withdraws every service and stops the ticker.
func (b *builtin) Close() error {
	b.mu.Lock()
	closed, pubs := b.closed, b.pubs
	b.closed, b.pubs = true, nil
	b.mu.Unlock()
	if closed {
		return nil
	}
	// First, so that a tick under way does not sit out its lookups.
	for _, p := range pubs {
		p.cancel()
	}
	close(b.stop)
	<-b.done
	for _, p := range pubs {
		p.shut()
	}
	return nil
}

func zeroconfRegister(instance string, port int, hostLabel string, ip netip.Addr, ifaces []net.Interface) (shutdowner, error) {
	s, err := zeroconf.RegisterProxy(instance, ServiceType, "local.", port, hostLabel, []string{ip.String()}, nil, ifaces, zeroconf.TTL(recordTTL))
	if err != nil {
		return nil, err // not a nil *zeroconf.Server inside a shutdowner
	}
	return s, nil
}

func lookupHost(ctx context.Context, host string) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func interfaceSignature() string {
	addrs, _ := net.InterfaceAddrs()
	list := make([]string, len(addrs))
	for i, a := range addrs {
		list[i] = a.String()
	}
	slices.Sort(list)
	return strings.Join(list, " ")
}
