package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"rssreader/internal/store"
)

func bigFeedHandler(hits *int32, etag bool) http.HandlerFunc {
	body := func() string {
		var b strings.Builder
		b.WriteString(`<?xml version="1.0"?><rss version="2.0"><channel><title>Big</title><link>https://example.com</link>`)
		for i := 0; i < 100; i++ {
			fmt.Fprintf(&b, `<item><title>Item %d</title><link>https://example.com/%d</link><guid>g%d</guid><description><![CDATA[<p>body %d</p>]]></description></item>`, i, i, i, i)
		}
		b.WriteString(`</channel></rss>`)
		return b.String()
	}()
	return func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(hits, 1)
		if etag && r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if etag {
			w.Header().Set("ETag", `"v1"`)
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(body))
	}
}

func TestFetchThroughput100(t *testing.T) {
	if testing.Short() || os.Getenv("RUN_PERF") == "" {
		t.Skip("set RUN_PERF=1 to run the fetch throughput gate")
	}
	app, _ := testApp(t)
	var hits int32
	feedSrv := httptest.NewServer(bigFeedHandler(&hits, false))
	defer feedSrv.Close()
	sub, err := app.store.CreateSubscription(app.admin.ID, store.CreateSubscriptionParams{URL: feedSrv.URL})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	n, err := app.fetchSource(context.Background(), sub.SourceID)
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	perSec := float64(n) / elapsed.Seconds()
	t.Logf("fetch_ingest articles=%d elapsed=%s articles_per_sec=%.1f", n, elapsed, perSec)
	if n != 100 {
		t.Fatalf("expected 100 articles, got %d", n)
	}
	if perSec < 50 {
		t.Fatalf("fetch throughput %.1f articles/s is below 50/s budget", perSec)
	}
}

func TestConditionalFetchPreservesETag(t *testing.T) {
	app, _ := testApp(t)
	var hits int32
	feedSrv := httptest.NewServer(bigFeedHandler(&hits, true))
	defer feedSrv.Close()
	sub, err := app.store.CreateSubscription(app.admin.ID, store.CreateSubscriptionParams{URL: feedSrv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.fetchSource(context.Background(), sub.SourceID); err != nil {
		t.Fatal(err)
	}
	src, err := app.store.SourceByID(sub.SourceID)
	if err != nil {
		t.Fatal(err)
	}
	if src.ETag != `"v1"` {
		t.Fatalf("etag=%q", src.ETag)
	}
	if _, err := app.fetchSource(context.Background(), sub.SourceID); err != nil {
		t.Fatal(err)
	}
	src, err = app.store.SourceByID(sub.SourceID)
	if err != nil {
		t.Fatal(err)
	}
	if src.ETag != `"v1"` {
		t.Fatalf("304 lost etag: %q", src.ETag)
	}
	if atomic.LoadInt32(&hits) != 2 {
		t.Fatalf("hits=%d", hits)
	}
}

func TestBackoffGrowsAndCaps(t *testing.T) {
	if b := backoff(1, 0); b < time.Minute || b > 90*time.Second {
		t.Fatalf("first backoff out of range: %s", b)
	}
	if backoff(2, 0) <= backoff(1, 0) {
		t.Fatal("backoff should grow")
	}
	if backoff(100, 0) != 24*time.Hour {
		t.Fatal("backoff should cap near 24h")
	}
	if backoff(1, 10*time.Minute) < 10*time.Minute {
		t.Fatal("retry-after should be honored")
	}
}
