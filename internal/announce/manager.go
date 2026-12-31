package announce

import (
	"errors"
	"net"
	"strconv"
	"sync"

	"github.com/AC8L/TCIAnnouncer/internal/config"
	"github.com/AC8L/TCIAnnouncer/internal/target"
)

// Status is how one announcement is doing.
type Status struct {
	State         string `json:"state"` // "disabled" | "starting" | "announcing" | "error"
	AnnouncedName string `json:"announcedName,omitempty"`
	Target        string `json:"target,omitempty"` // "<HostTarget>:<port>"
	Error         string `json:"error,omitempty"`
}

// Manager keeps a backend's publications in step with the announcements.
// It is safe for concurrent use.
type Manager struct {
	backend Backend

	applyMu sync.Mutex // one Apply or Close at a time; guards closed and entry.pub
	closed  bool

	// mu guards entries and their status. It is never held across a call into
	// the backend, so that a state report can always be taken.
	mu      sync.Mutex
	entries map[string]*entry // the enabled announcements, by id
}

// entry is one attempt to publish an announcement. A new attempt is a new
// entry, which is how reports from an older publication are recognised.
type entry struct {
	ann    config.Announcement
	pub    Publication // nil: publishing failed
	status Status
}

// NewManager returns a Manager that publishes through b and owns it.
func NewManager(b Backend) *Manager {
	return &Manager{backend: b, entries: map[string]*entry{}}
}

// Apply reconciles the publications to list. Entries that did not change are
// left alone; entries that failed to publish are tried again.
func (m *Manager) Apply(list []config.Announcement) {
	m.applyMu.Lock()
	defer m.applyMu.Unlock()
	if m.closed {
		return
	}

	wanted := map[string]config.Announcement{}
	for _, a := range list {
		if a.Enabled {
			wanted[a.ID] = a
		}
	}

	var stale []Publication
	var fresh []*entry
	m.mu.Lock()
	for id, e := range m.entries {
		if a, ok := wanted[id]; ok && a == e.ann && e.pub != nil {
			continue
		}
		if e.pub != nil {
			stale = append(stale, e.pub)
		}
		delete(m.entries, id)
	}
	for _, a := range list {
		if _, ok := wanted[a.ID]; ok && m.entries[a.ID] == nil {
			e := &entry{ann: a, status: Status{State: "starting"}}
			m.entries[a.ID] = e
			fresh = append(fresh, e)
		}
	}
	m.mu.Unlock()

	// All withdrawals first: a new entry may take over an old one's name.
	for _, p := range stale {
		p.Close() // nothing to do about a failed goodbye: the record expires
	}
	for _, e := range fresh {
		m.publish(e)
	}
}

func (m *Manager) publish(e *entry) {
	svc, err := serviceFor(e.ann)
	if err == nil {
		e.pub, err = m.backend.Publish(svc, func(s State) { m.report(e, s) })
	}
	if err != nil {
		m.mu.Lock()
		defer m.mu.Unlock()
		e.status = Status{State: "error", Error: err.Error()}
	}
}

// serviceFor checks a and says what to publish for it. The settings file can be
// edited by hand, so nothing in it has been checked yet.
func serviceFor(a config.Announcement) (Service, error) {
	name, err := target.NormalizeName(a.Name)
	if err != nil {
		return Service{}, err
	}
	t, err := target.Classify(a.Host)
	if err != nil {
		return Service{}, err
	}
	if err := target.ValidatePort(a.Port); err != nil {
		return Service{}, err
	}
	if t.Kind == target.IP && ownAddress(t.IP) {
		t = target.Target{Kind: target.Local}
	}
	return Service{Instance: name, Port: a.Port, Target: t}, nil
}

// report takes a state from e's publication.
func (m *Manager) report(e *entry, s State) {
	status := Status{State: "starting"}
	switch {
	case s.Err != nil:
		status = Status{State: "error", Error: s.Err.Error()}
	case s.Announced:
		status = Status{
			State:         "announcing",
			AnnouncedName: s.Instance,
			Target:        net.JoinHostPort(s.HostTarget, strconv.Itoa(e.ann.Port)),
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries[e.ann.ID] == e {
		e.status = status
	}
}

// Status says how the announcement with this id is doing.
func (m *Manager) Status(id string) Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.entries[id]; e != nil {
		return e.status
	}
	return Status{State: "disabled"}
}

// Close withdraws every publication, then closes the backend.
func (m *Manager) Close() error {
	m.applyMu.Lock()
	defer m.applyMu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true

	m.mu.Lock()
	entries := m.entries
	m.entries = map[string]*entry{}
	m.mu.Unlock()

	var errs []error
	for _, e := range entries {
		if e.pub != nil {
			errs = append(errs, e.pub.Close())
		}
	}
	return errors.Join(append(errs, m.backend.Close())...)
}
