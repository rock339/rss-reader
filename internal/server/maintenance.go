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
		retention, err := s.store.EnforceAllPolicies()
		if err != nil {
			slog.Error("enforce retention and quotas", "error", err)
			return
		}
		if retention.Hidden > 0 || retention.PurgedArticles > 0 {
			slog.Info("retention cleanup", "hidden", retention.Hidden, "purged_articles", retention.PurgedArticles)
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
