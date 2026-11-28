package api

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"nightjar/internal/sshd"
)

const sshdBudget = time.Minute

func readSSHKey(w http.ResponseWriter, r *http.Request) (user, key string, ok bool) {
	var body struct {
		User string `json:"user"`
		Key  string `json:"key"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil || body.User == "" || body.Key == "" {
		writeJSON(w, http.StatusBadRequest, errBody(`Expected {"user": "root", "key": "ssh-ed25519 AAAA…"}`))
		return "", "", false
	}
	return body.User, body.Key, true
}

func readKeysOnly(w http.ResponseWriter, r *http.Request) (on bool, user string, ok bool) {
	var body struct {
		On   *bool  `json:"on"`
		User string `json:"user"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil || body.On == nil {
		writeJSON(w, http.StatusBadRequest, errBody(`Expected {"on": true, "user": "root"} or {"on": false}`))
		return false, "", false
	}
	return *body.On, body.User, true
}

func (s *Server) localSSHD(w http.ResponseWriter, r *http.Request) {
	if s.ctx.SSHD == nil {
		writeJSON(w, http.StatusOK, sshd.Access{Ports: []uint16{}, Users: []sshd.User{}, Problem: "This dashboard does not manage SSH logins."})
		return
	}
	writeJSON(w, http.StatusOK, s.ctx.SSHD.State(r.Context()))
}

func (s *Server) sshdChange(w http.ResponseWriter, r *http.Request, change func() error) {
	if s.ctx.SSHD == nil {
		writeJSON(w, http.StatusConflict, errBody("This dashboard does not manage SSH logins"))
		return
	}
	if err := change(); err != nil {
		writeJSON(w, statusRefused, errBody(err.Error()))
		return
	}
	s.localSSHD(w, r)
}

func (s *Server) addLocalSSHKey(w http.ResponseWriter, r *http.Request) {
	user, key, ok := readSSHKey(w, r)
	if !ok {
		return
	}
	s.sshdChange(w, r, func() error { return s.ctx.SSHD.AddKey(r.Context(), user, key) })
}

func (s *Server) setLocalKeysOnly(w http.ResponseWriter, r *http.Request) {
	on, user, ok := readKeysOnly(w, r)
	if !ok {
		return
	}
	s.sshdChange(w, r, func() error { return s.ctx.SSHD.SetKeysOnly(r.Context(), on, user) })
}

func (s *Server) keepLocalKeysOnly(w http.ResponseWriter, r *http.Request) {
	keep, ok := readKeep(w, r)
	if !ok {
		return
	}
	s.sshdChange(w, r, func() error { return s.ctx.SSHD.Keep(r.Context(), keep) })
}

func (s *Server) hostSSHD(w http.ResponseWriter, r *http.Request) {
	v, err := s.ctx.Remote.SSHD(r.Context(), r.PathValue("id"))
	answerAgent(w, v, err)
}

func (s *Server) addHostSSHKey(w http.ResponseWriter, r *http.Request) {
	user, key, ok := readSSHKey(w, r)
	if !ok {
		return
	}
	v, err := s.ctx.Remote.AddSSHKey(r.Context(), r.PathValue("id"), user, key)
	answerAgent(w, v, err)
}

func (s *Server) setHostKeysOnly(w http.ResponseWriter, r *http.Request) {
	on, user, ok := readKeysOnly(w, r)
	if !ok {
		return
	}
	v, err := s.ctx.Remote.SetKeysOnly(r.Context(), r.PathValue("id"), on, user)
	answerAgent(w, v, err)
}

func (s *Server) keepHostKeysOnly(w http.ResponseWriter, r *http.Request) {
	keep, ok := readKeep(w, r)
	if !ok {
		return
	}
	v, err := s.ctx.Remote.KeepKeysOnly(r.Context(), r.PathValue("id"), keep)
	answerAgent(w, v, err)
}
