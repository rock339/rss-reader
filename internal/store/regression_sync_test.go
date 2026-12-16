package store

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestSubscriptionUpdateConcurrentVersionIsAtomic(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/concurrent.xml"})
	if err != nil {
		t.Fatal(err)
	}
	version := sub.Version
	const n = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			paused := i%2 == 0
			_, err := s.UpdateSubscription(u.ID, sub.ID, UpdateSubscriptionParams{Version: &version, Paused: &paused})
			results <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)
	successes, conflicts := 0, 0
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrConflict):
			conflicts++
		default:
			t.Fatalf("unexpected update error: %v", err)
		}
	}
	if successes != 1 || conflicts != n-1 {
		t.Fatalf("successes=%d conflicts=%d, want 1/%d", successes, conflicts, n-1)
	}
	got, err := s.GetSubscription(u.ID, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != version+1 {
		t.Fatalf("version=%d want %d", got.Version, version+1)
	}
}

func TestSubscriptionPatchDoesNotPinFeedTitle(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/title.xml"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE feed_sources SET title='Feed title' WHERE id=?`, sub.SourceID); err != nil {
		t.Fatal(err)
	}
	paused := true
	updated, err := s.UpdateSubscription(u.ID, sub.ID, UpdateSubscriptionParams{Paused: &paused})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Title != "Feed title" {
		t.Fatalf("display title=%q", updated.Title)
	}
	var custom string
	if err := s.db.QueryRow(`SELECT COALESCE(custom_title,'') FROM subscriptions WHERE id=?`, sub.ID).Scan(&custom); err != nil {
		t.Fatal(err)
	}
	if custom != "" {
		t.Fatalf("unrelated patch pinned custom title %q", custom)
	}
	title := "My title"
	titlePtr := &title
	updated, err = s.UpdateSubscription(u.ID, sub.ID, UpdateSubscriptionParams{Title: &titlePtr})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Title != title {
		t.Fatalf("custom title=%q want %q", updated.Title, title)
	}
	var nullTitle *string
	updated, err = s.UpdateSubscription(u.ID, sub.ID, UpdateSubscriptionParams{Title: &nullTitle})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Title != "Feed title" {
		t.Fatalf("cleared title=%q want feed title", updated.Title)
	}
}

func TestUnreadCountFollowsStateAndMarkAllRead(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/unread.xml"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := 0; i < 3; i++ {
		res, err := s.UpsertArticle(sub.SourceID, ArticleInput{
			GUID: fmt.Sprintf("u%d", i), GUIDPolicy: "id", URL: fmt.Sprintf("https://example.com/u%d", i),
			Title: "U", ContentHash: fmt.Sprintf("h%d", i), PublishedAt: time.Unix(int64(100+i), 0),
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.ID)
	}
	updated, err := s.GetSubscription(u.ID, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.UnreadCount != 3 {
		t.Fatalf("initial unread=%d want 3", updated.UnreadCount)
	}
	read := true
	if _, _, err := s.SetArticleState(u.ID, ids[0], &read, nil); err != nil {
		t.Fatal(err)
	}
	updated, _ = s.GetSubscription(u.ID, sub.ID)
	if updated.UnreadCount != 2 {
		t.Fatalf("after read unread=%d want 2", updated.UnreadCount)
	}
	before := time.Now().Add(time.Hour)
	bulk, _, err := s.MarkAllRead(u.ID, nil, &sub.ID, before)
	if err != nil {
		t.Fatal(err)
	}
	if bulk.Updated != 3 {
		t.Fatalf("bulk updated=%d want all 3 in scope", bulk.Updated)
	}
	updated, _ = s.GetSubscription(u.ID, sub.ID)
	if updated.UnreadCount != 0 {
		t.Fatalf("after mark-all unread=%d want 0", updated.UnreadCount)
	}
}

func TestBootstrapSnapshotSurvivesLaterUpdates(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/snapshot.xml"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 105; i++ {
		_, err := s.UpsertArticle(sub.SourceID, ArticleInput{
			GUID: fmt.Sprintf("snap-%d", i), GUIDPolicy: "id", ContentHash: fmt.Sprintf("h-%d", i),
			Title: "Original", PublishedAt: time.Unix(int64(1000+i), 0),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.Bootstrap(u.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if first.NextCursor == nil || len(first.Articles) != 100 {
		t.Fatalf("first page len=%d cursor=%v", len(first.Articles), first.NextCursor)
	}
	// Update an article on the unread second page, including its sort key.
	var hiddenID string
	if err := s.db.QueryRow(`SELECT article_id FROM sync_snapshot_articles WHERE snapshot_id=? ORDER BY sort_ts ASC LIMIT 1`, first.SnapshotID).Scan(&hiddenID); err != nil {
		t.Fatal(err)
	}
	var guid string
	if err := s.db.QueryRow(`SELECT guid FROM articles WHERE id=?`, hiddenID).Scan(&guid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertArticle(sub.SourceID, ArticleInput{
		GUID: guid, GUIDPolicy: "id", ContentHash: "changed", Title: "Changed", PublishedAt: time.Now().Add(48 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	second, err := s.Bootstrap(u.ID, first.SnapshotID, *first.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Articles) != 5 {
		t.Fatalf("second page len=%d want 5", len(second.Articles))
	}
	// Hiding a not-yet-read page member must not remove it from the fixed
	// snapshot. This simulates retention/quota running between pages.
	if _, err := s.db.Exec(`UPDATE user_article_states SET hidden_at=? WHERE user_id=? AND article_id=?`,
		unix(time.Now()), u.ID, hiddenID); err != nil {
		t.Fatal(err)
	}
	second, err = s.Bootstrap(u.ID, first.SnapshotID, *first.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Articles) != 5 {
		t.Fatalf("hidden article disappeared from fixed snapshot: len=%d", len(second.Articles))
	}
	found := false
	for _, a := range second.Articles {
		if a.ID == hiddenID {
			found = true
		}
	}
	if !found {
		t.Fatal("updated article disappeared from the fixed bootstrap snapshot")
	}
}

func TestUnchangedArticleDoesNotTouchUpdatedAt(t *testing.T) {
	s, u := testStore(t)
	sub, _ := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/unchanged.xml"})
	in := ArticleInput{GUID: "same", GUIDPolicy: "id", ContentHash: "same-hash", Title: "T"}
	first, err := s.UpsertArticle(sub.SourceID, in)
	if err != nil {
		t.Fatal(err)
	}
	var before int64
	if err := s.db.QueryRow(`SELECT updated_at FROM articles WHERE id=?`, first.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return time.Now().Add(time.Hour) }
	second, err := s.UpsertArticle(sub.SourceID, in)
	if err != nil {
		t.Fatal(err)
	}
	if second.Updated {
		t.Fatal("identical article reported as updated")
	}
	var after int64
	if err := s.db.QueryRow(`SELECT updated_at FROM articles WHERE id=?`, first.ID).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatalf("updated_at moved from %d to %d without a sync event", before, after)
	}
}
