package api

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

const maxBody = 64 << 10

func (s *Server) writable(next http.HandlerFunc) http.Handler {
	return s.writableUpTo(maxBody, next)
}

func (s *Server) writableUpTo(limit int64, next http.HandlerFunc) http.Handler {
	return s.auth(adminOnly(s.fromDashboardUpTo(limit, s.logged(next))))
}

func (s *Server) fromDashboard(next http.HandlerFunc) http.HandlerFunc {
	return s.fromDashboardUpTo(maxBody, next)
}

func (s *Server) fromDashboardUpTo(limit int64, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.sameOrigin(w, r) {
			return
		}
		if r.Method != http.MethodDelete && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			writeJSON(w, http.StatusUnsupportedMediaType, errBody("Send JSON"))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next(w, r)
	}
}

func (s *Server) sameOrigin(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err == nil && u.Host != "" {
		if u.Host == r.Host {
			return true
		}
		if behindProxy(r) {
			if fwd, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Host"), ","); strings.TrimSpace(fwd) == u.Host {
				return true
			}
		}
		if d, err := url.Parse(s.ctx.Config().DashboardURL); err == nil && d.Host != "" && d.Host == u.Host {
			return true
		}
	}
	if r.Header.Get("Sec-Fetch-Site") == "same-origin" {
		return true
	}
	msg := "Cross-origin changes are not allowed"
	if behindProxy(r) {
		msg += ". Behind a reverse proxy, have it pass on the Host it was asked for (nginx: proxy_set_header Host $host), or set DASHBOARD_URL"
	}
	writeJSON(w, http.StatusForbidden, errBody(msg))
	return false
}

func behindProxy(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
