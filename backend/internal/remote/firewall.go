package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"nightjar/internal/agent"
	"nightjar/internal/firewall"
)

func (m *Monitor) Firewall(ctx context.Context, id string) (agent.FirewallView, error) {
	return m.firewallCall(ctx, id, http.MethodGet, agent.FirewallPath, nil)
}

func (m *Monitor) AddFirewallRule(ctx context.Context, id string, r firewall.Rule) (agent.FirewallView, error) {
	return m.firewallCall(ctx, id, http.MethodPost, agent.FirewallPath+"/rules", r)
}

func (m *Monitor) RemoveFirewallRule(ctx context.Context, id, rule string) (agent.FirewallView, error) {
	return m.firewallCall(ctx, id, http.MethodDelete, agent.FirewallPath+"/rules/"+url.PathEscape(rule), nil)
}

func (m *Monitor) UpdateFirewallRule(ctx context.Context, id, rule string, r firewall.Rule) (agent.FirewallView, error) {
	return m.firewallCall(ctx, id, http.MethodPut, agent.FirewallPath+"/rules/"+url.PathEscape(rule), r)
}

func (m *Monitor) OrderFirewall(ctx context.Context, id string, ids []string) (agent.FirewallView, error) {
	return m.firewallCall(ctx, id, http.MethodPut, agent.FirewallPath+"/order", map[string][]string{"ids": ids})
}

func (m *Monitor) SetFirewallDefault(ctx context.Context, id, def string) (agent.FirewallView, error) {
	return m.firewallCall(ctx, id, http.MethodPut, agent.FirewallPath+"/default", map[string]string{"default": def})
}

func (m *Monitor) KeepFirewallDefault(ctx context.Context, id string, keep bool) (agent.FirewallView, error) {
	return m.firewallCall(ctx, id, http.MethodPost, agent.FirewallPath+"/default/keep", map[string]bool{"keep": keep})
}

func (m *Monitor) LockPort(ctx context.Context, id string, port uint16, proto string) (agent.FirewallView, error) {
	return m.firewallCall(ctx, id, http.MethodPost, agent.FirewallPath+"/locks", map[string]any{"port": port, "proto": proto})
}

func (m *Monitor) RelockPort(ctx context.Context, id, lock string) (agent.FirewallView, error) {
	return m.firewallCall(ctx, id, http.MethodPut, agent.FirewallPath+"/locks/"+url.PathEscape(lock), nil)
}

func (m *Monitor) UnlockPort(ctx context.Context, id, lock string) (agent.FirewallView, error) {
	return m.firewallCall(ctx, id, http.MethodDelete, agent.FirewallPath+"/locks/"+url.PathEscape(lock), nil)
}

func (m *Monitor) SetDefense(ctx context.Context, id string, on bool) (agent.FirewallView, error) {
	return m.firewallCall(ctx, id, http.MethodPut, agent.DefensePath, map[string]bool{"on": on})
}

func (m *Monitor) Unblock(ctx context.Context, id, address string) (agent.FirewallView, error) {
	return m.firewallCall(ctx, id, http.MethodDelete, agent.BlockedPath+"/"+url.PathEscape(address), nil)
}

var ErrNoAgent = errors.New("this server has no agent; install it to manage its firewall from here")

func (m *Monitor) firewallCall(ctx context.Context, id, method, path string, body any) (agent.FirewallView, error) {
	var v agent.FirewallView
	if err := m.agentCall(ctx, id, method, path, body, ErrNoAgent, "this agent is too old for that; it updates itself to this dashboard's version shortly", &v); err != nil {
		return v, err
	}
	if v.Firewall.Rules == nil {
		v.Firewall.Rules = []firewall.Rule{}
	}
	if v.Firewall.Drops == nil {
		v.Firewall.Drops = []firewall.Drop{}
	}
	if v.Firewall.Open == nil {
		v.Firewall.Open = []firewall.Open{}
	}
	if v.Firewall.Listening == nil {
		v.Firewall.Listening = []firewall.Port{}
	}
	return v, nil
}

func (m *Monitor) agentCall(ctx context.Context, id, method, path string, body any, noAgent error, tooOld string, out any) error {
	status, raw, name, err := m.agentDo(ctx, id, method, path, body, noAgent, 30*time.Second)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		msg := strings.TrimSpace(string(raw))
		if tooOldAgent(status, msg) {
			msg, status = tooOld, http.StatusNotFound
		}
		return &AgentError{Status: status, Msg: msg}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s did not answer like an agent: %v", name, err)
	}
	return nil
}

func tooOldAgent(status int, msg string) bool {
	return (status == http.StatusNotFound && strings.Contains(msg, "page not found")) || status == http.StatusMethodNotAllowed
}

func (m *Monitor) agentDo(ctx context.Context, id, method, path string, body any, noAgent error, timeout time.Duration) (int, []byte, string, error) {
	m.mu.Lock()
	e := m.find(id)
	var h Host
	if e != nil {
		h = e.host
	}
	m.mu.Unlock()
	if e == nil {
		return 0, nil, "", ErrNotFound
	}
	if h.isSSHOnly() || h.isCheck() {
		return 0, nil, h.Name, noAgent
	}
	var payload io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		payload = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, h.Address+path, payload)
	if err != nil {
		return 0, nil, h.Name, err
	}
	req.Header.Set("Authorization", "Bearer "+h.Token)
	req.Header.Set("Content-Type", "application/json")
	client := *m.client(h.Address, h.Token)
	client.Timeout = timeout
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, h.Name, fmt.Errorf("no answer from %s: %s", h.Name, plainError(err))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, raw, h.Name, nil
}

type AgentError struct {
	Status int
	Msg    string
}

func (e *AgentError) Error() string { return e.Msg }
