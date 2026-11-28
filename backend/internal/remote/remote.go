package remote

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"nightjar/internal/agent"
	"nightjar/internal/analytics"
	"nightjar/internal/discord"
	"nightjar/internal/logx"
	"nightjar/internal/services"
	"nightjar/internal/storage"
)

var log = logx.Component("Servers")

const hostsKey = "remote.hosts"

const (
	KindAgent = "agent"
	KindCheck = "check"
)

type Host struct {
	ID       string                `json:"id"`
	Name     string                `json:"name"`
	Kind     string                `json:"kind,omitempty"`
	Address  string                `json:"address"`
	Token    string                `json:"token,omitempty"`
	Check    *Check                `json:"check,omitempty"`
	SSH      *SSH                  `json:"ssh,omitempty"`
	SSHCheck *SSHCheck             `json:"ssh_check,omitempty"`
	Added    float64               `json:"added"`
	Alerts   []string              `json:"alerts,omitempty"`
	Updates  map[string]UpdateMark `json:"updates,omitzero"`
}

type Check struct {
	Type       string `json:"type"`
	Target     string `json:"target"`
	SelfSigned bool   `json:"self_signed,omitempty"`
}

type Point struct {
	T    float64  `json:"t"`
	CPU  *float64 `json:"cpu"`
	Mem  *float64 `json:"mem"`
	Temp *float64 `json:"temp"`
}

func (h Host) isCheck() bool { return h.Kind == KindCheck && h.Check != nil }

type State struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Address    string          `json:"address"`
	Added      float64         `json:"added"`
	Kind       string          `json:"kind"`
	SSH        *SSH            `json:"ssh,omitempty"`
	SSHCommand string          `json:"ssh_command,omitempty"`
	SSHCheck   *SSHCheck       `json:"ssh_check,omitempty"`
	Update     *AgentUpdate    `json:"update,omitempty"`
	Status     string          `json:"status"`
	LastSeen   float64         `json:"last_seen,omitempty"`
	Error      string          `json:"error,omitempty"`
	Readings   *agent.Readings `json:"readings"`
	History    []Point         `json:"history"`
	Problems   []string        `json:"problems"`
	Recovery   *Recovery       `json:"recovery,omitempty"`
}

type Limits struct{ Temp, Memory, Disk float64 }

type Options struct {
	Store         *storage.Store
	Alerts        discord.Sender
	Limits        func() Limits
	Interval      time.Duration
	HTTP          *http.Client
	Now           func() time.Time
	Analytics     *analytics.Recorder
	SSHDir        string
	AutoUpdate    func() bool
	AutoRecover   func() bool
	AgentBuild    func(arch string) ([]byte, string, error)
	Exec          func(ctx context.Context, stdin []byte, env []string, name string, args ...string) (stdout, stderr string, err error)
	AskPass       string
	UpdatesNotify func() bool
}

type Monitor struct {
	opt Options

	mu     sync.Mutex
	hosts  []*entry
	legacy []Host
	outbox chan func()

	clientsMu sync.Mutex
	clients   map[string]*http.Client

	started time.Time

	unsaved bool
}

type entry struct {
	host           Host
	status         string
	fails          int
	lastSeen       time.Time
	err            string
	readings       *agent.Readings
	update         AgentUpdate
	updateTried    time.Time
	updating       bool
	history        []Point
	over           map[string]int
	problems       map[string]string
	updates        *agent.UpdatesView
	updatesErr     string
	updatesAt      time.Time
	updatesPolling bool
	stale          int
	recovery       Recovery
	recovering     bool
	recoverNext    time.Time
	restartSeen    float64
}

const History = 360

const offlineAfter = 3

func New(opt Options) *Monitor {
	opt.Interval = cmp.Or(opt.Interval, 10*time.Second)
	if opt.HTTP == nil {
		opt.HTTP = &http.Client{Timeout: 5 * time.Second}
	}
	plain := *opt.HTTP
	plain.CheckRedirect = noRedirects
	opt.HTTP = &plain
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Limits == nil {
		opt.Limits = func() Limits { return Limits{Temp: 80, Memory: 90, Disk: 90} }
	}
	m := &Monitor{opt: opt, outbox: make(chan func(), 256), clients: map[string]*http.Client{}, started: opt.Now()}
	go func() {
		for send := range m.outbox {
			send()
		}
	}()
	var saved []Host
	if raw := opt.Store.Meta(hostsKey); raw != "" {
		if err := json.Unmarshal([]byte(raw), &saved); err != nil {
			log.Warn("Saved servers unreadable", "err", err)
		}
	}
	for _, h := range saved {
		if h.isCheck() {
			m.legacy = append(m.legacy, h)
			continue
		}
		h.Kind = cmp.Or(h.Kind, KindAgent)
		m.hosts = append(m.hosts, newEntry(h))
	}
	return m
}

func (m *Monitor) MoveLegacyChecks(checks *services.Monitor) {
	m.mu.Lock()
	legacy := slices.Clone(m.legacy)
	m.mu.Unlock()
	for _, h := range legacy {
		name := h.Name
		for i := 2; slices.ContainsFunc(checks.Specs(), func(s services.Spec) bool { return s.Name == name }); i++ {
			name = fmt.Sprintf("%s %d", h.Name, i)
		}
		raw := map[string]any{"name": name, "type": h.Check.Type, "target": h.Check.Target, "verify_tls": !h.Check.SelfSigned}
		if h.Check.Type == "http" {
			raw["expected_status"] = []int{200, 401, 403, 404}
		}
		data, _ := json.Marshal(raw)
		spec, err := services.ParseSpec(data)
		if err != nil {
			log.Warn("Could not move a server watched with no agent", "name", h.Name, "err", err)
			continue
		}
		if err := m.opt.Store.RecordSamples(spec.Name, m.opt.Store.SampleBuckets(h.ID, 0, 60)); err != nil {
			log.Warn("Could not copy a server's history to its check", "name", h.Name, "err", err)
		}
		if err := checks.Save("", spec); err != nil {
			log.Warn("Could not move a server watched with no agent", "name", h.Name, "err", err)
			continue
		}
		m.mu.Lock()
		m.legacy = slices.DeleteFunc(m.legacy, func(l Host) bool { return l.ID == h.ID })
		err = m.saveLocked()
		m.mu.Unlock()
		m.opt.Analytics.Forget(h.ID)
		m.opt.Store.DeleteSamples(h.ID)
		if err != nil {
			log.Warn("Moved server still listed", "name", h.Name, "err", err)
		}
		log.Info("Server watched with no agent is now an uptime check", "name", spec.Name, "type", spec.Type, "target", spec.Target)
	}
}

func newEntry(h Host) *entry {
	e := &entry{host: h, status: "waiting", over: map[string]int{}, problems: map[string]string{}}
	for _, k := range h.Alerts {
		e.problems[k] = ""
	}
	return e
}

func (m *Monitor) List(points int) []State {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]State, 0, len(m.hosts))
	for _, e := range m.hosts {
		out = append(out, e.state(points))
	}
	return out
}

func (m *Monitor) Get(id string) (State, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.find(id); e != nil {
		return e.state(History), true
	}
	return State{}, false
}

func (e *entry) state(points int) State {
	s := State{ID: e.host.ID, Name: e.host.Name, Address: e.host.Address, Added: e.host.Added, Kind: e.host.Kind, SSH: e.host.SSH, SSHCommand: SSHCommand(e.host), SSHCheck: e.host.SSHCheck, Status: e.status, Error: e.err,
		Readings: e.readings, History: slices.Clone(e.history[max(0, len(e.history)-points):]), Problems: []string{}}
	if s.History == nil {
		s.History = []Point{}
	}
	if e.update.State != "" {
		u := e.update
		s.Update = &u
	}
	if e.recovery.State != "" {
		r := e.recovery
		r.Log = slices.Clone(r.Log)
		s.Recovery = &r
	}
	if !e.lastSeen.IsZero() {
		s.LastSeen = float64(e.lastSeen.Unix())
	}
	keys := make([]string, 0, len(e.problems))
	for k := range e.problems {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if w := e.problems[k]; w != "" {
			s.Problems = append(s.Problems, w)
		}
	}
	return s
}

func (e *entry) addPoint(p Point) {
	e.history = append(e.history, p)
	if len(e.history) > History {
		e.history = slices.Delete(e.history, 0, len(e.history)-History)
	}
}

func (m *Monitor) find(id string) *entry {
	for _, e := range m.hosts {
		if e.host.ID == id {
			return e
		}
	}
	return nil
}

var (
	ErrNotFound   = errors.New("no such server")
	ErrExists     = errors.New("that server is already added")
	ErrPlainToken = errors.New("this agent's token has crossed the network unencrypted, and over HTTPS the token is also its key: reinstall the agent with a new token and give that token here")
)

func (m *Monitor) Add(ctx context.Context, name, address, token string) (State, error) {
	address, err := NormalizeAddress(address)
	if err != nil {
		return State{}, err
	}
	name = strings.TrimSpace(name)
	token = strings.TrimSpace(token)
	if token == "" {
		return State{}, errors.New("enter the token the agent was installed with")
	}
	m.mu.Lock()
	for _, e := range m.hosts {
		if e.host.Address == address {
			m.mu.Unlock()
			return State{}, ErrExists
		}
	}
	m.mu.Unlock()
	r, err := m.fetch(ctx, address, token)
	if err != nil {
		m.forgetUnusedClient(token)
		return State{}, err
	}
	h := Host{ID: newID(), Name: cmp.Or(name, r.System.Hostname, address), Kind: KindAgent, Address: address, Token: token, Added: float64(m.opt.Now().Unix())}
	if err := validName(h.Name); err != nil {
		m.forgetUnusedClient(token)
		return State{}, err
	}
	e := newEntry(h)
	m.mu.Lock()
	m.hosts = append(m.hosts, e)
	m.recordLocked(e, r, nil)
	err = m.saveLocked()
	st := e.state(History)
	m.mu.Unlock()
	if err != nil {
		return State{}, err
	}
	log.Info("Server added", "name", h.Name, "address", address)
	return st, nil
}

func (m *Monitor) Update(ctx context.Context, id, name, address, token string) (State, error) {
	address, err := NormalizeAddress(address)
	if err != nil {
		return State{}, err
	}
	name, token = strings.TrimSpace(name), strings.TrimSpace(token)
	if err := validName(name); err != nil {
		return State{}, err
	}
	m.mu.Lock()
	e := m.find(id)
	if e == nil {
		m.mu.Unlock()
		return State{}, ErrNotFound
	}
	if e.host.isSSHOnly() {
		m.mu.Unlock()
		return State{}, errors.New("this server has no agent; change its address under SSH")
	}
	for _, o := range m.hosts {
		if o != e && o.host.Address == address {
			m.mu.Unlock()
			return State{}, ErrExists
		}
	}
	token = cmp.Or(token, e.host.Token)
	if strings.HasPrefix(e.host.Address, "http://") && strings.HasPrefix(address, "https://") && token == e.host.Token {
		m.mu.Unlock()
		return State{}, ErrPlainToken
	}
	moved := address != e.host.Address || token != e.host.Token
	m.mu.Unlock()
	var r *agent.Readings
	if moved {
		if r, err = m.fetch(ctx, address, token); err != nil {
			m.forgetUnusedClient(token)
			return State{}, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.find(id) != e {
		m.forgetUnusedClientLocked(token)
		return State{}, ErrNotFound
	}
	if token != e.host.Token {
		m.forgetClient(e.host.Token)
	}
	if e.host.SSH != nil && e.host.SSH.Host == "" && address != e.host.Address {
		e.host.SSHCheck = nil
	}
	e.host.Name, e.host.Address, e.host.Token = name, address, token
	if r != nil {
		m.recordLocked(e, r, nil)
	}
	if err := m.saveLocked(); err != nil {
		return State{}, err
	}
	return e.state(History), nil
}

func (m *Monitor) Remove(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.hosts, func(e *entry) bool { return e.host.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	log.Info("Server removed", "name", m.hosts[i].host.Name)
	m.forgetClient(m.hosts[i].host.Token)
	m.opt.Analytics.Forget(m.hosts[i].host.ID)
	m.hosts = slices.Delete(m.hosts, i, i+1)
	return m.saveLocked()
}

func (m *Monitor) saveLocked() error {
	m.unsaved = false
	hosts := make([]Host, 0, len(m.hosts))
	for _, e := range m.hosts {
		h := e.host
		h.Alerts = nil
		for k := range e.problems {
			h.Alerts = append(h.Alerts, k)
		}
		slices.Sort(h.Alerts)
		hosts = append(hosts, h)
	}
	hosts = append(hosts, m.legacy...)
	raw, _ := json.Marshal(hosts)
	return m.opt.Store.SetMeta(hostsKey, string(raw))
}

func validName(name string) error {
	if name == "" || len(name) > 64 || strings.ContainsAny(name, "\n\r\t") {
		return errors.New("give the server a name of up to 64 characters")
	}
	return nil
}

func newID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func NewToken() string {
	b := make([]byte, 24)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func NormalizeAddress(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("enter the server's address, e.g. 192.168.0.20")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" {
		return "", fmt.Errorf("%q is not a server address; enter a host name or IP, with :port if the agent uses another", strings.TrimSpace(s))
	}
	port := u.Port()
	if port == "" {
		port = strconv.Itoa(agent.DefaultPort)
	} else if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		return "", fmt.Errorf("%s is not a port", port)
	}
	return u.Scheme + "://" + net.JoinHostPort(u.Hostname(), port), nil
}

func (m *Monitor) Run(ctx context.Context) {
	updatesDone := make(chan struct{})
	go func() {
		defer close(updatesDone)
		m.updatesLoop(ctx)
	}()
	defer func() { <-updatesDone }()
	t := time.NewTicker(m.opt.Interval)
	defer t.Stop()
	m.PollAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.PollAll(ctx)
		}
	}
}

func (m *Monitor) PollAll(ctx context.Context) {
	m.mu.Lock()
	hosts := slices.Clone(m.hosts)
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, e := range hosts {
		m.mu.Lock()
		h := e.host
		m.mu.Unlock()
		wg.Go(func() {
			if h.isSSHOnly() {
				m.pollSSH(ctx, e, h)
				return
			}
			r, err := m.fetch(ctx, h.Address, h.Token)
			if ctx.Err() != nil {
				return
			}
			m.record(e, r, err)
		})
	}
	wg.Wait()
}

func (m *Monitor) fetch(ctx context.Context, address, token string) (*agent.Readings, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+agent.Path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := m.client(address, token).Do(req)
	if err != nil {
		switch msg := err.Error(); {
		case errors.Is(err, agent.ErrWrongKey):
			return nil, fmt.Errorf("%s answered over HTTPS, but %v: is something else on that port?", address, agent.ErrWrongKey)
		case strings.Contains(msg, "HTTP response to HTTPS client"):
			return nil, fmt.Errorf("the agent at %s serves plain HTTP: use http:// in its address", strings.TrimPrefix(address, "https://"))
		}
		return nil, fmt.Errorf("no answer from %s: %s", address, plainError(err))
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusBadRequest && strings.HasPrefix(address, "http://"):
		return nil, fmt.Errorf("the agent at %s serves HTTPS: use https:// in its address", strings.TrimPrefix(address, "http://"))
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, errors.New("the agent turned the token down; it must match the one it was installed with")
	case resp.StatusCode == http.StatusServiceUnavailable:
		return nil, errors.New("the agent is still taking its first reading; try again in a few seconds")
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%s answered HTTP %d; is that the agent's port?", address, resp.StatusCode)
	}
	var r agent.Readings
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&r); err != nil {
		return nil, fmt.Errorf("%s did not answer like an agent: %v", address, err)
	}
	r.Disks, r.Drives, r.Locks = firstFew(r.Disks), firstFew(r.Drives), firstFew(r.Locks)
	if r.Version > agent.Version {
		return nil, fmt.Errorf("the agent (%s) is newer than this dashboard; update the dashboard", r.Agent)
	}
	return &r, nil
}

const maxListed = 256

func firstFew[T any](l []T) []T { return l[:min(len(l), maxListed)] }

func (m *Monitor) client(address, token string) *http.Client {
	if !strings.HasPrefix(address, "https://") {
		return m.opt.HTTP
	}
	m.clientsMu.Lock()
	defer m.clientsMu.Unlock()
	if c := m.clients[token]; c != nil {
		return c
	}
	c := &http.Client{Timeout: m.opt.HTTP.Timeout, CheckRedirect: noRedirects, Transport: &http.Transport{TLSClientConfig: agent.ClientTLS(token), MaxIdleConnsPerHost: 1, IdleConnTimeout: time.Minute}}
	m.clients[token] = c
	return c
}

func noRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (m *Monitor) forgetClient(token string) {
	m.clientsMu.Lock()
	defer m.clientsMu.Unlock()
	if c := m.clients[token]; c != nil {
		c.CloseIdleConnections()
		delete(m.clients, token)
	}
}

func (m *Monitor) forgetUnusedClient(token string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.forgetUnusedClientLocked(token)
}

func (m *Monitor) forgetUnusedClientLocked(token string) {
	if !slices.ContainsFunc(m.hosts, func(e *entry) bool { return e.host.Token == token }) {
		m.forgetClient(token)
	}
}

func plainError(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "connection refused"):
		return "connection refused (is the agent running, on that port?)"
	case strings.Contains(msg, "Client.Timeout") || strings.Contains(msg, "i/o timeout") || errors.Is(err, context.DeadlineExceeded):
		return "timed out (a firewall is blocking the port: on the server, or on a cloud server in the provider's firewall too)"
	case strings.Contains(msg, "no such host"):
		return "no such host"
	}
	return msg
}

func (m *Monitor) record(e *entry, r *agent.Readings, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recordLocked(e, r, err)
}

func (m *Monitor) recordLocked(e *entry, r *agent.Readings, err error) {
	if !slices.Contains(m.hosts, e) {
		return
	}
	defer func() {
		if m.unsaved {
			m.saveLocked()
		}
	}()
	now := m.opt.Now()
	if err == nil && e.readings != nil && r.Time <= e.readings.Time && r.Started == e.readings.Started {
		e.stale++
		if e.stale >= offlineAfter {
			err = fmt.Errorf("the agent answers, but its readings have not changed for %s: its sampling is stuck", (time.Duration(e.stale) * m.opt.Interval).Round(time.Second))
			r = nil
			e.fails = max(e.fails, offlineAfter-1)
		}
	} else if err == nil {
		e.stale = 0
	}
	m.opt.Analytics.Add(e.host.ID, agentReading(r, err))
	if err != nil {
		e.fails++
		e.err = err.Error()
		if e.fails >= offlineAfter {
			if e.status == "online" {
				e.addPoint(Point{T: float64(now.UnixMilli()) / 1000})
			}
			e.status = "offline"
			m.raise(e, "offline", discord.Critical, "Server offline: "+e.host.Name,
				fmt.Sprintf("%s has not answered for %s: %s", e.host.Name, (time.Duration(e.fails)*m.opt.Interval).Round(time.Second), e.err),
				"Offline: "+e.err)
			m.considerRecoverLocked(e)
		}
		return
	}
	e.fails, e.err, e.status, e.lastSeen, e.readings = 0, "", "online", now, r
	m.clear(e, "offline", "Server back online: "+e.host.Name, e.host.Name+" is answering again."+m.backOnlineLocked(e))
	m.restartedLocked(e, r)
	m.considerUpdateLocked(e, r)
	m.attackLocked(e, r.Attacks)
	m.locksLocked(e, r.Locks)
	e.addPoint(Point{T: r.Time, CPU: &r.CPU.Percent, Mem: &r.Memory.Percent, Temp: r.Temperature})

	lim := m.opt.Limits()
	if t := r.Temperature; t != nil && lim.Temp > 0 {
		m.threshold(e, "temp", *t, lim.Temp, 5, 2, discord.Warning,
			fmt.Sprintf("%s: CPU at %.0f°C", e.host.Name, *t), fmt.Sprintf("The CPU is at %.0f°C, over the %.0f°C limit.", *t, lim.Temp),
			fmt.Sprintf("CPU at %.0f°C", *t),
			fmt.Sprintf("%s: CPU temperature back to %.0f°C", e.host.Name, *t))
	}
	if lim.Memory > 0 {
		mem := r.Memory.Percent
		m.threshold(e, "memory", mem, lim.Memory, 5, 3, discord.Warning,
			fmt.Sprintf("%s: memory at %.0f%%", e.host.Name, mem), fmt.Sprintf("Memory use is %.0f%%, over the %.0f%% limit.", mem, lim.Memory),
			fmt.Sprintf("Memory at %.0f%%", mem),
			fmt.Sprintf("%s: memory back to %.0f%%", e.host.Name, mem))
	}
	seen := map[string]bool{}
	if lim.Disk > 0 {
		for _, d := range r.Disks {
			key := "disk:" + d.Mountpoint
			seen[key] = true
			m.threshold(e, key, d.Percent, lim.Disk, 2, 1, discord.Warning,
				fmt.Sprintf("%s: %s is %.0f%% full", e.host.Name, d.Mountpoint, d.Percent),
				fmt.Sprintf("%s on %s is %.0f%% full, over the %.0f%% limit.", d.Mountpoint, e.host.Name, d.Percent, lim.Disk),
				fmt.Sprintf("%s %.0f%% full", d.Mountpoint, d.Percent),
				fmt.Sprintf("%s: %s back to %.0f%% full", e.host.Name, d.Mountpoint, d.Percent))
		}
	}
	for _, d := range r.Drives {
		key := "drive:" + d.Device
		seen[key] = true
		name := cmp.Or(d.Model, d.Device)
		gone := "drive-gone:" + d.Device
		if d.Missing != 0 {
			seen[gone] = true
			sev, also := discord.Warning, ""
			switch d.Health {
			case "failing":
				sev, also = discord.Critical, " It was already failing."
			case "warning":
				sev, also = discord.Critical, " It already needed attention."
			}
			m.raise(e, gone, sev, fmt.Sprintf("%s: drive %s disappeared", e.host.Name, d.Device),
				fmt.Sprintf("%s (%s) is no longer found by smartctl. A drive that drops off like this has often failed, or its cable came loose: check it, and back up what is on it.%s", name, d.Device, also),
				fmt.Sprintf("Drive %s disappeared", d.Device))
			continue
		}
		m.clear(e, gone, fmt.Sprintf("%s: drive %s is back", e.host.Name, d.Device), name+" is found again.")
		switch d.Health {
		case "failing", "warning":
			sev := discord.Warning
			if d.Health == "failing" {
				sev = discord.Critical
			}
			state := "needs attention"
			if d.Health == "failing" {
				state = "is failing"
			}
			why := strings.Join(d.Problems, "; ")
			m.raise(e, key, sev, fmt.Sprintf("%s: drive %s %s", e.host.Name, d.Device, state), fmt.Sprintf("%s (%s): %s", name, d.Device, cmp.Or(why, d.Health)),
				fmt.Sprintf("Drive %s %s", d.Device, state))
		case "good":
			m.clear(e, key, fmt.Sprintf("%s: drive %s is healthy again", e.host.Name, d.Device), name+" passes its checks again.")
		}
	}
	for k := range e.problems {
		drive := strings.HasPrefix(k, "drive:") || strings.HasPrefix(k, "drive-gone:")
		if (strings.HasPrefix(k, "disk:") || (drive && !r.DrivesPending)) && !seen[k] {
			delete(e.problems, k)
			m.unsaved = true
		}
	}
	for k := range e.over {
		if strings.HasPrefix(k, "disk:") && !seen[k] {
			delete(e.over, k)
		}
	}
}

func agentReading(r *agent.Readings, err error) analytics.Reading {
	if err != nil || r == nil {
		return analytics.Reading{}
	}
	x := analytics.Reading{Up: true, CPU: &r.CPU.Percent, Mem: &r.Memory.Percent, Temp: r.Temperature, Rx: &r.Network.RecvPerSec, Tx: &r.Network.SentPerSec}
	for _, d := range r.Disks {
		if x.Disk == nil || d.Percent > *x.Disk {
			v := d.Percent
			x.Disk = &v
		}
	}
	return x
}

func (m *Monitor) threshold(e *entry, key string, v, limit, margin float64, polls int, sev discord.Severity, title, desc, words, recovered string) {
	_, active := e.problems[key]
	switch {
	case v >= limit:
		e.over[key]++
		if e.over[key] >= polls {
			m.raise(e, key, sev, title, desc, words)
		}
	case v < limit-margin:
		e.over[key] = 0
		if active {
			m.clear(e, key, recovered, "")
		}
	default:
		e.over[key] = 0
		if active {
			e.problems[key] = words
		}
	}
}

func (m *Monitor) raise(e *entry, key string, sev discord.Severity, title, desc, words string) {
	_, known := e.problems[key]
	e.problems[key] = words
	if known {
		return
	}
	m.unsaved = true
	log.Warn(title, "server", e.host.Name)
	m.send(e, title, desc, sev)
}

func (m *Monitor) clear(e *entry, key, title, desc string) {
	if _, ok := e.problems[key]; !ok {
		return
	}
	delete(e.problems, key)
	e.over[key] = 0
	m.unsaved = true
	log.Info(title, "server", e.host.Name)
	m.send(e, title, cmp.Or(desc, title+"."), discord.OK)
}

func (m *Monitor) send(e *entry, title, desc string, sev discord.Severity) {
	m.sendAs(e, title, desc, sev, "Servers")
}

func (m *Monitor) sendAs(e *entry, title, desc string, sev discord.Severity, category string) {
	m.sendFields(e, title, desc, sev, category, nil)
}

func (m *Monitor) sendFields(e *entry, title, desc string, sev discord.Severity, category string, more []discord.Field) {
	if m.opt.Alerts == nil {
		return
	}
	s := discord.About(m.opt.Alerts, "host:"+e.host.ID)
	fields := append([]discord.Field{{Name: "Server", Value: e.host.Name, Inline: true}, {Name: "Address", Value: e.host.Address, Inline: true}}, more...)
	select {
	case m.outbox <- func() { s.SendEmbed(title, desc, sev, fields, category) }:
	default:
		log.Warn("Too many alerts waiting to be sent; dropped one", "title", title)
	}
}
