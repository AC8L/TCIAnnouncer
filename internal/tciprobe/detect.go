package tciprobe

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

// CandidatePorts are the ports TCI programs use: ExpertSDR2, SmartSDR and
// Link705 on 40001; ExpertSDR3, Thetis and AetherSDR on 50001.
var CandidatePorts = []int{40001, 50001, 40002, 50002}

const (
	detectTimeout = 1500 * time.Millisecond // per port
	lanTimeout    = 500 * time.Millisecond
)

// Found is a TCI server running on this machine.
type Found struct {
	Port int
	Info Info
	// LoopbackOnly means the server does not accept connections on this
	// machine's network address, so other devices cannot reach it.
	LoopbackOnly bool
}

// DetectLocal returns the TCI servers on this machine, in CandidatePorts order.
func DetectLocal(ctx context.Context) []Found {
	return detect(ctx, CandidatePorts, firstLANAddr)
}

func detect(ctx context.Context, ports []int, lanAddr func() (netip.Addr, bool)) []Found {
	lan, hasLAN := lanAddr()
	results := make([]*Found, len(ports))
	var wg sync.WaitGroup
	for i, port := range ports {
		wg.Go(func() {
			probeCtx, cancel := context.WithTimeout(ctx, detectTimeout)
			defer cancel()
			info, err := Probe(probeCtx, "127.0.0.1", port)
			if err != nil {
				return
			}
			results[i] = &Found{Port: port, Info: info, LoopbackOnly: hasLAN && !reachable(ctx, lan, port)}
		})
	}
	wg.Wait()

	var found []Found
	for _, f := range results {
		if f != nil {
			found = append(found, *f)
		}
	}
	return found
}

// reachable reports whether a TCP connection to the address can be made. A
// check cut short by the caller proves nothing, and counts as reachable.
func reachable(ctx context.Context, addr netip.Addr, port int) bool {
	dialer := net.Dialer{Timeout: lanTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(addr.String(), strconv.Itoa(port)))
	if err != nil {
		return ctx.Err() != nil
	}
	conn.Close()
	return true
}

// firstLANAddr returns the first non-loopback IPv4 address of an interface
// that is up.
func firstLANAddr() (netip.Addr, bool) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return netip.Addr{}, false
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			prefix, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			if ip := prefix.Addr().Unmap(); ip.Is4() && !ip.IsLoopback() {
				return ip, true
			}
		}
	}
	return netip.Addr{}, false
}
