package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testStore(t *testing.T) (*Store, User) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "rss.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	u, err := s.EnsureAdmin("admin@example.com", "admin12345")
	if err != nil {
		t.Fatal(err)
	}
	return s, u
}

func TestAuthAndFolderLifecycle(t *testing.T) {
	s, u := testStore(t)
	if _, err := s.Authenticate("admin@example.com", "wrong"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong password: %v", err)
	}
	if got, err := s.Authenticate("admin@example.com", "admin12345"); err != nil || got.ID != u.ID {
		t.Fatalf("auth: %v %v", got, err)
	}
	f, err := s.CreateFolder(u.ID, "Tech", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateFolder(u.ID, "Tech", 1); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate folder: %v", err)
	}
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/feed.xml", FolderID: &f.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteFolder(u.ID, f.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSubscription(u.ID, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.FolderID != nil {
		t.Fatalf("folder should be null: %v", got.FolderID)
	}
	page, err := s.Changes(u.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Changes) < 3 {
		t.Fatalf("expected folder/sub changes, got %d", len(page.Changes))
	}
}

func TestSubscriptionSoftDeleteAndResubscribe(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/feed.xml"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/feed.xml"}); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate active subscription: %v", err)
	}
	if err := s.DeleteSubscription(u.ID, sub.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSubscription(u.ID, sub.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted subscription should be hidden: %v", err)
	}
	if _, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/feed.xml"}); err != nil {
		t.Fatalf("resubscribe: %v", err)
	}
}

func TestArticleDedupeAndState(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/feed.xml"})
	if err != nil {
		t.Fatal(err)
	}
	in := ArticleInput{GUID: "g1", GUIDPolicy: "id", URL: "https://example.com/a", Title: "A",
		Author: "Me", PublishedAt: time.Unix(100, 0), ContentHTML: "<p>hello</p>", ContentText: "hello",
		Summary: "hello", ContentHash: "h1"}
	first, err := s.UpsertArticle(sub.SourceID, in)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Created {
		t.Fatal("expected created")
	}
	second, err := s.UpsertArticle(sub.SourceID, in)
	if err != nil {
		t.Fatal(err)
	}
	if second.Created || second.Updated {
		t.Fatalf("unchanged article should not update: %+v", second)
	}
	in.ContentHTML = "<p>hello v2</p>"
	in.ContentHash = "h2"
	third, err := s.UpsertArticle(sub.SourceID, in)
	if err != nil {
		t.Fatal(err)
	}
	if !third.Updated || third.ContentVersion != 2 {
		t.Fatalf("expected content v2: %+v", third)
	}
	page, err := s.ListArticles(ArticleFilter{UserID: u.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("expected one article, got %d", len(page.Items))
	}
	a := page.Items[0]
	yes := true
	st, seq, err := s.SetArticleState(u.ID, a.ID, &yes, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !st.IsRead || seq == 0 || st.Version != 1 {
		t.Fatalf("state: %+v seq=%d", st, seq)
	}
	st2, seq2, err := s.SetArticleState(u.ID, a.ID, nil, &yes)
	if err != nil {
		t.Fatal(err)
	}
	if !st2.IsRead || !st2.IsStarred || seq2 <= seq || st2.Version != 2 {
		t.Fatalf("second state: %+v seq=%d", st2, seq2)
	}
	page, _ = s.ListArticles(ArticleFilter{UserID: u.ID, State: "starred", Limit: 10})
	if len(page.Items) != 1 {
		t.Fatalf("starred filter: %d", len(page.Items))
	}
}

func TestSyncCursorBoundaries(t *testing.T) {
	s, u := testStore(t)
	if _, err := s.CreateFolder(u.ID, "A", 0); err != nil {
		t.Fatal(err)
	}
	status, err := s.SyncStatus(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Changes(u.ID, status.CurrentSeq+1, 10); !errors.Is(err, ErrCursorAhead) {
		t.Fatalf("cursor ahead: %v", err)
	}
	if _, err := s.db.Exec(`UPDATE user_sync_state SET oldest_retained_seq=100 WHERE user_id=?`, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Changes(u.ID, 1, 10); !errors.Is(err, ErrSyncReset) {
		t.Fatalf("sync reset: %v", err)
	}
}

func TestMarkAllReadBulkChange(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/feed.xml"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		_, err := s.UpsertArticle(sub.SourceID, ArticleInput{
			GUID: "g" + string(rune('a'+i)), GUIDPolicy: "id", URL: "https://example.com/" + string(rune('a'+i)),
			Title: "A", PublishedAt: time.Unix(int64(100+i), 0), ContentHTML: "<p>x</p>", ContentText: "x",
			Summary: "x", ContentHash: "h" + string(rune('a'+i)),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	b, seq, err := s.MarkAllRead(u.ID, nil, &sub.ID, time.Unix(200, 0))
	if err != nil {
		t.Fatal(err)
	}
	if b.Updated != 3 || seq == 0 {
		t.Fatalf("bulk: %+v seq=%d", b, seq)
	}
	page, _ := s.ListArticles(ArticleFilter{UserID: u.ID, State: "unread", Limit: 10})
	if len(page.Items) != 0 {
		t.Fatalf("expected no unread, got %d", len(page.Items))
	}
}

func TestImageRewrite(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/feed.xml"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.UpsertArticle(sub.SourceID, ArticleInput{
		GUID: "img", GUIDPolicy: "id", URL: "https://example.com/post",
		Title: "Image", ContentHTML: `<p><img src="/a.png" srcset="x 2x"></p>`, ContentText: "Image",
		Summary: "Image", ContentHash: "hi",
	})
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.GetArticle(u.ID, out.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.ContentHTML, "/api/v1/assets/") || strings.Contains(a.ContentHTML, "srcset") {
		t.Fatalf("rewrite failed: %s", a.ContentHTML)
	}
	assets, err := s.ArticleAssets(u.ID, out.ID)
	if err != nil || len(assets) != 1 {
		t.Fatalf("assets: %v %v", assets, err)
	}
}

func TestArticleCursorPagination(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/paging.xml"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := s.UpsertArticle(sub.SourceID, ArticleInput{
			GUID: "p" + string(rune('0'+i)), GUIDPolicy: "id", URL: "https://example.com/p" + string(rune('0'+i)),
			Title: "P", PublishedAt: time.Unix(int64(100+i), 0), ContentHTML: "<p>x</p>", ContentText: "x",
			Summary: "x", ContentHash: "ph" + string(rune('0'+i)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 10; page++ {
		p, err := s.ListArticles(ArticleFilter{UserID: u.ID, Limit: 2, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range p.Items {
			if seen[a.ID] {
				t.Fatalf("duplicate article %s", a.ID)
			}
			seen[a.ID] = true
		}
		if p.NextCursor == nil {
			break
		}
		cursor = *p.NextCursor
	}
	if len(seen) != 5 {
		t.Fatalf("expected 5 unique articles, got %d", len(seen))
	}
}

func TestBootstrapPagination(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/bootstrap.xml"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 250; i++ {
		if _, err := s.UpsertArticle(sub.SourceID, ArticleInput{
			GUID: "b" + string(rune('0'+i%10)) + "-" + string(rune('a'+i/10)), GUIDPolicy: "id",
			URL:   "https://example.com/b" + string(rune('0'+i%10)) + string(rune('a'+i/10)),
			Title: "B", PublishedAt: time.Unix(int64(1000+i), 0), ContentHTML: "<p>x</p>", ContentText: "x",
			Summary: "x", ContentHash: "bh" + string(rune('0'+i%10)) + string(rune('a'+i/10)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	var snapshotID, cursor string
	for page := 0; page < 10; page++ {
		b, err := s.Bootstrap(u.ID, snapshotID, cursor)
		if err != nil {
			t.Fatal(err)
		}
		snapshotID = b.SnapshotID
		for _, a := range b.Articles {
			if seen[a.ID] {
				t.Fatalf("duplicate bootstrap article %s", a.ID)
			}
			seen[a.ID] = true
		}
		if b.NextCursor == nil {
			break
		}
		cursor = *b.NextCursor
	}
	if len(seen) != 250 {
		t.Fatalf("expected 250 unique articles, got %d", len(seen))
	}
	if _, err := s.db.Exec(`UPDATE sync_snapshots SET expires_at=0 WHERE id=?`, snapshotID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Bootstrap(u.ID, snapshotID, cursor); !errors.Is(err, ErrSnapshotExpired) {
		t.Fatalf("expected snapshot expiry, got %v", err)
	}
}

func TestCleanupChangesRetention(t *testing.T) {
	s, u := testStore(t)
	if _, err := s.CreateFolder(u.ID, "Old", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateFolder(u.ID, "New", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE sync_changes SET changed_at=? WHERE seq=1`, unix(time.Now().Add(-48*time.Hour))); err != nil {
		t.Fatal(err)
	}
	n, err := s.CleanupChanges(24 * time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected 1 deleted change, got %d", n)
	}
	status, err := s.SyncStatus(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status.OldestRetainedSeq != 2 {
		t.Fatalf("oldest=%d want 2", status.OldestRetainedSeq)
	}
	if _, err := s.Changes(u.ID, 0, 10); !errors.Is(err, ErrSyncReset) {
		t.Fatalf("old cursor should reset, got %v", err)
	}
	page, err := s.Changes(u.ID, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Changes) != 1 || page.Changes[0].Seq != 2 {
		t.Fatalf("recent change missing: %+v", page.Changes)
	}
}

func TestFulltextSearch(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/search.xml"})
	if err != nil {
		t.Fatal(err)
	}
	items := []ArticleInput{
		{GUID: "s1", GUIDPolicy: "id", URL: "https://example.com/s1", Title: "Alpha", ContentHTML: "<p>quick brown fox</p>", ContentText: "quick brown fox", Summary: "quick", ContentHash: "sh1"},
		{GUID: "s2", GUIDPolicy: "id", URL: "https://example.com/s2", Title: "Beta", ContentHTML: "<p>你好世界</p>", ContentText: "你好世界", Summary: "你好", ContentHash: "sh2"},
	}
	for _, in := range items {
		if _, err := s.UpsertArticle(sub.SourceID, in); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		q    string
		want int
	}{{"quick brown", 1}, {"你好世界", 1}, {"Alpha", 1}, {"Al", 1}, {"missing", 0}}
	for _, c := range cases {
		page, err := s.ListArticles(ArticleFilter{UserID: u.ID, Query: c.q, Limit: 10})
		if err != nil {
			t.Fatalf("query %q: %v", c.q, err)
		}
		if len(page.Items) != c.want {
			t.Fatalf("query %q: got %d want %d", c.q, len(page.Items), c.want)
		}
	}
}

// ---------------------------------------------------------------------------
// Regression tests for the pre-optimization audit findings
// ---------------------------------------------------------------------------

func testSubscription(t *testing.T, s *Store, u User) Subscription {
	t.Helper()
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/feed.xml"})
	if err != nil {
		t.Fatal(err)
	}
	return sub
}

func testArticleInput(guid, title string, published, fetched time.Time) ArticleInput {
	return ArticleInput{
		GUID: guid, GUIDPolicy: "id", URL: "https://example.com/" + guid, Title: title,
		ContentHTML: "<p>" + title + "</p>", ContentText: title, Summary: title,
		ContentHash: sha256Hex(guid), PublishedAt: published, FetchedAt: fetched,
	}
}

// A feed item without a publish date must store the 0 sentinel (not the zero
// time in Unix seconds), sort by fetched_at, and still match date filters.
func TestUndatedArticleUsesFetchedAtForSorting(t *testing.T) {
	s, u := testStore(t)
	sub := testSubscription(t, s, u)
	fetched := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	dated := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	undated, err := s.UpsertArticle(sub.SourceID, testArticleInput("undated", "No date", time.Time{}, fetched))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertArticle(sub.SourceID, testArticleInput("dated", "Dated", dated, dated.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}

	var publishedAt int64
	if err := s.db.QueryRow(`SELECT published_at FROM articles WHERE id=?`, undated.ID).Scan(&publishedAt); err != nil {
		t.Fatal(err)
	}
	if publishedAt != 0 {
		t.Fatalf("undated article stored published_at=%d, want 0 sentinel", publishedAt)
	}

	page, err := s.ListArticles(ArticleFilter{UserID: u.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].ID != undated.ID {
		t.Fatalf("undated article should sort first by fetched_at, got %+v", page.Items)
	}
	if !page.Items[0].SortAt.Equal(fetched) {
		t.Fatalf("sort_at=%s want %s", page.Items[0].SortAt, fetched)
	}

	after := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	page, err = s.ListArticles(ArticleFilter{UserID: u.ID, Limit: 10, PublishedAfter: &after})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != undated.ID {
		t.Fatalf("published_after should keep only the undated (fetched 12-15) article, got %+v", page.Items)
	}

	before := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	page, err = s.ListArticles(ArticleFilter{UserID: u.ID, Limit: 10, Before: &before})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Title != "Dated" {
		t.Fatalf("published_before should keep only the dated article, got %+v", page.Items)
	}
}

// The same image URL twice in one body used to abort the whole batch on the
// article_media unique constraint.
func TestDuplicateImageDoesNotAbortBatch(t *testing.T) {
	s, u := testStore(t)
	sub := testSubscription(t, s, u)
	now := time.Now().UTC()
	body := `<p>a</p><img src="https://example.com/pic.png"><p>b</p><img src="https://example.com/pic.png">`

	before := testArticleInput("before", "Before", now, now)
	dup := testArticleInput("dup", "Dup", now, now)
	dup.ContentHTML = body
	dup.ContentHash = sha256Hex("dup-body")
	after := testArticleInput("after", "After", now, now)

	results, err := s.UpsertArticles(sub.SourceID, []ArticleInput{before, dup, after})
	if err != nil {
		t.Fatalf("duplicate image must not abort the batch: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("got %d results, want 3", len(results))
	}

	var mediaRows int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM article_media WHERE article_id=?`, results[1].ID).Scan(&mediaRows); err != nil {
		t.Fatal(err)
	}
	if mediaRows != 2 {
		t.Fatalf("article_media rows=%d, want 2 (one per <img>)", mediaRows)
	}

	article, err := s.GetArticle(u.ID, results[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(article.ContentHTML, "/api/v1/assets/"); n != 2 {
		t.Fatalf("both images should be rewritten, got %d in %s", n, article.ContentHTML)
	}
	// The articles around the duplicate must survive too.
	if _, err := s.GetArticle(u.ID, results[0].ID); err != nil {
		t.Fatalf("earlier article missing: %v", err)
	}
	if _, err := s.GetArticle(u.ID, results[2].ID); err != nil {
		t.Fatalf("later article missing: %v", err)
	}
}

// SetArticleStates must apply the whole batch and report per-item failures
// without rolling back the successful items.
func TestBatchArticleStateOutcomes(t *testing.T) {
	s, u := testStore(t)
	sub := testSubscription(t, s, u)
	now := time.Now().UTC()
	first, err := s.UpsertArticle(sub.SourceID, testArticleInput("a1", "A1", now, now))
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.UpsertArticle(sub.SourceID, testArticleInput("a2", "A2", now, now))
	if err != nil {
		t.Fatal(err)
	}

	read, starred := true, true
	outcomes, maxSeq, err := s.SetArticleStates(u.ID, []StateInput{
		{ArticleID: first.ID, IsRead: &read},
		{ArticleID: "does-not-exist", IsRead: &read},
		{ArticleID: "", IsRead: &read},
		{ArticleID: second.ID, IsStarred: &starred},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != 4 {
		t.Fatalf("got %d outcomes, want 4", len(outcomes))
	}
	if outcomes[0].Err != nil || !outcomes[0].State.IsRead || outcomes[0].State.Version != 1 {
		t.Fatalf("first item: %+v", outcomes[0])
	}
	if !errors.Is(outcomes[1].Err, ErrNotFound) {
		t.Fatalf("missing article should be ErrNotFound, got %v", outcomes[1].Err)
	}
	if !errors.Is(outcomes[2].Err, ErrInvalid) {
		t.Fatalf("blank article id should be ErrInvalid, got %v", outcomes[2].Err)
	}
	if outcomes[3].Err != nil || !outcomes[3].State.IsStarred {
		t.Fatalf("last item: %+v", outcomes[3])
	}
	if maxSeq <= 0 {
		t.Fatalf("expected a sync sequence, got %d", maxSeq)
	}

	updated, _, err := s.SetArticleState(u.ID, first.ID, &read, nil)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Version != 2 {
		t.Fatalf("second write should bump version to 2, got %d", updated.Version)
	}
	stored, err := s.GetArticleState(u.ID, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.IsRead || stored.Version != 2 {
		t.Fatalf("stored state=%+v", stored)
	}
}

// The change feed must hydrate articles, states, subscriptions and folders.
func TestChangesHydratesMixedEntities(t *testing.T) {
	s, u := testStore(t)
	folder, err := s.CreateFolder(u.ID, "Tech", 0)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/feed.xml", FolderID: &folder.ID})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	created, err := s.UpsertArticle(sub.SourceID, testArticleInput("h1", "Hydrated", now, now))
	if err != nil {
		t.Fatal(err)
	}
	read := true
	if _, _, err := s.SetArticleState(u.ID, created.ID, &read, nil); err != nil {
		t.Fatal(err)
	}
	renamed := "Tech 2"
	if _, err := s.UpdateFolder(u.ID, folder.ID, &renamed, nil, nil); err != nil {
		t.Fatal(err)
	}

	page, err := s.Changes(u.ID, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	var sawArticle, sawState, sawSubscription, sawFolder bool
	for _, c := range page.Changes {
		switch c.Type {
		case "article":
			if c.Article != nil && c.Article.ID == created.ID && c.Op == "upsert" {
				sawArticle = true
			}
		case "article_state":
			if c.State != nil && c.State.ArticleID == created.ID && c.State.IsRead {
				sawState = true
			}
		case "subscription":
			if c.Subscription != nil && c.Subscription.ID == sub.ID {
				sawSubscription = true
			}
		case "folder":
			if c.Folder != nil && c.Folder.ID == folder.ID && c.Folder.Name == renamed {
				sawFolder = true
			}
		}
	}
	if !sawArticle || !sawState || !sawSubscription || !sawFolder {
		t.Fatalf("missing hydration: article=%v state=%v subscription=%v folder=%v",
			sawArticle, sawState, sawSubscription, sawFolder)
	}
}

// Opening an older database must repair the zero-date sentinel and install the
// global sort index (migrateV7).
func TestMigrateV7RepairsAndIndexes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "migrate.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.EnsureAdmin("migrate@example.com", "migrate12345")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/legacy.xml"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.UpsertArticle(sub.SourceID, testArticleInput("legacy", "Legacy", time.Time{}, time.Now().UTC()))
	if err != nil {
		t.Fatal(err)
	}
	// Roll the database back to look like a v6 install with the old sentinel.
	if _, err := s.db.Exec(`DROP INDEX articles_global_sort_idx`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM schema_migrations WHERE version>=7`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE articles SET published_at=-62135596800 WHERE id=?`, res.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })

	var publishedAt int64
	if err := reopened.db.QueryRow(`SELECT published_at FROM articles WHERE id=?`, res.ID).Scan(&publishedAt); err != nil {
		t.Fatal(err)
	}
	if publishedAt != 0 {
		t.Fatalf("legacy sentinel not repaired: published_at=%d", publishedAt)
	}
	var indexes int
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='articles_global_sort_idx'`).Scan(&indexes); err != nil {
		t.Fatal(err)
	}
	if indexes != 1 {
		t.Fatalf("articles_global_sort_idx missing after migration")
	}
	var hiddenTable int
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='hidden_articles'`).Scan(&hiddenTable); err != nil {
		t.Fatal(err)
	}
	if hiddenTable != 1 {
		t.Fatalf("hidden_articles missing after v8 migration")
	}
	var version int
	if err := reopened.db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 8 {
		t.Fatalf("schema version=%d, want 8", version)
	}
}
