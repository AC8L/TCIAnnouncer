package tciprobe

import (
	"context"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func noLAN() (netip.Addr, bool) { return netip.Addr{}, false }

func lanAt(ip string) func() (netip.Addr, bool) {
	return func() (netip.Addr, bool) { return netip.MustParseAddr(ip), true }
}

func tciFake(t *testing.T) *fakeTCI {
	t.Helper()
	return startFake(t, greeting("protocol:CommonRadio,2.1;", "device:FLEX-6700;"))
}

func TestDetectFindsInGivenOrder(t *testing.T) {
	p1, p2 := tciFake(t).port, tciFake(t).port
	found := detect(context.Background(), []int{p2, p1, freePort(t)}, noLAN)
	var ports []int
	for _, f := range found {
		ports = append(ports, f.Port)
	}
	if !slices.Equal(ports, []int{p2, p1}) {
		t.Fatalf("ports = %v, want %v", ports, []int{p2, p1})
	}
	want := Info{Protocol: "CommonRadio", Version: "2.1", Device: "FLEX-6700"}
	if found[0].Info != want {
		t.Errorf("info = %+v, want %+v", found[0].Info, want)
	}
}

func TestDetectSkipsNonTCI(t *testing.T) {
	ports := []int{startFake(t, httpPage).port, startFake(t, silent).port}
	start := time.Now()
	if found := detect(context.Background(), ports, noLAN); len(found) != 0 {
		t.Errorf("found %+v, want nothing", found)
	}
	if elapsed := time.Since(start); elapsed > 3500*time.Millisecond {
		t.Errorf("took %v", elapsed)
	}
}

func detectOne(t *testing.T, lanAddr func() (netip.Addr, bool)) Found {
	t.Helper()
	found := detect(context.Background(), []int{tciFake(t).port}, lanAddr)
	if len(found) != 1 {
		t.Fatalf("found %+v, want one server", found)
	}
	return found[0]
}

// The fake is bound to 127.0.0.1, so any other address refuses or times out.
func TestDetectLoopbackOnly(t *testing.T) {
	if !detectOne(t, lanAt("127.0.0.2")).LoopbackOnly {
		t.Error("LoopbackOnly = false, want true")
	}
}

func TestDetectNotLoopbackOnlyWhenLANAnswers(t *testing.T) {
	if detectOne(t, lanAt("127.0.0.1")).LoopbackOnly {
		t.Error("LoopbackOnly = true, want false")
	}
}

func TestDetectNoLANAddress(t *testing.T) {
	if detectOne(t, noLAN).LoopbackOnly {
		t.Error("LoopbackOnly = true, want false")
	}
}
