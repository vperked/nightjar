package collect

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"

	"nightjar/internal/logx"
)

var diskLog = logx.Component("Disk")

type CPUFreq struct {
	Current float64 `json:"current"`
	Min     float64 `json:"min"`
	Max     float64 `json:"max"`
}

func PerCore() ([]float64, error) {
	return cpu.Percent(0, true)
}

func Freq() CPUFreq {
	var f CPUFreq
	f.Current = khzFile("/sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq")
	f.Max = khzFile("/sys/devices/system/cpu/cpu0/cpufreq/cpuinfo_max_freq")
	f.Min = khzFile("/sys/devices/system/cpu/cpu0/cpufreq/cpuinfo_min_freq")
	if f.Max == 0 {
		if infos, err := cpu.Info(); err == nil && len(infos) > 0 {
			f.Max = infos[0].Mhz
		}
	}
	if f.Current == 0 {
		f.Current = f.Max
	}
	return f
}

func khzFile(path string) float64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var khz float64
	if _, err := fmt.Sscan(strings.TrimSpace(string(data)), &khz); err != nil {
		return 0
	}
	return khz / 1000
}

func LoadAverage() []float64 {
	avg, err := load.Avg()
	if err != nil {
		return nil
	}
	return []float64{avg.Load1, avg.Load5, avg.Load15}
}

func CPUCount() int {
	if n, err := cpu.Counts(true); err == nil && n > 0 {
		return n
	}
	return max(1, runtime.NumCPU())
}

type Memory struct {
	Total     uint64  `json:"total"`
	Used      uint64  `json:"used"`
	Free      uint64  `json:"free"`
	Available uint64  `json:"available"`
	Percent   float64 `json:"percent"`
}

func VirtualMemory() (Memory, error) {
	v, err := mem.VirtualMemory()
	if err != nil {
		return Memory{}, err
	}
	return Memory{Total: v.Total, Used: v.Used, Free: v.Free, Available: v.Available, Percent: v.UsedPercent}, nil
}

func Swap() (Memory, error) {
	s, err := mem.SwapMemory()
	if err != nil {
		return Memory{}, err
	}
	return Memory{Total: s.Total, Used: s.Used, Free: s.Free, Percent: s.UsedPercent}, nil
}

type Partition struct {
	Device     string  `json:"device"`
	Mountpoint string  `json:"mountpoint"`
	Fstype     string  `json:"fstype"`
	Opts       string  `json:"opts"`
	Total      uint64  `json:"total"`
	Used       uint64  `json:"used"`
	Free       uint64  `json:"free"`
	Percent    float64 `json:"percent"`
	IsNVMe     bool    `json:"is_nvme"`
}

var excludedFstypes = map[string]bool{
	"squashfs": true, "tmpfs": true, "devtmpfs": true, "proc": true, "sysfs": true, "devpts": true,
	"cgroup": true, "cgroup2": true, "pstore": true, "bpf": true, "tracefs": true, "debugfs": true,
	"securityfs": true, "configfs": true, "fusectl": true, "hugetlbfs": true, "mqueue": true,
	"overlay": true, "rpc_pipefs": true, "systemd-1": true,
}

func (p Partition) ShouldMonitor() bool {
	opts := strings.Split(strings.ToLower(p.Opts), ",")
	readOnly := false
	for _, o := range opts {
		if o == "ro" {
			readOnly = true
		}
		if o == "rw" {
			readOnly = false
			break
		}
	}
	switch {
	case strings.Contains(strings.ToLower(p.Mountpoint), "/snap/"),
		strings.Contains(strings.ToLower(p.Device), "loop"),
		readOnly,
		excludedFstypes[strings.ToLower(p.Fstype)]:
		return false
	}
	return !(p.Total > 0 && p.Total < 100*1024*1024)
}

func filesystemKey(p disk.PartitionStat) string {
	if strings.HasPrefix(p.Device, "/dev/") {
		return p.Device
	}
	return p.Mountpoint
}

func Partitions(onlyMonitorable bool) []Partition {
	parts, err := disk.Partitions(false)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []Partition
	for _, p := range parts {
		key := filesystemKey(p)
		if seen[key] || seen[p.Mountpoint] {
			continue
		}
		usage, err := usageOf(p.Mountpoint)
		if err != nil {
			continue
		}
		part := Partition{
			Device: p.Device, Mountpoint: p.Mountpoint, Fstype: p.Fstype, Opts: strings.Join(p.Opts, ","),
			Total: usage.Total, Used: usage.Used, Free: usage.Free, Percent: usage.UsedPercent,
			IsNVMe: runtime.GOOS == "linux" && strings.Contains(strings.ToLower(p.Device), "nvme"),
		}
		if onlyMonitorable && !part.ShouldMonitor() {
			continue
		}
		seen[key], seen[p.Mountpoint] = true, true
		out = append(out, part)
	}
	return out
}

const usageTimeout = 5 * time.Second

var (
	stuckMu sync.Mutex
	stuck   = map[string]bool{}

	errStuck = errors.New("the filesystem did not answer")
)

func usageOf(mount string) (*disk.UsageStat, error) {
	stuckMu.Lock()
	if stuck[mount] {
		stuckMu.Unlock()
		return nil, errStuck
	}
	stuckMu.Unlock()
	type result struct {
		usage *disk.UsageStat
		err   error
	}
	ch := make(chan result, 1)
	done := false
	go func() {
		u, err := disk.Usage(mount)
		stuckMu.Lock()
		done = true
		if stuck[mount] {
			delete(stuck, mount)
			diskLog.Info("A filesystem answers again", "mount", mount)
		}
		stuckMu.Unlock()
		ch <- result{u, err}
	}()
	select {
	case r := <-ch:
		return r.usage, r.err
	case <-time.After(usageTimeout):
		stuckMu.Lock()
		if !done {
			stuck[mount] = true
			diskLog.Warn("A filesystem did not say how full it is; leaving it out until it does", "mount", mount)
		}
		stuckMu.Unlock()
		return nil, errStuck
	}
}

type DiskTotal struct {
	Total      uint64  `json:"total"`
	Used       uint64  `json:"used"`
	Free       uint64  `json:"free"`
	Percent    float64 `json:"percent"`
	Partitions int     `json:"partitions"`
}

func TotalDisk(parts []Partition) DiskTotal {
	t := DiskTotal{Partitions: len(parts)}
	for _, p := range parts {
		t.Total += p.Total
		t.Used += p.Used
		t.Free += p.Free
	}
	if t.Total > 0 {
		t.Percent = float64(t.Used) / float64(t.Total) * 100
	}
	return t
}

func DiskUsage(path string) (Partition, error) {
	u, err := disk.Usage(path)
	if err != nil {
		return Partition{}, err
	}
	return Partition{Mountpoint: path, Total: u.Total, Used: u.Used, Free: u.Free, Percent: u.UsedPercent}, nil
}

type IO struct {
	ReadBytes  uint64 `json:"read_bytes"`
	WriteBytes uint64 `json:"write_bytes"`
	BytesSent  uint64 `json:"bytes_sent"`
	BytesRecv  uint64 `json:"bytes_recv"`
}

func physicalDisk(name string) bool {
	_, err := os.Stat(filepath.Join("/sys/block", strings.ReplaceAll(name, "/", "!"), "device"))
	return err == nil
}

func DiskIO() (IO, error) {
	counters, err := diskCounters()
	if err != nil {
		return IO{}, err
	}
	var all, physical IO
	found := false
	for name, c := range counters {
		all.ReadBytes += c.ReadBytes
		all.WriteBytes += c.WriteBytes
		if physicalDisk(name) {
			found = true
			physical.ReadBytes += c.ReadBytes
			physical.WriteBytes += c.WriteBytes
		}
	}
	if found {
		return physical, nil
	}
	return all, nil
}

func diskCounters() (map[string]IO, error) {
	out := map[string]IO{}
	if runtime.GOOS != "linux" {
		counters, err := disk.IOCounters()
		for name, c := range counters {
			out[name] = IO{ReadBytes: c.ReadBytes, WriteBytes: c.WriteBytes}
		}
		return out, err
	}
	data, err := os.ReadFile(procRoot + "/diskstats")
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) < 14 {
			continue
		}
		var v [11]uint64
		busy := false
		for i := range v {
			if v[i], err = strconv.ParseUint(f[3+i], 10, 64); err != nil {
				return out, err
			}
			busy = busy || v[i] != 0
		}
		if busy {
			out[f[2]] = IO{ReadBytes: v[2] * 512, WriteBytes: v[6] * 512}
		}
	}
	return out, nil
}

func physicalInterface(name string) bool {
	_, err := os.Stat(filepath.Join("/sys/class/net", name, "device"))
	return err == nil
}

func defaultRouteInterface() string {
	data, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n")[1:] {
		if f := strings.Fields(line); len(f) > 2 && f[1] == "00000000" {
			return f[0]
		}
	}
	return ""
}

func NetworkIO() (IO, error) {
	counters, err := net.IOCounters(true)
	if err != nil || len(counters) == 0 {
		return IO{}, err
	}
	var physical, uplink, rest IO
	foundPhysical, foundUplink := false, false
	def := defaultRouteInterface()
	add := func(io *IO, c net.IOCountersStat) {
		io.BytesSent += c.BytesSent
		io.BytesRecv += c.BytesRecv
	}
	for _, c := range counters {
		switch {
		case c.Name == "lo":
			continue
		case physicalInterface(c.Name):
			foundPhysical = true
			add(&physical, c)
		case c.Name == def:
			foundUplink = true
			add(&uplink, c)
		}
		add(&rest, c)
	}
	switch {
	case foundPhysical:
		return physical, nil
	case foundUplink:
		return uplink, nil
	}
	return rest, nil
}

type Bandwidth struct {
	SentPerSec float64 `json:"bytes_sent_per_sec"`
	RecvPerSec float64 `json:"bytes_recv_per_sec"`
}

type BandwidthMeter struct {
	mu   sync.Mutex
	last IO
	at   time.Time
	rate Bandwidth
}

func (m *BandwidthMeter) Read() (Bandwidth, bool) {
	io, err := NetworkIO()
	if err != nil {
		return Bandwidth{}, false
	}
	return m.Add(io)
}

func (m *BandwidthMeter) Add(io IO) (Bandwidth, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if m.at.IsZero() {
		m.last, m.at = io, now
		return Bandwidth{}, false
	}
	elapsed := now.Sub(m.at).Seconds()
	if elapsed < 0.2 {
		return m.rate, true
	}
	delta := func(cur, prev uint64) float64 {
		if cur < prev {
			return 0
		}
		return float64(cur - prev)
	}
	m.rate = Bandwidth{
		SentPerSec: delta(io.BytesSent, m.last.BytesSent) / elapsed,
		RecvPerSec: delta(io.BytesRecv, m.last.BytesRecv) / elapsed,
	}
	m.last, m.at = io, now
	return m.rate, true
}

type Interface struct {
	Name      string   `json:"name"`
	Addresses []string `json:"addresses"`
	IsUp      bool     `json:"is_up"`
	Speed     int      `json:"speed"`
}

func Interfaces() []Interface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []Interface
	for _, i := range ifaces {
		up, loopback := false, false
		for _, f := range i.Flags {
			up = up || f == "up"
			loopback = loopback || f == "loopback"
		}
		if loopback {
			continue
		}
		iface := Interface{Name: i.Name, IsUp: up, Addresses: []string{}}
		for _, a := range i.Addrs {
			iface.Addresses = append(iface.Addresses, a.Addr)
		}
		if data, err := os.ReadFile("/sys/class/net/" + i.Name + "/speed"); err == nil {
			fmt.Sscan(strings.TrimSpace(string(data)), &iface.Speed)
		}
		out = append(out, iface)
	}
	return out
}

func BootTime() float64 {
	t, err := host.BootTime()
	if err != nil {
		return 0
	}
	return float64(t)
}

func UptimeSeconds() int64 {
	up, err := host.Uptime()
	if err != nil {
		return 0
	}
	return int64(up)
}

type System struct {
	Hostname        string `json:"hostname"`
	Platform        string `json:"platform"`
	PlatformRelease string `json:"platform_release"`
	PlatformVersion string `json:"platform_version"`
	Architecture    string `json:"architecture"`
	BootTime        int64  `json:"boot_time"`
	UptimeSeconds   int64  `json:"uptime_seconds"`
	UptimeFormatted string `json:"uptime_formatted"`
	Users           int    `json:"users"`
}

func SystemInfo() System {
	s := System{Architecture: runtime.GOARCH, Platform: runtime.GOOS}
	if info, err := host.Info(); err == nil {
		s.Hostname = info.Hostname
		s.Platform = info.OS
		s.PlatformRelease = info.KernelVersion
		s.PlatformVersion = strings.TrimSpace(info.Platform + " " + info.PlatformVersion)
		s.BootTime = int64(info.BootTime)
		s.UptimeSeconds = int64(info.Uptime)
	}
	if s.Platform == "linux" {
		s.Platform = "Linux"
	}
	if users, err := host.Users(); err == nil {
		s.Users = len(users)
	}
	up := s.UptimeSeconds
	s.UptimeFormatted = fmt.Sprintf("%d days, %d hours, %d minutes, %d seconds", up/86400, up%86400/3600, up%3600/60, up%60)
	return s
}
