package monitor

import (
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"nightjar/internal/alerts"
	"nightjar/internal/analytics"
	"nightjar/internal/apps"
	"nightjar/internal/cleanup"
	"nightjar/internal/collect"
	"nightjar/internal/config"
	"nightjar/internal/ddos"
	"nightjar/internal/discord"
	"nightjar/internal/docker"
	"nightjar/internal/firewall"
	"nightjar/internal/kernel"
	"nightjar/internal/logx"
	"nightjar/internal/maintenance"
	"nightjar/internal/mediacleanup"
	"nightjar/internal/metrics"
	"nightjar/internal/netload"
	"nightjar/internal/notify"
	"nightjar/internal/plex"
	"nightjar/internal/plugins"
	"nightjar/internal/qbittorrent"
	"nightjar/internal/remote"
	"nightjar/internal/repair"
	"nightjar/internal/services"
	"nightjar/internal/smart"
	"nightjar/internal/sshd"
	"nightjar/internal/storage"
	"nightjar/internal/tailscale"
	"nightjar/internal/units"
	"nightjar/internal/updates"
)

var log = logx.Component("Core")

type Context struct {
	Cfg              config.Settings
	Processes        *collect.ProcessScanner
	Sensors          *collect.Sensors
	GPU              *collect.GPUReader
	Bandwidth        *collect.BandwidthMeter
	Logs             *cleanup.LogMonitor
	Cleaner          *cleanup.Cleaner
	Kernel           *kernel.Monitor
	QBittorrent      *qbittorrent.Client
	QBittorrentBoard *qbittorrent.Board
	Services         *services.Monitor
	Plex             *plex.Monitor
	PlexLogs         *plex.LogWatcher
	Updates          *updates.Manager
	Units            *units.Monitor
	Drives           *smart.Reader
	Network          *netload.Meter
	Store            *storage.Store
	Apps             *apps.Manager
	Plugins          *plugins.Manager
	Repairs          *repair.Runner
	Maintenance      *maintenance.Manager
	MediaCleanup     *mediacleanup.Manager
	DiscordBot       *discord.Bot
	Activity         func(who, kind, target, detail string)
	Docker           *docker.Client
	Remote           *remote.Monitor
	Attacks          *ddos.Watcher
	Firewall         *firewall.Manager
	SSHD             *sshd.Manager
	Tailscale        *tailscale.Manager
	Analytics        *analytics.Recorder
	Freeze           *FreezeMonitor
	Watchdog         *Watchdog

	Webhook            discord.Sender
	DiskWebhook        discord.Sender
	CrashWebhook       discord.Sender
	QBittorrentWebhook discord.Sender
	PlexWebhook        discord.Sender
	Channels           []notify.Channel
	Notifications      *notify.Hub

	Metrics *metrics.Collector
	Gates   *alerts.Gates

	ErrorLogFile      string
	errorMu           sync.Mutex
	lastErrorWebhook  time.Time
	errorWebhookCycle time.Duration

	snapMu  sync.RWMutex
	latest  *Snapshot
	samples []Sample

	cfgMu   sync.RWMutex
	pending *config.Settings

	cleaning   atomic.Bool
	loopThread atomic.Int64
}

func (c *Context) Config() config.Settings {
	c.cfgMu.RLock()
	defer c.cfgMu.RUnlock()
	if c.pending != nil {
		return *c.pending
	}
	return c.Cfg
}

func (c *Context) Reconfigure(s config.Settings) {
	c.cfgMu.Lock()
	defer c.cfgMu.Unlock()
	c.pending = &s
}

func (c *Context) applyPending() bool {
	c.cfgMu.Lock()
	defer c.cfgMu.Unlock()
	if c.pending == nil {
		return false
	}
	c.Cfg, c.pending = *c.pending, nil
	logx.SetLevel(c.Cfg.LogLevel)
	if c.Gates != nil {
		c.Gates.SetRecovery(GateRecovery(c.Cfg))
	}
	return true
}

func GateRecovery(cfg config.Settings) float64 {
	return max(cfg.AlertRecoverySeconds, 3*cfg.CheckInterval)
}

type Sample struct {
	TS     float64  `json:"ts"`
	CPU    float64  `json:"cpu"`
	Memory float64  `json:"memory"`
	Disk   float64  `json:"disk"`
	RxBps  *float64 `json:"rx_bps"`
	TxBps  *float64 `json:"tx_bps"`
}

const maxSamples = 360

func (c *Context) History() []Sample {
	c.snapMu.RLock()
	defer c.snapMu.RUnlock()
	return append([]Sample(nil), c.samples...)
}

func (c *Context) Heartbeat() {
	if c.Watchdog != nil {
		c.Watchdog.Heartbeat()
	}
	if c.Freeze != nil {
		c.Freeze.Heartbeat()
	}
}

func (c *Context) LoopWaiting() {
	if t := c.loopThread.Load(); t != 0 && int64(unix.Gettid()) == t {
		c.Heartbeat()
	}
}

func (c *Context) claimThread() (release func()) {
	runtime.LockOSThread()
	c.loopThread.Store(int64(unix.Gettid()))
	return func() {
		c.loopThread.Store(0)
		runtime.UnlockOSThread()
	}
}

func (c *Context) Latest() *Snapshot {
	c.snapMu.RLock()
	defer c.snapMu.RUnlock()
	return c.latest
}

func (c *Context) setLatest(s *Snapshot) {
	sample := Sample{TS: s.Now, CPU: s.CPUPercent, Memory: s.Memory.Percent, Disk: s.DiskPercent}
	if s.Bandwidth != nil {
		rx, tx := s.Bandwidth.RecvPerSec, s.Bandwidth.SentPerSec
		sample.RxBps, sample.TxBps = &rx, &tx
	}
	c.snapMu.Lock()
	defer c.snapMu.Unlock()
	c.latest = s
	c.samples = append(c.samples, sample)
	if len(c.samples) > maxSamples {
		c.samples = c.samples[len(c.samples)-maxSamples:]
	}
}

func (c *Context) ReportError(err error, where string) {
	stack := string(debug.Stack())
	entry := fmt.Sprintf("[%s] %T: %v\nContext: %s\nTraceback:\n%s\n%s\n",
		time.Now().Format("2006-01-02 15:04:05"), err, err, where, stack, "================================================================================")
	c.errorMu.Lock()
	defer c.errorMu.Unlock()
	if c.ErrorLogFile != "" {
		if f, ferr := os.OpenFile(c.ErrorLogFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640); ferr == nil {
			f.WriteString(entry)
			f.Close()
		}
	}
	target := c.CrashWebhook
	if target == nil {
		target = c.Webhook
	}
	cooldown := c.errorWebhookCycle
	if cooldown == 0 {
		cooldown = 5 * time.Minute
	}
	if target == nil || time.Since(c.lastErrorWebhook) < cooldown {
		return
	}
	if len(stack) > 1000 {
		stack = stack[:1000] + "... (truncated)"
	}
	fields := []discord.Field{
		{Name: "Where", Value: discord.Truncate(where, 500), Inline: true},
		{Name: "Kind", Value: fmt.Sprintf("`%T`", err), Inline: true},
		{Name: "Stack", Value: "```\n" + stack + "\n```"},
	}
	if target.SendEmbed("Nightjar hit an error", discord.Truncate(err.Error(), 500), discord.Critical, fields, "Error Alert") {
		c.lastErrorWebhook = time.Now()
	}
}

type Snapshot struct {
	Time         time.Time
	Now          float64
	CPUPercent   float64
	PerCore      []float64
	Memory       collect.Memory
	Swap         collect.Memory
	GPU          *collect.GPU
	Partitions   []collect.Partition
	TotalDisk    collect.DiskTotal
	DiskPercent  float64
	CPUTemp      *float64
	Bandwidth    *collect.Bandwidth
	NetworkMBps  *float64
	DiskIO       *collect.IO
	NetworkIO    *collect.IO
	TopCPU       []collect.Process
	TopMemory    []collect.Process
	ProcessTotal int
}

type handler struct {
	ctx *Context
	log *slog.Logger
}

func newHandler(ctx *Context, component string) handler {
	return handler{ctx: ctx, log: logx.Component(component)}
}

func (h handler) raiseAlert(key string, now float64, message string, webhook discord.Sender, send func() bool, alertType string, recordResult bool) bool {
	return h.raiseAlertEvery(key, now, 0, message, webhook, send, alertType, recordResult)
}

func (h handler) raiseAlertEvery(key string, now, interval float64, message string, webhook discord.Sender, send func() bool, alertType string, recordResult bool) bool {
	gate := h.ctx.Gates.GetEvery(key, now, interval)
	if !gate.Allow(now) {
		h.log.Debug(fmt.Sprintf("%s cooldown: %.0fs", key, gate.SecondsUntilNext(now)))
		return false
	}
	if webhook != nil {
		h.log.Warn("[ALERT] " + message)
		if alertType != "" {
			h.ctx.Metrics.RecordAlert(alertType)
		}
		ok := send()
		if recordResult {
			h.ctx.Metrics.RecordWebhookResult(ok)
		}
		if ok {
			h.log.Info("    Discord alert sent")
		} else {
			h.log.Warn("    Discord alert failed")
		}
	} else {
		h.log.Warn(message)
	}
	return true
}

const beatEvery = 5 * time.Second

func withTimeout[T any](c *Context, timeout time.Duration, def T, name string, fn func() T) T {
	ch := make(chan T, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				log.Error("panic in "+name, "panic", p)
				ch <- def
			}
		}()
		ch <- fn()
	}()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	beat := time.NewTicker(beatEvery)
	defer beat.Stop()
	for {
		select {
		case v := <-ch:
			return v
		case <-beat.C:
			if c != nil {
				c.Heartbeat()
			}
		case <-deadline.C:
			log.Warn(fmt.Sprintf("%s timed out after %s", name, timeout))
			return def
		}
	}
}

func cleanupStep[T any](h handler, timeout time.Duration, def T, name string, fn func() T) (v T, ran bool) {
	if !h.ctx.cleaning.CompareAndSwap(false, true) {
		h.log.Debug(fmt.Sprintf("Skipping %s: an earlier cleanup is still running", name))
		return def, false
	}
	return withTimeout(h.ctx, timeout, def, name, func() T {
		defer h.ctx.cleaning.Store(false)
		return fn()
	}), true
}

func field(name, value string, inline bool) discord.Field {
	return discord.Field{Name: name, Value: value, Inline: inline}
}

func (c *Context) send(webhook discord.Sender, sev discord.Severity, title, desc string, fields []discord.Field, footer string) bool {
	if webhook == nil {
		return false
	}
	return webhook.SendEmbed(title, desc, sev, fields, footer)
}

func UpdateWindow(cfg config.Settings) updates.Window {
	return updates.Window{Start: cfg.UpdatesWindowStart, End: cfg.UpdatesWindowEnd}
}

func (c *Context) AlertDestinations() string {
	if c.Notifications != nil {
		if ch := c.Notifications.Channels(); len(ch) > 0 {
			return strings.Join(ch, ", ")
		}
	}
	return "the dashboard's notifications (no alert channels set up)"
}
