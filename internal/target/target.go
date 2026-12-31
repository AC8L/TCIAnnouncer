// Package target holds the rules for what an announcement points at: the
// host, the port and the instance name (design spec, section 3).
package target

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxNameBytes  = 63
	maxHostBytes  = 253
	maxLabelBytes = 63
)

// Kind says how a target is published.
type Kind int

const (
	Local    Kind = iota // this machine
	IP                   // an address literal, published through a proxy host record
	Hostname             // a name somebody else answers for
)

// Target is a classified host.
type Target struct {
	Kind Kind
	IP   netip.Addr // Kind == IP, unmapped, no zone
	Host string     // Kind == Hostname: lower-case FQDN, no trailing dot
}

// String returns "localhost", the IP text or the host name.
func (t Target) String() string {
	switch t.Kind {
	case IP:
		return t.IP.String()
	case Hostname:
		return t.Host
	}
	return "localhost"
}

var errPortInHost = errors.New("leave the port out of the host: the port goes in its own field")

// normalize trims spaces, one pair of surrounding brackets and one trailing dot.
func normalize(host string) string {
	h := strings.TrimSpace(host)
	if len(h) >= 2 && h[0] == '[' && h[len(h)-1] == ']' {
		h = h[1 : len(h)-1]
	}
	return strings.TrimSuffix(h, ".")
}

// IsEmpty reports whether nothing is left of host once it is normalised.
func IsEmpty(host string) bool { return normalize(host) == "" }

// Classify turns what the user typed in the host field into a Target.
func Classify(host string) (Target, error) {
	h := normalize(host)
	if h == "" || strings.ToLower(h) == "localhost" {
		return Target{Kind: Local}, nil
	}
	if strings.Contains(h, "/") {
		return Target{}, errors.New(`the host cannot contain "/": enter only a name or an IP address`)
	}
	if strings.IndexFunc(h, unicode.IsSpace) >= 0 {
		return Target{}, errors.New("the host cannot contain spaces")
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		if ip.Zone() != "" {
			return Target{}, errors.New(`an IPv6 zone (the part from "%") cannot be announced: use an address without it`)
		}
		ip = ip.Unmap()
		switch {
		case ip.IsUnspecified():
			return Target{}, fmt.Errorf("%s is not the address of any machine: enter the TCI server's own address", ip)
		case ip.IsLoopback():
			return Target{Kind: Local}, nil
		}
		return Target{Kind: IP, IP: ip}, nil
	}
	if hasPort(h) {
		return Target{}, errPortInHost
	}
	return classifyName(h)
}

// hasPort reports whether h looks like host:port or [v6]:port.
func hasPort(h string) bool {
	i := strings.LastIndexByte(h, ':')
	if i < 0 {
		return false
	}
	head, tail := h[:i], h[i+1:]
	bracketed := strings.HasPrefix(head, "[") && strings.HasSuffix(head, "]")
	return allDigits(tail) && (bracketed || !strings.Contains(head, ":"))
}

func classifyName(h string) (Target, error) {
	labels := strings.Split(h, ".")
	for _, label := range labels {
		if err := checkLabel(label); err != nil {
			return Target{}, err
		}
	}
	if allDigits(labels[len(labels)-1]) {
		return Target{}, fmt.Errorf("%q is not a complete IP address or a host name: check for a typing mistake", h)
	}
	name := strings.ToLower(h)
	if len(labels) == 1 {
		name += ".local"
	}
	if len(name) > maxHostBytes {
		return Target{}, fmt.Errorf("the host name is longer than %d characters", maxHostBytes)
	}
	return Target{Kind: Hostname, Host: name}, nil
}

func checkLabel(label string) error {
	switch {
	case label == "":
		return errors.New("the host name has two dots in a row or starts with a dot")
	case len(label) > maxLabelBytes:
		return fmt.Errorf("a part of the host name between dots is longer than %d characters", maxLabelBytes)
	case label[0] == '-' || label[len(label)-1] == '-':
		return errors.New(`a part of the host name cannot begin or end with "-"`)
	}
	for _, r := range label {
		if !(r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return fmt.Errorf(`a host name cannot contain %q: use letters, digits, "-" and dots`, r)
		}
	}
	return nil
}

func allDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// ProxyLabel is the first label of the proxy host record for ip.
func ProxyLabel(ip netip.Addr) string {
	label := "tci-" + strings.NewReplacer(".", "-", ":", "-").Replace(ip.String())
	if strings.HasSuffix(label, "-") { // the address ends in "::"
		label += "0"
	}
	return label
}

// ValidatePort checks that port is a usable TCP port.
func ValidatePort(port int) error {
	if port < 1 || port > 65535 {
		return errors.New("the port must be a number from 1 to 65535")
	}
	return nil
}

// NormalizeName trims an instance name and checks it.
func NormalizeName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", errors.New("enter a name")
	case !utf8.ValidString(name):
		return "", errors.New("the name is not valid text: type it again")
	case len(name) > maxNameBytes:
		return "", fmt.Errorf("the name is too long: shorten it to %d characters or fewer (accented letters count more than once)", maxNameBytes)
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return "", errors.New("the name cannot contain line breaks, tabs or other invisible characters")
	case strings.HasSuffix(name, "."):
		// The library of the built-in responder cannot announce it.
		return "", errors.New("the name cannot end with a dot")
	}
	return name, nil
}

// SuggestName proposes an instance name from the TCI server's device value
// (may be empty), the target and this machine's host name.
func SuggestName(device string, t Target, machine string) string {
	// The device value comes from the network: keep only what a name may hold.
	device = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(device, "")))
	device = strings.TrimRight(device, ". ")
	if device == "" {
		device = "TCI"
	}

	name := device
	switch t.Kind {
	case Local:
		if m := ShortHostname(machine); m != "" {
			name += " on " + m
		}
	case IP:
		name += " at " + t.IP.String()
	case Hostname:
		name += " at " + ShortHostname(t.Host)
	}
	return strings.TrimRight(truncate(name, maxNameBytes), ". ") // a name cannot end with a dot
}

// truncate cuts s to at most max bytes without splitting a character.
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return strings.TrimSpace(s[:max])
}

// ShortHostname returns h up to its first dot.
func ShortHostname(h string) string {
	short, _, _ := strings.Cut(h, ".")
	return short
}
