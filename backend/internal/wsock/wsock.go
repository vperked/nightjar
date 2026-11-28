// Package wsock is a minimal server side of WebSocket (RFC 6455).
package wsock

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// Frame opcodes.
	OpContinuation = 0x0
	OpText         = 0x1
	OpBinary       = 0x2
	OpClose        = 0x8
	OpPing         = 0x9
	OpPong         = 0xA
)

const (
	// Close status codes.
	CloseNormal    = 1000
	CloseGoingAway = 1001
	CloseProtocol  = 1002
	CloseTooBig    = 1009
)

// MaxMessage is the largest message accepted; larger ones close the connection.
const MaxMessage = 4 << 20

const acceptGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// ErrClosed is returned once the peer has closed the connection.
var ErrClosed = errors.New("websocket closed")

// Conn is a server-side WebSocket connection. One goroutine may read while others write.
type Conn struct {
	conn     net.Conn
	br       *bufio.Reader
	Protocol string

	wmu    sync.Mutex
	closed bool
}

// IsUpgrade reports whether r is a WebSocket handshake.
func IsUpgrade(r *http.Request) bool {
	return headerHas(r.Header, "Connection", "upgrade") && strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

func headerHas(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}

// Accept computes the Sec-WebSocket-Accept value for a client key.
func Accept(key string) string {
	sum := sha1.Sum([]byte(key + acceptGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// Upgrade completes the handshake and hijacks the connection. It selects the first
// subprotocol in protocols that the client offered. On error, a response has been written.
func Upgrade(w http.ResponseWriter, r *http.Request, protocols []string) (*Conn, error) {
	fail := func(code int, msg string) (*Conn, error) {
		http.Error(w, msg, code)
		return nil, errors.New(msg)
	}
	if r.Method != http.MethodGet || !IsUpgrade(r) {
		return fail(http.StatusUpgradeRequired, "this is a WebSocket")
	}
	if r.Header.Get("Sec-WebSocket-Version") != "13" {
		w.Header().Set("Sec-WebSocket-Version", "13")
		return fail(http.StatusUpgradeRequired, "unsupported WebSocket version")
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if k, err := base64.StdEncoding.DecodeString(key); err != nil || len(k) != 16 {
		return fail(http.StatusBadRequest, "bad Sec-WebSocket-Key")
	}
	chosen := ""
	for _, v := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); chosen == "" && slices.Contains(protocols, p) {
				chosen = p
			}
		}
	}
	conn, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return fail(http.StatusInternalServerError, "this connection cannot be taken over")
	}
	// Server deadlines are for requests; a WebSocket lasts as long as it is used.
	// Server timeouts are for requests; a WebSocket is long-lived.
	conn.SetDeadline(time.Time{})
	resp := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + Accept(key) + "\r\n"
	if chosen != "" {
		resp += "Sec-WebSocket-Protocol: " + chosen + "\r\n"
	}
	if _, err := io.WriteString(conn, resp+"\r\n"); err != nil {
		conn.Close()
		return nil, err
	}
	return &Conn{conn: conn, br: brw.Reader, Protocol: chosen}, nil
}

type frame struct {
	fin     bool
	op      byte
	payload []byte
}

func (c *Conn) readFrame(limit int) (frame, error) {
	var h [2]byte
	if _, err := io.ReadFull(c.br, h[:]); err != nil {
		return frame{}, err
	}
	f := frame{fin: h[0]&0x80 != 0, op: h[0] & 0x0F}
	if h[0]&0x70 != 0 {
		return f, c.fail(CloseProtocol, "reserved bits set")
	}
	masked := h[1]&0x80 != 0
	n := uint64(h[1] & 0x7F)
	switch n {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(c.br, b[:]); err != nil {
			return f, err
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(c.br, b[:]); err != nil {
			return f, err
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if !masked {
		return f, c.fail(CloseProtocol, "unmasked frame")
	}
	control := f.op >= 0x8
	if control && (n > 125 || !f.fin) {
		return f, c.fail(CloseProtocol, "bad control frame")
	}
	if n > uint64(limit) {
		return f, c.fail(CloseTooBig, "message too big")
	}
	var mask [4]byte
	if _, err := io.ReadFull(c.br, mask[:]); err != nil {
		return f, err
	}
	f.payload = make([]byte, n)
	if _, err := io.ReadFull(c.br, f.payload); err != nil {
		return f, err
	}
	for i := range f.payload {
		f.payload[i] ^= mask[i%4]
	}
	return f, nil
}

// ReadMessage returns the next text or binary message, reassembling fragments and answering
// pings and close frames. It returns ErrClosed after the peer closes.
func (c *Conn) ReadMessage() (op int, data []byte, err error) {
	var msg []byte
	msgOp := -1
	for {
		f, err := c.readFrame(MaxMessage - len(msg))
		if err != nil {
			return 0, nil, err
		}
		switch f.op {
		case OpPing:
			if err := c.write(OpPong, f.payload); err != nil {
				return 0, nil, err
			}
			continue
		case OpPong:
			continue
		case OpClose:
			code := CloseNormal
			if len(f.payload) >= 2 {
				code = int(binary.BigEndian.Uint16(f.payload))
			}
			c.Close(code, "")
			return 0, nil, ErrClosed
		case OpText, OpBinary:
			if msgOp != -1 {
				return 0, nil, c.fail(CloseProtocol, "a new message inside a fragmented one")
			}
			msgOp = int(f.op)
		case OpContinuation:
			if msgOp == -1 {
				return 0, nil, c.fail(CloseProtocol, "a continuation with nothing to continue")
			}
		default:
			return 0, nil, c.fail(CloseProtocol, fmt.Sprintf("unknown opcode %d", f.op))
		}
		msg = append(msg, f.payload...)
		if f.fin {
			if msg == nil {
				msg = []byte{}
			}
			return msgOp, msg, nil
		}
	}
}

// WriteMessage sends data as a single unfragmented frame of type op.
func (c *Conn) WriteMessage(op int, data []byte) error { return c.write(byte(op), data) }

// Ping sends a ping, keeping idle connections open through proxies.
func (c *Conn) Ping() error { return c.write(OpPing, nil) }

func (c *Conn) write(op byte, data []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.closed {
		return ErrClosed
	}
	return c.writeLocked(op, data)
}

func (c *Conn) writeLocked(op byte, data []byte) error {
	h := make([]byte, 0, 10+len(data))
	h = append(h, 0x80|op)
	switch n := len(data); {
	case n <= 125:
		h = append(h, byte(n))
	case n <= 0xFFFF:
		h = append(h, 126)
		h = binary.BigEndian.AppendUint16(h, uint16(n))
	default:
		h = append(h, 127)
		h = binary.BigEndian.AppendUint64(h, uint64(n))
	}
	c.conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	_, err := c.conn.Write(append(h, data...))
	return err
}

// Close sends a close frame and closes the connection. It is safe to call more than once.
func (c *Conn) Close(code int, reason string) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if len(reason) > 123 {
		reason = reason[:123]
	}
	payload := binary.BigEndian.AppendUint16(nil, uint16(code))
	c.writeLocked(OpClose, append(payload, reason...))
	return c.conn.Close()
}

func (c *Conn) fail(code int, reason string) error {
	c.Close(code, reason)
	return errors.New("websocket: " + reason)
}
