package server

import (
	"context"
	"errors"
	"log/slog"
	"math/rand"
	"strings"
	"sync"
	"time"

	"rssreader/internal/feed"
	"rssreader/internal/store"
)

func (s *Server) scheduler(ctx context.Context) {
	interval := s.cfg.FetchInterval
	if interval < 5*time.Second {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	s.fetchDue(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.fetchDue(ctx)
		}
	}
}

func (s *Server) fetchDue(ctx context.Context) {
	due, err := s.store.DueSources(time.Now(), 20)
	if err != nil {
		slog.Error("list due sources", "error", err)
		return
	}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, src := range due {
		src := src
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if _, err := s.fetchSource(ctx, src.ID); err != nil && !errors.Is(err, context.Canceled) {
				slog.Warn("fetch source", "source", src.URL, "error", err)
			}
		}()
	}
	wg.Wait()
}

func (s *Server) lockSource(id string) func() {
	v, _ := s.sourceMu.LoadOrStore(id, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (s *Server) refreshSubscription(ctx context.Context, userID, subID string) (int, error) {
	sub, err := s.store.GetSubscription(userID, subID)
	if err != nil {
		return 0, err
	}
	n, err := s.fetchSource(ctx, sub.SourceID)
	if err != nil {
		return n, err
	}
	// fetchSource already refreshes the counters of every active subscriber of
	// the source, this caller included.
	s.notify.Notify(userID)
	return n, nil
}

func (s *Server) fetchSource(ctx context.Context, sourceID string) (int, error) {
	unlock := s.lockSource(sourceID)
	defer unlock()
	src, err := s.store.SourceByID(sourceID)
	if err != nil {
		return 0, err
	}
	res, err := s.fetcher.Fetch(ctx, feed.Source{
		URL: src.URL, ETag: src.ETag, LastModified: src.LastModified, GUIDPolicy: src.GUIDPolicy,
	})
	if err != nil {
		return 0, s.recordFetchFailure(src, err)
	}
	subs, err := s.store.ActiveSubscribers(sourceID)
	if err != nil {
		return 0, err
	}
	next := s.nextPoll(subs, time.Now())
	if res.NotModified {
		return 0, s.store.UpdateSourceAfterFetch(src.ID, "", "", "", firstNonEmpty(res.ETag, src.ETag), firstNonEmpty(res.LastModified, src.LastModified), "", "active", "", unixTime(next), 0)
	}
	inputs := make([]store.ArticleInput, 0, len(res.Items))
	for _, item := range res.Items {
		inputs = append(inputs, store.ArticleInput{
			GUID: item.GUID, GUIDPolicy: res.GUIDPolicy, URL: item.URL, Title: item.Title, Author: item.Author,
			PublishedAt: item.PublishedAt, FetchedAt: item.FetchedAt, ContentHTML: item.ContentHTML,
			ContentText: item.ContentText, Summary: item.Summary, ContentHash: item.ContentHash,
		})
	}
	results, err := s.store.UpsertArticles(sourceID, inputs)
	if err != nil {
		return 0, err
	}
	updated := 0
	for _, out := range results {
		if out.Created || out.Updated {
			updated++
		}
	}
	if err := s.store.UpdateSourceAfterFetch(src.ID, res.Title, res.SiteURL, res.Kind, firstNonEmpty(res.ETag, src.ETag), firstNonEmpty(res.LastModified, src.LastModified), res.GUIDPolicy, "active", "", unixTime(next), 0); err != nil {
		return updated, err
	}
	_ = s.store.SetSourceWebSub(src.ID, res.HubURL, res.SelfURL)
	if res.HubURL != "" {
		s.startBackground(func(ctx context.Context) { s.ensureWebSub(ctx, src.ID) })
	}
	// A user can subscribe to the same source more than once; refresh their
	// counters once per user (scoped to this source) instead of once per
	// subscription.
	refreshed := make(map[string]struct{}, len(subs))
	for _, sub := range subs {
		if _, ok := refreshed[sub.UserID]; ok {
			continue
		}
		refreshed[sub.UserID] = struct{}{}
		_ = s.store.RefreshSubscriptionStatsForSource(sub.UserID, sourceID)
		if report, err := s.store.EnforceUserPolicies(sub.UserID); err != nil {
			slog.Warn("enforce retention policy", "user_id", sub.UserID, "error", err)
		} else if report.Hidden > 0 {
			slog.Info("retention evicted articles", "user_id", sub.UserID, "hidden", report.Hidden)
		}
		s.notify.Notify(sub.UserID)
	}
	return updated, nil
}

func (s *Server) recordFetchFailure(src store.Source, err error) error {
	failures := src.FailureCount + 1
	status := "error"
	next := time.Now().Add(backoff(failures, 0))
	var he *feed.HTTPError
	switch {
	case errors.Is(err, feed.ErrGone):
		status = "gone"
		next = time.Now().Add(7 * 24 * time.Hour)
	case errors.As(err, &he):
		if he.Status == 401 || he.Status == 403 {
			status = "paused"
		}
		next = time.Now().Add(backoff(failures, he.RetryAfter))
	}
	if failures >= 20 {
		status = "paused"
	}
	_ = s.store.UpdateSourceAfterFetch(src.ID, "", "", "", src.ETag, src.LastModified, "", status, err.Error(), unixTime(next), int64(failures))
	return err
}

func (s *Server) nextPoll(subs []store.Subscriber, now time.Time) time.Time {
	if len(subs) == 0 {
		return now.Add(24 * time.Hour)
	}
	minTTL := 0
	for _, sub := range subs {
		if sub.TTLSeconds > 0 && (minTTL == 0 || sub.TTLSeconds < minTTL) {
			minTTL = sub.TTLSeconds
		}
	}
	if minTTL == 0 {
		minTTL = s.cfg.DefaultTTL
	}
	if minTTL < 900 {
		minTTL = 900
	}
	jitter := time.Duration(rand.Intn(minTTL/10+1)) * time.Second
	return now.Add(time.Duration(minTTL)*time.Second + jitter)
}

func backoff(failures int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		if retryAfter > 48*time.Hour {
			retryAfter = 48 * time.Hour
		}
		if retryAfter < time.Minute {
			retryAfter = time.Minute
		}
		return retryAfter
	}
	if failures < 1 {
		failures = 1
	}
	d := time.Minute
	for i := 1; i < failures && d < 24*time.Hour; i++ {
		d *= 2
	}
	if d > 24*time.Hour {
		d = 24 * time.Hour
	}
	jitter := time.Duration(rand.Int63n(int64(d/3 + 1)))
	total := d + jitter
	if total > 24*time.Hour {
		total = 24 * time.Hour
	}
	return total
}

func unixTime(t time.Time) int64 { return t.UTC().Unix() }

func firstNonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}
