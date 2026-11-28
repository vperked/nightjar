package api

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"nightjar/internal/services"
)

func (s *Server) listChecks(w http.ResponseWriter, r *http.Request) {
	if s.ctx.Services == nil {
		writeJSON(w, http.StatusOK, map[string]any{"checks": []any{}, "types": services.CheckTypes})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"checks": publicSpecs(s.ctx.Services.Specs(), whoFrom(r).Admin()), "types": services.CheckTypes})
}

func publicSpecs(specs []services.Spec, admin bool) []services.PublicSpec {
	out := make([]services.PublicSpec, len(specs))
	for i, sp := range specs {
		if admin {
			out[i] = sp.Public()
		} else {
			out[i] = sp.ForViewer()
		}
	}
	return out
}

func (s *Server) keepPassword(spec *services.Spec, name string, body []byte) {
	var flags struct {
		Clear bool `json:"clear_password"`
	}
	json.Unmarshal(body, &flags)
	if spec.Type != "redis" || spec.Password != "" || flags.Clear || s.ctx.Services == nil {
		return
	}
	if old, ok := s.ctx.Services.SpecOf(name); ok && old.Type == "redis" {
		spec.Password = old.Password
	}
}

func (s *Server) saveCheck(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("Request too large"))
		return
	}
	spec, err := services.ParseSpec(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	oldName := r.PathValue("name")
	s.keepPassword(&spec, oldName, body)
	if err := s.ctx.Services.Save(oldName, spec); err != nil {
		writeJSON(w, checkErrorStatus(err), errBody(err.Error()))
		return
	}
	s.renameInDesign(oldName, spec.Name)
	if oldName != "" && oldName != spec.Name {
		s.cfg.Store.RenameRepairs(oldName, spec.Name)
		s.ctx.Maintenance.Rename(oldName, spec.Name)
	}
	s.ctx.Repairs.Forget(cmp.Or(oldName, spec.Name))
	code := http.StatusOK
	if oldName == "" {
		code = http.StatusCreated
	}
	writeJSON(w, code, map[string]any{"check": spec.Public()})
}

const maxTestTimeout = 20

func (s *Server) testCheck(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("Request too large"))
		return
	}
	spec, err := services.ParseSpec(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	var named struct {
		Original string `json:"original"`
	}
	json.Unmarshal(body, &named)
	s.keepPassword(&spec, cmp.Or(named.Original, spec.Name), body)
	spec.Timeout = min(spec.Timeout, maxTestTimeout)
	for spec.Type == "ping" && spec.PingCount > 1 && spec.PingDuration() > maxTestTimeout {
		spec.PingCount--
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": services.Run(spec)})
}

func (s *Server) deleteCheck(w http.ResponseWriter, r *http.Request) {
	if err := s.ctx.Services.Delete(r.PathValue("name")); err != nil {
		writeJSON(w, checkErrorStatus(err), errBody(err.Error()))
		return
	}
	s.ctx.Repairs.Forget(r.PathValue("name"))
	s.removeFromDesign(r.PathValue("name"))
	w.WriteHeader(http.StatusNoContent)
}

func checkErrorStatus(err error) int {
	switch {
	case errors.Is(err, services.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, services.ErrExists):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}
