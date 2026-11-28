package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// HealthPath reports whether the agent is still sampling.
const HealthPath = "/v1/health"

// Self-check timing: how often it runs, how many misses trigger a restart, and the oldest
// sample still considered fresh.
const (
	HealthEvery = 20 * time.Second
	HealthFails = 3
	StaleAfter  = 12 * Interval
)

// Health is the response served at HealthPath.
type Health struct {
	OK bool `json:"ok"`
	// SampleAge is the newest sample's age in seconds, or -1 before the first.
	SampleAge float64 `json:"sample_age"`
	Started   float64 `json:"started"`
	Error     string  `json:"error,omitempty"`
}

// Restart records why the previous run restarted itself.
type Restart struct {
	At     float64 `json:"at"`
	Reason string  `json:"reason"`
}

var restartFile = filepath.Join(StateDir, "last-restart.json")

const restartShownFor = 24 * time.Hour

func (s *Sampler) health(now time.Time) Health {
	h := Health{SampleAge: -1, Started: float64(s.started.Unix())}
	latest := s.Latest()
	if latest == nil {
		if now.Sub(s.started) > StaleAfter {
			h.Error = fmt.Sprintf("no reading taken in the %s since the agent started", now.Sub(s.started).Round(time.Second))
		} else {
			h.OK = true
		}
		return h
	}
	at := time.UnixMilli(int64(latest.Time * 1000))
	h.SampleAge = max(0, now.Sub(at).Seconds())
	if age := now.Sub(at); age > StaleAfter {
		h.Error = fmt.Sprintf("the newest reading is %s old: sampling is stuck", age.Round(time.Second))
		return h
	}
	h.OK = true
	return h
}

func healthHandler(s *Sampler, authorized func(*http.Request) bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h := s.health(time.Now())
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if !h.OK {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		json.NewEncoder(w).Encode(h)
	}
}

// probeAddress maps an unspecified listen host to loopback for the self-check.
func probeAddress(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// SelfCheck polls the agent's own HealthPath, exercising the listener, TLS, auth and sampler.
type SelfCheck struct {
	URL    string
	Token  string
	Client *http.Client
}

func newSelfCheck(listen, token string, plain bool) *SelfCheck {
	scheme, transport := "https", &http.Transport{TLSClientConfig: ClientTLS(token), DisableKeepAlives: true}
	if plain {
		scheme, transport = "http", &http.Transport{DisableKeepAlives: true}
	}
	return &SelfCheck{URL: scheme + "://" + probeAddress(listen) + HealthPath, Token: token, Client: &http.Client{Timeout: 10 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Check runs one probe and returns nil when healthy.
func (c *SelfCheck) Check(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.Client.Do(req)
	if err != nil {
		return fmt.Errorf("its own port did not answer: %w", err)
	}
	defer resp.Body.Close()
	var h Health
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
		return fmt.Errorf("its own port answered HTTP %d, not its health", resp.StatusCode)
	}
	if !h.OK {
		return errors.New(h.Error)
	}
	return nil
}

// Watch probes every interval and calls unhealthy once fails consecutive probes have failed.
func (c *SelfCheck) Watch(ctx context.Context, every time.Duration, fails int, unhealthy func(reason string)) {
	t := time.NewTicker(every)
	defer t.Stop()
	missed := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		cctx, cancel := context.WithTimeout(ctx, every)
		err := c.Check(cctx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			missed = 0
			continue
		}
		missed++
		slog.Warn("Agent self-check failed", "missed", missed, "of", fails, "err", err)
		if missed >= fails {
			unhealthy(err.Error())
			return
		}
	}
}

// underSystemd reports whether a supervisor will restart the agent after it exits.
func underSystemd() bool { return os.Getenv("INVOCATION_ID") != "" }

func noteRestart(reason string, now time.Time) {
	b, _ := json.Marshal(Restart{At: float64(now.Unix()), Reason: reason})
	if err := os.WriteFile(restartFile, b, 0o600); err != nil {
		slog.Debug("Could not keep the reason for restarting", "err", err)
	}
}

// lastRestart returns the recorded restart reason if it is under a day old.
func lastRestart(now time.Time) *Restart {
	b, err := os.ReadFile(restartFile)
	if err != nil {
		return nil
	}
	var r Restart
	if json.Unmarshal(b, &r) != nil || r.Reason == "" || now.Sub(time.Unix(int64(r.At), 0)) > restartShownFor {
		return nil
	}
	return &r
}
