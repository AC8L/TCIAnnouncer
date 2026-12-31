package tciprobe

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func probeFake(t *testing.T, b behaviour) (Info, time.Duration, error) {
	t.Helper()
	f := startFake(t, b)
	start := time.Now()
	info, err := Probe(context.Background(), "127.0.0.1", f.port)
	return info, time.Since(start), err
}

func wantInfo(t *testing.T, b behaviour, want Info) {
	t.Helper()
	got, elapsed, err := probeFake(t, b)
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if got != want {
		t.Errorf("Probe = %+v, want %+v", got, want)
	}
	if elapsed > 3500*time.Millisecond {
		t.Errorf("took %v", elapsed)
	}
}

func wantNotTCI(t *testing.T, b behaviour, within time.Duration) {
	t.Helper()
	_, elapsed, err := probeFake(t, b)
	if !errors.Is(err, ErrNotTCI) {
		t.Errorf("err = %v, want ErrNotTCI", err)
	}
	if elapsed > within {
		t.Errorf("took %v, want under %v", elapsed, within)
	}
}

func TestProbeSmartSDRGreeting(t *testing.T) {
	wantInfo(t, greeting("protocol:CommonRadio,2.1;", "device:FLEX-6700;", "receive_only:false;"),
		Info{Protocol: "CommonRadio", Version: "2.1", Device: "FLEX-6700"})
}

func TestProbeOneFrameManyCommands(t *testing.T) {
	wantInfo(t, greeting("PROTOCOL:ExpertSDR3,1.9;device:SunSDR2DX;ready;"),
		Info{Protocol: "ExpertSDR3", Version: "1.9", Device: "SunSDR2DX"})
}

func TestProbeCommandSplitAcrossFrames(t *testing.T) {
	wantInfo(t, greeting("proto", "col:CommonRadio,2.1;dev", "ice:FLEX-6700;"),
		Info{Protocol: "CommonRadio", Version: "2.1", Device: "FLEX-6700"})
}

func TestProbeFrameKinds(t *testing.T) {
	long16 := "x:" + strings.Repeat("a", 300) + ";"
	long64 := "x:" + strings.Repeat("a", 70_000) + ";"
	wantInfo(t, frames(
		frame(0x89, "ping"),
		frame(0x8A, "pong"),
		frame(0x82, "protocol:Binary,0;"), // binary: skipped,
		frame(0x81, long16),
		frame(0x81, long64),
		frame(0x01, "protocol:Common"), // first fragment
		frame(0x89, "ping between fragments"),
		frame(0x80, "Radio,2.1;"), // continuation
		frame(0x02, "device:Binary;"),
		frame(0x80, "device:BinaryToo;"), // continuation of a binary message
		frame(0x81, "device:FLEX-6700;"),
	), Info{Protocol: "CommonRadio", Version: "2.1", Device: "FLEX-6700"})
}

func TestProbeNoDeviceIsStillTCI(t *testing.T) {
	wantInfo(t, greeting("protocol:ExpertSDR3,1.9;", "ready;"),
		Info{Protocol: "ExpertSDR3", Version: "1.9"})
}

func TestProbeNoDeviceNoReadyStopsOnItsOwn(t *testing.T) {
	wantInfo(t, greeting("protocol:ExpertSDR3,1.9;"),
		Info{Protocol: "ExpertSDR3", Version: "1.9"})
}

func TestProbeStopsAtReady(t *testing.T) {
	_, elapsed, err := probeFake(t, greeting("protocol:X,1;", "ready;"))
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if elapsed > time.Second {
		t.Errorf("took %v, want under 1 s", elapsed)
	}
}

func TestProbeHTTPPageIsNotTCI(t *testing.T) { wantNotTCI(t, httpPage, time.Second) }

func TestProbeBigFrameIsNotTCI(t *testing.T) { wantNotTCI(t, bigFrame, time.Second) }

func TestProbeCloseAfterHandshakeIsNotTCI(t *testing.T) {
	wantNotTCI(t, closeAfterHandshake, time.Second)
}

func TestProbeCloseFrameIsNotTCI(t *testing.T) {
	wantNotTCI(t, frames(frame(0x88, "")), time.Second)
}

func TestProbeSilentServerTimesOut(t *testing.T) {
	wantNotTCI(t, silent, 3500*time.Millisecond)
}

func TestProbeRefused(t *testing.T) {
	_, err := Probe(context.Background(), "127.0.0.1", freePort(t))
	if err == nil || errors.Is(err, ErrNotTCI) {
		t.Errorf("err = %v, want a network error", err)
	}
}

func TestProbeSendsNoTCICommand(t *testing.T) {
	// Nothing is left unread after "ready", so the close frame must arrive whole.
	f := startFake(t, greeting("protocol:X,1;", "ready;"))
	if _, err := Probe(context.Background(), "127.0.0.1", f.port); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	got := f.received(t)
	// FIN + close, masked with an empty payload, then the 4 mask bytes.
	if len(got) != 6 || got[0] != 0x88 || got[1] != 0x80 {
		t.Errorf("client sent % x after the handshake, want one masked close frame", got)
	}
}

func TestProbeHonoursContext(t *testing.T) {
	f := startFake(t, silent)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	_, err := Probe(ctx, "127.0.0.1", f.port)
	if !errors.Is(err, ErrNotTCI) {
		t.Errorf("err = %v, want ErrNotTCI", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("took %v, want under 1 s", elapsed)
	}
}
