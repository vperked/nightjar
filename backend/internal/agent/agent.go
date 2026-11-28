package agent

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"nightjar/internal/collect"
	"nightjar/internal/ddos"
	"nightjar/internal/firewall"
	"nightjar/internal/smart"
	"nightjar/internal/sshd"
	"nightjar/internal/tailscale"
)

const Version = 1

const DefaultPort = 9101

const Path = "/v1/readings"

type Readings struct {
	Version   int     `json:"version"`
	Agent     string  `json:"agent"`
	Build     string  `json:"build,omitempty"`
	CanUpdate bool    `json:"can_update,omitempty"`
	Time      float64 `json:"time"`

	System        collect.System       `json:"system"`
	CPU           CPU                  `json:"cpu"`
	Memory        collect.Memory       `json:"memory"`
	Swap          collect.Memory       `json:"swap"`
	Temperature   *float64             `json:"temperature"`
	Fans          []collect.Fan        `json:"fans"`
	GPU           *collect.GPU         `json:"gpu"`
	Disks         []collect.Partition  `json:"disks"`
	Network       collect.Bandwidth    `json:"network"`
	DiskIO        DiskIO               `json:"disk_io"`
	Drives        []smart.Drive        `json:"drives"`
	DrivesError   string               `json:"drives_error,omitempty"`
	DrivesPending bool                 `json:"drives_pending,omitempty"`
	Attacks       *ddos.View           `json:"attacks,omitempty"`
	Locks         []firewall.LockState `json:"locks,omitempty"`

	Started   float64  `json:"started,omitempty"`
	Restarted *Restart `json:"restarted,omitempty"`
	VNC       bool     `json:"vnc,omitempty"`
	VNCPorts  []int    `json:"vnc_ports,omitempty"`
}

type CPU struct {
	Percent float64   `json:"percent"`
	Cores   []float64 `json:"cores"`
	Count   int       `json:"count"`
	Load    []float64 `json:"load"`
	FreqMHz float64   `json:"freq_mhz"`
}

type DiskIO struct {
	ReadPerSec  float64 `json:"read_per_sec"`
	WritePerSec float64 `json:"write_per_sec"`
}

type Sampler struct {
	build     string
	sensors   *collect.Sensors
	gpu       *collect.GPUReader
	bandwidth *collect.BandwidthMeter
	drives    *smart.Reader
	attacks   *ddos.Watcher
	firewall  *firewall.Manager
	port      uint16
	sshd      *sshd.Manager
	tailscale *tailscale.Manager
	updates   *Updates

	dashboards map[string]time.Time

	started     time.Time
	restarted   *Restart
	vncPorts    []int
	vncAt       time.Time
	vncSessions int

	mu                     sync.Mutex
	latest                 *Readings
	lastIO                 collect.IO
	lastAt                 time.Time
	drivesT                time.Time
	drivesBusy, drivesRead bool
}

func NewSampler(build string) *Sampler {
	return &Sampler{build: build, sensors: collect.NewSensors(), gpu: &collect.GPUReader{}, bandwidth: &collect.BandwidthMeter{}, drives: smart.NewReader(), started: time.Now()}
}

func (s *Sampler) noteDashboard(remoteAddr string) {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dashboards == nil {
		s.dashboards = map[string]time.Time{}
	}
	s.dashboards[host] = time.Now()
	for addr, at := range s.dashboards {
		if time.Since(at) > 24*time.Hour {
			delete(s.dashboards, addr)
		}
	}
}

func (s *Sampler) trusted() []string {
	s.mu.Lock()
	out := make([]string, 0, len(s.dashboards))
	for addr := range s.dashboards {
		out = append(out, addr)
	}
	s.mu.Unlock()
	return append(out, strings.FieldsFunc(os.Getenv("AGENT_TRUSTED"), func(r rune) bool { return r == ',' || r == ' ' })...)
}

const Interval = 5 * time.Second

const drivesEvery = 5 * time.Minute

func (s *Sampler) Run(ctx context.Context) {
	collect.PerCore()
	s.bandwidth.Read()
	t := time.NewTicker(Interval)
	defer t.Stop()
	s.Sample(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Sample(ctx)
		}
	}
}

func (s *Sampler) Sample(ctx context.Context) {
	now := time.Now()
	r := &Readings{Version: Version, Agent: s.build, Time: float64(now.UnixMilli()) / 1000, System: collect.SystemInfo(), Started: float64(s.started.Unix()), Restarted: s.restarted}
	if cores, err := collect.PerCore(); err == nil {
		r.CPU.Cores = cores
		for _, c := range cores {
			r.CPU.Percent += c
		}
		if len(cores) > 0 {
			r.CPU.Percent /= float64(len(cores))
		}
	}
	r.CPU.Count, r.CPU.Load, r.CPU.FreqMHz = collect.CPUCount(), collect.LoadAverage(), collect.Freq().Current
	r.Memory, _ = collect.VirtualMemory()
	r.Swap, _ = collect.Swap()
	r.Temperature = s.sensors.CPUTemperature()
	r.Fans = s.sensors.Fans()
	if s.gpu.Available() {
		r.GPU = s.gpu.Read()
	}
	r.Disks = collect.Partitions(true)
	r.Network, _ = s.bandwidth.Read()

	if io, err := collect.DiskIO(); err == nil {
		s.mu.Lock()
		if secs := now.Sub(s.lastAt).Seconds(); !s.lastAt.IsZero() && secs > 0 && io.ReadBytes >= s.lastIO.ReadBytes && io.WriteBytes >= s.lastIO.WriteBytes {
			r.DiskIO = DiskIO{float64(io.ReadBytes-s.lastIO.ReadBytes) / secs, float64(io.WriteBytes-s.lastIO.WriteBytes) / secs}
		}
		s.lastIO, s.lastAt = io, now
		s.mu.Unlock()
	}

	s.mu.Lock()
	readDrives := now.Sub(s.drivesT) >= drivesEvery && !s.drivesBusy
	if readDrives {
		s.drivesT, s.drivesBusy = now, true
	}
	r.DrivesPending = !s.drivesRead
	s.mu.Unlock()
	if readDrives {
		go func() {
			dctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			s.drives.Read(dctx, now, smart.Limits{HDD: 50, SSD: 70})
			s.mu.Lock()
			s.drivesBusy, s.drivesRead = false, true
			s.mu.Unlock()
		}()
	}
	r.Drives, r.DrivesError = s.drives.Drives()
	if s.attacks != nil {
		v := s.attacks.View()
		v.Methods = nil
		v.History = v.History[:min(5, len(v.History))]
		r.Attacks = &v
	}
	if s.firewall != nil {
		r.Locks = s.firewall.Taken()
	}
	s.mu.Lock()
	if now.Sub(s.vncAt) >= vncScanEvery {
		s.vncPorts, s.vncAt = listeningVNC("/proc"), now
	}
	r.VNCPorts = s.vncPorts
	s.mu.Unlock()
	if r.Drives == nil {
		r.Drives = []smart.Drive{}
	}
	if r.Fans == nil {
		r.Fans = []collect.Fan{}
	}
	if r.Disks == nil {
		r.Disks = []collect.Partition{}
	}

	s.mu.Lock()
	s.latest = r
	s.mu.Unlock()
}

func (s *Sampler) Latest() *Readings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latest
}

func Handler(s *Sampler, token string, self *Self, secure bool) http.Handler {
	mux := http.NewServeMux()
	authorized := func(r *http.Request) bool {
		got, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		return token != "" && subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(token)) == 1
	}
	mux.HandleFunc("POST "+UpdatePath, updateHandler(self, func() string { return s.updates.Busy() }, authorized, secure))
	firewallRoutes(mux, s, authorized, secure)
	sshdRoutes(mux, s, authorized, secure)
	tailscaleRoutes(mux, s, authorized, secure)
	updatesRoutes(mux, s, authorized, secure)
	vncRoutes(mux, s, authorized, secure)
	mux.HandleFunc("GET "+HealthPath, healthHandler(s, authorized))
	mux.HandleFunc("GET "+Path, func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		s.noteDashboard(r.RemoteAddr)
		latest := s.Latest()
		if latest == nil {
			http.Error(w, "still taking the first reading", http.StatusServiceUnavailable)
			return
		}
		copied := *latest
		copied.VNC = secure
		if self != nil {
			copied.Build, copied.CanUpdate = self.Build(), secure && self.CanUpdate()
		}
		latest = &copied
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(latest)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("nightjar agent: add this server in the dashboard under Servers\n"))
	})
	return mux
}

const MinToken = 24

var ErrShortToken = errors.New("the token must be at least 24 characters; the dashboard's Add server makes one")

func NewHTTPServer(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
}

func Serve(ctx context.Context, listen, token, build string, plain bool) error {
	if len(token) < MinToken {
		return ErrShortToken
	}
	var tlsConfig *tls.Config
	if !plain {
		var err error
		if tlsConfig, err = serverTLS(token); err != nil {
			return err
		}
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	s := NewSampler(build)
	s.restarted = lastRestart(time.Now())
	s.port = listenPort(listen)
	webLogs, _ := filepath.Glob("/var/log/nginx/*access*.log")
	s.attacks = &ddos.Watcher{WebLogs: webLogs, Defender: &ddos.Defender{On: Defending, Trusted: s.trusted}}
	attacksDone := make(chan struct{})
	go func() {
		defer close(attacksDone)
		s.attacks.Run(ctx)
	}()
	s.firewall = newFirewall(s.port)
	go s.firewall.Start(ctx)
	s.sshd = &sshd.Manager{}
	sshdDone := make(chan struct{})
	go func() {
		defer close(sshdDone)
		s.sshd.Run(ctx)
	}()
	s.tailscale = &tailscale.Manager{}
	tailscaleDone := make(chan struct{})
	go func() {
		defer close(tailscaleDone)
		s.tailscale.Run(ctx)
	}()
	s.updates = startUpdates()
	updatesDone := make(chan struct{})
	go func() {
		defer close(updatesDone)
		s.updates.Run(ctx)
	}()
	go s.Run(ctx)
	self, err := FindSelf()
	if err != nil {
		self = nil
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	if tlsConfig != nil {
		ln = tls.NewListener(ln, tlsConfig)
	}
	srv := NewHTTPServer(Handler(s, token, self, !plain))
	go newSelfCheck(listen, token, plain).Watch(ctx, HealthEvery, HealthFails, func(reason string) {
		if !underSystemd() {
			slog.Error("The agent is not healthy; restart it", "err", reason)
			return
		}
		slog.Error("The agent is not healthy; restarting", "err", reason)
		noteRestart(reason, time.Now())
		stop(errUnhealthy{reason})
		time.AfterFunc(45*time.Second, func() { os.Exit(1) })
	})
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-updatesDone
	s.updates.Manager.Wait(30 * time.Second)
	wait, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, done := range []chan struct{}{attacksDone, sshdDone, tailscaleDone} {
		select {
		case <-done:
		case <-wait.Done():
		}
	}
	if err := context.Cause(ctx); errors.As(err, new(errUnhealthy)) {
		return err
	}
	return nil
}

type errUnhealthy struct{ reason string }

func (e errUnhealthy) Error() string { return "restarting after failing its self-check: " + e.reason }
