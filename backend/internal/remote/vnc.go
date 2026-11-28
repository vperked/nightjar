package remote

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"nightjar/internal/agent"
)

var errNoAgentVNC = noAgentError("this server has no agent; install it to use its remote desktop from here")

// VNC opens a remote-desktop session to port on the server's loopback, relayed by its agent
// over the token-pinned HTTPS connection. The returned conn carries raw RFB bytes.
func (m *Monitor) VNC(ctx context.Context, id string, port int) (net.Conn, error) {
	m.mu.Lock()
	e := m.find(id)
	var h Host
	if e != nil {
		h = e.host
	}
	m.mu.Unlock()
	if e == nil {
		return nil, ErrNotFound
	}
	if h.isSSHOnly() || h.isCheck() {
		return nil, errNoAgentVNC
	}
	u, err := url.Parse(h.Address)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "https" {
		return nil, &AgentError{Status: http.StatusForbidden, Msg: "this agent serves plain HTTP; reinstall it with HTTPS to use its remote desktop from here"}
	}
	addr := u.Host
	if u.Port() == "" {
		addr = net.JoinHostPort(u.Hostname(), "443")
	}
	cfg := agent.ClientTLS(h.Token)
	// Upgrade needs HTTP/1.1; HTTP/2 cannot hijack the connection.
	cfg.NextProtos = []string{"http/1.1"}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := (&tls.Dialer{Config: cfg, NetDialer: &net.Dialer{}}).DialContext(dctx, "tcp", addr)
	if err != nil {
		if errors.Is(err, agent.ErrWrongKey) {
			return nil, fmt.Errorf("%s answered over HTTPS, but %v", h.Name, agent.ErrWrongKey)
		}
		return nil, fmt.Errorf("no answer from %s: %s", h.Name, plainError(err))
	}
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	path := agent.VNCPath + "?port=" + strconv.Itoa(port)
	req := "GET " + path + " HTTP/1.1\r\nHost: " + u.Host + "\r\nAuthorization: Bearer " + h.Token + "\r\nConnection: Upgrade\r\nUpgrade: " + agent.VNCUpgrade + "\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		conn.Close()
		return nil, fmt.Errorf("no answer from %s: %s", h.Name, plainError(err))
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("%s did not answer like an agent: %v", h.Name, err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		conn.Close()
		msg := strings.TrimSpace(string(body))
		status := resp.StatusCode
		if tooOldAgent(status, msg) {
			msg, status = "this server's agent is too old for remote desktop; it updates itself to this dashboard's build shortly", http.StatusNotFound
		}
		return nil, &AgentError{Status: status, Msg: msg}
	}
	conn.SetDeadline(time.Time{})
	return &bufConn{Conn: conn, r: br}, nil
}

// bufConn reads bytes buffered while parsing the upgrade response first.
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufConn) Read(p []byte) (int, error) { return c.r.Read(p) }
