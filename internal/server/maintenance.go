package server

import (
	"context"
	"log/slog"
	"time"
)

func (s *Server) maintenance(ctx context.Context) {
	interval := s.cfg.CleanupInterval
	if interval <= 0 {
		interval = time.Hour
	}
	run := func() {
		n, err := s.store.CleanupChanges(s.cfg.ChangeRetention)
		if err != nil {
			slog.Error("cleanup changes", "error", err)
			return
		}
		if n > 0 {
			slog.Info("cleanup changes", "deleted", n)
		}
		if err := s.store.EnforceAllPolicies(); err != nil {
			slog.Error("enforce retention policies", "error", err)
		}
	}
	run()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}
