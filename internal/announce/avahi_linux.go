//go:build linux

// The D-Bus side of the Avahi backend: maps avahiConn and avahiGroup to the
// interface avahi-daemon has on the system bus.

package announce

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	avahiName        = "org.freedesktop.Avahi"
	avahiServer      = "org.freedesktop.Avahi.Server"
	avahiEntryGroup  = "org.freedesktop.Avahi.EntryGroup"
	avahiErrConflict = "org.freedesktop.Avahi.CollisionError"
	busName          = "org.freedesktop.DBus"

	avahiAny       int32  = -1 // every interface, IPv4 and IPv6
	avahiNoReverse uint32 = 16 // no PTR record from the address to the name

	avahiServerRunning int32 = 2 // the server's state, of its StateChanged signal

	busTimeout = 5 * time.Second
)

// NewAvahi connects to avahi-daemon. Its error wraps ErrUnavailable.
func NewAvahi() (Backend, error) {
	c, err := dialAvahi()
	if err != nil {
		return nil, fmt.Errorf("%w: cannot reach avahi-daemon, check that it is installed and running: %w", ErrUnavailable, err)
	}
	return newAvahiBackend(c), nil
}

type dbusConn struct {
	bus     *dbus.Conn
	events  chan avahiEvent
	closing chan struct{} // closed by Close

	mu     sync.Mutex
	groups map[groupKey]*dbusGroup // where to send StateChanged
}

// groupKey names an entry group. A restarted daemon uses the same paths again,
// so the path alone is not enough.
type groupKey struct {
	owner string // the daemon's unique bus name
	path  dbus.ObjectPath
}

type dbusGroup struct {
	c      *dbusConn
	key    groupKey
	states chan avahiGroupState
	freed  chan struct{} // closed by Free
}

func dialAvahi() (*dbusConn, error) {
	bus, err := dbus.ConnectSystemBus(dbus.WithSignalHandler(dbus.NewSequentialSignalHandler()))
	if err != nil {
		return nil, err
	}
	c := &dbusConn{
		bus:     bus,
		events:  make(chan avahiEvent),
		closing: make(chan struct{}),
		groups:  map[groupKey]*dbusGroup{},
	}
	signals := make(chan *dbus.Signal, 16)
	bus.Signal(signals) // closed with the connection
	go c.dispatch(signals)

	err = errors.Join(
		bus.AddMatchSignal(dbus.WithMatchSender(busName), dbus.WithMatchInterface(busName),
			dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, avahiName)),
		bus.AddMatchSignal(dbus.WithMatchSender(avahiName), dbus.WithMatchInterface(avahiEntryGroup),
			dbus.WithMatchMember("StateChanged")),
		bus.AddMatchSignal(dbus.WithMatchSender(avahiName), dbus.WithMatchInterface(avahiServer),
			dbus.WithMatchMember("StateChanged"), dbus.WithMatchObjectPath("/")),
	)
	if err == nil {
		_, err = c.serverString("GetVersionString")
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// dispatch passes the bus's signals on until the connection ends.
func (c *dbusConn) dispatch(signals <-chan *dbus.Signal) {
	defer close(c.events)
	for s := range signals {
		switch s.Name {
		case busName + ".NameOwnerChanged":
			var name, before, after string
			if dbus.Store(s.Body, &name, &before, &after) != nil || name != avahiName {
				continue
			}
			if before != "" {
				c.send(daemonDown)
			}
			if after != "" {
				c.send(daemonUp)
			}
		case avahiServer + ".StateChanged":
			var code int32
			var text string
			if dbus.Store(s.Body, &code, &text) != nil {
				continue
			}
			if code == avahiServerRunning {
				c.send(serverRunning)
			} else {
				c.send(serverBusy)
			}
		case avahiEntryGroup + ".StateChanged":
			var code int32
			var text string
			if dbus.Store(s.Body, &code, &text) != nil {
				continue
			}
			c.mu.Lock()
			g := c.groups[groupKey{s.Sender, s.Path}]
			c.mu.Unlock()
			if g == nil {
				continue
			}
			select {
			case g.states <- avahiGroupState{code: int(code), text: text}:
			case <-g.freed:
			case <-c.closing:
			}
		}
	}
}

func (c *dbusConn) send(e avahiEvent) {
	select {
	case c.events <- e:
	case <-c.closing:
	}
}

// call calls a method and stores its results in out.
func (c *dbusConn) call(dest string, path dbus.ObjectPath, method string, args []any, out ...any) error {
	ctx, cancel := context.WithTimeout(context.Background(), busTimeout)
	defer cancel()
	err := c.bus.Object(dest, path).CallWithContext(ctx, method, 0, args...).Store(out...)
	var e dbus.Error
	if errors.As(err, &e) && e.Name == avahiErrConflict {
		return errAvahiCollision
	}
	return err
}

func (c *dbusConn) serverString(method string, args ...any) (s string, err error) {
	err = c.call(avahiName, "/", avahiServer+"."+method, args, &s)
	return s, err
}

func (c *dbusConn) HostNameFqdn() (string, error) { return c.serverString("GetHostNameFqdn") }

func (c *dbusConn) AlternativeServiceName(name string) (string, error) {
	return c.serverString("GetAlternativeServiceName", name)
}

func (c *dbusConn) NewGroup() (avahiGroup, error) {
	g := &dbusGroup{c: c, states: make(chan avahiGroupState), freed: make(chan struct{})}
	if err := c.call(busName, "/org/freedesktop/DBus", busName+".GetNameOwner", []any{avahiName}, &g.key.owner); err != nil {
		return nil, err
	}
	if err := c.call(g.key.owner, "/", avahiServer+".EntryGroupNew", nil, &g.key.path); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.groups[g.key] = g
	return g, nil
}

func (c *dbusConn) Events() <-chan avahiEvent { return c.events }

// Close must be called once.
func (c *dbusConn) Close() error {
	close(c.closing)
	return c.bus.Close()
}

func (g *dbusGroup) call(method string, args ...any) error {
	return g.c.call(g.key.owner, g.key.path, avahiEntryGroup+"."+method, args)
}

func (g *dbusGroup) AddService(name, host string, port uint16) error {
	return g.call("AddService", avahiAny, avahiAny, uint32(0), name, ServiceType, "", host, port, [][]byte{})
}

func (g *dbusGroup) AddAddress(name string, ip netip.Addr) error {
	return g.call("AddAddress", avahiAny, avahiAny, avahiNoReverse, name, ip.String())
}

func (g *dbusGroup) Commit() error { return g.call("Commit") }
func (g *dbusGroup) Reset() error  { return g.call("Reset") }

// Free must be called once.
func (g *dbusGroup) Free() error {
	g.c.mu.Lock()
	delete(g.c.groups, g.key)
	g.c.mu.Unlock()
	close(g.freed)
	return g.call("Free")
}

func (g *dbusGroup) States() <-chan avahiGroupState { return g.states }
