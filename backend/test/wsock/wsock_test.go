package wsock_test

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nightjar/internal/wsock"
)

type client struct {
	c  net.Conn
	br *bufio.Reader
}

func dial(t *testing.T, url string, headers string) (*client, *http.Response) {
	c, err := net.Dial("tcp", strings.TrimPrefix(url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\n"+headers+"\r\n")
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &client{c, br}, resp
}

const handshake = "Connection: keep-alive, Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Protocol: chat, binary\r\n"

func (c *client) send(fin bool, op byte, payload []byte) {
	b := []byte{op}
	if fin {
		b[0] |= 0x80
	}
	switch n := len(payload); {
	case n <= 125:
		b = append(b, 0x80|byte(n))
	case n <= 0xFFFF:
		b = append(b, 0x80|126)
		b = binary.BigEndian.AppendUint16(b, uint16(n))
	default:
		b = append(b, 0x80|127)
		b = binary.BigEndian.AppendUint64(b, uint64(n))
	}
	mask := []byte{1, 2, 3, 4}
	b = append(b, mask...)
	for i, x := range payload {
		b = append(b, x^mask[i%4])
	}
	c.c.Write(b)
}

func (c *client) read(t *testing.T) (byte, []byte) {
	var h [2]byte
	if _, err := io.ReadFull(c.br, h[:]); err != nil {
		t.Fatal(err)
	}
	if h[1]&0x80 != 0 {
		t.Fatal("the server masked a frame")
	}
	n := int(h[1] & 0x7F)
	switch n {
	case 126:
		var b [2]byte
		io.ReadFull(c.br, b[:])
		n = int(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		io.ReadFull(c.br, b[:])
		n = int(binary.BigEndian.Uint64(b[:]))
	}
	p := make([]byte, n)
	io.ReadFull(c.br, p)
	return h[0] & 0x0F, p
}

func echoServer(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := wsock.Upgrade(w, r, []string{"binary"})
		if err != nil {
			return
		}
		for {
			op, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			ws.WriteMessage(op, data)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHandshakeEchoAndClose(t *testing.T) {
	srv := echoServer(t)
	c, resp := dial(t, srv.URL, handshake)
	if resp.StatusCode != 101 || resp.Header.Get("Sec-WebSocket-Accept") != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" || resp.Header.Get("Sec-WebSocket-Protocol") != "binary" {
		t.Fatalf("handshake: %d %v", resp.StatusCode, resp.Header)
	}

	c.send(true, wsock.OpBinary, []byte{0, 1, 2, 255})
	if op, p := c.read(t); op != wsock.OpBinary || string(p) != "\x00\x01\x02\xff" {
		t.Fatalf("binary: %d %q", op, p)
	}
	c.send(false, wsock.OpText, []byte("hel"))
	c.send(true, wsock.OpPing, []byte("p"))
	c.send(true, wsock.OpContinuation, []byte("lo"))
	if op, p := c.read(t); op != wsock.OpPong || string(p) != "p" {
		t.Fatalf("pong: %d %q", op, p)
	}
	if op, p := c.read(t); op != wsock.OpText || string(p) != "hello" {
		t.Fatalf("fragments: %d %q", op, p)
	}
	big := []byte(strings.Repeat("x", 70000))
	c.send(true, wsock.OpBinary, big)
	if _, p := c.read(t); len(p) != len(big) {
		t.Fatalf("a big message came back as %d bytes", len(p))
	}
	c.send(true, wsock.OpClose, []byte{0x03, 0xE8})
	if op, p := c.read(t); op != wsock.OpClose || binary.BigEndian.Uint16(p) != wsock.CloseNormal {
		t.Fatalf("close: %d %v", op, p)
	}
}

func TestBadFramesAndHandshakesAreTurnedAway(t *testing.T) {
	srv := echoServer(t)
	if _, resp := dial(t, srv.URL, ""); resp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("not a websocket: %d", resp.StatusCode)
	}
	if _, resp := dial(t, srv.URL, strings.Replace(handshake, "dGhlIHNhbXBsZSBub25jZQ==", "short", 1)); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad key: %d", resp.StatusCode)
	}
	c, _ := dial(t, srv.URL, handshake)
	c.c.Write([]byte{0x82, 0x01, 'x'})
	if op, p := c.read(t); op != wsock.OpClose || binary.BigEndian.Uint16(p) != wsock.CloseProtocol {
		t.Fatalf("unmasked: %d %v", op, p)
	}
	c, _ = dial(t, srv.URL, handshake)
	h := []byte{0x82, 0x80 | 127}
	h = binary.BigEndian.AppendUint64(h, wsock.MaxMessage+1)
	c.c.Write(append(h, 1, 2, 3, 4))
	if op, p := c.read(t); op != wsock.OpClose || binary.BigEndian.Uint16(p) != wsock.CloseTooBig {
		t.Fatalf("too big: %d %v", op, p)
	}
}
