package api

import (
	"net"
	"net/http"
	"strings"
)

func requestHost(r *http.Request) string {
	h := r.Host
	if behindProxy(r) {
		if fwd, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Host"), ","); strings.TrimSpace(fwd) != "" {
			h = strings.TrimSpace(fwd)
		}
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return strings.ToLower(strings.TrimSuffix(h, "."))
}

func (s *Server) onStatusHost(r *http.Request) bool {
	d := s.ctx.Config().StatusPageDomain
	return d != "" && requestHost(r) == d
}

func (s *Server) isStatusPage(r *http.Request) bool {
	if s.onStatusHost(r) {
		return r.URL.Path == "/"
	}
	p := r.URL.Path
	return p == "/status" || p == s.ctx.Config().StatusPagePath
}

func (s *Server) statusHostOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.onStatusHost(r) {
			next.ServeHTTP(w, r)
			return
		}
		p := r.URL.Path
		read := r.Method == http.MethodGet || r.Method == http.MethodHead
		switch {
		case read && (p == "/" || p == "/api/status" || p == "/boot.js" || strings.HasPrefix(p, "/assets/")):
			next.ServeHTTP(w, r)
		case strings.HasPrefix(p, "/api/") || p == "/health" || p == "/metrics":
			writeJSON(w, http.StatusNotFound, errBody("Not found"))
		case read:
			http.Redirect(w, r, "/", http.StatusFound)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, errBody("Method not allowed"))
		}
	})
}

func markStatusPage(index []byte) []byte {
	return []byte(strings.Replace(string(index), "<html", `<html data-page="status"`, 1))
}
