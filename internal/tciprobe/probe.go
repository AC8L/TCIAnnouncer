// Package tciprobe tells whether a host and port are a TCI radio server, and
// finds the TCI servers on this machine.
package tciprobe

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Info is what a TCI server says about itself when a client connects.
type Info struct{ Protocol, Version, Device string }

// ErrNotTCI means the port answers but no TCI greeting came from it.
var ErrNotTCI = errors.New("something answers on this port, but it is not a TCI server")

const (
	probeTimeout    = 3 * time.Second        // the whole probe
	greetingTimeout = 2 * time.Second        // reading, after the handshake
	closeTimeout    = 300 * time.Millisecond // reading on, after the close frame
	maxFrame        = 1 << 20
	maxResponse     = 64 << 10 // the HTTP answer to the handshake
)

// WebSocket opcodes.
const (
	opContinuation = 0
	opText         = 1
	opBinary       = 2
	opClose        = 8
	opPing         = 9
	opPong         = 10
)

// Probe connects to host (an IP or a name) and reads the TCI greeting. It sends
// nothing but the WebSocket handshake and a close frame.
//
// An error that is not ErrNotTCI means no connection was made.
func Probe(ctx context.Context, host string, port int) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	address := net.JoinHostPort(host, strconv.Itoa(port))
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return Info{}, fmt.Errorf("cannot connect to %s: %w", address, err)
	}
	defer conn.Close()

	deadline, _ := ctx.Deadline()
	conn.SetWriteDeadline(deadline)
	// Ending the context, for whatever reason, unblocks a pending read.
	unblocked := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		conn.SetReadDeadline(time.Unix(1, 0))
		close(unblocked)
	})
	defer stop()

	limit := &io.LimitedReader{R: conn, N: maxResponse}
	r := bufio.NewReader(limit)
	if err := handshake(conn, r, address); err != nil {
		return Info{}, ErrNotTCI
	}
	limit.N = math.MaxInt64

	// Early enough to close politely before the deadline.
	timer := time.AfterFunc(min(greetingTimeout, time.Until(deadline)-closeTimeout), cancel)
	defer timer.Stop()

	info, isTCI := readGreeting(r)

	if !stop() {
		<-unblocked // or it could undo the read deadline sayGoodbye sets
	}
	sayGoodbye(conn, deadline)
	if !isTCI {
		return Info{}, ErrNotTCI
	}
	return info, nil
}

func handshake(w io.Writer, r *bufio.Reader, address string) error {
	var key [16]byte
	rand.Read(key[:])
	_, err := fmt.Fprintf(w, "GET / HTTP/1.1\r\nHost: %s\r\n"+
		"Upgrade: websocket\r\nConnection: Upgrade\r\n"+
		"Sec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		address, base64.StdEncoding.EncodeToString(key[:]))
	if err != nil {
		return err
	}
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return fmt.Errorf("handshake answered %s", resp.Status)
	}
	return nil
}

// readGreeting reads commands until the protocol and device are known, the
// greeting ends, or nothing more can be read. isTCI reports whether a protocol
// command was seen.
func readGreeting(r io.Reader) (info Info, isTCI bool) {
	var pending string // a command not yet ended by ";"
	var hasDevice, binaryMessage bool
	for {
		opcode, payload, err := readFrame(r)
		if err != nil {
			return info, isTCI
		}
		switch opcode {
		case opText:
			binaryMessage = false
		case opBinary:
			binaryMessage = true
			continue
		case opContinuation:
			if binaryMessage {
				continue
			}
		case opPing, opPong:
			continue
		default: // close, or an opcode that does not exist
			return info, isTCI
		}

		commands := strings.Split(pending+string(payload), ";")
		pending = commands[len(commands)-1]
		for _, command := range commands[:len(commands)-1] {
			name, args, _ := strings.Cut(strings.TrimSpace(command), ":")
			switch strings.ToLower(name) {
			case "protocol":
				fields := strings.Split(args, ",")
				info.Protocol, info.Version = strings.TrimSpace(fields[0]), ""
				if len(fields) > 1 {
					info.Version = strings.TrimSpace(fields[1])
				}
				isTCI = true
			case "device":
				info.Device = strings.TrimSpace(args)
				hasDevice = true
			case "ready":
				return info, isTCI
			}
			if isTCI && hasDevice {
				return info, isTCI
			}
		}
		if len(pending) > maxFrame {
			return info, isTCI
		}
	}
}

// readFrame reads one frame from a server, which never masks its frames.
func readFrame(r io.Reader) (opcode byte, payload []byte, err error) {
	var header [8]byte
	if _, err := io.ReadFull(r, header[:2]); err != nil {
		return 0, nil, err
	}
	opcode = header[0] & 0x0F
	if header[1]&0x80 != 0 {
		return 0, nil, errors.New("masked frame from a server")
	}
	length := uint64(header[1])
	switch length {
	case 126:
		if _, err := io.ReadFull(r, header[:2]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(header[:2]))
	case 127:
		if _, err := io.ReadFull(r, header[:8]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(header[:8])
	}
	if length > maxFrame {
		return 0, nil, errors.New("frame too large")
	}
	payload = make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return opcode, payload, nil
}

// sayGoodbye sends the close frame and the end of the stream, then reads on for
// a moment, not past deadline. A server is usually still sending: closing with
// its data unread resets the connection, and the close frame may be lost.
func sayGoodbye(conn net.Conn, deadline time.Time) {
	sendClose(conn)
	if tcp, ok := conn.(*net.TCPConn); ok {
		tcp.CloseWrite()
	}
	if soon := time.Now().Add(closeTimeout); soon.Before(deadline) {
		deadline = soon
	}
	conn.SetReadDeadline(deadline)
	io.Copy(io.Discard, conn)
}

// sendClose sends an empty close frame, masked as a client's must be.
func sendClose(conn net.Conn) {
	frame := [6]byte{0x80 | opClose, 0x80}
	rand.Read(frame[2:])
	// The probe's own deadline may have just passed; six bytes do not block.
	conn.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
	conn.Write(frame[:]) // a server that already hung up is no problem
}
