package notify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"nightjar/internal/discord"
	"nightjar/internal/logx"
)

var log = logx.Component("Notify")

type Alert struct {
	Title       string
	Description string
	Severity    discord.Severity
	Fields      []discord.Field
	Category    string
	Time        time.Time
}

type Channel interface {
	discord.Sender
	Name() string
	LastError() string
}

type delivery struct {
	mu      sync.Mutex
	lastErr string
}

func (d *delivery) LastError() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lastErr
}

func (d *delivery) record(channel string, err error) bool {
	d.mu.Lock()
	d.lastErr = ""
	if err != nil {
		d.lastErr = logx.Redact(err.Error())
	}
	d.mu.Unlock()
	if err != nil && !errors.Is(err, discord.ErrBreakerOpen) {
		log.Warn(channel+" delivery failed", "err", err)
	}
	return err == nil
}

func newAlert(title, description string, sev discord.Severity, fields []discord.Field, category string) Alert {
	return Alert{Title: title, Description: description, Severity: sev, Fields: fields, Category: category, Time: time.Now()}
}

type base struct {
	delivery
	name    string
	client  *http.Client
	breaker *discord.CircuitBreaker
	render  func(Alert) (*http.Request, error)
}

func newBase(name string, render func(Alert) (*http.Request, error)) *base {
	return &base{
		name: name, render: render,
		client:  &http.Client{Timeout: 10 * time.Second, CheckRedirect: discord.KeepMethod},
		breaker: discord.NewCircuitBreaker(5, time.Minute, 2).Named(name),
	}
}

func (b *base) Name() string { return b.name }

func (b *base) SendEmbed(title, description string, sev discord.Severity, fields []discord.Field, footer string) bool {
	return b.record(b.name, b.deliver(newAlert(title, description, sev, fields, footer)))
}

func (b *base) deliver(a Alert) error {
	req, err := b.render(a)
	if err != nil {
		return err
	}
	return b.breaker.Call(func() error {
		resp, err := b.client.Do(req)
		if err != nil {
			return withoutURL(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return discord.RedirectError(resp)
		}
		if resp.StatusCode >= 300 {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		return nil
	})
}

func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func jsonRequest(url string, payload any) (*http.Request, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

var (
	boldRE = regexp.MustCompile(`\*\*(.+?)\*\*`)
	codeRE = regexp.MustCompile("`([^`]+)`")
)

func plain(s string) string {
	s = strings.ReplaceAll(s, "```", "")
	return codeRE.ReplaceAllString(boldRE.ReplaceAllString(s, "$1"), "$1")
}

func htmlText(s string) string {
	s = html.EscapeString(strings.ReplaceAll(s, "```", ""))
	return codeRE.ReplaceAllString(boldRE.ReplaceAllString(s, "<b>$1</b>"), "<code>$1</code>")
}

func lines(fields []discord.Field, format func(name, value string) string) string {
	var b strings.Builder
	for _, f := range fields {
		if f.Value == "" {
			continue
		}
		b.WriteString(format(f.Name, f.Value))
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

func joinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}

type Result struct {
	Channel string `json:"channel"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
}

func Test(channels []Channel) []Result {
	results := make([]Result, len(channels))
	var wg sync.WaitGroup
	for i, c := range channels {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok := c.SendEmbed("Test alert", "Alerts from Nightjar reach this channel.", discord.Info,
				[]discord.Field{{Name: "Severity colours", Value: "🔴 critical · 🟠 warning · 🟢 recovered · 🔵 info"}}, "Test")
			results[i] = Result{Channel: c.Name(), OK: ok}
			if !ok {
				results[i].Error = c.LastError()
			}
		}()
	}
	wg.Wait()
	return results
}
