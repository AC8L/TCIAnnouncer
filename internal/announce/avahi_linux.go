//go:build linux

package announce

// NewAvahi is a stand-in until the Avahi backend is written.
func NewAvahi() (Backend, error) { return nil, ErrUnavailable }
