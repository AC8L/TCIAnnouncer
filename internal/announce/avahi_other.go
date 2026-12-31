//go:build !linux

package announce

// NewAvahi reports that there is no Avahi here: it is a Linux service.
func NewAvahi() (Backend, error) { return nil, ErrUnavailable }
