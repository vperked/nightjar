package firewall

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"nightjar/internal/ddos"
	"nightjar/internal/logx"
)

var log = logx.Component("Firewall")

const (
	Chain    = ddos.RulesChain
	OutChain = "NIGHTJAR-OUT"
)

type Rule struct {
	ID        string  `json:"id"`
	Action    string  `json:"action"`
	Direction string  `json:"direction,omitempty"`
	Source    string  `json:"source,omitempty"`
	Port      string  `json:"port,omitempty"`
	Proto     string  `json:"proto,omitempty"`
	Rate      string  `json:"rate,omitempty"`
	Note      string  `json:"note,omitempty"`
	Paused    bool    `json:"paused,omitempty"`
	Added     float64 `json:"added"`
}

func (r Rule) Out() bool { return r.Direction == "out" }

type Port struct {
	Port  uint16 `json:"port"`
	Proto string `json:"proto"`
	Service
	Local   bool     `json:"local,omitempty"`
	Allowed bool     `json:"allowed,omitempty"`
	Blocked bool     `json:"blocked,omitempty"`
	Only    []string `json:"only,omitempty"`
}

type Open struct {
	Port uint16 `json:"port"`
	What string `json:"what"`
}

type Hits struct {
	Packets uint64 `json:"packets"`
	Bytes   uint64 `json:"bytes"`
}

type Drop struct {
	At        float64 `json:"at"`
	Rule      string  `json:"rule"`
	Direction string  `json:"direction,omitempty"`
	Source    string  `json:"source"`
	Dest      string  `json:"dest,omitempty"`
	Proto     string  `json:"proto,omitempty"`
	Port      uint16  `json:"port,omitempty"`
}

type Pending struct {
	Default string  `json:"default"`
	Until   float64 `json:"until"`
}

type Status struct {
	Full      bool            `json:"full"`
	Tool      string          `json:"tool"`
	Policy    string          `json:"policy,omitempty"`
	Default   string          `json:"default"`
	Pending   *Pending        `json:"pending,omitempty"`
	Open      []Open          `json:"open"`
	Rules     []Rule          `json:"rules"`
	Listening []Port          `json:"listening"`
	Locks     []LockState     `json:"locks"`
	Hits      map[string]Hits `json:"hits"`
	Since     float64         `json:"since,omitempty"`
	Drops     []Drop          `json:"drops"`
	DropsNote string          `json:"drops_note,omitempty"`
	Native    string          `json:"native,omitempty"`
	Problem   string          `json:"problem,omitempty"`
	Now       float64         `json:"now"`
}

type Reach struct {
	Address string
	Ports   []uint16
	What    string
}

type Manager struct {
	Load       func() []byte
	Save       func([]byte) error
	Exec       func(ctx context.Context, stdin []byte, name string, args ...string) (string, error)
	Proc       string
	Now        func() time.Time
	Open       []Open
	KeepWithin time.Duration
	CheckEvery time.Duration
	LockEvery  time.Duration
	OnLock     func(LockState)

	mu      sync.Mutex
	started bool
	problem string
	ipv6    bool
	rules   []Rule
	def     string
	pending *pendingChange
	applied time.Time
	built   string
	v6Err   string
	locks   []Lock
	states  map[string]LockState
	watch   lockWatch
}

type pendingChange struct {
	prev  string
	until time.Time
	timer *time.Timer
}

func (m *Manager) proc() string {
	if m.Proc != "" {
		return m.Proc
	}
	return "/proc"
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) run(ctx context.Context, stdin []byte, name string, args ...string) (string, error) {
	if m.Exec != nil {
		return m.Exec(ctx, stdin, name, args...)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != nil {
		cmd.Stdin = strings.NewReader(string(stdin))
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			lines := strings.Split(msg, "\n")
			err = errors.New(strings.TrimSpace(lines[len(lines)-1]))
		}
	}
	return string(out), err
}

type saved struct {
	Version int    `json:"version"`
	Rules   []Rule `json:"rules"`
	Default string `json:"default,omitempty"`
	Locks   []Lock `json:"locks,omitempty"`
}

func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.startLocked(ctx)
	go m.keepInPlace(ctx)
	go m.watchLocks(ctx)
}

func (m *Manager) keepInPlace(ctx context.Context) {
	t := time.NewTicker(cmp.Or(m.CheckEvery, time.Minute))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.mu.Lock()
			m.checkLocked(ctx)
			m.mu.Unlock()
		}
	}
}

func (m *Manager) checkLocked(ctx context.Context) {
	if !m.started || m.problem != "" {
		return
	}
	needIn, needOut, rules := m.wantLocked()
	if strings.Join(rules, "") != m.built {
		if m.v6Err == "" {
			log.Info("Putting the firewall rules in place again", "open", fmt.Sprint(m.openLocked()))
		}
	} else {
		gone := false
		for _, cmd := range m.familiesLocked() {
			for _, c := range []struct {
				chain, hook string
				need        bool
			}{{Chain, "INPUT", needIn}, {OutChain, "OUTPUT", needOut}} {
				if c.need && !gone {
					_, _, placed, _ := m.jumpsLocked(ctx, cmd, c.chain, c.hook)
					gone = !placed
				}
			}
		}
		if !gone {
			return
		}
		log.Warn("The firewall rules were taken out of the firewall, or put before the attack defence; putting them back")
	}
	if err := m.applyLocked(ctx); err != nil {
		log.Warn("Could not put the firewall rules back in place", "err", err)
	}
}

func (m *Manager) Uninstall(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending != nil {
		m.pending.timer.Stop()
		m.pending = nil
	}
	cmds := []string{"iptables"}
	if _, err := exec.LookPath("ip6tables"); err == nil || m.Exec != nil {
		cmds = append(cmds, "ip6tables")
	}
	for _, cmd := range cmds {
		m.takeOutLocked(ctx, cmd, Chain, "INPUT")
		m.takeOutLocked(ctx, cmd, OutChain, "OUTPUT")
	}
	m.started, m.problem, m.built = true, "The firewall rules were taken out for good.", ""
}

func (m *Manager) startLocked(ctx context.Context) {
	m.started = true
	if m.states == nil {
		m.states = map[string]LockState{}
	}
	if m.Load != nil {
		var s saved
		if b := m.Load(); len(b) > 0 && json.Unmarshal(b, &s) == nil {
			m.rules, m.def, m.locks = s.Rules, s.Default, s.Locks
			if s.Version < 2 {
				slices.SortStableFunc(m.rules, func(a, b Rule) int { return cmp.Compare(rank(a.Action), rank(b.Action)) })
			}
		}
	}
	if m.def != "drop" {
		m.def = ""
	}
	if m.Exec == nil {
		if os.Geteuid() != 0 {
			m.problem = "This runs without root here, so it cannot change the firewall."
			return
		}
		if _, err := exec.LookPath("iptables-restore"); err != nil {
			m.problem = "iptables is not installed here."
			return
		}
		if _, err := exec.LookPath("ip6tables-restore"); err == nil {
			if _, err := m.run(ctx, nil, "ip6tables", "-w", "-S", "INPUT"); err != nil {
				log.Info("IPv6 has no firewall here; the rules are for IPv4 only", "err", err)
				m.takeOutLocked(ctx, "ip6tables", Chain, "INPUT")
				m.takeOutLocked(ctx, "ip6tables", OutChain, "OUTPUT")
			} else {
				m.ipv6 = true
			}
		}
	} else {
		m.ipv6 = true
	}
	if err := m.applyLocked(ctx); err != nil {
		log.Warn("Could not put the firewall rules back in place", "err", err)
	}
	if len(m.rules) > 0 || m.def != "" {
		log.Info("Firewall rules in place", "rules", len(m.rules), "default", cmp.Or(m.def, "machine's own"))
	}
}

func rank(action string) int {
	return map[string]int{"block": 0, "limit": 1, "allow": 2}[action]
}

func (m *Manager) Status(ctx context.Context) Status {
	m.mu.Lock()
	if !m.started {
		m.startLocked(ctx)
	}
	st := Status{Full: true, Rules: slices.Clone(m.rules), Default: m.def, Problem: m.problem, Open: m.openLocked(), Now: float64(m.now().Unix())}
	if m.pending != nil {
		st.Pending = &Pending{Default: m.def, Until: float64(m.pending.until.Unix())}
	}
	if !m.applied.IsZero() {
		st.Since = float64(m.applied.Unix())
	}
	st.Locks = m.lockStatesLocked()
	locks := m.locks
	ipv6 := m.ipv6
	m.mu.Unlock()
	if st.Rules == nil {
		st.Rules = []Rule{}
	}
	st.Tool = "iptables"
	if out, err := m.run(ctx, nil, "ufw", "status", "verbose"); err == nil && strings.Contains(out, "Status: active") {
		st.Tool, st.Native = "ufw", out
	} else if out, err := m.run(ctx, nil, "firewall-cmd", "--state"); err == nil && strings.TrimSpace(out) == "running" {
		st.Tool = "firewalld"
		st.Native, _ = m.run(ctx, nil, "firewall-cmd", "--list-all")
	}
	st.Hits = map[string]Hits{}
	if st.Problem == "" {
		if out, err := m.run(ctx, nil, "iptables", "-w", "-S"); err == nil {
			var own []string
			for line := range strings.Lines(out) {
				if f := strings.Fields(line); len(f) == 3 && f[0] == "-P" && f[1] == "INPUT" {
					st.Policy = f[2]
				}
				if !strings.Contains(line, "NIGHTJAR") {
					own = append(own, strings.TrimRight(line, "\n"))
				}
			}
			if st.Tool == "iptables" {
				st.Native = strings.Join(own, "\n")
			}
		}
		saves := []string{"iptables-save"}
		if ipv6 {
			saves = append(saves, "ip6tables-save")
		}
		for _, cmd := range saves {
			if out, err := m.run(ctx, nil, cmd, "-c", "-t", "filter"); err == nil {
				countHits(out, st.Hits)
			}
		}
		named := slices.Clone(st.Rules)
		for _, l := range locks {
			named = append(named, Rule{ID: l.ID})
		}
		st.Drops, st.DropsNote = m.drops(ctx, named)
	}
	if st.Drops == nil {
		st.Drops = []Drop{}
	}
	st.Native = clip(st.Native, 300)
	if st.Listening = Listening(m.proc()); st.Listening == nil {
		st.Listening = []Port{}
	}
	for i, p := range st.Listening {
		st.Listening[i].Allowed, st.Listening[i].Blocked, st.Listening[i].Only = Reachable(p, st.Rules, st.Open)
	}
	return st
}

func (m *Manager) openLocked() []Open {
	out := []Open{}
	seen := map[uint16]bool{}
	for _, p := range ddos.SSHPorts(m.proc()) {
		if !seen[p] {
			seen[p] = true
			out = append(out, Open{Port: p, What: "SSH"})
		}
	}
	for _, o := range m.Open {
		if o.Port != 0 && !seen[o.Port] {
			seen[o.Port] = true
			out = append(out, o)
		}
	}
	return out
}

func Allowed(p Port, rules []Rule, open []Open) bool {
	allowed, _, _ := Reachable(p, rules, open)
	return allowed
}

func Reachable(p Port, rules []Rule, open []Open) (allowed, blocked bool, only []string) {
	for _, r := range rules {
		if r.Paused || r.Out() || (r.Proto != "" && r.Proto != p.Proto) || !covers(r, p.Port) {
			continue
		}
		if r.Source != "" {
			if r.Action == "allow" && !slices.Contains(only, r.Source) {
				only = append(only, r.Source)
			}
			continue
		}
		switch r.Action {
		case "allow":
			return true, false, nil
		case "block":
			return false, true, only
		}
	}
	kept := p.Proto == "tcp" && slices.ContainsFunc(open, func(o Open) bool { return o.Port == p.Port })
	return kept, false, nil
}

func (m *Manager) Add(ctx context.Context, r Rule, keep []Reach) (Rule, error) {
	r, err := m.check(r, keep)
	if err != nil {
		return r, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.readyLocked(ctx); err != nil {
		return r, err
	}
	if m.sameLocked(r, "") {
		return r, errors.New("there is already a rule like that")
	}
	if len(m.rules) >= 500 {
		return r, errors.New("there are 500 rules already; remove some first")
	}
	r.ID = strconv.FormatInt(m.now().UnixNano(), 36)
	r.Added = float64(m.now().Unix())
	at := allowAt(m.rules, r)
	if r.Action != "allow" {
		at = blockAt(m.rules, r)
	}
	rules := slices.Insert(slices.Clone(m.rules), at, r)
	if err := m.guardLocked(rules, keep); err != nil {
		return r, err
	}
	if err := m.changeLocked(ctx, rules); err != nil {
		return r, err
	}
	log.Info("Firewall rule added", "rule", Describe(r))
	return r, nil
}

func (m *Manager) Update(ctx context.Context, id string, r Rule, keep []Reach) (Rule, error) {
	r, err := m.check(r, keep)
	if err != nil {
		return r, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.readyLocked(ctx); err != nil {
		return r, err
	}
	i := slices.IndexFunc(m.rules, func(o Rule) bool { return o.ID == id })
	if i < 0 {
		return r, ErrNotFound
	}
	if m.sameLocked(r, id) {
		return r, errors.New("there is already a rule like that")
	}
	r.ID, r.Added = id, m.rules[i].Added
	rules := slices.Clone(m.rules)
	rules[i] = r
	if err := m.guardLocked(rules, keep); err != nil {
		return r, err
	}
	if err := m.changeLocked(ctx, rules); err != nil {
		return r, err
	}
	log.Info("Firewall rule changed", "rule", Describe(r), "paused", r.Paused)
	return r, nil
}

func (m *Manager) Order(ctx context.Context, ids []string, keep ...Reach) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.readyLocked(ctx); err != nil {
		return err
	}
	if len(ids) != len(m.rules) {
		return errors.New("the order must name every rule once; reload and try again")
	}
	byID := map[string]Rule{}
	for _, r := range m.rules {
		byID[r.ID] = r
	}
	rules := make([]Rule, 0, len(ids))
	for _, id := range ids {
		r, ok := byID[id]
		if !ok {
			return errors.New("the order must name every rule once; reload and try again")
		}
		delete(byID, id)
		rules = append(rules, r)
	}
	if err := m.guardLocked(rules, keep); err != nil {
		return err
	}
	return m.changeLocked(ctx, rules)
}

func (m *Manager) Remove(ctx context.Context, id string, keep ...Reach) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.rules, func(r Rule) bool { return r.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	if m.problem != "" {
		return errors.New(m.problem)
	}
	gone := m.rules[i]
	rules := slices.Delete(slices.Clone(m.rules), i, i+1)
	if err := m.guardLocked(rules, keep); err != nil {
		return err
	}
	if err := m.changeLocked(ctx, rules); err != nil {
		return err
	}
	log.Info("Firewall rule removed", "rule", Describe(gone))
	return nil
}

func (m *Manager) SetDefault(ctx context.Context, def string) (Pending, error) {
	if def != "" && def != "drop" {
		return Pending{}, errors.New(`the default is "drop", or empty to leave it to the machine's firewall`)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.readyLocked(ctx); err != nil {
		return Pending{}, err
	}
	prev := m.def
	if m.pending != nil {
		prev = m.pending.prev
		m.pending.timer.Stop()
		m.pending = nil
	}
	m.def = def
	if err := m.applyLocked(ctx); err != nil {
		m.def = prev
		m.applyLocked(ctx)
		return Pending{}, err
	}
	if def == prev {
		m.saveLocked()
		return Pending{Default: def}, nil
	}
	wait := cmp.Or(m.KeepWithin, time.Minute)
	p := &pendingChange{prev: prev, until: m.now().Add(wait)}
	p.timer = time.AfterFunc(wait, func() { m.lapse(p) })
	m.pending = p
	log.Info("Firewall default changed; waiting to be kept", "default", cmp.Or(def, "machine's own"), "within", wait)
	return Pending{Default: def, Until: float64(p.until.Unix())}, nil
}

func (m *Manager) Keep(ctx context.Context, keep bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending == nil {
		return errors.New("there is no change waiting; it may have gone back already")
	}
	m.pending.timer.Stop()
	prev := m.pending.prev
	m.pending = nil
	if keep {
		m.saveLocked()
		log.Info("Firewall default kept", "default", cmp.Or(m.def, "machine's own"))
		return nil
	}
	m.def = prev
	log.Info("Firewall default put back", "default", cmp.Or(m.def, "machine's own"))
	return m.applyLocked(context.WithoutCancel(ctx))
}

func (m *Manager) lapse(p *pendingChange) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending != p {
		return
	}
	m.pending = nil
	m.def = p.prev
	log.Warn("Firewall default was not kept in time; put back", "default", cmp.Or(m.def, "machine's own"))
	if err := m.applyLocked(context.Background()); err != nil {
		log.Warn("Could not put the firewall default back", "err", err)
	}
}

var ErrNotFound = errors.New("no such rule")

func (m *Manager) check(r Rule, _ []Reach) (Rule, error) {
	return Normalize(r)
}

func (m *Manager) guardLocked(rules []Rule, keep []Reach) error {
	return guard(rules, append(slices.Clone(keep), sshLogins(m.proc())...))
}

func (m *Manager) readyLocked(ctx context.Context) error {
	if !m.started {
		m.startLocked(ctx)
	}
	if m.problem != "" {
		return errors.New(m.problem)
	}
	return nil
}

func (m *Manager) sameLocked(r Rule, skip string) bool {
	return slices.ContainsFunc(m.rules, func(o Rule) bool {
		return o.ID != skip && o.Action == r.Action && o.Direction == r.Direction && o.Source == r.Source && o.Port == r.Port && o.Proto == r.Proto && o.Rate == r.Rate
	})
}

func (m *Manager) changeLocked(ctx context.Context, rules []Rule) error {
	before := m.rules
	m.rules = rules
	if err := m.applyLocked(ctx); err != nil {
		m.rules = before
		m.applyLocked(ctx)
		return err
	}
	m.saveLocked()
	return nil
}

func (m *Manager) saveLocked() {
	if m.Save == nil {
		return
	}
	def := m.def
	if m.pending != nil {
		def = m.pending.prev
	}
	b, _ := json.Marshal(saved{Version: 2, Rules: m.rules, Default: def, Locks: m.locks})
	if err := m.Save(b); err != nil {
		log.Warn("Could not keep the firewall rules", "err", err)
	}
}

func (m *Manager) familiesLocked() []string {
	if m.ipv6 {
		return []string{"iptables", "ip6tables"}
	}
	return []string{"iptables"}
}

func (m *Manager) wantLocked() (needIn, needOut bool, rules []string) {
	open := []uint16{}
	for _, o := range m.openLocked() {
		open = append(open, o.Port)
	}
	taken := m.takenLocked()
	needIn = m.def == "drop" || len(taken) > 0 || slices.ContainsFunc(m.rules, func(r Rule) bool { return !r.Paused && !r.Out() })
	needOut = slices.ContainsFunc(m.rules, func(r Rule) bool { return !r.Paused && r.Out() })
	if needIn || needOut {
		for _, cmd := range m.familiesLocked() {
			rules = append(rules, Build(m.rules, m.def, open, cmd == "ip6tables", taken...))
		}
	}
	return needIn, needOut, rules
}

func (m *Manager) takeOutLocked(ctx context.Context, cmd, chain, hook string) {
	for range 10 {
		if _, err := m.run(ctx, nil, cmd, "-w", "-D", hook, "-j", chain); err != nil {
			break
		}
	}
	if _, err := m.run(ctx, nil, cmd, "-w", "-F", chain); err == nil {
		m.run(ctx, nil, cmd, "-w", "-X", chain)
	}
}

func (m *Manager) applyLocked(ctx context.Context) error {
	needIn, needOut, rules := m.wantLocked()
	m.built = ""
	built := ""
	v6Err := ""
	for i, cmd := range m.familiesLocked() {
		var family string
		if needIn || needOut {
			family = rules[i]
		}
		if err := m.applyFamilyLocked(ctx, cmd, family, needIn, needOut); err != nil {
			if cmd != "ip6tables" {
				return err
			}
			if v6Err = err.Error(); v6Err != m.v6Err {
				log.Warn("Could not put the firewall rules in place for IPv6; IPv4 has them", "err", err)
			}
			continue
		}
		built += family
	}
	m.applied, m.built, m.v6Err = m.now(), built, v6Err
	return nil
}

func (m *Manager) applyFamilyLocked(ctx context.Context, cmd, rules string, needIn, needOut bool) error {
	if rules != "" {
		if _, err := m.run(ctx, []byte(rules), cmd+"-restore", "-w", "--noflush"); err != nil {
			return fmt.Errorf("%s turned the rules down: %w", cmd, err)
		}
	}
	for _, c := range []struct {
		chain, hook string
		need        bool
	}{{Chain, "INPUT", needIn}, {OutChain, "OUTPUT", needOut}} {
		if !c.need {
			m.takeOutLocked(ctx, cmd, c.chain, c.hook)
			continue
		}
		if err := m.jumpLocked(ctx, cmd, c.chain, c.hook); err != nil {
			return fmt.Errorf("could not send traffic through the rules: %w", err)
		}
	}
	return nil
}

func (m *Manager) jumpsLocked(ctx context.Context, cmd, chain, hook string) (own, defender []int, placed bool, err error) {
	if hook != "INPUT" {
		_, err := m.run(ctx, nil, cmd, "-w", "-C", hook, "-j", chain)
		return nil, nil, err == nil, nil
	}
	listing, err := m.run(ctx, nil, cmd, "-w", "-S", hook)
	if err != nil {
		return nil, nil, false, err
	}
	own, defender = ddos.JumpPositions(listing, hook, chain), ddos.JumpPositions(listing, hook, ddos.Chain)
	return own, defender, len(own) > 0 && (len(defender) == 0 || own[0] > defender[0]), nil
}

func (m *Manager) jumpLocked(ctx context.Context, cmd, chain, hook string) error {
	own, defender, placed, err := m.jumpsLocked(ctx, cmd, chain, hook)
	if placed || err != nil {
		return err
	}
	at := 1
	if len(defender) > 0 {
		at = defender[0] + 1
	}
	if _, err := m.run(ctx, nil, cmd, "-w", "-I", hook, strconv.Itoa(at), "-j", chain); err != nil {
		return err
	}
	for _, p := range own {
		if p < at {
			m.run(ctx, nil, cmd, "-w", "-D", hook, "-j", chain)
		}
	}
	return nil
}

func Normalize(r Rule) (Rule, error) {
	r.Action = strings.ToLower(strings.TrimSpace(r.Action))
	r.Direction = strings.ToLower(strings.TrimSpace(r.Direction))
	r.Source, r.Port, r.Proto = strings.TrimSpace(r.Source), strings.TrimSpace(r.Port), strings.ToLower(strings.TrimSpace(r.Proto))
	r.Note = strings.TrimSpace(r.Note)
	if r.Direction == "in" {
		r.Direction = ""
	}
	if r.Direction != "" && r.Direction != "out" {
		return r, errors.New(`a rule is for incoming traffic, or "out" for outgoing`)
	}
	if r.Action != "allow" && r.Action != "block" && r.Action != "limit" {
		return r, errors.New(`a rule allows, blocks or limits`)
	}
	if r.Action == "limit" && r.Out() {
		return r, errors.New("limits are for incoming traffic; block or allow outgoing traffic instead")
	}
	if r.Action == "limit" {
		rate, err := normalizeRate(r.Rate)
		if err != nil {
			return r, err
		}
		r.Rate = rate
	} else {
		r.Rate = ""
	}
	if strings.EqualFold(r.Source, "any") || strings.EqualFold(r.Source, "anyone") || r.Source == "*" {
		r.Source = ""
	}
	if r.Source != "" {
		if ip := net.ParseIP(r.Source); ip != nil {
			r.Source = ip.String()
		} else if _, n, err := net.ParseCIDR(r.Source); err == nil {
			r.Source = n.String()
		} else {
			return r, fmt.Errorf("%q is not an address or a network like 203.0.113.0/24", r.Source)
		}
		if ip, _, _ := net.ParseCIDR(cidr(r.Source)); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
			return r, errors.New("that is this machine itself")
		}
	}
	if r.Port != "" {
		port, err := normalizePorts(r.Port)
		if err != nil {
			return r, err
		}
		r.Port = port
	}
	if r.Proto != "" && r.Proto != "tcp" && r.Proto != "udp" {
		return r, errors.New("the protocol is tcp, udp, or both")
	}
	if r.Proto != "" && r.Port == "" {
		return r, errors.New("give a port for tcp or udp alone, or leave both")
	}
	if r.Action == "limit" && r.Port == "" {
		return r, errors.New("give the port of the service to limit")
	}
	if r.Source == "" && r.Port == "" {
		switch {
		case r.Out():
			return r, errors.New("a rule for all outgoing traffic would cut this machine off, or change nothing; give an address or a port")
		case r.Action == "block":
			return r, errors.New("blocking everyone from every port would cut this machine off; give an address or a port")
		default:
			return r, errors.New("allowing everyone to every port would open the whole machine; give an address or a port")
		}
	}
	if len(r.Note) > 200 {
		r.Note = r.Note[:200]
	}
	return r, nil
}

func normalizePorts(s string) (string, error) {
	var parts []string
	n := 0
	for item := range strings.SplitSeq(s, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		lo, hi, ok := strings.Cut(strings.ReplaceAll(item, "-", ":"), ":")
		a, err1 := strconv.Atoi(strings.TrimSpace(lo))
		b, err2 := a, error(nil)
		if ok {
			b, err2 = strconv.Atoi(strings.TrimSpace(hi))
		}
		if err1 != nil || err2 != nil || a < 1 || b > 65535 || a > b {
			return "", fmt.Errorf("%q is not a port from 1 to 65535, a range like 8000-8100, or a list like 80,443", s)
		}
		p := strconv.Itoa(a)
		n++
		if b != a {
			p += ":" + strconv.Itoa(b)
			n++
		}
		if !slices.Contains(parts, p) {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("%q is not a port", s)
	}
	if n > 15 {
		return "", errors.New("a rule takes at most 15 ports, a range counting as two; split it in two")
	}
	return strings.Join(parts, ","), nil
}

func cidr(s string) string {
	if strings.Contains(s, "/") {
		return s
	}
	if strings.Contains(s, ":") {
		return s + "/128"
	}
	return s + "/32"
}

func covers(r Rule, p uint16) bool {
	if r.Port == "" {
		return true
	}
	for item := range strings.SplitSeq(r.Port, ",") {
		lo, hi, ok := strings.Cut(item, ":")
		a, _ := strconv.Atoi(lo)
		b := a
		if ok {
			b, _ = strconv.Atoi(hi)
		}
		if int(p) >= a && int(p) <= b {
			return true
		}
	}
	return false
}

const minKeptPerMinute = 6

func guard(rules []Rule, keep []Reach) error {
	for _, k := range keep {
		ip := net.ParseIP(k.Address)
		if ip == nil {
			continue
		}
		for _, p := range k.Ports {
			for _, r := range rules {
				if r.Paused || r.Out() || !catches(r, ip, p) {
					continue
				}
				switch {
				case r.Action == "allow", r.Action == "limit" && perMinute(r.Rate) >= minKeptPerMinute:
				case r.Action == "limit":
					return fmt.Errorf("that limit is too tight for %s (%s, port %d); allow at least %d a minute", k.What, k.Address, p, minKeptPerMinute)
				default:
					return fmt.Errorf("that would cut off %s (%s, port %d)", k.What, k.Address, p)
				}
				break
			}
		}
	}
	return nil
}

func allowAt(rules []Rule, r Rule) int {
	if i := slices.IndexFunc(rules, func(o Rule) bool { return o.Action != "allow" && within(r, o) }); i >= 0 {
		return i
	}
	return len(rules)
}

func blockAt(rules []Rule, r Rule) int {
	if i := slices.IndexFunc(rules, func(o Rule) bool { return o.Action == "allow" && overlaps(o, r) && !within(o, r) }); i >= 0 {
		return i
	}
	return len(rules)
}

func overlaps(a, b Rule) bool {
	if a.Out() != b.Out() || (a.Proto != "" && b.Proto != "" && a.Proto != b.Proto) {
		return false
	}
	if a.Source != "" && b.Source != "" {
		_, an, errA := net.ParseCIDR(cidr(a.Source))
		_, bn, errB := net.ParseCIDR(cidr(b.Source))
		if errA != nil || errB != nil || !(an.Contains(bn.IP) || bn.Contains(an.IP)) {
			return false
		}
	}
	if a.Port == "" || b.Port == "" {
		return true
	}
	return slices.ContainsFunc(ports(a), func(p uint16) bool { return covers(b, p) })
}

func ports(r Rule) []uint16 {
	var out []uint16
	for item := range strings.SplitSeq(r.Port, ",") {
		lo, hi, ok := strings.Cut(item, ":")
		from, _ := strconv.Atoi(lo)
		to := from
		if ok {
			to, _ = strconv.Atoi(hi)
		}
		for p := from; p <= to && p <= 65535; p++ {
			out = append(out, uint16(p))
		}
	}
	return out
}

func catches(r Rule, ip net.IP, p uint16) bool {
	if r.Proto != "" && r.Proto != "tcp" {
		return false
	}
	if r.Source != "" {
		if _, n, err := net.ParseCIDR(cidr(r.Source)); err != nil || !n.Contains(ip) {
			return false
		}
	}
	return covers(r, p)
}

func within(a, b Rule) bool {
	if a.Out() != b.Out() || (b.Proto != "" && a.Proto != b.Proto) {
		return false
	}
	if b.Source != "" {
		_, bn, err := net.ParseCIDR(cidr(b.Source))
		if err != nil || a.Source == "" {
			return false
		}
		_, an, err := net.ParseCIDR(cidr(a.Source))
		if err != nil {
			return false
		}
		aBits, _ := an.Mask.Size()
		bBits, _ := bn.Mask.Size()
		if !bn.Contains(an.IP) || aBits < bBits {
			return false
		}
	}
	if b.Port == "" {
		return true
	}
	if a.Port == "" {
		return false
	}
	return !slices.ContainsFunc(ports(a), func(p uint16) bool { return !covers(b, p) })
}

func sshLogins(proc string) []Reach {
	logins := ddos.SSHLogins(proc)
	if len(logins) == 0 {
		return nil
	}
	ports := ddos.SSHPorts(proc)
	var out []Reach
	for _, l := range logins {
		p := ports
		if l.Port != 0 && !slices.Contains(p, l.Port) {
			p = append(slices.Clone(ports), l.Port)
		}
		out = append(out, Reach{Address: l.Address, Ports: p, What: "an SSH login"})
	}
	return out
}

func Describe(r Rule) string {
	who := "anyone"
	if r.Source != "" {
		who = r.Source
	}
	if r.Out() {
		who = "outgoing to " + who
	}
	what := "every port"
	if r.Port != "" {
		what = "port " + strings.ReplaceAll(strings.ReplaceAll(r.Port, ":", "-"), ",", ", ")
		if strings.Contains(r.Port, ",") {
			what = "ports " + strings.TrimPrefix(what, "port ")
		}
		if r.Proto != "" {
			what = r.Proto + " " + what
		}
	}
	if r.Action == "limit" {
		return fmt.Sprintf("limit %s on %s to %s each", who, what, r.Rate)
	}
	return fmt.Sprintf("%s %s on %s", r.Action, who, what)
}

var rateUnits = map[string]struct {
	unit      string
	perMinute float64
}{
	"s": {"sec", 60}, "sec": {"sec", 60}, "second": {"sec", 60},
	"m": {"min", 1}, "min": {"min", 1}, "minute": {"min", 1},
	"h": {"hour", 1.0 / 60}, "hour": {"hour", 1.0 / 60},
}

func normalizeRate(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, " per ", "/")
	n, unit, ok := strings.Cut(strings.ReplaceAll(s, " ", ""), "/")
	u, known := rateUnits[strings.TrimSuffix(unit, "s")]
	if !known {
		u, known = rateUnits[unit]
	}
	count, err := strconv.Atoi(n)
	if !ok || !known || err != nil || count < 1 || count > 100000 {
		return "", fmt.Errorf("%q is not a rate like 6/min, 20/sec or 100/hour", s)
	}
	return strconv.Itoa(count) + "/" + u.unit, nil
}

func perMinute(rate string) float64 {
	n, unit, _ := strings.Cut(rate, "/")
	count, _ := strconv.ParseFloat(n, 64)
	return count * rateUnits[unit].perMinute
}

func clip(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = append(lines[:n], fmt.Sprintf("… and %d more lines", len(lines)-n))
	}
	return strings.Join(lines, "\n")
}
