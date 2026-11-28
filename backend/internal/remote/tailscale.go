package remote

import (
	"context"
	"net/http"

	"nightjar/internal/agent"
	"nightjar/internal/tailscale"
)

var errNoAgentTailscale = noAgentError("this server has no agent; install it to manage its Tailscale from here")

func (m *Monitor) Tailscale(ctx context.Context, id string) (tailscale.State, error) {
	return m.tailscaleCall(ctx, id, http.MethodGet, agent.TailscalePath, nil)
}

func (m *Monitor) TailscaleLogin(ctx context.Context, id, key string) (tailscale.State, error) {
	return m.tailscaleCall(ctx, id, http.MethodPost, agent.TailscalePath+"/login", map[string]string{"auth_key": key})
}

func (m *Monitor) TailscaleAction(ctx context.Context, id, action string) (tailscale.State, error) {
	return m.tailscaleCall(ctx, id, http.MethodPost, agent.TailscalePath+"/"+action, nil)
}

func (m *Monitor) SetTailscale(ctx context.Context, id string, s tailscale.Settings) (tailscale.State, error) {
	return m.tailscaleCall(ctx, id, http.MethodPut, agent.TailscalePath+"/settings", s)
}

func (m *Monitor) KeepTailscale(ctx context.Context, id string, keep bool) (tailscale.State, error) {
	return m.tailscaleCall(ctx, id, http.MethodPost, agent.TailscalePath+"/keep", map[string]bool{"keep": keep})
}

func (m *Monitor) tailscaleCall(ctx context.Context, id, method, path string, body any) (tailscale.State, error) {
	var v tailscale.State
	if err := m.agentCall(ctx, id, method, path, body, errNoAgentTailscale, sshdTooOld, &v); err != nil {
		return v, err
	}
	if v.Peers == nil {
		v.Peers = []tailscale.Node{}
	}
	if v.Health == nil {
		v.Health = []string{}
	}
	if v.Settings.AdvertiseRoutes == nil {
		v.Settings.AdvertiseRoutes = []string{}
	}
	for i := range v.Peers {
		if v.Peers[i].IPs == nil {
			v.Peers[i].IPs = []string{}
		}
	}
	return v, nil
}
