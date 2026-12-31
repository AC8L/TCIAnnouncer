package target

import (
	"net/netip"
	"strings"
	"testing"
	"unicode/utf8"
)

func ipTarget(s string) Target { return Target{Kind: IP, IP: netip.MustParseAddr(s)} }

func TestClassify(t *testing.T) {
	label64 := strings.Repeat("a", 64)
	tests := []struct {
		in    string
		kind  Kind
		ip    string
		host  string
		label string
		err   bool
	}{
		{in: "", kind: Local},
		{in: " localhost ", kind: Local},
		{in: "LOCALHOST", kind: Local},
		{in: "127.0.0.1", kind: Local},
		{in: "127.5.6.7", kind: Local},
		{in: "::1", kind: Local},
		{in: "[::1]", kind: Local},
		{in: "192.168.1.50", kind: IP, ip: "192.168.1.50", label: "tci-192-168-1-50"},
		{in: "fe80::1", kind: IP, ip: "fe80::1", label: "tci-fe80--1"},
		{in: "2001:db8::", kind: IP, ip: "2001:db8::", label: "tci-2001-db8--0"},
		{in: "fe80::", kind: IP, ip: "fe80::", label: "tci-fe80--0"},
		{in: "2001:DB8::10", kind: IP, ip: "2001:db8::10", label: "tci-2001-db8--10"},
		{in: "[2001:db8::10]", kind: IP, ip: "2001:db8::10", label: "tci-2001-db8--10"},
		{in: "::ffff:192.168.1.5", kind: IP, ip: "192.168.1.5", label: "tci-192-168-1-5"},
		{in: "flexpad", kind: Hostname, host: "flexpad.local"},
		{in: "Johns-iPad.local.", kind: Hostname, host: "johns-ipad.local"},
		{in: "radio.example.com", kind: Hostname, host: "radio.example.com"},
		{in: "fe80::1%en0", err: true},
		{in: "0.0.0.0", err: true},
		{in: "::", err: true},
		{in: "192.168.1", err: true},
		{in: "999.1.1.1", err: true},
		{in: "bad host", err: true},
		{in: "a..b", err: true},
		{in: "-x.com", err: true},
		{in: "x-.com", err: true},
		{in: "http://x", err: true},
		{in: "host:40001", err: true},
		{in: label64, err: true},
		{in: label64 + ".com", err: true},
		{in: strings.Repeat("a.", 127) + "com", err: true}, // over 253 bytes
		{in: "rádio", err: true},
		{in: "a_b", err: true},
	}
	for _, tt := range tests {
		got, err := Classify(tt.in)
		if tt.err {
			if err == nil {
				t.Errorf("Classify(%q) = %+v, want error", tt.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("Classify(%q): %v", tt.in, err)
			continue
		}
		var ip, label string
		if got.IP.IsValid() {
			ip = got.IP.String()
			label = ProxyLabel(got.IP)
		}
		if got.Kind != tt.kind || ip != tt.ip || got.Host != tt.host || label != tt.label {
			t.Errorf("Classify(%q) = kind %d ip %q host %q label %q, want kind %d ip %q host %q label %q",
				tt.in, got.Kind, ip, got.Host, label, tt.kind, tt.ip, tt.host, tt.label)
		}
	}
}

func TestClassifyErrorsSayWhy(t *testing.T) {
	for in, want := range map[string]string{
		"host:40001":  "port",
		"[::1]:40001": "port",
		"fe80::1%en0": "zone",
		"192.168.1":   "IP address",
	} {
		_, err := Classify(in)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Classify(%q) error = %v, want it to contain %q", in, err, want)
		}
	}
}

func TestString(t *testing.T) {
	for _, tt := range []struct {
		in   Target
		want string
	}{
		{Target{Kind: Local}, "localhost"},
		{ipTarget("2001:db8::10"), "2001:db8::10"},
		{Target{Kind: Hostname, Host: "flexpad.local"}, "flexpad.local"},
	} {
		if got := tt.in.String(); got != tt.want {
			t.Errorf("String() = %q, want %q", got, tt.want)
		}
	}
}

func TestNormalizeName(t *testing.T) {
	if got, err := NormalizeName("  FLEX  "); err != nil || got != "FLEX" {
		t.Errorf(`NormalizeName("  FLEX  ") = %q, %v`, got, err)
	}
	for _, in := range []string{"", "   ", strings.Repeat("a", 64), "a\x00b", "a\nb", "a\xffb", "FLEX.", "FLEX. ", "."} {
		if _, err := NormalizeName(in); err == nil {
			t.Errorf("NormalizeName(%q) succeeded, want error", in)
		}
	}
	for _, in := range []string{strings.Repeat("a", 63), "Rádio ü", "TCI at 192.168.1.50", ".a..b"} {
		if got, err := NormalizeName(in); err != nil || got != in {
			t.Errorf("NormalizeName(%q) = %q, %v", in, got, err)
		}
	}
}

func TestValidatePort(t *testing.T) {
	for _, p := range []int{0, -1, 65536} {
		if ValidatePort(p) == nil {
			t.Errorf("ValidatePort(%d) succeeded, want error", p)
		}
	}
	for _, p := range []int{1, 40001, 65535} {
		if err := ValidatePort(p); err != nil {
			t.Errorf("ValidatePort(%d): %v", p, err)
		}
	}
}

func TestSuggestName(t *testing.T) {
	for _, tt := range []struct {
		device  string
		target  Target
		machine string
		want    string
	}{
		{"FLEX-6700", Target{Kind: Local}, "Mac", "FLEX-6700 on Mac"},
		{"", Target{Kind: Local}, "Mac", "TCI on Mac"},
		{"FLEX-6700", Target{Kind: Local}, "", "FLEX-6700"},
		{"", ipTarget("192.168.1.50"), "Mac", "TCI at 192.168.1.50"},
		{"FLEX-6700", Target{Kind: Hostname, Host: "johns-ipad.local"}, "Mac", "FLEX-6700 at johns-ipad"},
		{"Radio Inc.", Target{Kind: Local}, "", "Radio Inc"},
		{" . ", Target{Kind: Local}, "Mac", "TCI on Mac"},
		{strings.Repeat("a", 55), ipTarget("192.168.1.50"), "", strings.Repeat("a", 55) + " at 192"},
		{"FLEX\x006700\n", Target{Kind: Local}, "Mac.local", "FLEX6700 on Mac"},
	} {
		if got := SuggestName(tt.device, tt.target, tt.machine); got != tt.want {
			t.Errorf("SuggestName(%q, %v, %q) = %q, want %q", tt.device, tt.target, tt.machine, got, tt.want)
		}
	}

	got := SuggestName(strings.Repeat("ü", 40), Target{Kind: Local}, "Mac")
	if want := strings.Repeat("ü", 31); got != want {
		t.Errorf("long device name: got %q (%d bytes, valid=%v), want %q", got, len(got), utf8.ValidString(got), want)
	}
}

func TestShortHostname(t *testing.T) {
	for in, want := range map[string]string{"Mac.local": "Mac", "pi": "pi", "": ""} {
		if got := ShortHostname(in); got != want {
			t.Errorf("ShortHostname(%q) = %q, want %q", in, got, want)
		}
	}
}
