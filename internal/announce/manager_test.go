package announce

import (
	"errors"
	"net/netip"
	"slices"
	"sync"
	"testing"

	"github.com/AC8L/TCIAnnouncer/internal/config"
	"github.com/AC8L/TCIAnnouncer/internal/target"
)

type fakePub struct {
	svc     Service
	onState func(State)
	closes  int
}

func (p *fakePub) Close() error { p.closes++; return nil }

type fakeBackend struct {
	mu     sync.Mutex
	pubs   []*fakePub
	tries  int
	err    error
	closes int
}

func (b *fakeBackend) Name() string { return "fake" }

func (b *fakeBackend) Publish(svc Service, onState func(State)) (Publication, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tries++
	if b.err != nil {
		return nil, b.err
	}
	p := &fakePub{svc: svc, onState: onState}
	b.pubs = append(b.pubs, p)
	return p, nil
}

func (b *fakeBackend) Close() error { b.closes++; return nil }

func ann(id, name, host string, port int) config.Announcement {
	return config.Announcement{ID: id, Name: name, Host: host, Port: port, Enabled: true}
}

func newTestManager(t *testing.T) (*Manager, *fakeBackend) {
	t.Helper()
	ownsAddresses(t) // none, whatever this computer's addresses are
	b := &fakeBackend{}
	m := NewManager(b)
	t.Cleanup(func() { m.Close() })
	return m, b
}

// ownsAddresses makes these, and no others, the computer's own addresses.
func ownsAddresses(t *testing.T, own ...string) {
	t.Helper()
	was := ownAddress
	t.Cleanup(func() { ownAddress = was })
	ownAddress = func(ip netip.Addr) bool { return slices.Contains(own, ip.String()) }
}

func wantStatus(t *testing.T, m *Manager, id string, want Status) {
	t.Helper()
	if got := m.Status(id); got != want {
		t.Errorf("Status(%q) = %+v, want %+v", id, got, want)
	}
}

func TestApplyPublishesEnabledOnly(t *testing.T) {
	m, b := newTestManager(t)
	off := ann("2", "B", "localhost", 50001)
	off.Enabled = false
	m.Apply([]config.Announcement{ann("1", "A", "localhost", 40001), off})

	if len(b.pubs) != 1 {
		t.Fatalf("Publish called %d times, want 1", len(b.pubs))
	}
	want := Service{Instance: "A", Port: 40001, Target: target.Target{Kind: target.Local}}
	if b.pubs[0].svc != want {
		t.Errorf("published %+v, want %+v", b.pubs[0].svc, want)
	}
	wantStatus(t, m, "1", Status{State: "starting"})
	wantStatus(t, m, "2", Status{State: "disabled"})
	wantStatus(t, m, "nobody", Status{State: "disabled"})
}

func TestStatusFollowsState(t *testing.T) {
	m, b := newTestManager(t)
	m.Apply([]config.Announcement{ann("1", "A", "localhost", 40001)})

	b.pubs[0].onState(State{Announced: true, Instance: "A (2)", HostTarget: "mac.local"})
	wantStatus(t, m, "1", Status{State: "announcing", AnnouncedName: "A (2)", Target: "mac.local:40001"})

	b.pubs[0].onState(State{Err: errors.New("boom")})
	wantStatus(t, m, "1", Status{State: "error", Error: "boom"})

	b.pubs[0].onState(State{})
	wantStatus(t, m, "1", Status{State: "starting"})
}

func TestApplyUnchangedDoesNotRepublish(t *testing.T) {
	m, b := newTestManager(t)
	list := []config.Announcement{ann("1", "A", "localhost", 40001)}
	m.Apply(list)
	b.pubs[0].onState(State{Announced: true, Instance: "A", HostTarget: "mac.local"})
	m.Apply(list)

	if len(b.pubs) != 1 || b.pubs[0].closes != 0 {
		t.Errorf("publishes = %d, closes = %d, want 1 and 0", len(b.pubs), b.pubs[0].closes)
	}
	wantStatus(t, m, "1", Status{State: "announcing", AnnouncedName: "A", Target: "mac.local:40001"})
}

func TestApplyChangeRepublishes(t *testing.T) {
	for what, changed := range map[string]config.Announcement{
		"port": ann("1", "A", "localhost", 50001),
		"name": ann("1", "B", "localhost", 40001),
		"host": ann("1", "A", "192.168.1.50", 40001),
	} {
		t.Run(what, func(t *testing.T) {
			m, b := newTestManager(t)
			m.Apply([]config.Announcement{ann("1", "A", "localhost", 40001)})
			m.Apply([]config.Announcement{changed})

			if len(b.pubs) != 2 {
				t.Fatalf("Publish called %d times, want 2", len(b.pubs))
			}
			if b.pubs[0].closes != 1 || b.pubs[1].closes != 0 {
				t.Errorf("closes = %d, %d, want 1, 0", b.pubs[0].closes, b.pubs[1].closes)
			}
			wantTarget, _ := target.Classify(changed.Host)
			want := Service{Instance: changed.Name, Port: changed.Port, Target: wantTarget}
			if b.pubs[1].svc != want {
				t.Errorf("published %+v, want %+v", b.pubs[1].svc, want)
			}
		})
	}
}

func TestApplyRemovedAndDisabledClose(t *testing.T) {
	m, b := newTestManager(t)
	one, two := ann("1", "A", "localhost", 40001), ann("2", "B", "localhost", 50001)
	m.Apply([]config.Announcement{one, two})
	for _, p := range b.pubs {
		p.onState(State{Announced: true, Instance: p.svc.Instance, HostTarget: "mac.local"})
	}
	two.Enabled = false
	m.Apply([]config.Announcement{two})

	for i, p := range b.pubs {
		if p.closes != 1 {
			t.Errorf("publication %d closed %d times, want 1", i, p.closes)
		}
	}
	wantStatus(t, m, "1", Status{State: "disabled"})
	wantStatus(t, m, "2", Status{State: "disabled"})
}

func TestPublishErrorIsStatus(t *testing.T) {
	m, b := newTestManager(t)
	b.err = errors.New("no daemon")
	list := []config.Announcement{ann("1", "A", "localhost", 40001)}
	m.Apply(list)
	wantStatus(t, m, "1", Status{State: "error", Error: "no daemon"})

	b.err = nil
	m.Apply(list)
	if b.tries != 2 {
		t.Errorf("Publish tried %d times, want 2", b.tries)
	}
	wantStatus(t, m, "1", Status{State: "starting"})
}

func TestBadHostIsStatusNotPanic(t *testing.T) {
	m, b := newTestManager(t)
	m.Apply([]config.Announcement{ann("1", "A", "bad host", 40001)})

	got := m.Status("1")
	if got.State != "error" || got.Error == "" {
		t.Errorf("status = %+v, want an error", got)
	}
	if b.tries != 0 {
		t.Errorf("Publish called %d times, want 0", b.tries)
	}
}

// A settings file edited by hand can hold anything.
func TestBadPortOrNameIsStatus(t *testing.T) {
	for _, tt := range []struct {
		name string
		port int
		want string
	}{
		{"A", 70000, "the port must be a number from 1 to 65535"},
		{"A", 0, "the port must be a number from 1 to 65535"},
		{" ", 40001, "enter a name"},
		{"A.", 40001, "the name cannot end with a dot"},
	} {
		m, b := newTestManager(t)
		m.Apply([]config.Announcement{ann("1", tt.name, "localhost", tt.port)})
		wantStatus(t, m, "1", Status{State: "error", Error: tt.want})
		if b.tries != 0 {
			t.Errorf("%q port %d: Publish called %d times, want 0", tt.name, tt.port, b.tries)
		}
	}
}

func TestNameIsPublishedTrimmed(t *testing.T) {
	m, b := newTestManager(t)
	m.Apply([]config.Announcement{ann("1", " A ", "localhost", 40001)})
	if len(b.pubs) != 1 || b.pubs[0].svc.Instance != "A" {
		t.Errorf("published %+v, want A once", b.pubs)
	}
}

func TestLateStateAfterCloseIsIgnored(t *testing.T) {
	m, b := newTestManager(t)
	m.Apply([]config.Announcement{ann("1", "A", "localhost", 40001)})
	m.Apply(nil)
	b.pubs[0].onState(State{Announced: true, Instance: "A", HostTarget: "mac.local"})
	wantStatus(t, m, "1", Status{State: "disabled"})

	// The same entry again: the old publication still has no say.
	m.Apply([]config.Announcement{ann("1", "A", "localhost", 40001)})
	b.pubs[0].onState(State{Err: errors.New("stale")})
	wantStatus(t, m, "1", Status{State: "starting"})
}

func TestClose(t *testing.T) {
	m, b := newTestManager(t)
	list := []config.Announcement{ann("1", "A", "localhost", 40001), ann("2", "B", "localhost", 50001)}
	m.Apply(list)
	for range 2 {
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
	}
	m.Apply(list) // after Close: nothing

	closes := []int{}
	for _, p := range b.pubs {
		closes = append(closes, p.closes)
	}
	if !slices.Equal(closes, []int{1, 1}) || b.closes != 1 {
		t.Errorf("publication closes = %v, backend closes = %d, want [1 1] and 1", closes, b.closes)
	}
	wantStatus(t, m, "1", Status{State: "disabled"})
}

func TestSelect(t *testing.T) {
	b, err := Select("builtin")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Name() != "builtin" {
		t.Errorf("name = %q, want builtin", b.Name())
	}
	if _, err := Select("nonsense"); err == nil {
		t.Error("Select(nonsense) did not fail")
	}
}

func TestOwnAddressIsPublishedAsLocal(t *testing.T) {
	m, b := newTestManager(t)
	ownsAddresses(t, "192.168.1.5")
	m.Apply([]config.Announcement{ann("1", "A", "192.168.1.5", 40001), ann("2", "B", "192.168.1.6", 40001)})

	want := []target.Target{{Kind: target.Local}, {Kind: target.IP, IP: netip.MustParseAddr("192.168.1.6")}}
	got := []target.Target{b.pubs[0].svc.Target, b.pubs[1].svc.Target}
	if !slices.Equal(got, want) {
		t.Errorf("targets = %+v, want %+v", got, want)
	}
}
