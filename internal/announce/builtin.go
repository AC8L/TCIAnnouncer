// The built-in responder: github.com/libp2p/zeroconf/v2 (design spec, section
// 5.1). It reads the network interfaces only when a service is registered, and
// puts ".local" on the end of any host name, so this backend watches the
// interfaces and resolves host names itself.
//
// No registration uses this computer's own host name, which belongs to the
// system's responder (section 3, "Interfaces"). A remote server is a proxy host
// record tci-<ip>.local on the interface the system reaches it through. A
// server on this computer is one registration on all interfaces under
// tci-<machine>.local with no address: the library then answers with the
// addresses of the interface a question came in on.

package announce

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/zeroconf/v2"
	"github.com/miekg/dns"

	"github.com/AC8L/TCIAnnouncer/internal/target"
)

const (
	tickEvery      = 10 * time.Second
	retryTicks     = 2 // an unresolved name: 20 s, the first step past 15 s
	refreshTicks   = 6 // everything else: 60 s
	resolveTimeout = 5 * time.Second
	recordTTL      = 120 // seconds
)

var (
	errNoNetwork = errors.New("No network yet. It will be announced when one appears.")
	// errUnread leaves a registration as it is.
	errUnread = errors.New("cannot read this computer's network interfaces: check its network settings (will try again)")
	// errName: the name cannot be put in a DNS message.
	errName = errors.New("this name cannot be announced: choose another name")
)

type shutdowner interface{ Shutdown() }

// builtinDeps is what the backend needs from the outside world.
type builtinDeps struct {
	// register publishes a service and its host record on ifaces; on all
	// interfaces when there are none. With no ips the host's addresses are
	// those of the interface a question came in on.
	register   func(instance string, port int, hostLabel string, ips []netip.Addr, ifaces []net.Interface) (shutdowner, error)
	route      func(ip net.IP) (iface *net.Interface, own bool, err error) // routeFor
	interfaces func() ([]ifaceAddr, error)                                 // localInterfaces
	resolve    func(ctx context.Context, host string) ([]netip.Addr, error)
	ifaceSig   func() string                                        // changes when the interface addresses change
	hostname   func() string                                        // os.Hostname
	zoneRoute  func(ip netip.Addr) (iface *net.Interface, own bool) // zoneRoute
	// fixedAddrs: the library does not learn which interface a question came in
	// on, so a local service must carry its addresses.
	fixedAddrs bool
	interval   time.Duration // between ticks; 0: tickEvery
}

// record is what one registration publishes, and where. A registration stays
// as long as its record is wanted.
type record struct {
	host  string // the SRV target
	ips   string // the addresses in the host record; "": the arrival interface's
	iface int    // the index of its only interface; 0: all interfaces
	name  string // that interface's name
	sig   string // the addresses there; a change needs a new announcement
}

// plan is a record to publish.
type plan struct {
	record
	addrs  []netip.Addr    // ips
	ifaces []net.Interface // empty: all
}

// registration is a plan that was carried out.
type registration struct {
	plan
	server shutdowner
}

// goodbye is a withdrawn address record: clients on that interface (0: on all)
// have dropped the address of host.
type goodbye struct {
	host  string
	iface int
	// again is where a new registration announces the address at once: an
	// interface, 0 for all, or nowhere.
	again int
}

const nowhere = -1

// drops says whether g withdrew the address that r announced.
func (g goodbye) drops(r record) bool {
	return r.ips != "" && g.host == r.host &&
		(g.iface == 0 || r.iface == 0 || g.iface == r.iface) &&
		g.again != 0 && g.again != r.iface
}

func newPlan(label, sig string, addrs []netip.Addr, iface *net.Interface) *plan {
	ips := make([]string, len(addrs))
	for i, a := range addrs {
		ips[i] = a.String()
	}
	p := &plan{record: record{host: label + ".local", ips: strings.Join(ips, " "), sig: sig}, addrs: addrs}
	if iface != nil {
		p.iface, p.name, p.ifaces = iface.Index, iface.Name, []net.Interface{*iface}
	}
	return p
}

// machineLabel is the program's own host name for a computer named name:
// "tci-" and the first part of the name, made into a DNS label.
func machineLabel(name string) string {
	const max = 63 - len("tci-")
	m := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '-'
	}, strings.ToLower(target.ShortHostname(name)))
	m = strings.TrimLeft(m, "-")
	m = strings.TrimRight(m[:min(len(m), max)], "-")
	if m == "" {
		m = "host"
	}
	return "tci-" + m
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
	reg     *registration // nil: not registered
	waiting bool          // there was no network to announce on
	sig     string        // the interfaces at the last attempt
	ticks   int           // ticks since the last attempt
}

// NewBuiltin returns the built-in mDNS responder.
func NewBuiltin() Backend {
	return newBuiltin(builtinDeps{
		register:   zeroconfRegister,
		route:      routeFor,
		interfaces: localInterfaces,
		resolve:    lookupHost,
		ifaceSig:   interfaceSignature,
		hostname:   machineName,
		zoneRoute:  zoneRoute,
		fixedAddrs: runtime.GOOS == "windows", // golang.org/x/net: no control messages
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
	case p.reg == nil && p.svc.Target.Kind == target.Hostname:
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

// attempt brings the registration up to date after begin: it finds what should
// be published where, and registers it if that differs. p.mu is not held: a
// lookup takes seconds.
func (p *builtinPub) attempt(sig string) {
	want, err := p.plan(sig)
	p.b.resend(p.apply(want, err))
}

// plan says what this publication should have registered now.
func (p *builtinPub) plan(sig string) (*plan, error) {
	ip := p.svc.Target.IP
	switch p.svc.Target.Kind {
	case target.Local:
		return p.b.localPlan()
	case target.Hostname:
		var err error
		if ip, err = p.resolve(); err != nil {
			return nil, err
		}
	}
	var iface *net.Interface
	var own bool
	var err error
	if ip.Zone() != "" {
		iface, own = p.b.d.zoneRoute(ip)
		ip = ip.WithZone("")
	} else {
		iface, own, err = p.b.d.route(ip.AsSlice())
	}
	label, addrs := target.ProxyLabel(ip), []netip.Addr{ip}
	switch {
	case own:
		return p.b.localPlan()
	case err != nil || iface == nil:
		return newPlan(label, sig, addrs, nil), nil
	}
	list, err := p.b.interfaces()
	if err != nil {
		return nil, err
	}
	var at []string
	for _, i := range list {
		if i.iface.Index == iface.Index {
			at = append(at, i.addr.String())
		}
	}
	return newPlan(label, strings.Join(at, " "), addrs, iface), nil
}

// interfaces lists the usable interfaces' addresses in an order that does not
// depend on how the system happens to list them.
func (b *builtin) interfaces() ([]ifaceAddr, error) {
	list, err := b.d.interfaces()
	if err != nil {
		return nil, errUnread
	}
	slices.SortFunc(list, func(x, y ifaceAddr) int {
		return cmp.Or(cmp.Compare(x.iface.Index, y.iface.Index), x.addr.Compare(y.addr))
	})
	return list, nil
}

// localPlan is one registration on all interfaces under the program's own name.
// It changes when the usable interfaces or their addresses do.
func (b *builtin) localPlan() (*plan, error) {
	list, err := b.interfaces()
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, errNoNetwork
	}
	var at []string
	var addrs []netip.Addr
	for _, i := range list {
		at = append(at, fmt.Sprintf("%d %s %s", i.iface.Index, i.iface.Name, i.addr))
		if b.d.fixedAddrs {
			addrs = append(addrs, i.addr)
		}
	}
	return newPlan(machineLabel(b.d.hostname()), strings.Join(at, ", "), addrs, nil), nil
}

// apply ends an attempt: unless what is wanted is registered already, it
// withdraws what is and registers want. It returns the goodbyes this sent.
func (p *builtinPub) apply(want *plan, err error) (gone []goodbye) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.busy = false
	if p.closed || p.ctx.Err() != nil { // closing: a lookup was cut short
		return nil
	}
	p.waiting = errors.Is(err, errNoNetwork)
	if errors.Is(err, errUnread) && p.reg != nil {
		return nil
	}
	if err != nil {
		gone = p.withdraw()
		p.report(State{Err: err})
		return gone
	}
	if p.reg != nil && p.reg.record == want.record {
		return nil
	}
	gone = p.withdraw()
	if p.open(*want) && len(gone) > 0 && gone[0].host == want.host {
		gone[0].again = want.iface
	}
	return gone
}

// open carries w out and reports how that went. p.mu is held.
func (p *builtinPub) open(w plan) (ok bool) {
	label := strings.TrimSuffix(w.host, ".local")
	server, err := p.b.d.register(p.svc.Instance, p.svc.Port, label, w.addrs, w.ifaces)
	if err != nil {
		// The library's own text means nothing to the user.
		if !errors.Is(err, errName) {
			err = errors.New("cannot announce on this network: check that this computer is connected (will try again)")
		}
		p.report(State{Err: err})
		return false
	}
	p.reg = &registration{w, server}
	p.report(State{Announced: true, Instance: p.svc.Instance, HostTarget: w.host})
	return true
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

// reopen withdraws and registers again what q has if g dropped its address. It
// returns the goodbye of a registration that was lost doing so.
func (q *builtinPub) reopen(g goodbye) (lost []goodbye) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.reg == nil || !g.drops(q.reg.record) {
		return nil
	}
	// q's own PTR and SRV vanish from clients for about a second. That is
	// known: the library can only send an address with a new registration, and
	// registering before the old goodbye would let that goodbye withdraw the
	// service and address again.
	w := q.reg.plan
	gone := q.withdraw()
	if !q.open(w) {
		return gone
	}
	return nil
}

// withdraw shuts the registration down, if there is one, and returns the
// goodbye for its address. p.mu is held.
func (p *builtinPub) withdraw() (gone []goodbye) {
	if p.reg == nil {
		return nil
	}
	p.reg.server.Shutdown()
	if p.reg.ips != "" { // else the library's goodbye carries no address
		gone = []goodbye{{p.reg.host, p.reg.iface, nowhere}}
	}
	p.reg = nil
	return gone
}

// resolve returns the address to publish for a host name: its first IPv4
// address, or its first IPv6 address when it has no IPv4. A link-local IPv6
// answer keeps its zone.
func (p *builtinPub) resolve() (netip.Addr, error) {
	name := p.svc.Target.Host
	found, err := p.b.d.resolve(p.ctx, name)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("cannot find the address of %s: check the name, or enter an IP address (will try again)", name)
	}
	var v6, loopback netip.Addr
	for _, ip := range found {
		ip = ip.Unmap()
		if !ip.IsLinkLocalUnicast() {
			ip = ip.WithZone("") // else it says which interface: see plan
		}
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

func zeroconfRegister(instance string, port int, hostLabel string, ips []netip.Addr, ifaces []net.Interface) (shutdowner, error) {
	name, err := escapeInstance(instance)
	if err != nil {
		return nil, err
	}
	var at []string
	for _, ip := range ips {
		at = append(at, ip.String())
	}
	s, err := zeroconf.RegisterProxy(name, ServiceType, "local.", port, hostLabel, at, nil, ifaces, zeroconf.TTL(recordTTL))
	if err != nil {
		return nil, err // not a nil *zeroconf.Server inside a shutdowner
	}
	return s, nil
}

// escapeInstance returns instance as the library must be given it. The library
// joins it to the service type and treats the result as a DNS name in text
// form, where a dot ends a label. It also compares that text with the name in a
// question it has read, so the escapes must be exactly those the dns package
// writes: hence the way through the wire form and back.
func escapeInstance(instance string) (string, error) {
	const suffix = "." + ServiceType + ".local."
	// The library trims dots from the end, which would leave a lone backslash.
	if strings.HasSuffix(instance, ".") {
		return "", errName
	}
	var b strings.Builder
	for i := range len(instance) {
		switch c := instance[i]; {
		case c == '.' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c < 0x21 || c > 0x7E:
			fmt.Fprintf(&b, `\%03d`, c)
		default:
			b.WriteByte(c)
		}
	}
	wire := make([]byte, 255) // the longest name there is
	n, err := dns.PackDomainName(b.String()+suffix, wire, 0, nil, false)
	if err != nil {
		return "", errName
	}
	name, _, err := dns.UnpackDomainName(wire[:n], 0)
	if err != nil {
		return "", errName
	}
	return strings.TrimSuffix(name, suffix), nil
}

func lookupHost(ctx context.Context, host string) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	// Not LookupNetIP: it drops the zone.
	list, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	return addrsOf(list), err
}

// addrsOf converts a resolver's answer. An IPv6 address keeps its zone.
func addrsOf(list []net.IPAddr) []netip.Addr {
	var addrs []netip.Addr
	for _, a := range list {
		if ip, ok := netip.AddrFromSlice(a.IP); ok {
			addrs = append(addrs, ip.Unmap().WithZone(a.Zone))
		}
	}
	return addrs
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

func machineName() string {
	name, _ := os.Hostname()
	return name
}
