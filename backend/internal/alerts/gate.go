package alerts

import (
	"math"
	"sync"
)

type Gate struct {
	mu                                   sync.Mutex
	base, maxCooldown, backoff, recovery float64
	floor                                float64
	lastSeen, lastSent                   float64
	seen, sent                           bool
	sentCount                            int
}

func NewGate(base, maxCooldown, backoff, recovery float64) *Gate {
	base = math.Max(0, base)
	return &Gate{
		base:        base,
		maxCooldown: math.Max(base, maxCooldown),
		backoff:     math.Max(1, backoff),
		recovery:    math.Max(0, recovery),
	}
}

func (g *Gate) CurrentCooldown() float64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.currentCooldown()
}

func (g *Gate) currentCooldown() float64 {
	if g.sentCount <= 1 {
		return g.base
	}
	return math.Min(g.maxCooldown, g.base*math.Pow(g.backoff, float64(g.sentCount-1)))
}

func (g *Gate) ShouldAlert(now float64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.shouldAlert(now)
}

func (g *Gate) shouldAlert(now float64) bool {
	if g.seen && now-g.lastSeen > g.recovery {
		g.sent = false
		g.sentCount = 0
	}
	g.lastSeen, g.seen = now, true
	if g.base <= 0 || !g.sent {
		return true
	}
	return now-g.lastSent >= g.currentCooldown()
}

func (g *Gate) MarkSent(now float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.markSent(now)
}

func (g *Gate) markSent(now float64) {
	g.lastSent, g.sent = now, true
	g.sentCount++
}

func (g *Gate) Allow(now float64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.shouldAlert(now) {
		return false
	}
	g.markSent(now)
	return true
}

func (g *Gate) SecondsUntilNext(now float64) float64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.sent {
		return 0
	}
	return math.Max(0, g.currentCooldown()-(now-g.lastSent))
}

func (g *Gate) tune(recovery, floor float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.floor = math.Max(0, floor)
	g.recovery = math.Max(math.Max(0, recovery), g.floor)
}

func (g *Gate) setRecovery(recovery float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.recovery = math.Max(math.Max(0, recovery), g.floor)
}

func (g *Gate) idle(now float64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.seen || now-g.lastSeen > g.recovery
}

type Gates struct {
	mu                                   sync.Mutex
	base, maxCooldown, backoff, recovery float64
	gates                                map[string]*Gate
}

const pruneAbove = 256

func NewGates(base, maxCooldown, backoff, recovery float64) *Gates {
	return &Gates{base: base, maxCooldown: maxCooldown, backoff: backoff, recovery: recovery, gates: map[string]*Gate{}}
}

func (s *Gates) Get(key string, now float64) *Gate {
	return s.GetEvery(key, now, 0)
}

func (s *Gates) GetEvery(key string, now, interval float64) *Gate {
	s.mu.Lock()
	defer s.mu.Unlock()
	floor := 3 * math.Max(0, interval)
	if g, ok := s.gates[key]; ok {
		if interval > 0 {
			g.tune(s.recovery, floor)
		}
		return g
	}
	if len(s.gates) >= pruneAbove {
		for k, g := range s.gates {
			if g.idle(now) {
				delete(s.gates, k)
			}
		}
	}
	g := NewGate(s.base, s.maxCooldown, s.backoff, s.recovery)
	g.tune(s.recovery, floor)
	s.gates[key] = g
	return g
}

func (s *Gates) Clear(key string) {
	s.mu.Lock()
	delete(s.gates, key)
	s.mu.Unlock()
}

func (s *Gates) SetRecovery(recovery float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recovery = recovery
	for _, g := range s.gates {
		g.setRecovery(recovery)
	}
}
