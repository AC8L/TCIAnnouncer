package tciprobe

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"
)

// behaviour is what a fake server does with a connection once it is accepted.
// Afterwards the fake records what the client sends until the client hangs up.
type behaviour func(conn net.Conn, r *bufio.Reader)

type fakeTCI struct {
	port int
	sent chan []byte // per connection: the bytes the client sent after its request
}

// received waits for the client to hang up and returns what it sent after the
// handshake request.
func (f *fakeTCI) received(t *testing.T) []byte {
	t.Helper()
	select {
	case b := <-f.sent:
		return b
	case <-time.After(5 * time.Second):
		t.Fatal("the client never closed its connection")
		return nil
	}
}

func startFake(t *testing.T, b behaviour) *fakeTCI {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeTCI{port: l.Addr().(*net.TCPAddr).Port, sent: make(chan []byte, 16)}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var conns []net.Conn
	wg.Go(func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
			wg.Go(func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				b(conn, r)
				rest, _ := io.ReadAll(r)
				select {
				case f.sent <- rest:
				default:
				}
			})
		}
	})
	t.Cleanup(func() {
		l.Close()
		mu.Lock()
		for _, c := range conns {
			c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	return f
}

// upgrade reads the client's request and answers 101.
func upgrade(conn net.Conn, r *bufio.Reader) bool {
	req, err := http.ReadRequest(r)
	if err != nil {
		return false
	}
	sum := sha1.Sum([]byte(req.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	_, err = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\n"+
		"Upgrade: websocket\r\nConnection: Upgrade\r\n"+
		"Sec-WebSocket-Accept: "+base64.StdEncoding.EncodeToString(sum[:])+"\r\n\r\n")
	return err == nil
}

// frame builds an unmasked server frame. first is the FIN bit and opcode.
func frame(first byte, payload string) []byte {
	out := []byte{first}
	switch n := len(payload); {
	case n < 126:
		out = append(out, byte(n))
	case n < 1<<16:
		out = binary.BigEndian.AppendUint16(append(out, 126), uint16(n))
	default:
		out = binary.BigEndian.AppendUint64(append(out, 127), uint64(n))
	}
	return append(out, payload...)
}

// frames sends the given frames after the handshake and keeps the connection open.
func frames(fs ...[]byte) behaviour {
	return func(conn net.Conn, r *bufio.Reader) {
		if !upgrade(conn, r) {
			return
		}
		for _, f := range fs {
			if _, err := conn.Write(f); err != nil {
				return
			}
		}
	}
}

// greeting sends one text frame per message.
func greeting(msgs ...string) behaviour {
	var fs [][]byte
	for _, m := range msgs {
		fs = append(fs, frame(0x81, m))
	}
	return frames(fs...)
}

func httpPage(conn net.Conn, r *bufio.Reader) {
	if _, err := http.ReadRequest(r); err != nil {
		return
	}
	io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nContent-Length: 13\r\n\r\n<html></html>")
}

// silent accepts and says nothing.
func silent(net.Conn, *bufio.Reader) {}

// bigFrame declares a 2 MiB text frame.
func bigFrame(conn net.Conn, r *bufio.Reader) {
	if upgrade(conn, r) {
		conn.Write(binary.BigEndian.AppendUint64([]byte{0x81, 127}, 2<<20))
	}
}

func closeAfterHandshake(conn net.Conn, r *bufio.Reader) {
	if upgrade(conn, r) {
		conn.Close()
	}
}

// freePort returns a port that nobody listens on.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
