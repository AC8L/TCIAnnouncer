// Package announce publishes TCI servers as _tci._tcp services: the backends
// that speak mDNS, and the Manager that keeps them in step with the settings.
package announce

import (
	"errors"
	"fmt"

	"github.com/AC8L/TCIAnnouncer/internal/target"
)

// ServiceType is the DNS-SD type TCI clients browse for.
const ServiceType = "_tci._tcp"

// Service is one thing to publish.
type Service struct {
	Instance string
	Port     int
	Target   target.Target
}

// State is what a backend reports, possibly many times, about one publication.
type State struct {
	Announced  bool
	Instance   string // the name really announced (may differ after a collision)
	HostTarget string // SRV target without the trailing dot, e.g. "mac.local"
	Err        error  // not nil: not announced right now, and why
}

// Publication is one published service. Close withdraws it.
type Publication interface{ Close() error }

// Backend publishes services by mDNS.
type Backend interface {
	Name() string // "builtin" | "avahi"
	// Publish returns at once. onState is called from another goroutine, never from inside Publish.
	Publish(svc Service, onState func(State)) (Publication, error)
	Close() error
}

// ErrUnavailable says that a backend cannot be used on this system.
var ErrUnavailable = errors.New("backend not available on this system")

// Select returns the backend pref names: "auto" (Avahi when it can be used,
// else the built-in responder), "avahi" or "builtin".
func Select(pref string) (Backend, error) {
	switch pref {
	case "auto":
		if b, err := NewAvahi(); err == nil {
			return b, nil
		}
		return NewBuiltin(), nil
	case "avahi":
		return NewAvahi()
	case "builtin":
		return NewBuiltin(), nil
	}
	return nil, fmt.Errorf(`unknown backend %q: use "auto", "avahi" or "builtin"`, pref)
}
