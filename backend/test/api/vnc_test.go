package api_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"nightjar/internal/agent"
	"nightjar/internal/api"
	"nightjar/internal/collect"
	"nightjar/internal/config"
	"nightjar/internal/monitor"
	"nightjar/internal/remote"
	"nightjar/internal/storage"
)

type wsClient struct {
	c  net.Conn
	br *bufio.Reader
}

func (w *wsClient) send(op byte, p []byte) {
	b := []byte{0x80 | op, 0x80 | byte(len(p))}
	mask := []byte{9, 8, 7, 6}
	b = append(b, mask...)
	for i, x := range p {
		b = append(b, x^mask[i%4])
	}
	w.c.Write(b)
}

func (w *wsClient) read(t *testing.T) (byte, []byte) {
	t.Helper()
	var h [2]byte
	if _, err := io.ReadFull(w.br, h[:]); err != nil {
		t.Fatal(err)
	}
	n := int(h[1] & 0x7F)
	if n == 126 {
		var b [2]byte
		io.ReadFull(w.br, b[:])
		n = int(binary.BigEndian.Uint16(b[:]))
	}
	p := make([]byte, n)
	io.ReadFull(w.br, p)
	return h[0] & 0x0F, p
}

func openVNC(t *testing.T, dashboard, id string, port int, origin string) (*wsClient, *http.Response) {
	t.Helper()
	addr := strings.TrimPrefix(dashboard, "http://")
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(10 * time.Second))
	req := "GET /api/hosts/" + id + "/vnc?port=" + strconv.Itoa(port) + " HTTP/1.1\r\nHost: " + addr + "\r\nAuthorization: Bearer tok\r\n" +
		"Connection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Protocol: binary\r\n" +
		"Accept-Encoding: gzip\r\n"
	if origin != "" {
		req += "Origin: " + origin + "\r\n"
	}
	io.WriteString(c, req+"\r\n")
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &wsClient{c, br}, resp
}

func TestRemoteDesktopGoesThroughTheAgentsPinnedHTTPS(t *testing.T) {
	db := storage.Open(filepath.Join(t.TempDir(), "d.db"))
	t.Cleanup(db.Close)
	const agentToken = "0123456789abcdef0123456789abcdef"

	vnc, _ := net.Listen("tcp", "127.0.0.1:0")
	t.Cleanup(func() { vnc.Close() })
	go func() {
		for {
			c, err := vnc.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.WriteString(c, "RFB 003.008\n")
				io.Copy(c, c)
			}()
		}
	}()
	vncPort := vnc.Addr().(*net.TCPAddr).Port

	s0 := agent.NewSampler("test")
	s0.Sample(context.Background())
	ag := httptest.NewUnstartedServer(agent.Handler(s0, agentToken, nil, true))
	cert, _ := agent.Certificate(agentToken)
	ag.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	ag.StartTLS()
	t.Cleanup(ag.Close)
	rm := remote.New(remote.Options{Store: db})
	host, err := rm.Add(context.Background(), "box", ag.URL, agentToken)
	if err != nil {
		t.Fatal(err)
	}

	ctx := &monitor.Context{Cfg: config.Settings{}, Processes: collect.NewProcessScanner(), Sensors: collect.NewSensors(), GPU: &collect.GPUReader{}, Bandwidth: &collect.BandwidthMeter{}, Remote: rm}
	s := api.New(api.Config{Host: "127.0.0.1", Port: "8080", AuthToken: "tok", Store: db, FrontendDir: t.TempDir()}, ctx)
	dash := httptest.NewServer(s.Handler())
	t.Cleanup(dash.Close)
	self := dash.URL

	ws, resp := openVNC(t, dash.URL, host.ID, vncPort, self)
	if resp.StatusCode != http.StatusSwitchingProtocols || resp.Header.Get("Sec-WebSocket-Protocol") != "binary" {
		t.Fatalf("open: %d %v", resp.StatusCode, resp.Header)
	}
	if op, p := ws.read(t); op != 0x2 || string(p) != "RFB 003.008\n" {
		t.Fatalf("greeting: %d %q", op, p)
	}
	ws.send(0x2, []byte("RFB 003.008\n"))
	if op, p := ws.read(t); op != 0x2 || string(p) != "RFB 003.008\n" {
		t.Fatalf("echo: %d %q", op, p)
	}

	free, _ := net.Listen("tcp", "127.0.0.1:0")
	freePort := free.Addr().(*net.TCPAddr).Port
	free.Close()
	ws, resp = openVNC(t, dash.URL, host.ID, freePort, self)
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("open: %d", resp.StatusCode)
	}
	op, p := ws.read(t)
	var msg struct{ Error string }
	json.Unmarshal(p, &msg)
	if op != 0x1 || !strings.Contains(msg.Error, "start a VNC server") {
		t.Fatalf("why: %d %q", op, p)
	}
	if op, _ := ws.read(t); op != 0x8 {
		t.Fatalf("then closed: %d", op)
	}

	for _, origin := range []string{"https://evil.example", ""} {
		if _, resp := openVNC(t, dash.URL, host.ID, vncPort, origin); resp.StatusCode != http.StatusForbidden {
			t.Fatalf("origin %q: %d", origin, resp.StatusCode)
		}
	}
	if _, resp := openVNC(t, dash.URL, "nope", vncPort, self); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown server: %d", resp.StatusCode)
	}
}
