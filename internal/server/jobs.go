package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"rssreader/internal/feed"
	"rssreader/internal/store"
)

const jobLease = 2 * time.Minute

func (s *Server) jobWorker(ctx context.Context) {
	for {
		j, ok, err := s.store.ClaimNextJob(jobLease)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				return
			}
			slog.Error("claim background job", "error", err)
			if !sleepContext(ctx, time.Second) {
				return
			}
			continue
		}
		if !ok {
			if !sleepContext(ctx, 250*time.Millisecond) {
				return
			}
			continue
		}
		s.runClaimedJob(ctx, j)
	}
}

func (s *Server) runClaimedJob(parent context.Context, j store.ClaimedJob) {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go s.renewJobLease(ctx, j.ID, j.Attempts, done)
	defer func() {
		cancel()
		<-done
	}()

	var result any
	var err error
	switch j.Kind {
	case "refresh":
		var p struct {
			SubscriptionID string `json:"subscription_id"`
		}
		if json.Unmarshal(j.Payload, &p) != nil || p.SubscriptionID == "" {
			err = fmt.Errorf("invalid refresh job payload")
		} else {
			var n int
			n, err = s.refreshSubscription(ctx, j.UserID, p.SubscriptionID)
			result = map[string]any{"updated": n}
		}
	case "fulltext":
		var p struct {
			ArticleID string `json:"article_id"`
		}
		if json.Unmarshal(j.Payload, &p) != nil || p.ArticleID == "" {
			err = fmt.Errorf("invalid fulltext job payload")
		} else {
			var article store.Article
			article, err = s.store.GetArticle(j.UserID, p.ArticleID)
			if err == nil && article.URL == "" {
				err = fmt.Errorf("article has no source URL")
			}
			if err == nil {
				fulltextCtx, fulltextCancel := context.WithTimeout(ctx, 60*time.Second)
				var raw []byte
				raw, _, err = s.fetcher.FetchPage(fulltextCtx, article.URL)
				if err == nil {
					var ft feed.Fulltext
					ft, err = feed.ExtractFulltext(raw, article.URL)
					if err == nil {
						var updated store.Article
						updated, err = s.store.SetFulltext(j.UserID, p.ArticleID, ft.Title, ft.HTML, ft.Text)
						result = map[string]any{"article_id": p.ArticleID, "content_version": updated.ContentVersion}
					}
				}
				fulltextCancel()
			}
		}
	case "mark_all_read":
		var p struct {
			FolderID       *string    `json:"folder_id"`
			SubscriptionID *string    `json:"subscription_id"`
			Before         *time.Time `json:"before"`
		}
		if json.Unmarshal(j.Payload, &p) != nil || (p.FolderID == nil && p.SubscriptionID == nil) || p.Before == nil {
			err = fmt.Errorf("invalid mark-all-read job payload")
		} else {
			var b store.BulkChange
			var seq int64
			b, seq, err = s.store.MarkAllRead(j.UserID, p.FolderID, p.SubscriptionID, *p.Before)
			result = map[string]any{"bulk": b, "seq": seq}
		}
	default:
		err = fmt.Errorf("unsupported job kind %q", j.Kind)
	}

	if ctx.Err() != nil {
		// Close releases all active job leases after workers have stopped.
		return
	}
	if err == nil {
		finished, finishErr := s.store.FinishJob(j.ID, j.Attempts, "done", result, "")
		if finishErr != nil {
			slog.Error("finish background job", "job", j.ID, "error", finishErr)
		} else if finished {
			s.notify.Notify(j.UserID)
		}
		return
	}
	if errors.Is(err, context.Canceled) && parent.Err() != nil {
		return
	}
	delay := time.Duration(5<<min(j.Attempts-1, 4)) * time.Second
	requeued, retryErr := s.store.RetryJob(j.ID, j.Attempts, err.Error(), delay)
	if retryErr != nil {
		slog.Error("retry background job", "job", j.ID, "error", retryErr)
		return
	}
	if requeued {
		s.notify.Notify(j.UserID)
	}
}

func (s *Server) renewJobLease(ctx context.Context, id string, attempt int, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(jobLease / 3)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := s.store.TouchJobLease(id, attempt, jobLease); err != nil && ctx.Err() == nil {
				slog.Warn("renew job lease", "job", id, "error", err)
			}
		}
	}
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
