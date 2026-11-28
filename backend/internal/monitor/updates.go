package monitor

import "time"

// updateScheduler gives the update manager the clock; it schedules checks and installs itself.
type updateScheduler struct {
	handler
}

func (h *updateScheduler) check(s *Snapshot) {
	cfg := h.ctx.Cfg
	if h.ctx.Updates == nil || !cfg.SystemUpdateEnabled {
		return
	}
	h.ctx.Updates.Tick(s.Time, time.Duration(cfg.SystemUpdateIntervalSeconds*float64(time.Second)), UpdateWindow(cfg))
}
