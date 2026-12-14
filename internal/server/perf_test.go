package server

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"rssreader/internal/store"
)

func seedAPIArticles(t *testing.T, app *Server, n int) {
	t.Helper()
	sub, err := app.store.CreateSubscription(app.admin.ID, store.CreateSubscriptionParams{URL: "https://bench.example.com/feed.xml"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	db := app.store.DB()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO articles(id,source_id,guid,guid_hash,guid_policy,canonical_url,title,author,published_at,fetched_at,content_hash,content_version,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,1,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("00000000-0000-7000-8000-%012d", i)
		guid := fmt.Sprintf("g-%d", i)
		if _, err := stmt.Exec(id, sub.SourceID, guid, fmt.Sprintf("hash-%d", i), "id",
			fmt.Sprintf("https://bench.example.com/%d", i), fmt.Sprintf("Article %d", i), "Bench",
			now-int64(i), now, fmt.Sprintf("content-%d", i), now, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := stmt.Close(); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO article_fts(article_id,title,body)
		SELECT id,title,COALESCE((SELECT text FROM article_bodies b WHERE b.article_id=articles.id),'')
		FROM articles`); err != nil {
		t.Fatal(err)
	}
}

func TestAPILatency100k(t *testing.T) {
	if testing.Short() || os.Getenv("RUN_PERF") == "" {
		t.Skip("set RUN_PERF=1 to run the 100k API latency gate")
	}
	oldLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer slog.SetDefault(oldLog)

	app, ts := testApp(t)
	seedAPIArticles(t, app, 100_000)
	tok := token(t, ts)
	client := &http.Client{Transport: &http.Transport{MaxIdleConns: 4}, Timeout: 5 * time.Second}
	do := func() time.Duration {
		start := time.Now()
		req, _ := http.NewRequest("GET", ts.URL+"/api/v1/articles?limit=50", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		closeBody(t, res.Body)
		if res.StatusCode != 200 {
			t.Fatalf("status %d", res.StatusCode)
		}
		return time.Since(start)
	}
	for i := 0; i < 5; i++ {
		do()
	}
	samples := make([]time.Duration, 0, 100)
	for i := 0; i < 100; i++ {
		samples = append(samples, do())
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	p50, p95 := samples[49], samples[94]
	rss := processRSSMiB()
	t.Logf("api_list_100k p50=%s p95=%s samples=100 articles=100000 rss_mib=%d", p50, p95, rss)
	// The list endpoint is keyset paginated and index-ordered, so a page must
	// not depend on the total row count. 5 ms leaves room for CI noise; before
	// articles_global_sort_idx existed this was 155 ms at the same data size.
	if p95 > 5*time.Millisecond {
		t.Fatalf("p95 %s exceeds 5ms budget", p95)
	}
	if rss > 256 {
		t.Fatalf("process RSS %d MiB exceeds 256 MiB budget", rss)
	}

	// Full-text search gate. The query uses the trigram FTS index, not a scan.
	search := func() time.Duration {
		start := time.Now()
		req, _ := http.NewRequest("GET", ts.URL+"/api/v1/articles?limit=50&q=Article%2050000", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		closeBody(t, res.Body)
		if res.StatusCode != 200 {
			t.Fatalf("search status %d", res.StatusCode)
		}
		return time.Since(start)
	}
	for i := 0; i < 5; i++ {
		search()
	}
	searchSamples := make([]time.Duration, 0, 50)
	for i := 0; i < 50; i++ {
		searchSamples = append(searchSamples, search())
	}
	sort.Slice(searchSamples, func(i, j int) bool { return searchSamples[i] < searchSamples[j] })
	sp50, sp95 := searchSamples[24], searchSamples[47]
	t.Logf("api_search_100k p50=%s p95=%s samples=50", sp50, sp95)
	if sp95 > 200*time.Millisecond {
		t.Fatalf("search p95 %s exceeds 200ms budget", sp95)
	}
}

func processRSSMiB() int64 {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				kb, _ := strconv.ParseInt(fields[1], 10, 64)
				return kb / 1024
			}
		}
	}
	return 0
}
