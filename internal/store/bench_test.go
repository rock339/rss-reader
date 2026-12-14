package store

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func seedBenchStore(tb testing.TB, n int) (*Store, User, Subscription) {
	tb.Helper()
	s, err := Open(filepath.Join(tb.TempDir(), "bench.db"))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = s.Close() })
	u, err := s.EnsureAdmin("bench@example.com", "bench12345")
	if err != nil {
		tb.Fatal(err)
	}
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://bench.example.com/feed.xml"})
	if err != nil {
		tb.Fatal(err)
	}
	now := time.Now().Unix()
	tx, err := s.db.Begin()
	if err != nil {
		tb.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO articles(id,source_id,guid,guid_hash,guid_policy,canonical_url,title,author,published_at,fetched_at,content_hash,content_version,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,1,?,?)`)
	if err != nil {
		tb.Fatal(err)
	}
	stateStmt, err := tx.Prepare(`INSERT INTO user_article_states(user_id,article_id,is_read,is_starred,version,updated_at) VALUES(?,?,?,0,1,?)`)
	if err != nil {
		tb.Fatal(err)
	}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("00000000-0000-7000-8000-%012d", i)
		guid := fmt.Sprintf("g-%d", i)
		if _, err := stmt.Exec(id, sub.SourceID, guid, sha256Hex(guid), "id",
			fmt.Sprintf("https://bench.example.com/%d", i), fmt.Sprintf("Article %d", i), "Bench",
			now-int64(i), now, sha256Hex(fmt.Sprintf("h-%d", i)), now, now); err != nil {
			tb.Fatal(err)
		}
		if i%2 == 0 {
			if _, err := stateStmt.Exec(u.ID, id, boolInt(i%4 == 0), now); err != nil {
				tb.Fatal(err)
			}
		}
	}
	if err := stmt.Close(); err != nil {
		tb.Fatal(err)
	}
	if err := stateStmt.Close(); err != nil {
		tb.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
	return s, u, sub
}

func BenchmarkListArticles100k(b *testing.B) {
	s, u, _ := seedBenchStore(b, 100_000)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		page, err := s.ListArticles(ArticleFilter{UserID: u.ID, Limit: 50})
		if err != nil || len(page.Items) != 50 {
			b.Fatalf("list: %v len=%d", err, len(page.Items))
		}
	}
}

func BenchmarkListArticlesOffsetBaseline(b *testing.B) {
	s, u, _ := seedBenchStore(b, 100_000)
	q := `SELECT a.id,a.title FROM articles a
		JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
		LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
		WHERE a.deleted_at IS NULL AND (s.id IS NOT NULL OR st.is_starred=1)
		ORDER BY COALESCE(NULLIF(a.published_at,0),a.fetched_at) DESC, a.id DESC
		LIMIT 50 OFFSET 50000`
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rows, err := s.db.Query(q, u.ID, u.ID)
		if err != nil {
			b.Fatal(err)
		}
		count := 0
		for rows.Next() {
			var id, title string
			if err := rows.Scan(&id, &title); err != nil {
				b.Fatal(err)
			}
			count++
		}
		_ = rows.Close() // benchmark-only cursor
		if count != 50 {
			b.Fatalf("offset rows=%d", count)
		}
	}
}

func BenchmarkIngestBatch50(b *testing.B) {
	s, _, sub := seedBenchStore(b, 1)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		inputs := make([]ArticleInput, 50)
		for j := range inputs {
			g := fmt.Sprintf("batch-%d-%d", i, j)
			inputs[j] = ArticleInput{GUID: g, GUIDPolicy: "id", URL: "https://bench.example.com/" + g,
				Title: g, ContentHTML: "<p>body</p>", ContentText: "body", Summary: "body", ContentHash: sha256Hex(g)}
		}
		if _, err := s.UpsertArticles(sub.SourceID, inputs); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.N*50)/b.Elapsed().Seconds(), "articles/s")
}

func BenchmarkIngestPerArticle50(b *testing.B) {
	s, _, sub := seedBenchStore(b, 1)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for j := 0; j < 50; j++ {
			g := fmt.Sprintf("single-%d-%d", i, j)
			if _, err := s.UpsertArticle(sub.SourceID, ArticleInput{GUID: g, GUIDPolicy: "id", URL: "https://bench.example.com/" + g,
				Title: g, ContentHTML: "<p>body</p>", ContentText: "body", Summary: "body", ContentHash: sha256Hex(g)}); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.ReportMetric(float64(b.N*50)/b.Elapsed().Seconds(), "articles/s")
}

func TestMemoryCeiling100k(t *testing.T) {
	if testing.Short() || os.Getenv("RUN_PERF") == "" {
		t.Skip("set RUN_PERF=1 to run the 100k memory gate")
	}
	s, u, _ := seedBenchStore(t, 100_000)
	page, err := s.ListArticles(ArticleFilter{UserID: u.ID, Limit: 50})
	if err != nil || len(page.Items) != 50 {
		t.Fatalf("list: %v %d", err, len(page.Items))
	}
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	t.Logf("heap_alloc=%d MiB heap_sys=%d MiB articles=100000", m.Alloc>>20, m.HeapSys>>20)
	if m.Alloc > 256<<20 {
		t.Fatalf("heap %d MiB exceeds 256 MiB budget", m.Alloc>>20)
	}
}
