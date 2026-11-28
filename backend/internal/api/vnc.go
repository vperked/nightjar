package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"nightjar/internal/remote"
	"nightjar/internal/wsock"
)

// vncProtocol is the WebSocket subprotocol the viewer requests.
const vncProtocol = "binary"

// vncPing keeps idle sessions alive through proxies such as nginx (60s default timeout).
const vncPing = 25 * time.Second

// hostVNC bridges a browser WebSocket to a VNC session relayed by the server's agent.
func (s *Server) hostVNC(w http.ResponseWriter, r *http.Request) {
	// Browsers always send Origin on a WebSocket, so a missing one is refused.
	if r.Header.Get("Origin") == "" {
		writeJSON(w, http.StatusForbidden, errBody("Open the remote desktop from the dashboard"))
		return
	}
	if !s.sameOrigin(w, r) {
		return
	}
	port := 5900
	if v := r.URL.Query().Get("port"); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			writeJSON(w, http.StatusBadRequest, errBody("The VNC port must be a number from 1 to 65535"))
			return
		}
		port = p
	}
	id := r.PathValue("id")
	host, ok := s.ctx.Remote.Get(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, errBody(remote.ErrNotFound.Error()))
		return
	}
	ws, err := wsock.Upgrade(w, r, []string{vncProtocol})
	if err != nil {
		return
	}
	// Browsers can't read a failed handshake's body, so errors are sent after upgrading.
	agentConn, err := s.ctx.Remote.VNC(r.Context(), id, port)
	if err != nil {
		var ae *remote.AgentError
		msg := err.Error()
		if errors.As(err, &ae) {
			msg = ae.Msg
		}
		b, _ := json.Marshal(map[string]string{"error": msg})
		ws.WriteMessage(wsock.OpText, b)
		ws.Close(wsock.CloseNormal, "")
		return
	}
	s.record(r, "Opened the remote desktop of "+host.Name+" (port "+strconv.Itoa(port)+")", "server", host.Name, "")
	log.Info("Remote desktop opened", "server", host.Name, "port", port, "who", s.who(r))
	bridgeVNC(ws, agentConn)
	log.Info("Remote desktop closed", "server", host.Name, "port", port)
}

// bridgeVNC copies between the WebSocket and the agent connection until either ends.
func bridgeVNC(ws *wsock.Conn, agent io.ReadWriteCloser) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 64<<10)
		for {
			n, err := agent.Read(buf)
			if n > 0 {
				if werr := ws.WriteMessage(wsock.OpBinary, buf[:n]); werr != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		ws.Close(wsock.CloseNormal, "the remote desktop ended")
	}()
	go func() {
		t := time.NewTicker(vncPing)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if ws.Ping() != nil {
					return
				}
			}
		}
	}()
	for {
		op, data, err := ws.ReadMessage()
		if err != nil {
			break
		}
		if op != wsock.OpBinary {
			continue
		}
		if _, err := agent.Write(data); err != nil {
			break
		}
	}
	agent.Close()
	ws.Close(wsock.CloseNormal, "")
	<-done
}
