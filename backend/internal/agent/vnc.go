package agent

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// VNCPath relays a VNC session to a server on the agent's loopback; ?port= picks the port.
const VNCPath = "/v1/vnc"

// VNCUpgrade is the Upgrade protocol name for a relayed session, which carries raw RFB bytes.
const VNCUpgrade = "nightjar-vnc"

// DefaultVNCPort is display :0.
const DefaultVNCPort = 5900

const maxVNCSessions = 4

const vncScanEvery = time.Minute

// vncPortFirst and vncPortLast bound the ports scanned for VNC servers (displays :0 to :99).
const vncPortFirst, vncPortLast = 5900, 5999

func vncRoutes(mux *http.ServeMux, s *Sampler, authorized func(*http.Request) bool, secure bool) {
	mux.HandleFunc("GET "+VNCPath, func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !secure {
			http.Error(w, "this agent serves plain HTTP; reinstall it with HTTPS to use its remote desktop from the dashboard", http.StatusForbidden)
			return
		}
		port := DefaultVNCPort
		if v := r.URL.Query().Get("port"); v != "" {
			p, err := strconv.Atoi(v)
			if err != nil || p < 1 || p > 65535 || p == int(s.port) {
				http.Error(w, "the VNC port must be a port number other than the agent's own", http.StatusBadRequest)
				return
			}
			port = p
		}
		if !strings.EqualFold(r.Header.Get("Upgrade"), VNCUpgrade) {
			http.Error(w, "ask with Upgrade: "+VNCUpgrade, http.StatusUpgradeRequired)
			return
		}
		s.mu.Lock()
		full := s.vncSessions >= maxVNCSessions
		if !full {
			s.vncSessions++
		}
		s.mu.Unlock()
		if full {
			http.Error(w, fmt.Sprintf("%d remote-desktop sessions are open already; close one first", maxVNCSessions), http.StatusTooManyRequests)
			return
		}
		defer func() {
			s.mu.Lock()
			s.vncSessions--
			s.mu.Unlock()
		}()
		vnc, err := dialLoopback(port)
		if err != nil {
			http.Error(w, fmt.Sprintf("nothing answers on port %d on this machine: start a VNC server there (x11vnc, TigerVNC, wayvnc, or a virtual machine's console)", port), http.StatusBadGateway)
			return
		}
		defer vnc.Close()
		conn, brw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			http.Error(w, "this connection cannot be taken over", http.StatusInternalServerError)
			return
		}
		defer conn.Close()
		// Server deadlines are for requests; a session lasts as long as it is used.
		conn.SetDeadline(time.Time{})
		if _, err := io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+VNCUpgrade+"\r\n\r\n"); err != nil {
			return
		}
		slog.Info("Remote desktop session", "from", r.RemoteAddr, "port", port)
		Splice(&bufferedConn{Conn: conn, r: brw.Reader}, vnc)
		slog.Info("Remote desktop session ended", "from", r.RemoteAddr, "port", port)
	})
}

// dialLoopback connects to port on 127.0.0.1, falling back to ::1.
func dialLoopback(port int) (net.Conn, error) {
	var err error
	for _, host := range []string{"127.0.0.1", "::1"} {
		var c net.Conn
		if c, err = net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 5*time.Second); err == nil {
			return c, nil
		}
	}
	return nil, err
}

// bufferedConn reads bytes buffered during the HTTP request before the connection itself.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// Splice copies in both directions until either side closes, then closes both.
func Splice(a, b io.ReadWriteCloser) {
	var once sync.Once
	closeBoth := func() { once.Do(func() { a.Close(); b.Close() }) }
	var wg sync.WaitGroup
	wg.Go(func() { io.Copy(a, b); closeBoth() })
	wg.Go(func() { io.Copy(b, a); closeBoth() })
	wg.Wait()
}

// listeningVNC returns the VNC-range TCP ports listening, read from proc/net/tcp{,6}.
func listeningVNC(proc string) []int {
	var out []int
	for _, file := range []string{"/net/tcp", "/net/tcp6"} {
		f, err := os.Open(proc + file)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 4096), 1<<20)
		sc.Scan()
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 4 || fields[3] != "0A" {
				continue
			}
			_, portHex, ok := strings.Cut(fields[1], ":")
			b, err := hex.DecodeString(portHex)
			if !ok || err != nil || len(b) != 2 {
				continue
			}
			if p := int(b[0])<<8 | int(b[1]); p >= vncPortFirst && p <= vncPortLast && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
		f.Close()
	}
	slices.Sort(out)
	return out
}
