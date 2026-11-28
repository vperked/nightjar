package kernel

// Flood detection: a kernel stuck repeating one message (a driver in an error loop, a failing disk
// retried forever) writes thousands of lines a second, costing CPU and disk and pushing older
// entries out of the journal. The ring buffer shows the rate for the price of one dmesg call.

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// FloodRate is the kernel messages per second that count as a flood; a healthy kernel writes a few
// a minute.
const FloodRate = 200

// Flood is a kernel writing far more than it should, and what it repeats most.
type Flood struct {
	PerSecond float64
	Top       string // the message repeated most, with its numbers taken out
	TopShare  float64
}

var (
	stamp = regexp.MustCompile(`^\[\s*(\d+\.\d+)\]\s?(.*)$`)
	// numbers match what changes between repeats of one message. PCI addresses (0000:01:00.0) say
	// which device and are kept.
	numbers = regexp.MustCompile(`[0-9a-fA-F]{4}:[0-9a-fA-F]{2}:[0-9a-fA-F]{2}\.[0-7]|0x[0-9a-fA-F]+|[0-9a-fA-F]{8,}|\d+`)
	pci     = regexp.MustCompile(`^[0-9a-fA-F]{4}:[0-9a-fA-F]{2}:[0-9a-fA-F]{2}\.[0-7]$`)
	// dump matches the registers, call trace and module list a kernel warning prints every time;
	// they repeat but say nothing about the cause.
	dump = regexp.MustCompile(`^(\?|<TASK>|</TASK>|-{3,}|\[ cut here|R[A-Z0-9]{1,3}:|E?FLAGS:|FS:|GS:|CS:|DS:|ES:|CR\d|DR\d|PKRU:|Code:|Call Trace|Modules linked in|CPU:|Hardware name:|Workqueue:|RIP:|ret_from_fork|Tainted:|irq event stamp|hardirqs |softirqs )`)
)

// flooding reads the ring buffer and reports whether the kernel is flooding it: the buffer holds
// the newest messages, so a span of only a few seconds means that rate.
func flooding() *Flood {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "dmesg").Output()
	if err != nil {
		return nil
	}
	return ParseFlood(out, uptime())
}

// uptime is the seconds since boot, what dmesg's times count; 0 when unknown.
func uptime() float64 {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	up, _ := strconv.ParseFloat(f[0], 64)
	return up
}

// ParseFlood measures a dmesg listing ("[seconds since boot] message") at now, in seconds since
// boot (0 when unknown). The rate runs up to now, not the newest message, so a kernel that flooded
// and went quiet is not flooding any more.
func ParseFlood(out []byte, now float64) *Flood {
	var first, last float64
	n := 0
	counts := map[string]int{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		m := stamp.FindSubmatch(sc.Bytes())
		if m == nil {
			continue
		}
		t, err := strconv.ParseFloat(string(m[1]), 64)
		if err != nil {
			continue
		}
		if n == 0 {
			first = t
		}
		last = t
		n++
		// Stack trace lines repeat with every warning; the line saying what went wrong is the one
		// to name.
		msg := strings.TrimSpace(string(m[2]))
		// A message's text follows its source ("nouveau 0000:01:00.0: timer: stalled"); a line
		// without one is a wrapped piece of a dump.
		if msg == "" || dump.MatchString(msg) || strings.Contains(msg, "+0x") || !strings.Contains(msg, ": ") {
			continue
		}
		counts[numbers.ReplaceAllStringFunc(msg, func(n string) string {
			if pci.MatchString(n) {
				return n
			}
			return "…"
		})]++
	}
	// dmesg's clock stops during suspend and /proc/uptime's does not, so the rate can only look
	// lower: a flood may be missed, never invented.
	span := max(last, now) - first
	if n < 1000 || span <= 0 {
		return nil // too little to say, or all in one instant at boot
	}
	rate := float64(n) / span
	if rate < FloodRate {
		return nil
	}
	f := &Flood{PerSecond: rate}
	total := 0
	for msg, c := range counts {
		total += c
		if c > counts[f.Top] || (c == counts[f.Top] && msg < f.Top) {
			f.Top = msg
		}
	}
	if total > 0 {
		f.TopShare = float64(counts[f.Top]) / float64(total)
	}
	return f
}
