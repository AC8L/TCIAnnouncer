package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestVersionFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"--version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
	if got := stdout.String(); got != "tci-announcer "+version+"\n" {
		t.Fatalf("stdout %q", got)
	}
}

func TestBadFlag(t *testing.T) {
	for _, args := range [][]string{{"--no-such-flag"}, {"extra"}} {
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), args, &stdout, &stderr); code != 2 {
			t.Errorf("%v: exit %d, want 2 (%s)", args, code, &stderr)
		}
	}
}

func TestCorruptConfigStops(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	args := []string{"--config", path, "--listen", "127.0.0.1:0", "--no-browser", "--backend", "builtin"}
	if code := run(t.Context(), args, &stdout, &stderr); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), path) {
		t.Errorf("stderr does not name the file: %s", &stderr)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "{not json" {
		t.Errorf("file changed: %q (%v)", b, err)
	}
}

func TestServesAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out, stdout := io.Pipe()
	var stderr bytes.Buffer
	exit := make(chan int, 1)
	go func() {
		args := []string{"--listen", "127.0.0.1:0", "--no-browser", "--backend", "builtin",
			"--config", filepath.Join(t.TempDir(), "config.json")}
		code := run(ctx, args, stdout, &stderr)
		stdout.Close()
		exit <- code
	}()

	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("no line on stdout: %v; stderr: %s", err, &stderr)
	}
	m := regexp.MustCompile(`^TCI Announcer is running\. Open (http://127\.0\.0\.1:\d+/)\n$`).FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("stdout %q", line)
	}

	client := &http.Client{Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	get := func(host string) int {
		req, err := http.NewRequest("GET", m[1]+"api/state", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host // "" keeps the URL's
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	if code := get(""); code != 200 {
		t.Errorf("GET /api/state: %d", code)
	}
	// Listening on loopback turns the Host check on.
	if code := get("evil.example"); code != 403 {
		t.Errorf("GET with a foreign Host: %d, want 403", code)
	}

	cancel()
	select {
	case code := <-exit:
		if code != 0 {
			t.Errorf("exit %d: %s", code, &stderr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run did not return within 3 s")
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr: %s", &stderr)
	}
}

func TestListenInUse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	address := ln.Addr().String()
	var stdout, stderr bytes.Buffer
	args := []string{"--listen", address, "--no-browser", "--backend", "builtin",
		"--config", filepath.Join(t.TempDir(), "config.json")}
	if code := run(t.Context(), args, &stdout, &stderr); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	for _, want := range []string{"already in use", address} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr lacks %q: %s", want, &stderr)
		}
	}
}

func TestListenAddress(t *testing.T) {
	for _, c := range []struct {
		listen   string
		loopback bool
		url      string
	}{
		{"127.0.0.1:8737", true, "http://127.0.0.1:9/"},
		{"localhost:8737", true, "http://localhost:9/"},
		{"[::1]:8737", true, "http://[::1]:9/"},
		{"0.0.0.0:8737", false, "http://pi:9/"},
		{"[::]:8737", false, "http://pi:9/"},
		{":8737", false, "http://pi:9/"},
		{"192.168.1.5:8737", false, "http://192.168.1.5:9/"},
	} {
		host, _, err := net.SplitHostPort(c.listen)
		if err != nil {
			t.Fatal(err)
		}
		if got := isLoopback(host); got != c.loopback {
			t.Errorf("%s: loopback %v", c.listen, got)
		}
		if got := pageURL(host, "pi", 9); got != c.url {
			t.Errorf("%s: URL %s, want %s", c.listen, got, c.url)
		}
	}
}
