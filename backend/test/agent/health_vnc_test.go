package agent_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nightjar/internal/agent"
)

func TestHealthAnswersWithTheToken(t *testing.T) {
	s := agent.NewSampler("test")
	s.Sample(context.Background())
	h := agent.Handler(s, tok, nil, true)
	req := httptest.NewRequest("GET", agent.HealthPath, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", rec.Code)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var got agent.Health
	json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != http.StatusOK || !got.OK || got.SampleAge < 0 || got.Started == 0 {
		t.Fatalf("healthy: %d %s", rec.Code, rec.Body)
	}
}

func TestTheSelfCheckGivesUpAfterMissesInARow(t *testing.T) {
	var answers atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := answers.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+tok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if n == 1 || n == 3 {
			json.NewEncoder(w).Encode(agent.Health{OK: true})
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(agent.Health{Error: "the newest reading is 1m0s old: sampling is stuck"})
	}))
	defer srv.Close()
	c := &agent.SelfCheck{URL: srv.URL + agent.HealthPath, Token: tok, Client: srv.Client()}
	if err := c.Check(context.Background()); err != nil {
		t.Fatalf("healthy: %v", err)
	}
	answers.Store(1)
	gave := make(chan string, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c.Watch(ctx, 5*time.Millisecond, 3, func(reason string) { gave <- reason })
	select {
	case reason := <-gave:
		if !strings.Contains(reason, "sampling is stuck") {
			t.Fatalf("reason: %q", reason)
		}
	default:
		t.Fatal("never gave up")
	}
	if n := answers.Load(); n != 6 {
		t.Fatalf("asked %d times", n-1)
	}
}

func fakeVNC(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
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
	return ln.Addr().(*net.TCPAddr).Port
}

func askVNC(t *testing.T, addr string, port int, token string) (*http.Response, net.Conn, *bufio.Reader) {
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(c, "GET "+agent.VNCPath+"?port="+strconv.Itoa(port)+" HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer "+token+"\r\nConnection: Upgrade\r\nUpgrade: "+agent.VNCUpgrade+"\r\n\r\n")
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	return resp, c, br
}

func TestTheAgentRelaysVNCFromItsLoopback(t *testing.T) {
	port := fakeVNC(t)
	s := agent.NewSampler("test")
	srv := httptest.NewServer(agent.Handler(s, tok, nil, true))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	resp, c, br := askVNC(t, addr, port, tok)
	if resp.StatusCode != http.StatusSwitchingProtocols || resp.Header.Get("Upgrade") != agent.VNCUpgrade {
		t.Fatalf("switch: %d %v", resp.StatusCode, resp.Header)
	}
	greeting := make([]byte, 12)
	if _, err := io.ReadFull(br, greeting); err != nil || string(greeting) != "RFB 003.008\n" {
		t.Fatalf("greeting %q %v", greeting, err)
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(c, "hello")
	echo := make([]byte, 5)
	if _, err := io.ReadFull(br, echo); err != nil || string(echo) != "hello" {
		t.Fatalf("echo %q %v", echo, err)
	}

	free, _ := net.Listen("tcp", "127.0.0.1:0")
	freePort := free.Addr().(*net.TCPAddr).Port
	free.Close()
	resp, _, _ = askVNC(t, addr, freePort, tok)
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), "start a VNC server") {
		t.Fatalf("nothing there: %d %s", resp.StatusCode, body)
	}
	if resp, _, _ = askVNC(t, addr, port, "a-token-that-is-long-enough-9999"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", resp.StatusCode)
	}

	plain := httptest.NewServer(agent.Handler(s, tok, nil, false))
	defer plain.Close()
	if resp, _, _ = askVNC(t, strings.TrimPrefix(plain.URL, "http://"), port, tok); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("plain HTTP: %d", resp.StatusCode)
	}
}

func TestReadingsSayTheAgentRelaysVNC(t *testing.T) {
	s := agent.NewSampler("test")
	s.Sample(context.Background())
	for _, secure := range []bool{true, false} {
		req := httptest.NewRequest("GET", agent.Path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		agent.Handler(s, tok, nil, secure).ServeHTTP(rec, req)
		var r agent.Readings
		json.Unmarshal(rec.Body.Bytes(), &r)
		if r.VNC != secure || r.Started == 0 {
			t.Fatalf("secure %v: vnc %v, started %v", secure, r.VNC, r.Started)
		}
	}
}
