package remote_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nightjar/internal/agent"
	"nightjar/internal/remote"
)

type clock struct{ ns atomic.Int64 }

func (c *clock) now() time.Time      { return time.Unix(0, c.ns.Load()) }
func (c *clock) add(d time.Duration) { c.ns.Add(int64(d)) }
func newClock() *clock               { c := &clock{}; c.ns.Store(time.Now().UnixNano()); return c }
func waitRecovery(t *testing.T, m *remote.Monitor, id string) *remote.Recovery {
	t.Helper()
	for range 300 {
		st, _ := m.Get(id)
		if st.Recovery != nil && st.Recovery.State != "recovering" {
			return st.Recovery
		}
		time.Sleep(10 * time.Millisecond)
	}
	st, _ := m.Get(id)
	t.Fatalf("recovery never finished: %+v", st.Recovery)
	return nil
}

func sshCalls(f *fakeSSH) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if c[0] == "ssh" {
			out = append(out, c[len(c)-1])
		}
	}
	return out
}

func recoverSetup(t *testing.T, f *fakeSSH, clk *clock, auto bool) (*remote.Monitor, *fakeAgent, string, *alerts) {
	t.Setenv("HOME", t.TempDir())
	sent := &alerts{}
	m := remote.New(remote.Options{Store: openDB(t), Alerts: sent, SSHDir: t.TempDir(), Exec: f.exec, Now: clk.now,
		AutoRecover: func() bool { return auto },
		AgentBuild:  func(arch string) ([]byte, string, error) { return []byte("BUILD-" + arch), "h", nil }})
	ctx := context.Background()
	a := newAgent(t)
	h, err := m.Add(ctx, "box", a.srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := m.NewSSHKey(ctx, "nightjar")
	if _, err := m.SetSSH(ctx, h.ID, &remote.SSH{Key: k.Path}); err != nil {
		t.Fatal(err)
	}
	return m, a, h.ID, sent
}

func tick(m *remote.Monitor, clk *clock, a *fakeAgent) {
	clk.add(10 * time.Second)
	a.set(func(r *agent.Readings, _ *bool) { r.Time++ })
	m.PollAll(context.Background())
}

func TestAnOfflineAgentIsRestartedThenReinstalledOverSSH(t *testing.T) {
	f := &fakeSSH{replies: map[string]string{"uname -m": "x86_64\n"}}
	clk := newClock()
	m, a, id, sent := recoverSetup(t, f, clk, true)
	before := len(sshCalls(f))

	f.mu.Lock()
	f.reply = "nightjar-recover: was failed\nnightjar-recover: now active\nlog: nightjar-agent listening\n"
	f.mu.Unlock()
	a.set(func(_ *agent.Readings, down *bool) { *down = true })
	for range 3 {
		tick(m, clk, a)
	}
	rec := waitRecovery(t, m, id)
	if rec.State != "restarted" || !strings.Contains(rec.Detail, "was failed") || rec.Attempts != 1 || rec.Next == 0 || len(rec.Log) != 1 || rec.Log[0] != "nightjar-agent listening" {
		t.Fatalf("first try: %+v", rec)
	}
	calls := sshCalls(f)[before:]
	if len(calls) != 1 || !strings.Contains(calls[0], "systemctl restart nightjar-agent.service") {
		t.Fatalf("ssh: %q", calls)
	}

	tick(m, clk, a)
	if n := len(sshCalls(f)) - before; n != 1 {
		t.Fatalf("tried again at once: %d calls", n)
	}
	clk.add(2 * time.Minute)
	tick(m, clk, a)
	rec = waitRecovery(t, m, id)
	if rec.State != "reinstalled" || rec.Attempts != 2 {
		t.Fatalf("second try: %+v", rec)
	}
	f.mu.Lock()
	stdin := string(f.stdins[len(f.stdins)-2])
	f.mu.Unlock()
	if stdin != "BUILD-amd64" {
		t.Fatalf("reinstalled with %q", stdin)
	}

	a.set(func(_ *agent.Readings, down *bool) { *down = false })
	tick(m, clk, a)
	st, _ := m.Get(id)
	if st.Status != "online" || st.Recovery == nil || st.Recovery.State != "reinstalled" || st.Recovery.Next != 0 || st.Recovery.Attempts != 0 {
		t.Fatalf("back: %s %+v", st.Status, st.Recovery)
	}
	got := strings.Join(sent.after(2), "\n")
	if !strings.Contains(got, "Server offline: box") || !strings.Contains(got, "Server back online: box") {
		t.Fatalf("alerts: %s", got)
	}
}

func TestAServerWhoseSSHDoesNotAnswerIsDownNotItsAgent(t *testing.T) {
	f := &fakeSSH{}
	clk := newClock()
	m, a, id, _ := recoverSetup(t, f, clk, true)
	f.mu.Lock()
	f.fail, f.stderr = true, "ssh: connect to host 10.0.0.9 port 22: Connection timed out"
	f.mu.Unlock()
	a.set(func(_ *agent.Readings, down *bool) { *down = true })
	for range 3 {
		tick(m, clk, a)
	}
	if rec := waitRecovery(t, m, id); rec.State != "unreachable" || !strings.Contains(rec.Detail, "the server itself looks down") {
		t.Fatalf("%+v", rec)
	}
}

func TestAMissingAgentIsNotGuessedAt(t *testing.T) {
	f := &fakeSSH{}
	clk := newClock()
	m, a, id, _ := recoverSetup(t, f, clk, true)
	f.mu.Lock()
	f.reply = "nightjar-recover: missing\n"
	f.mu.Unlock()
	a.set(func(_ *agent.Readings, down *bool) { *down = true })
	for range 3 {
		tick(m, clk, a)
	}
	if rec := waitRecovery(t, m, id); rec.State != "failed" || !strings.Contains(rec.Detail, "no longer installed") {
		t.Fatalf("%+v", rec)
	}
}

func TestNoRecoveryWhenItIsSwitchedOff(t *testing.T) {
	f := &fakeSSH{}
	clk := newClock()
	m, a, id, _ := recoverSetup(t, f, clk, false)
	before := len(sshCalls(f))
	a.set(func(_ *agent.Readings, down *bool) { *down = true })
	for range 5 {
		tick(m, clk, a)
	}
	time.Sleep(50 * time.Millisecond)
	if st, _ := m.Get(id); st.Status != "offline" || st.Recovery != nil || len(sshCalls(f)) != before {
		t.Fatalf("%s %+v, %d calls", st.Status, st.Recovery, len(sshCalls(f))-before)
	}
}

func TestAnAgentWhoseReadingsStopChangingIsOffline(t *testing.T) {
	sent := &alerts{}
	m := newMonitor(t, openDB(t), sent)
	a := newAgent(t)
	a.frozen = true
	ctx := context.Background()
	h, err := m.Add(ctx, "box", a.srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	m.PollAll(ctx)
	m.PollAll(ctx)
	if st, _ := m.Get(h.ID); st.Status != "online" {
		t.Fatalf("two polls alike are not enough: %s", st.Status)
	}
	m.PollAll(ctx)
	if st, _ := m.Get(h.ID); st.Status != "offline" || !strings.Contains(st.Error, "sampling is stuck") {
		t.Fatalf("stuck: %s %q", st.Status, st.Error)
	}
	a.set(func(r *agent.Readings, _ *bool) { r.Time = 2 })
	m.PollAll(ctx)
	if st, _ := m.Get(h.ID); st.Status != "online" {
		t.Fatalf("moving again: %s %q", st.Status, st.Error)
	}
}

func TestAnAgentThatRestartedItselfIsAnnouncedOnce(t *testing.T) {
	sent := &alerts{}
	m := newMonitor(t, openDB(t), sent)
	a := newAgent(t)
	ctx := context.Background()
	h, err := m.Add(ctx, "box", a.srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	a.set(func(r *agent.Readings, _ *bool) {
		r.Restarted = &agent.Restart{At: float64(time.Now().Unix() + 1), Reason: "the newest reading is 1m0s old: sampling is stuck"}
	})
	m.PollAll(ctx)
	m.PollAll(ctx)
	got := sent.after(1)
	if len(got) != 1 || got[0] != "warning: Agent restarted itself: box" {
		t.Fatalf("alerts: %q", got)
	}
	if st, _ := m.Get(h.ID); st.Readings.Restarted == nil {
		t.Fatal("its page does not show it")
	}
}
