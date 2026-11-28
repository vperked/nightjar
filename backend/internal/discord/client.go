package discord

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"nightjar/internal/logx"
)

type Severity int

const (
	Info Severity = iota
	OK
	Warning
	Critical
)

var severityStyle = map[Severity]struct {
	color int
	emoji string
	name  string
}{
	Info:     {0x2A78D6, "🔵", "info"},
	OK:       {0x0CA30C, "🟢", "ok"},
	Warning:  {0xFAB219, "🟠", "warning"},
	Critical: {0xD03B3B, "🔴", "critical"},
}

func (s Severity) Color() int     { return severityStyle[s].color }
func (s Severity) Emoji() string  { return severityStyle[s].emoji }
func (s Severity) String() string { return severityStyle[s].name }

var log = logx.Component("Discord")

type Field struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline"`
}

type Embed struct {
	Title       string  `json:"title"`
	Description string  `json:"description"`
	URL         string  `json:"url,omitempty"`
	Color       int     `json:"color"`
	Fields      []Field `json:"fields,omitempty"`
	Footer      *struct {
		Text string `json:"text"`
	} `json:"footer,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
}

func Truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

func BuildEmbed(title, description string, color int, fields []Field, footer string) Embed {
	e := Embed{Title: Truncate(title, 256), Description: Truncate(description, 4096), Color: color}
	for i, f := range fields {
		if i >= 25 {
			break
		}
		e.Fields = append(e.Fields, Field{Name: Truncate(f.Name, 256), Value: Truncate(f.Value, 1024), Inline: f.Inline})
	}
	if footer != "" {
		e.Footer = &struct {
			Text string `json:"text"`
		}{Truncate(footer, 2048)}
	}
	fit(&e)
	e.Timestamp = time.Now().UTC().Format(time.RFC3339)
	return e
}

const embedLimit = 6000

func fit(e *Embed) {
	n := utf8.RuneCountInString
	total := n(e.Title) + n(e.Description)
	for _, f := range e.Fields {
		total += n(f.Name) + n(f.Value)
	}
	if e.Footer != nil {
		total += n(e.Footer.Text)
	}
	cut := func(keep int) {
		if over := total - embedLimit; over > 0 && n(e.Description) > keep {
			d := n(e.Description)
			e.Description = Truncate(e.Description, max(keep, d-over))
			total -= d - n(e.Description)
		}
	}
	cut(1024)
	for total > embedLimit && len(e.Fields) > 0 {
		last := e.Fields[len(e.Fields)-1]
		total -= n(last.Name) + n(last.Value)
		e.Fields = e.Fields[:len(e.Fields)-1]
	}
	cut(0)
}

func tidy(fields []Field) []Field {
	out := make([]Field, 0, len(fields))
	for _, f := range fields {
		v := strings.TrimSpace(f.Value)
		if v == "" || v == "n/a" || v == "N/A" || v == "None" {
			continue
		}
		out = append(out, f)
	}
	return out
}

type Sender interface {
	SendEmbed(title, description string, sev Severity, fields []Field, footer string) bool
}

func About(s Sender, subject string) Sender {
	if a, ok := s.(interface{ About(string) Sender }); ok {
		return a.About(subject)
	}
	return s
}

type Origin struct {
	Host         string
	DashboardURL string
}

var areaLabel = map[string]string{
	"Storage Monitoring": "Storage", "Directory Monitoring": "Storage", "Disk": "Storage", "Emergency": "Storage",
	"Kernel Warning": "Kernel", "Kernel Stability": "Kernel",
	"Watchdog": "Nightjar", "Error Alert": "Nightjar", "Metrics Report": "Nightjar", "Monitor": "Nightjar",
}

func (o Origin) Footer(category string) string {
	area := category
	if l, ok := areaLabel[category]; ok {
		area = l
	}
	parts := []string{}
	for _, p := range []string{cmp.Or(o.Host, "Nightjar"), area} {
		if p != "" && !slices.Contains(parts, p) {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " · ")
}

type Webhook struct {
	URL          string
	AlertLogPath string
	Origin       Origin
	client       *http.Client
	limiter      *rateLimiter
	breaker      *CircuitBreaker
	mu           sync.Mutex
	lastErr      string
	classic      atomic.Bool
	RetryWaits   []time.Duration
}

func (w *Webhook) Name() string { return "Discord" }

func (w *Webhook) LastError() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastErr
}

func (w *Webhook) setError(msg string) {
	w.mu.Lock()
	w.lastErr = msg
	w.mu.Unlock()
}

func NewWebhook(url, alertLogPath string) (*Webhook, error) {
	if url == "" {
		return nil, errors.New("webhook URL not provided")
	}
	return &Webhook{
		URL:          url,
		AlertLogPath: alertLogPath,
		client:       &http.Client{Timeout: 10 * time.Second, CheckRedirect: KeepMethod},
		limiter:      &rateLimiter{max: 30, period: 60 * time.Second},
		breaker:      NewCircuitBreaker(5, 60*time.Second, 2).Named("Discord"),
		RetryWaits:   []time.Duration{time.Second, 3 * time.Second, 6 * time.Second},
	}, nil
}

func retryable(status int, err error) bool {
	if status >= 500 {
		return true
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return !dns.IsTimeout
	}
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH)
}

func (w *Webhook) SendEmbed(title, description string, sev Severity, fields []Field, footer string) bool {
	fallback := title
	if description != "" {
		fallback = fmt.Sprintf("%s: %s", title, Truncate(description, 100))
	}
	if !w.classic.Load() {
		status, err := w.send(withComponents(w.URL), Message(title, description, sev, fields, footer, w.Origin, time.Now()))
		if err == nil {
			w.setError("")
			return true
		}
		if status != http.StatusBadRequest {
			w.failed(err, fallback)
			return false
		}
		log.Warn("Discord refused a components message; sending classic embeds from now on", "err", err)
		w.classic.Store(true)
	}
	embed := BuildEmbed(title, description, sev.Color(), tidy(fields), w.Origin.Footer(footer))
	embed.URL = w.Origin.DashboardURL
	return w.post(map[string]any{"embeds": []Embed{embed}}, fallback)
}

func (w *Webhook) SendMessage(content string) bool {
	return w.post(map[string]any{"content": Truncate(content, 2000)}, content)
}

var errRateLimited = errors.New("discord returned 429")

func (w *Webhook) post(payload any, fallback string) bool {
	if _, err := w.send(w.URL, payload); err != nil {
		w.failed(err, fallback)
		return false
	}
	w.setError("")
	return true
}

func (w *Webhook) failed(err error, fallback string) {
	w.setError(logx.Redact(err.Error()))
	w.logFallback(fallback)
}

func (w *Webhook) send(target string, payload any) (int, error) {
	if w.breaker.IsOpen() {
		log.Debug("Circuit breaker open, using fallback")
		return 0, errors.New("paused after repeated failures")
	}
	if !w.limiter.tryAcquire() {
		log.Warn("Rate limit reached, dropping alert", "next_slot_s", fmt.Sprintf("%.1f", w.limiter.retryAfter().Seconds()))
		return 0, errors.New("rate limited")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		log.Error("Encode payload", "err", err)
		return 0, err
	}
	status := 0
	err = w.breaker.Call(func() error {
		var resp *http.Response
		var err error
		for try := 0; ; try++ {
			status = 0
			resp, err = w.client.Post(target, "application/json", bytes.NewReader(body))
			if err == nil {
				status = resp.StatusCode
			}
			if try >= len(w.RetryWaits) || !retryable(status, err) {
				break
			}
			if resp != nil {
				resp.Body.Close()
			}
			log.Debug("Delivery failed; trying again", "status", status, "err", err, "in", w.RetryWaits[try])
			time.Sleep(w.RetryWaits[try])
		}
		if err != nil {
			return withoutURL(err)
		}
		defer resp.Body.Close()
		status = resp.StatusCode
		if resp.StatusCode == http.StatusTooManyRequests {
			log.Warn("Discord returned 429", "retry_after", resp.Header.Get("Retry-After"))
			return errRateLimited
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return RedirectError(resp)
		}
		if resp.StatusCode >= 400 {
			msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
			if m := strings.TrimSpace(string(msg)); m != "" {
				return fmt.Errorf("HTTP %d: %s", resp.StatusCode, m)
			}
			return fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return nil
	})
	if err != nil && !errors.Is(err, errRateLimited) && !errors.Is(err, ErrBreakerOpen) {
		log.Warn("Webhook request failed", "err", err)
	}
	return status, err
}

func KeepMethod(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if req.Method != via[0].Method {
		return http.ErrUseLastResponse
	}
	return nil
}

func RedirectError(resp *http.Response) error {
	where := "elsewhere"
	if loc, err := resp.Location(); err == nil && loc.Host != "" {
		where = loc.Scheme + "://" + loc.Host + "/…"
	}
	return fmt.Errorf("HTTP %d: the address redirects to %s; use that address instead", resp.StatusCode, where)
}

func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func (w *Webhook) logFallback(message string) {
	if w.AlertLogPath == "" {
		return
	}
	f, err := os.OpenFile(w.AlertLogPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640)
	if err != nil {
		log.Debug("Alert log write failed", "err", err)
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s: %s\n", time.Now().UTC().Format(time.RFC3339), message)
}

type rateLimiter struct {
	mu     sync.Mutex
	max    int
	period time.Duration
	calls  []time.Time
}

func (r *rateLimiter) prune(now time.Time) {
	for len(r.calls) > 0 && r.calls[0].Before(now.Add(-r.period)) {
		r.calls = r.calls[1:]
	}
}

func (r *rateLimiter) tryAcquire() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	r.prune(now)
	if len(r.calls) >= r.max {
		return false
	}
	r.calls = append(r.calls, now)
	return true
}

func (r *rateLimiter) retryAfter() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) < r.max {
		return 0
	}
	return max(0, r.period-time.Since(r.calls[0]))
}
