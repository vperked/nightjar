package services

import (
	"cmp"
	"sync"

	"nightjar/internal/diagnose"
	"nightjar/internal/storage"
)

const (
	maxHistory  = 1440
	RecentBeats = 60
)

const (
	StatusUnknown     = "unknown"
	StatusUp          = "up"
	StatusDown        = "down"
	StatusPaused      = "paused"
	StatusMaintenance = "maintenance"
)

type beat struct {
	ts      float64
	up      bool
	latency *float64
}

type State struct {
	Spec                Spec
	Status              string
	ConsecutiveFailures int
	LastCheck           float64
	LastChange          *float64
	LastResult          *Result
	runNow              bool
	running             bool
	stale               bool
	held                bool
	history             []beat
	slots               slotRing
}

type Monitor struct {
	mu         sync.RWMutex
	order      []string
	states     map[string]*State
	store      *storage.Store
	heartbeats map[string]*Pings
	renamed    map[string]string
	Resting    func(name string, now float64) bool
	Settling   func(now float64) bool
}

func NewMonitor(specs []Spec, store *storage.Store) *Monitor {
	m := &Monitor{states: map[string]*State{}}
	if store.Available() {
		m.store = store
	}
	for _, spec := range specs {
		m.order = append(m.order, spec.Name)
		m.states[spec.Name] = m.restore(spec)
	}
	return m
}

func (m *Monitor) restore(spec Spec) *State {
	st := &State{Spec: spec, Status: StatusUnknown, slots: make(slotRing, slotCount)}
	if m.store == nil {
		return st
	}
	for _, c := range m.store.Counts(spec.Name, slotSeconds, slotCount) {
		st.slots.merge(c)
	}
	if isUp, ok := m.store.LastStatus(spec.Name); ok {
		st.Status = StatusDown
		if isUp {
			st.Status = StatusUp
		}
	}
	for _, p := range m.store.Series(spec.Name, 0, RecentBeats) {
		st.history = append(st.history, beat{p.TS, p.Up, p.LatencyMS})
	}
	return st
}

func (m *Monitor) Has(name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.states[name]
	return ok
}

func (m *Monitor) State(name string) State {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, ok := m.states[name]
	if !ok {
		return State{}
	}
	cp := *st
	cp.history = nil
	return cp
}

const defaultRetryInterval = 20.0

func (st *State) due(now float64) bool {
	wait := st.Spec.Interval
	if (st.ConsecutiveFailures > 0 || st.held) && st.Status != StatusDown {
		wait = min(wait, cmp.Or(st.Spec.RetryInterval, defaultRetryInterval))
	}
	return st.runNow || now-st.LastCheck >= wait
}

type Claimed struct {
	Spec Spec
	st   *State
}

func (m *Monitor) Claim(now float64) []Spec {
	runs := m.ClaimRuns(now)
	due := make([]Spec, len(runs))
	for i, r := range runs {
		due[i] = r.Spec
	}
	return due
}

func (m *Monitor) ClaimRuns(now float64) []Claimed {
	m.mu.Lock()
	defer m.mu.Unlock()
	var due []Claimed
	for _, name := range m.order {
		st := m.states[name]
		if !st.Spec.Paused && !st.running && st.due(now) && (m.Resting == nil || !m.Resting(name, now)) {
			st.running = true
			due = append(due, Claimed{Spec: st.Spec, st: st})
		}
	}
	return due
}

func (m *Monitor) Record(name string, r Result, now float64) string {
	_, change, _ := m.RecordAs(name, r, now)
	return change
}

func (m *Monitor) RecordAs(name string, r Result, now float64) (to, change string, recorded bool) {
	held := m.settling(r, now)
	m.mu.Lock()
	st, ok := m.states[name]
	if to, moved := m.renamed[name]; moved && (!ok || !st.running) {
		delete(m.renamed, name)
		name = to
		st, ok = m.states[name]
	}
	if !ok {
		m.mu.Unlock()
		return name, "", false
	}
	change, recorded = m.foldLocked(st, r, now, held)
	m.mu.Unlock()
	if recorded && m.store != nil {
		m.store.Record(name, now, r.Up, r.LatencyMS, r.Detail)
	}
	return name, change, recorded
}

func (m *Monitor) Report(run Claimed, r Result, now float64) (spec Spec, change string, recorded bool) {
	held := m.settling(r, now)
	m.mu.Lock()
	st := run.st
	if st == nil || m.states[st.Spec.Name] != st {
		m.mu.Unlock()
		return run.Spec, "", false
	}
	name := st.Spec.Name
	for from, to := range m.renamed {
		if to == name {
			delete(m.renamed, from)
		}
	}
	change, recorded = m.foldLocked(st, r, now, held)
	spec = st.Spec
	m.mu.Unlock()
	if recorded && m.store != nil {
		m.store.Record(name, now, r.Up, r.LatencyMS, r.Detail)
	}
	return spec, change, recorded
}

func (m *Monitor) settling(r Result, now float64) bool {
	return !r.Up && m.Settling != nil && m.Settling(now)
}

func (m *Monitor) foldLocked(st *State, r Result, now float64, held bool) (change string, recorded bool) {
	stale := st.stale
	st.running, st.stale = false, false
	if st.Spec.Paused || stale {
		return "", false
	}
	st.LastCheck, st.runNow, st.held = now, false, held
	if held {
		return "", false
	}
	st.LastResult = &r
	st.history = append(st.history, beat{now, r.Up, r.LatencyMS})
	st.slots.record(now, r)
	if len(st.history) > maxHistory {
		st.history = st.history[len(st.history)-maxHistory:]
	}
	previous := st.Status
	if r.Up {
		st.ConsecutiveFailures = 0
		st.Status = StatusUp
	} else {
		st.ConsecutiveFailures++
		if st.ConsecutiveFailures > st.Spec.Retries {
			st.Status = StatusDown
		}
	}
	if st.Status != previous {
		st.LastChange = &now
		if st.Status == StatusDown {
			change = StatusDown
		} else if previous == StatusDown {
			change = StatusUp
		}
	}
	return change, true
}

func (m *Monitor) Uptime(name string, since float64) *float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if st, ok := m.states[name]; ok {
		return st.slots.uptime(since)
	}
	return nil
}

func (m *Monitor) History(name string, since, until float64, points int) []storage.Point {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, ok := m.states[name]
	if !ok {
		return nil
	}
	if (until-since)/float64(points) >= slotSeconds && since >= until-slotSpan {
		return st.slots.buckets(since, until, points)
	}
	if m.store != nil {
		return m.store.Buckets(name, since, until, points)
	}
	var out []storage.Point
	for _, b := range st.history {
		if b.ts >= since {
			p := storage.Point{TS: b.ts, Up: b.up, LatencyMS: b.latency}
			if !b.up {
				p.Fails = 1
			}
			out = append(out, p)
		}
	}
	return out
}

func (m *Monitor) Prune(olderThan float64) int64 {
	if m.store == nil {
		return 0
	}
	return m.store.Prune(olderThan)
}

type Beat struct {
	TS        float64  `json:"ts"`
	Up        bool     `json:"up"`
	LatencyMS *float64 `json:"latency_ms"`
}

type Summary struct {
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Target     string            `json:"target"`
	Status     string            `json:"status"`
	LatencyMS  *float64          `json:"latency_ms"`
	Detail     string            `json:"detail"`
	LastCheck  *float64          `json:"last_check"`
	LastChange *float64          `json:"last_change"`
	Uptime24h  *float64          `json:"uptime_24h"`
	Uptime7d   *float64          `json:"uptime_7d"`
	Uptime30d  *float64          `json:"uptime_30d"`
	Recent     []Beat            `json:"recent"`
	Cause      *diagnose.Finding `json:"cause,omitempty"`
	Schedule   string            `json:"schedule,omitempty"`
	Pings      *Pings            `json:"pings,omitempty"`
	Repair     *Repair           `json:"repair,omitempty"`
	Server     string            `json:"server,omitempty"`
}

func (m *Monitor) Summaries(now float64) []Summary {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rows := make([]Summary, 0, len(m.order))
	for _, name := range m.order {
		st := m.states[name]
		row := Summary{Name: name, Type: st.Spec.Type, Target: ShownTarget(st.Spec), Status: st.Status, LastChange: st.LastChange, Recent: []Beat{}, Repair: st.Spec.Repair, Server: st.Spec.Server}
		if st.Spec.Type == "heartbeat" {
			row.Schedule = st.Spec.Schedule
			if p, ok := m.heartbeats[st.Spec.Target]; ok {
				cp := *p
				row.Pings = &cp
			}
		}
		if st.Spec.Paused {
			row.Status = StatusPaused
		} else if m.Resting != nil && m.Resting(name, now) {
			row.Status = StatusMaintenance
		}
		if st.LastResult != nil {
			row.LatencyMS, row.Detail = st.LastResult.LatencyMS, st.LastResult.Detail
			if !st.LastResult.Up {
				if f, ok := diagnose.Text(row.Detail); ok {
					row.Cause = &f
				}
			}
		}
		if st.LastCheck > 0 {
			lc := st.LastCheck
			row.LastCheck = &lc
		}
		start := max(0, len(st.history)-RecentBeats)
		for _, b := range st.history[start:] {
			row.Recent = append(row.Recent, Beat{b.ts, b.up, b.latency})
		}
		row.Uptime24h = st.slots.uptime(now - 86400)
		row.Uptime7d = st.slots.uptime(now - 7*86400)
		row.Uptime30d = st.slots.uptime(now - 30*86400)
		rows = append(rows, row)
	}
	return rows
}
