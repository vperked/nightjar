package firewall

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Lock struct {
	ID    string `json:"id"`
	Port  uint16 `json:"port"`
	Proto string `json:"proto"`
	Service
	Added float64 `json:"added"`
}

const (
	LockHeld  = "held"
	LockIdle  = "idle"
	LockTaken = "taken"
)

type LockState struct {
	Lock
	State     string   `json:"state"`
	Holder    *Service `json:"holder,omitempty"`
	Since     float64  `json:"since,omitempty"`
	WatchOnly bool     `json:"watch_only,omitempty"`
}

func (s LockState) Words() string {
	port := fmt.Sprintf("port %d/%s", s.Port, s.Proto)
	switch s.State {
	case LockTaken:
		by := "another program"
		if h := s.Holder; h != nil {
			by = cmp.Or(h.Program, filepath.Base(h.Exe))
			if h.Exe != "" && h.Exe != by {
				by += " (" + h.Exe + ")"
			}
			if h.Unit != "" && h.Unit != s.Unit {
				by += " in " + h.Unit
			}
		}
		return fmt.Sprintf("%s is held by %s, not %s", port, by, s.Name())
	case LockIdle:
		return fmt.Sprintf("nothing listens on %s; it is locked to %s", port, s.Name())
	}
	return fmt.Sprintf("%s is held by %s", port, s.Name())
}

const maxLocks = 100

const fullScanEvery = 6

type lockWatch struct {
	sig   string
	count int
}

func (l Lock) matches(s Service) bool {
	if l.Unit != "" {
		return s.Unit == l.Unit
	}
	if l.Exe != "" {
		return s.Exe == l.Exe
	}
	return l.Program == "" || s.Program == l.Program
}

func sameService(a, b Service) bool {
	if a.Unit != "" || b.Unit != "" {
		return a.Unit == b.Unit
	}
	return a.Exe == b.Exe
}

func evaluate(locks []Lock, holders map[string][]holder) map[string]LockState {
	out := map[string]LockState{}
	for _, l := range locks {
		st := LockState{Lock: l, State: LockIdle}
		hs := holders[portKey(l.Proto, l.Port)]
		ours := map[int]bool{}
		for _, h := range hs {
			if h.pid != 1 && h.Exe != "" && l.matches(h.Service) {
				ours[h.pid] = true
			}
		}
		for grew := len(ours) > 0; grew; {
			grew = false
			for _, h := range hs {
				if !ours[h.pid] && h.pid != 1 && ours[h.ppid] {
					ours[h.pid], grew = true, true
				}
			}
		}
		if len(ours) > 0 {
			st.State = LockHeld
		}
		for _, h := range hs {
			if h.pid == 1 || h.Exe == "" || h.local || ours[h.pid] {
				continue
			}
			svc := h.Service
			st.State, st.Holder = LockTaken, &svc
			break
		}
		out[l.ID] = st
	}
	return out
}

func (m *Manager) Locks() []LockState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lockStatesLocked()
}

func (m *Manager) Taken() []LockState {
	var out []LockState
	for _, s := range m.Locks() {
		if s.State == LockTaken {
			out = append(out, s)
		}
	}
	return out
}

func (m *Manager) lockStatesLocked() []LockState {
	out := make([]LockState, 0, len(m.locks))
	kept := m.keptPortsLocked()
	for _, l := range m.locks {
		st, ok := m.states[l.ID]
		if !ok {
			st = LockState{State: LockIdle}
		}
		st.Lock = l
		st.WatchOnly = l.Proto == "tcp" && slices.Contains(kept, l.Port)
		out = append(out, st)
	}
	return out
}

func (m *Manager) keptPortsLocked() []uint16 {
	var out []uint16
	for _, o := range m.openLocked() {
		out = append(out, o.Port)
	}
	return out
}

func (m *Manager) takenLocked() []Lock {
	var out []Lock
	for _, s := range m.lockStatesLocked() {
		if s.State == LockTaken && !s.WatchOnly {
			out = append(out, s.Lock)
		}
	}
	return out
}

func (m *Manager) Lock(ctx context.Context, port uint16, proto string) (LockState, error) {
	proto = strings.ToLower(strings.TrimSpace(proto))
	if proto == "" {
		proto = "tcp"
	}
	if proto != "tcp" && proto != "udp" {
		return LockState{}, errors.New("the protocol is tcp or udp")
	}
	if port == 0 {
		return LockState{}, errors.New("give the port to lock")
	}
	_, holders := scan(m.proc())
	svc, err := soleService(holders[portKey(proto, port)], port, proto)
	if err != nil {
		return LockState{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.readyLocked(ctx); err != nil {
		return LockState{}, err
	}
	if slices.ContainsFunc(m.locks, func(l Lock) bool { return l.Port == port && l.Proto == proto }) {
		return LockState{}, fmt.Errorf("port %d/%s is locked already", port, proto)
	}
	if len(m.locks) >= maxLocks {
		return LockState{}, fmt.Errorf("there are %d locked ports already; unlock some first", maxLocks)
	}
	l := Lock{ID: "l" + strconv.FormatInt(m.now().UnixNano(), 36), Port: port, Proto: proto, Service: svc, Added: float64(m.now().Unix())}
	m.locks = append(slices.Clone(m.locks), l)
	m.states[l.ID] = LockState{Lock: l, State: LockHeld}
	m.watch.sig = ""
	m.saveLocked()
	log.Info("Port locked to its service", "port", port, "proto", proto, "service", svc.Name(), "exe", svc.Exe)
	return m.lockStatesLocked()[len(m.locks)-1], nil
}

func (m *Manager) Relock(ctx context.Context, id string) (LockState, error) {
	m.mu.Lock()
	i := slices.IndexFunc(m.locks, func(l Lock) bool { return l.ID == id })
	if i < 0 {
		m.mu.Unlock()
		return LockState{}, ErrNotFound
	}
	l := m.locks[i]
	m.mu.Unlock()
	_, holders := scan(m.proc())
	svc, err := soleService(holders[portKey(l.Proto, l.Port)], l.Port, l.Proto)
	if err != nil {
		return LockState{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.readyLocked(ctx); err != nil {
		return LockState{}, err
	}
	if i = slices.IndexFunc(m.locks, func(o Lock) bool { return o.ID == id }); i < 0 {
		return LockState{}, ErrNotFound
	}
	was := m.lockStatesLocked()[i]
	l.Service = svc
	m.locks = slices.Clone(m.locks)
	m.locks[i] = l
	m.states[id] = LockState{Lock: l, State: LockHeld}
	m.watch.sig = ""
	if was.State == LockTaken && !was.WatchOnly {
		if err := m.applyLocked(ctx); err != nil {
			log.Warn("Could not lift the drop on a relocked port", "err", err)
		}
	}
	m.saveLocked()
	log.Info("Port locked to the service holding it now", "port", l.Port, "proto", l.Proto, "service", svc.Name(), "exe", svc.Exe)
	return m.lockStatesLocked()[i], nil
}

func (m *Manager) Unlock(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.locks, func(l Lock) bool { return l.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	if m.problem != "" {
		return errors.New(m.problem)
	}
	was := m.lockStatesLocked()[i]
	m.locks = slices.Delete(slices.Clone(m.locks), i, i+1)
	delete(m.states, id)
	if was.State == LockTaken && !was.WatchOnly {
		if err := m.applyLocked(ctx); err != nil {
			return err
		}
	}
	m.saveLocked()
	log.Info("Port unlocked", "port", was.Port, "proto", was.Proto)
	return nil
}

func soleService(hs []holder, port uint16, proto string) (Service, error) {
	rs := roots(hs)
	if slices.ContainsFunc(rs, func(h holder) bool { return !h.local }) {
		rs = slices.DeleteFunc(rs, func(h holder) bool { return h.local })
	}
	var svcs []Service
	for _, h := range rs {
		if !slices.ContainsFunc(svcs, func(s Service) bool { return sameService(s, h.Service) }) {
			svcs = append(svcs, h.Service)
		}
	}
	onDemand := slices.ContainsFunc(hs, func(h holder) bool { return h.pid == 1 })
	switch {
	case len(svcs) == 1:
		return svcs[0], nil
	case len(svcs) > 1:
		names := make([]string, len(svcs))
		for i, s := range svcs {
			names[i] = s.Name()
		}
		return Service{}, fmt.Errorf("more than one program listens on port %d/%s (%s); stop the one that should not be there first", port, proto, strings.Join(names, ", "))
	case onDemand:
		return Service{}, fmt.Errorf("systemd holds port %d/%s for a service it starts when needed; lock it while that service runs", port, proto)
	}
	return Service{}, fmt.Errorf("nothing listens on port %d/%s to lock it to", port, proto)
}

func (m *Manager) watchLocks(ctx context.Context) {
	m.CheckLocks(ctx)
	t := time.NewTicker(cmp.Or(m.LockEvery, 5*time.Second))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.CheckLocks(ctx)
		}
	}
}

func (m *Manager) CheckLocks(ctx context.Context) {
	m.mu.Lock()
	if !m.started || m.problem != "" || len(m.locks) == 0 {
		m.mu.Unlock()
		return
	}
	locks := slices.Clone(m.locks)
	wanted := map[string]bool{}
	for _, l := range locks {
		wanted[portKey(l.Proto, l.Port)] = true
	}
	var sig []string
	for _, l := range listeners(m.proc()) {
		if wanted[portKey(l.proto, l.port)] {
			sig = append(sig, portKey(l.proto, l.port)+"="+l.inode)
		}
	}
	slices.Sort(sig)
	m.watch.count++
	if s := strings.Join(sig, ","); s == m.watch.sig && m.watch.count%fullScanEvery != 0 {
		m.mu.Unlock()
		return
	} else {
		m.watch.sig = s
	}
	m.mu.Unlock()

	_, holders := scan(m.proc())
	states := evaluate(locks, holders)

	read := map[string]Lock{}
	for _, l := range locks {
		read[l.ID] = l
	}
	m.mu.Lock()
	before := slices.Clone(m.takenLocked())
	var events []LockState
	for _, l := range m.locks {
		if r, ok := read[l.ID]; !ok || r != l {
			continue
		}
		st := states[l.ID]
		prev, had := m.states[l.ID]
		if st.State == LockTaken {
			if prev.State == LockTaken && prev.Holder != nil && st.Holder != nil && *prev.Holder == *st.Holder {
				st.Since = prev.Since
			} else {
				st.Since = float64(m.now().Unix())
			}
		}
		m.states[l.ID] = st
		if had && (prev.State == LockTaken) != (st.State == LockTaken) || !had && st.State == LockTaken ||
			prev.State == LockTaken && st.State == LockTaken && st.Since != prev.Since {
			events = append(events, st)
		}
	}
	after := m.takenLocked()
	if !slices.EqualFunc(before, after, func(a, b Lock) bool { return a.ID == b.ID }) {
		if err := m.applyLocked(ctx); err != nil {
			log.Warn("Could not change the drops on locked ports", "err", err)
		}
	}
	full := map[string]LockState{}
	for _, s := range m.lockStatesLocked() {
		full[s.ID] = s
	}
	for i, e := range events {
		events[i] = full[e.ID]
	}
	m.mu.Unlock()

	for _, e := range events {
		if e.State == LockTaken {
			if e.WatchOnly {
				log.Warn("A locked port was taken by another program; it is kept open, so only watched", "what", e.Words())
			} else {
				log.Warn("A locked port was taken by another program; dropping what comes to it", "what", e.Words())
			}
		} else {
			log.Info("A locked port is back to its service, or free", "what", e.Words())
		}
		if m.OnLock != nil {
			m.OnLock(e)
		}
	}
}
