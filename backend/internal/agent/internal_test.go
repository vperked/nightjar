package agent

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestVNCServersAreFoundListening(t *testing.T) {
	proc := t.TempDir()
	os.MkdirAll(filepath.Join(proc, "net"), 0o755)
	os.WriteFile(filepath.Join(proc, "net", "tcp"), []byte(`  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:170C 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 1 1 0000000000000000 100 0 0 10 0
   1: 0100007F:170E 0100007F:D431 01 00000000:00000000 00:00000000 00000000  1000        0 2 1 0000000000000000 20 4 30 10 -1
   2: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 3 1 0000000000000000 100 0 0 10 0
`), 0o644)
	os.WriteFile(filepath.Join(proc, "net", "tcp6"), []byte(`  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000000000000:170D 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 4 1 0000000000000000 100 0 0 10 0
   1: 00000000000000000000000001000000:170C 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 5 1 0000000000000000 100 0 0 10 0
`), 0o644)
	if got := listeningVNC(proc); !slices.Equal(got, []int{5900, 5901}) {
		t.Fatalf("found %v", got)
	}
	if got := listeningVNC(filepath.Join(proc, "missing")); got != nil {
		t.Fatalf("no /proc: %v", got)
	}
}

func TestTheAgentChecksItselfWhereItListens(t *testing.T) {
	for listen, want := range map[string]string{":9101": "127.0.0.1:9101", "0.0.0.0:9101": "127.0.0.1:9101", "[::]:9101": "127.0.0.1:9101", "192.168.0.5:9101": "192.168.0.5:9101", "[fd7a::1]:9101": "[fd7a::1]:9101"} {
		if got := probeAddress(listen); got != want {
			t.Errorf("%s: %s, want %s", listen, got, want)
		}
	}
}

func TestStuckSamplingIsUnhealthy(t *testing.T) {
	s := NewSampler("test")
	now := time.Now()
	if h := s.health(now); !h.OK || h.SampleAge != -1 {
		t.Fatalf("just started, no sample yet: %+v", h)
	}
	if h := s.health(now.Add(StaleAfter + time.Second)); h.OK || h.Error == "" {
		t.Fatalf("still no sample long after starting: %+v", h)
	}
	s.latest = &Readings{Time: float64(now.UnixMilli()) / 1000}
	if h := s.health(now.Add(time.Second)); !h.OK || h.SampleAge < 0.9 || h.SampleAge > 1.1 {
		t.Fatalf("fresh: %+v", h)
	}
	if h := s.health(now.Add(StaleAfter + time.Second)); h.OK || h.Error == "" {
		t.Fatalf("stale: %+v", h)
	}
}

func TestTheRestartReasonIsKeptForADay(t *testing.T) {
	old := restartFile
	restartFile = filepath.Join(t.TempDir(), "last-restart.json")
	t.Cleanup(func() { restartFile = old })
	now := time.Now()
	if r := lastRestart(now); r != nil {
		t.Fatalf("none yet: %+v", r)
	}
	noteRestart("the newest reading is 2m0s old: sampling is stuck", now)
	if r := lastRestart(now.Add(time.Hour)); r == nil || r.Reason != "the newest reading is 2m0s old: sampling is stuck" {
		t.Fatalf("an hour on: %+v", r)
	}
	if r := lastRestart(now.Add(25 * time.Hour)); r != nil {
		t.Fatalf("a day on: %+v", r)
	}
}
