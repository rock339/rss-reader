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
