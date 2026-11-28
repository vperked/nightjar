package kernel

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

const FloodRate = 200

type Flood struct {
	PerSecond float64
	Top       string
	TopShare  float64
}

var (
	stamp   = regexp.MustCompile(`^\[\s*(\d+\.\d+)\]\s?(.*)$`)
	numbers = regexp.MustCompile(`[0-9a-fA-F]{4}:[0-9a-fA-F]{2}:[0-9a-fA-F]{2}\.[0-7]|0x[0-9a-fA-F]+|[0-9a-fA-F]{8,}|\d+`)
	pci     = regexp.MustCompile(`^[0-9a-fA-F]{4}:[0-9a-fA-F]{2}:[0-9a-fA-F]{2}\.[0-7]$`)
	dump    = regexp.MustCompile(`^(\?|<TASK>|</TASK>|-{3,}|\[ cut here|R[A-Z0-9]{1,3}:|E?FLAGS:|FS:|GS:|CS:|DS:|ES:|CR\d|DR\d|PKRU:|Code:|Call Trace|Modules linked in|CPU:|Hardware name:|Workqueue:|RIP:|ret_from_fork|Tainted:|irq event stamp|hardirqs |softirqs )`)
)

func flooding() *Flood {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "dmesg").Output()
	if err != nil {
		return nil
	}
	return ParseFlood(out, uptime())
}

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
		msg := strings.TrimSpace(string(m[2]))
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
	span := max(last, now) - first
	if n < 1000 || span <= 0 {
		return nil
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
