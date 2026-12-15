package store

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func ptr[T any](v T) *T { return &v }

func newUser(t *testing.T, s *Store, email string) User {
	t.Helper()
	u, err := s.CreateUser(email, "password12345", "user")
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func addArticle(t *testing.T, s *Store, sourceID, guid, title string, published time.Time, body string) UpsertResult {
	t.Helper()
	res, err := s.UpsertArticle(sourceID, ArticleInput{
		GUID: guid, GUIDPolicy: "id", URL: "https://example.com/" + guid,
		Title: title, PublishedAt: published, FetchedAt: time.Now().UTC(),
		ContentHTML: "<p>" + body + "</p>", ContentText: body, Summary: body,
		ContentHash: "hash-" + guid + "-" + title,
	})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func visibleIDs(t *testing.T, s *Store, userID string) map[string]bool {
	t.Helper()
	page, err := s.ListArticles(ArticleFilter{UserID: userID, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]bool, len(page.Items))
	for _, a := range page.Items {
		out[a.ID] = true
	}
	return out
}

func TestFolderAndSubscriptionVersionConflict(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/version.xml"})
	if err != nil {
		t.Fatal(err)
	}
	folder, err := s.CreateFolder(u.ID, "Original", 0)
	if err != nil {
		t.Fatal(err)
	}
	title, stale := "first", "stale"
	titlePtr, stalePtr := &title, &stale
	if _, err := s.UpdateSubscription(u.ID, sub.ID, UpdateSubscriptionParams{Title: &titlePtr, Version: ptr(1)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateSubscription(u.ID, sub.ID, UpdateSubscriptionParams{Title: &stalePtr, Version: ptr(1)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale subscription update: %v", err)
	}
	got, err := s.GetSubscription(u.ID, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "first" || got.Version != 2 {
		t.Fatalf("stale update overwrote subscription: %+v", got)
	}

	name := "renamed"
	if _, err := s.UpdateFolder(u.ID, folder.ID, &name, nil, ptr(1)); err != nil {
		t.Fatal(err)
	}
	staleName := "stale"
	if _, err := s.UpdateFolder(u.ID, folder.ID, &staleName, nil, ptr(1)); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale folder update: %v", err)
	}
	folders, err := s.ListFolders(u.ID)
	if err != nil || len(folders) != 1 {
		t.Fatal(err)
	}
	if folders[0].Name != "renamed" || folders[0].Version != 2 {
		t.Fatalf("stale folder update overwrote name: %+v", folders[0])
	}
}

func TestConcurrentSubscriptionUpdateHasOneWinner(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/concurrent.xml"})
	if err != nil {
		t.Fatal(err)
	}
	const writers = 8
	start := make(chan struct{})
	results := make(chan error, writers)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			title := "writer-" + string(rune('a'+i))
			titlePtr := &title
			_, err := s.UpdateSubscription(u.ID, sub.ID, UpdateSubscriptionParams{Title: &titlePtr, Version: ptr(1)})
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
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if successes != 1 || conflicts != writers-1 {
		t.Fatalf("successes=%d conflicts=%d, want 1/%d", successes, conflicts, writers-1)
	}
	got, err := s.GetSubscription(u.ID, sub.ID)
	if err != nil || got.Version != 2 {
		t.Fatalf("version=%d err=%v", got.Version, err)
	}
}

func TestRetentionIsPerUserAndPurgesOnlyWhenNobodyCanSee(t *testing.T) {
	s, admin := testStore(t)
	member := newUser(t, s, "member@example.com")
	subA, err := s.CreateSubscription(admin.ID, CreateSubscriptionParams{URL: "https://example.com/shared.xml"})
	if err != nil {
		t.Fatal(err)
	}
	subB, err := s.CreateSubscription(member.ID, CreateSubscriptionParams{URL: "https://example.com/shared.xml"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	old := addArticle(t, s, subA.SourceID, "old", "Old", now.Add(-30*24*time.Hour), "old body")
	starred := addArticle(t, s, subA.SourceID, "starred", "Starred", now.Add(-30*24*time.Hour), "keep me")
	recent := addArticle(t, s, subA.SourceID, "recent", "Recent", now, "recent body")
	star := true
	if _, _, err := s.SetArticleState(admin.ID, starred.ID, nil, &star); err != nil {
		t.Fatal(err)
	}
	// Simulate a policy written before this version or by an external worker.
	if _, err := s.DB().Exec(`UPDATE subscriptions SET retention_days=7 WHERE id=?`, subA.ID); err != nil {
		t.Fatal(err)
	}
	report, err := s.EnforceUserPolicies(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if report.Hidden != 1 {
		t.Fatalf("hidden=%d, want 1", report.Hidden)
	}
	visA := visibleIDs(t, s, admin.ID)
	if visA[old.ID] || !visA[starred.ID] || !visA[recent.ID] {
		t.Fatalf("unexpected admin visibility: old=%v starred=%v recent=%v", visA[old.ID], visA[starred.ID], visA[recent.ID])
	}
	if _, err := s.GetArticle(admin.ID, old.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("hidden article detail: %v", err)
	}
	if visB := visibleIDs(t, s, member.ID); len(visB) != 3 || !visB[old.ID] {
		t.Fatalf("admin retention leaked into member: %v", visB)
	}
	subA, err = s.GetSubscription(admin.ID, subA.ID)
	if err != nil {
		t.Fatal(err)
	}
	if subA.UnreadCount != 2 {
		t.Fatalf("unread=%d, want 2", subA.UnreadCount)
	}
	changes, err := s.Changes(admin.ID, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	sawDelete := false
	for _, c := range changes.Changes {
		if c.Type == "article" && c.ID == old.ID && c.Op == "delete" {
			sawDelete = true
		}
	}
	if !sawDelete {
		t.Fatal("retention did not emit article delete")
	}

	// Member still subscribes, so the shared global row must survive.
	if purged, err := s.purgeOrphanArticles(); err != nil || purged != 0 {
		t.Fatalf("shared article purged: n=%d err=%v", purged, err)
	}
	if err := s.DeleteSubscription(member.ID, subB.ID); err != nil {
		t.Fatal(err)
	}
	purged, err := s.purgeOrphanArticles()
	if err != nil {
		t.Fatal(err)
	}
	if purged != 1 {
		t.Fatalf("purged=%d, want 1", purged)
	}
	var global int
	if err := s.DB().QueryRow(`SELECT COUNT(*) FROM articles WHERE id=?`, old.ID).Scan(&global); err != nil {
		t.Fatal(err)
	}
	if global != 0 {
		t.Fatal("orphan article was not removed")
	}

	// A re-ingested copy with the same GUID must stay hidden for the user.
	reborn := addArticle(t, s, subA.SourceID, "old", "Old again", now.Add(-30*24*time.Hour), "new body")
	if visibleIDs(t, s, admin.ID)[reborn.ID] {
		t.Fatal("re-ingested hidden GUID became visible")
	}
}

func TestMaxArticlesUsesFullWindowAndKeepsStarred(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/max.xml"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	old := addArticle(t, s, sub.SourceID, "old", "Old", now, "body")
	newer := addArticle(t, s, sub.SourceID, "newer", "Newer", now.Add(time.Hour), "body")
	newest := addArticle(t, s, sub.SourceID, "newest", "Newest", now.Add(2*time.Hour), "body")
	star := true
	for _, id := range []string{newer.ID, newest.ID} {
		if _, _, err := s.SetArticleState(u.ID, id, nil, &star); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DB().Exec(`UPDATE subscriptions SET max_articles=1 WHERE id=?`, sub.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnforceUserPolicies(u.ID); err != nil {
		t.Fatal(err)
	}
	vis := visibleIDs(t, s, u.ID)
	if vis[old.ID] || !vis[newer.ID] || !vis[newest.ID] {
		t.Fatalf("max_articles window wrong: %v", vis)
	}

	unlimited := 0
	if _, err := s.UpdateSubscription(u.ID, sub.ID, UpdateSubscriptionParams{MaxArticles: &unlimited}); err != nil {
		t.Fatal(err)
	}
	if len(visibleIDs(t, s, u.ID)) != 2 {
		t.Fatal("unlimited must not resurrect evicted rows")
	}
	negative := -1
	if _, err := s.UpdateSubscription(u.ID, sub.ID, UpdateSubscriptionParams{MaxArticles: &negative}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("negative max accepted: %v", err)
	}
}

func TestQuotaEvictsOldestUnstarred(t *testing.T) {
	s, admin := testStore(t)
	sub, err := s.CreateSubscription(admin.ID, CreateSubscriptionParams{URL: "https://example.com/quota.xml"})
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	if _, err := s.UpdateSubscription(admin.ID, sub.ID, UpdateSubscriptionParams{RetentionDays: &zero, MaxArticles: &zero}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		addArticle(t, s, sub.SourceID, "q"+string(rune('a'+i)), "Q", now.Add(time.Duration(i)*time.Hour), "0123456789")
	}
	usedBefore, err := s.UserUsage(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if usedBefore == 0 {
		t.Fatal("expected measurable usage")
	}
	batch, err := s.usersUsage([]string{admin.ID})
	if err != nil {
		t.Fatal(err)
	}
	if batch[admin.ID] != usedBefore {
		t.Fatalf("batch usage=%d single=%d", batch[admin.ID], usedBefore)
	}
	quota := usedBefore * 2 / 3
	if _, err := s.UpdateUser(admin.ID, UserUpdate{QuotaBytes: &quota}); err != nil {
		t.Fatal(err)
	}
	usedAfter, err := s.UserUsage(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if usedAfter > quota {
		t.Fatalf("usage=%d still above quota=%d", usedAfter, quota)
	}
	if len(visibleIDs(t, s, admin.ID)) >= 3 {
		t.Fatal("quota did not evict any article")
	}
}

func TestGetArticlesByIDsBatchesAndPreservesOrder(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/batch.xml"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	a := addArticle(t, s, sub.SourceID, "b1", "One", now, "one")
	b := addArticle(t, s, sub.SourceID, "b2", "Two", now, `<p>two</p><img src="/x.png">`)
	items, missing, err := s.GetArticlesByIDs(u.ID, []string{b.ID, "does-not-exist", a.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || len(missing) != 1 || missing[0] != "does-not-exist" {
		t.Fatalf("items=%d missing=%v", len(items), missing)
	}
	if items[0].ID != b.ID || items[1].ID != a.ID {
		t.Fatalf("order not preserved: %s %s", items[0].ID, items[1].ID)
	}
	if items[0].ContentHTML == "" || items[0].ContentETag == "" {
		t.Fatalf("batch body not hydrated: %+v", items[0].ArticleSummary)
	}
	if len(items[0].Assets) != 1 {
		t.Fatalf("batch assets=%d, want 1", len(items[0].Assets))
	}
}
