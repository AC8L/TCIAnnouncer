// The built-in responder: github.com/libp2p/zeroconf/v2 (design spec, section
// 5.1). It reads the network interfaces only when a service is registered, and
// puts ".local" on the end of any host name, so this backend watches the
// interfaces and resolves host names itself.

package announce

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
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
	reresolveTicks = 6 // a resolved name: 60 s
	resolveTimeout = 5 * time.Second
	recordTTL      = 120 // seconds
)

type shutdowner interface{ Shutdown() }

// builtinDeps is what the backend needs from the outside world.
type builtinDeps struct {
	register      func(instance string, port int) (shutdowner, error)
	registerProxy func(instance string, port int, hostLabel string, ip netip.Addr) (shutdowner, error)
	resolve       func(ctx context.Context, host string) ([]netip.Addr, error)
	ifaceSig      func() string // changes when the interface addresses change
	hostname      func() string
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

	mu      sync.Mutex // guards what follows; held while resolving and registering
	started bool
	closed  bool
	server  shutdowner // nil: not registered
	ip      netip.Addr // the address in the proxy record
	host    string     // the SRV target of the registration
	sig     string     // the interfaces at the last attempt
	ticks   int        // ticks since the last attempt
}

// NewBuiltin returns the built-in mDNS responder.
func NewBuiltin() Backend {
	return newBuiltin(builtinDeps{
		register:      zeroconfRegister,
		registerProxy: zeroconfRegisterProxy,
		resolve:       lookupHost,
		ifaceSig:      interfaceSignature,
		hostname:      machineName,
	})
}

func newBuiltin(d builtinDeps) *builtin {
	b := &builtin{d: d, stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(b.done)
		t := time.NewTicker(tickEvery)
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
	p.mu.Lock()
	if !p.closed {
		p.started = true
		p.attempt(p.b.d.ifaceSig(), true)
	}
	p.mu.Unlock()

	for {
		select {
		case s := <-p.states:
			onState(s)
		case <-p.ctx.Done():
			return
		}
	}
}

// tick is one 10 s step: the interface check and the resolve timers.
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
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || !p.started {
		return
	}
	p.ticks++
	timer := retryTicks
	if p.server != nil {
		timer = reresolveTicks
	}
	switch {
	case sig != p.sig:
		p.attempt(sig, true)
	case p.svc.Target.Kind == target.Hostname && p.ticks >= timer:
		p.attempt(sig, false)
	}
}

// attempt brings the registration up to date: it finds the address to publish
// and registers. Without always, a registration that already has that address
// is left alone. p.mu is held.
func (p *builtinPub) attempt(sig string, always bool) {
	p.sig, p.ticks = sig, 0
	var ip netip.Addr
	switch p.svc.Target.Kind {
	case target.IP:
		ip = p.svc.Target.IP
	case target.Hostname:
		var err error
		if ip, err = p.resolve(); err != nil {
			p.withdraw()
			p.report(State{Err: err})
			return
		}
	}
	if !always && p.server != nil && ip == p.ip {
		return
	}
	p.ip = ip
	p.register()
}

// register (re-)registers the service with the address p.ip. p.mu is held.
func (p *builtinPub) register() {
	p.withdraw()
	var server shutdowner
	var host string
	var err error
	if p.svc.Target.Kind == target.Local {
		host = strings.ToLower(target.ShortHostname(p.b.d.hostname())) + ".local"
		server, err = p.b.d.register(p.svc.Instance, p.svc.Port)
	} else {
		label := target.ProxyLabel(p.ip)
		host = label + ".local"
		server, err = p.b.d.registerProxy(p.svc.Instance, p.svc.Port, label, p.ip)
	}
	if err != nil {
		p.report(State{Err: fmt.Errorf("cannot announce on this network, check that this computer is connected: %w", err)})
		return
	}
	p.server, p.host = server, host
	p.report(State{Announced: true, Instance: p.svc.Instance, HostTarget: host})
}

// withdraw shuts the registration down, if there is one. p.mu is held.
func (p *builtinPub) withdraw() {
	if p.server != nil {
		p.server.Shutdown()
		p.server = nil
	}
}

// resolve returns the address to publish for a host name: its first IPv4
// address, or its first IPv6 address when it has no IPv4.
func (p *builtinPub) resolve() (netip.Addr, error) {
	name := p.svc.Target.Host
	found, err := p.b.d.resolve(p.ctx, name)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("cannot find the address of %s, check the name or enter an IP address (will try again): %w", name, err)
	}
	var v6 netip.Addr
	for _, ip := range found {
		ip = ip.Unmap().WithZone("")
		switch {
		case ip.IsLoopback() || ip.IsUnspecified():
			// Of no use to another machine.
		case ip.Is4():
			return ip, nil
		case !v6.IsValid():
			v6 = ip
		}
	}
	if !v6.IsValid() {
		return netip.Addr{}, fmt.Errorf(`%s has no address other machines can reach: enter an IP address, or "localhost" if the TCI server runs on this computer`, name)
	}
	return v6, nil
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
	host := p.shut()

	b := p.b
	b.mu.Lock()
	b.pubs = slices.DeleteFunc(b.pubs, func(q *builtinPub) bool { return q == p })
	b.mu.Unlock()

	// The goodbye withdrew the address record too. Where another announcement
	// uses the same record, send that announcement again.
	if host != "" {
		for _, q := range b.list() {
			q.mu.Lock()
			if !q.closed && q.server != nil && q.host == host {
				q.register()
			}
			q.mu.Unlock()
		}
	}
	return nil
}

// shut ends the publication for good and returns the SRV target it had
// registered, or "".
func (p *builtinPub) shut() (host string) {
	p.cancel() // also ends a lookup in progress
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	if p.server != nil {
		host = p.host
		p.withdraw()
	}
	return host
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
	close(b.stop)
	<-b.done
	for _, p := range pubs {
		p.shut()
	}
	return nil
}

func zeroconfRegister(instance string, port int) (shutdowner, error) {
	name, err := os.Hostname()
	if err != nil {
		return nil, fmt.Errorf("cannot read this computer's name: %w", err)
	}
	return registerSelf(name, instance, port)
}

// registerSelf registers a service of this machine, whose host name is name.
func registerSelf(name, instance string, port int) (shutdowner, error) {
	if !strings.Contains(name, ".") {
		s, err := zeroconf.Register(instance, ServiceType, "local.", port, nil, nil, zeroconf.TTL(recordTTL))
		if err != nil {
			return nil, err
		}
		return s, nil
	}
	// zeroconf.Register would make "mac.lan" into "mac.lan.local.", which
	// nobody can look up: publish the short name with our own addresses.
	ips := ownAddresses()
	if len(ips) == 0 {
		return nil, errors.New("this computer has no network address")
	}
	return registerHost(instance, port, target.ShortHostname(name), ips)
}

func zeroconfRegisterProxy(instance string, port int, hostLabel string, ip netip.Addr) (shutdowner, error) {
	return registerHost(instance, port, hostLabel, []string{ip.String()})
}

func registerHost(instance string, port int, hostLabel string, ips []string) (shutdowner, error) {
	s, err := zeroconf.RegisterProxy(instance, ServiceType, "local.", port, hostLabel, ips, nil, nil, zeroconf.TTL(recordTTL))
	if err != nil {
		return nil, err // not a nil *zeroconf.Server inside a shutdowner
	}
	return s, nil
}

// ownAddresses lists the addresses other machines may reach this one at.
func ownAddresses() []string {
	var list []string
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && (n.IP.To4() != nil || n.IP.IsGlobalUnicast()) {
				list = append(list, n.IP.String())
			}
		}
	}
	return list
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

func machineName() string {
	name, _ := os.Hostname()
	return name
}
