package remote

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"nightjar/internal/agent"
	"nightjar/internal/discord"
)

// Recovery reports attempts to bring an offline agent back over SSH.
type Recovery struct {
	// State is recovering, restarted, reinstalled, unreachable or failed.
	State    string  `json:"state"`
	Detail   string  `json:"detail,omitempty"`
	At       float64 `json:"at,omitempty"`
	Attempts int     `json:"attempts"`
	// Next is when the next attempt is due, while the agent is still offline.
	Next float64 `json:"next,omitempty"`
	// Log holds the agent's last journal lines from the latest attempt.
	Log []string `json:"log,omitempty"`
}

// recoverAfter is the backoff between attempts; the last entry repeats.
var recoverAfter = []time.Duration{2 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour, 3 * time.Hour}

func recoverWait(attempts int) time.Duration {
	return recoverAfter[min(max(attempts-1, 0), len(recoverAfter)-1)]
}

const recoverMark = "nightjar-recover: "

// recoverScript inspects and restarts the agent service, reporting its findings on lines
// prefixed with recoverMark and the journal tail on lines prefixed with "log: ".
var recoverScript = `if ! command -v systemctl >/dev/null 2>&1; then echo "` + recoverMark + `no-systemd"; exit 0; fi
if ! systemctl cat nightjar-agent.service >/dev/null 2>&1; then
  if [ -f /etc/nightjar-agent.env ]; then echo "` + recoverMark + `missing-unit"; else echo "` + recoverMark + `missing"; fi
  exit 0
fi
echo "` + recoverMark + `was $(systemctl is-active nightjar-agent.service)"
` + asRoot("systemctl reset-failed nightjar-agent.service") + ` >/dev/null 2>&1
` + asRoot("systemctl restart nightjar-agent.service") + ` || exit 1
sleep 5
echo "` + recoverMark + `now $(systemctl is-active nightjar-agent.service)"
` + recoverJournal

var recoverJournal = `(` + asRoot("journalctl -u nightjar-agent.service -n 8 --no-pager -o cat") + `) 2>/dev/null | sed 's/^/log: /'`

// considerRecoverLocked starts a recovery attempt if one is due. Attempts alternate between
// restarting and reinstalling the agent.
func (m *Monitor) considerRecoverLocked(e *entry) {
	h := e.host
	if h.SSH == nil || h.isSSHOnly() || e.recovering || (m.opt.AutoRecover != nil && !m.opt.AutoRecover()) {
		return
	}
	now := m.opt.Now()
	if now.Before(e.recoverNext) {
		return
	}
	e.recovering = true
	e.recovery.State, e.recovery.At, e.recovery.Next = "recovering", float64(now.Unix()), 0
	reinstall := e.recovery.Attempts%2 == 1
	go m.recoverAgent(e, h, reinstall)
}

// recoverAgent runs one recovery attempt over SSH and records the outcome.
func (m *Monitor) recoverAgent(e *entry, h Host, reinstall bool) {
	ctx := context.Background()
	r := Recovery{}
	out, stderr, err := m.ssh(ctx, h, recoverScript, nil, 90*time.Second)
	lines := strings.Split(out, "\n")
	found := map[string]string{}
	for _, l := range lines {
		if rest, ok := strings.CutPrefix(l, recoverMark); ok {
			word, arg, _ := strings.Cut(strings.TrimSpace(rest), " ")
			found[word] = arg
		} else if rest, ok := strings.CutPrefix(l, "log: "); ok && strings.TrimSpace(rest) != "" {
			r.Log = append(r.Log, clipLine(rest))
		}
	}
	switch {
	case err != nil && unreachable(stderr, err):
		r.State, r.Detail = "unreachable", "SSH does not answer either, so the server itself looks down or cut off from this machine: "+sshError(stderr, err).Error()
	case err != nil:
		r.State, r.Detail = "failed", "Logged in over SSH, but could not restart the agent: "+sshError(stderr, err).Error()
	case has(found, "no-systemd"):
		r.State, r.Detail = "failed", "The server has no systemd to run the agent with."
	case has(found, "missing"):
		r.State, r.Detail = "failed", "The agent is no longer installed there, nor its settings. Add the server again to install it."
	case has(found, "missing-unit"):
		reinstall = true
	case found["now"] == "active" && !reinstall:
		r.State = "restarted"
		if found["was"] == "active" {
			r.Detail = "Its service was running but not answering; restarted it over SSH. If it stays offline, something between this machine and its port is blocking it (a firewall, or the address changed)."
		} else {
			r.Detail = fmt.Sprintf("Its service was %s; started it again over SSH.", cmp.Or(found["was"], "stopped"))
		}
	case !reinstall:
		r.State, r.Detail = "failed", fmt.Sprintf("Restarted its service over SSH, but it is %s: it stops as it starts. Its log is below; the next try reinstalls it.", cmp.Or(found["now"], "not running"))
	}
	if reinstall && r.State == "" {
		r.Log = nil
		if _, rerr := m.RunSSH(ctx, h.ID, SSHReinstallAgent); rerr != nil {
			r.State, r.Detail = "failed", "Could not reinstall the agent over SSH: "+rerr.Error()
		} else {
			r.State, r.Detail = "reinstalled", "Reinstalled the agent over SSH with this dashboard's build, on the settings already on the server."
			if has(found, "missing-unit") {
				r.Detail = "Its service had been removed; reinstalled the agent over SSH, on the settings still on the server."
			}
		}
		if lout, _, lerr := m.ssh(ctx, h, recoverJournal, nil, 30*time.Second); lerr == nil {
			for _, l := range strings.Split(lout, "\n") {
				if rest, ok := strings.CutPrefix(l, "log: "); ok && strings.TrimSpace(rest) != "" {
					r.Log = append(r.Log, clipLine(rest))
				}
			}
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	e.recovering = false
	now := m.opt.Now()
	attempts := e.recovery.Attempts + 1
	if e.status == "online" {
		attempts = 1
	}
	r.Attempts, r.At = attempts, float64(now.Unix())
	e.recoverNext = now.Add(recoverWait(attempts))
	if e.status != "online" {
		r.Next = float64(e.recoverNext.Unix())
	}
	e.recovery = r
	log.Info("Agent recovery over SSH", "name", h.Name, "state", r.State, "detail", r.Detail)
	if r.State == "failed" && attempts == 2 {
		m.sendAs(e, "Agent not coming back: "+h.Name, r.Detail, discord.Critical, "Servers")
	}
}

func has(m map[string]string, k string) bool { _, ok := m[k]; return ok }

// unreachable reports whether ssh failed to connect at all, meaning the server rather than
// the agent is down.
func unreachable(stderr string, err error) bool {
	for _, s := range []string{"Connection timed out", "No route to host", "Connection refused", "Network is unreachable", "Could not resolve hostname", "Operation timed out", "Connection closed by"} {
		if strings.Contains(stderr, s) {
			return true
		}
	}
	return strings.Contains(err.Error(), "timed out") && stderr == ""
}

func clipLine(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

// backOnlineLocked resets recovery state and returns a note on how the agent came back.
func (m *Monitor) backOnlineLocked(e *entry) string {
	e.recoverNext = time.Time{}
	if e.recovery.State == "" {
		return ""
	}
	how := ""
	switch e.recovery.State {
	case "restarted":
		how = " Nightjar restarted its agent over SSH."
	case "reinstalled":
		how = " Nightjar reinstalled its agent over SSH."
	}
	e.recovery.Attempts, e.recovery.Next = 0, 0
	if e.recovery.State != "restarted" && e.recovery.State != "reinstalled" {
		e.recovery = Recovery{}
	}
	return how
}

// restartedLocked alerts once when an agent reports having restarted itself.
func (m *Monitor) restartedLocked(e *entry, r *agent.Readings) {
	if r.Restarted == nil || r.Restarted.At <= e.restartSeen {
		return
	}
	e.restartSeen = r.Restarted.At
	if time.Unix(int64(r.Restarted.At), 0).Before(m.started) {
		return
	}
	log.Warn("Agent restarted itself", "name", e.host.Name, "reason", r.Restarted.Reason)
	m.send(e, "Agent restarted itself: "+e.host.Name, "Its self-check failed, so it restarted: "+r.Restarted.Reason, discord.Warning)
}
