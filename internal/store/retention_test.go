package store

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func createTestUser(t *testing.T, s *Store, email string) User {
	t.Helper()
	u, err := s.CreateUser(email, "password12345", "user")
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func createArticleAt(t *testing.T, s *Store, sourceID, guid, title string, published time.Time, body string) UpsertResult {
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

func updateSubscriptionPolicy(t *testing.T, s *Store, userID, subID string, retention, maxArticles *int) Subscription {
	t.Helper()
	sub, err := s.UpdateSubscription(userID, subID, UpdateSubscriptionParams{
		RetentionDays: retention, MaxArticles: maxArticles,
	})
	if err != nil {
		t.Fatal(err)
	}
	return sub
}

func articleIDs(t *testing.T, s *Store, userID string) map[string]bool {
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

func TestSubscriptionAndFolderOptimisticVersionIsAtomic(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/version.xml"})
	if err != nil {
		t.Fatal(err)
	}
	folder, err := s.CreateFolder(u.ID, "Original", 0)
	if err != nil {
		t.Fatal(err)
	}
	v1 := 1
	title := "first"
	titlePtr := &title
	if _, err := s.UpdateSubscription(u.ID, sub.ID, UpdateSubscriptionParams{Title: &titlePtr, Version: &v1}); err != nil {
		t.Fatal(err)
	}
	staleTitle := "stale"
	staleTitlePtr := &staleTitle
	v1copy := 1
	if _, err := s.UpdateSubscription(u.ID, sub.ID, UpdateSubscriptionParams{Title: &staleTitlePtr, Version: &v1copy}); !errors.Is(err, ErrConflict) {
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
	if _, err := s.UpdateFolder(u.ID, folder.ID, &name, nil, &v1); err != nil {
		t.Fatal(err)
	}
	staleName := "stale"
	if _, err := s.UpdateFolder(u.ID, folder.ID, &staleName, nil, &v1); !errors.Is(err, ErrConflict) {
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

func TestConcurrentSubscriptionUpdatesAllowOneWinner(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/concurrent.xml"})
	if err != nil {
		t.Fatal(err)
	}
	const writers = 8
	start := make(chan struct{})
	errs := make(chan error, writers)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			title := "writer-" + string(rune('a'+i))
			titlePtr := &title
			v := 1
			_, err := s.UpdateSubscription(u.ID, sub.ID, UpdateSubscriptionParams{Title: &titlePtr, Version: &v})
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	successes, conflicts := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrConflict):
			conflicts++
		default:
			t.Fatalf("unexpected update error: %v", err)
		}
	}
	if successes != 1 || conflicts != writers-1 {
		t.Fatalf("successes=%d conflicts=%d, want 1/%d", successes, conflicts, writers-1)
	}
	got, err := s.GetSubscription(u.ID, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 2 {
		t.Fatalf("version=%d, want 2", got.Version)
	}
}

func TestRetentionHidesPerUserAndPurgesOnlyWhenNobodyCanSee(t *testing.T) {
	s, admin := testStore(t)
	member := createTestUser(t, s, "member@example.com")
	subA, err := s.CreateSubscription(admin.ID, CreateSubscriptionParams{URL: "https://example.com/shared.xml"})
	if err != nil {
		t.Fatal(err)
	}
	subB, err := s.CreateSubscription(member.ID, CreateSubscriptionParams{URL: "https://example.com/shared.xml"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	old := createArticleAt(t, s, subA.SourceID, "old", "Old", now.Add(-30*24*time.Hour), "old body")
	starredOld := createArticleAt(t, s, subA.SourceID, "starred", "Starred", now.Add(-30*24*time.Hour), "keep me")
	recent := createArticleAt(t, s, subA.SourceID, "recent", "Recent", now, "recent body")
	star := true
	if _, _, err := s.SetArticleState(admin.ID, starredOld.ID, nil, &star); err != nil {
		t.Fatal(err)
	}

	// Simulate a policy written before this version or by an external worker;
	// the periodic maintenance pass must converge it without a PATCH.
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
	visibleA := articleIDs(t, s, admin.ID)
	if visibleA[old.ID] || !visibleA[starredOld.ID] || !visibleA[recent.ID] {
		t.Fatalf("unexpected A visibility: old=%v starred=%v recent=%v", visibleA[old.ID], visibleA[starredOld.ID], visibleA[recent.ID])
	}
	if _, err := s.GetArticle(admin.ID, old.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("hidden article detail: %v", err)
	}
	visibleB := articleIDs(t, s, member.ID)
	if len(visibleB) != 3 || !visibleB[old.ID] {
		t.Fatalf("A retention leaked into B: %v", visibleB)
	}
	subA, err = s.GetSubscription(admin.ID, subA.ID)
	if err != nil {
		t.Fatal(err)
	}
	if subA.UnreadCount != 2 {
		t.Fatalf("unread count after retention=%d, want 2", subA.UnreadCount)
	}
	changes, err := s.Changes(admin.ID, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	var sawTombstone bool
	for _, c := range changes.Changes {
		if c.Type == "article" && c.ID == old.ID && c.Op == "delete" {
			sawTombstone = true
		}
	}
	if !sawTombstone {
		t.Fatal("retention did not emit article delete")
	}

	// B still subscribes, so the shared global row must survive.
	purged, err := s.purgeOrphanArticles()
	if err != nil || purged != 0 {
		t.Fatalf("shared article purged: n=%d err=%v", purged, err)
	}
	if err := s.DeleteSubscription(member.ID, subB.ID); err != nil {
		t.Fatal(err)
	}
	purged, err = s.purgeOrphanArticles()
	if err != nil {
		t.Fatal(err)
	}
	if purged != 1 {
		t.Fatalf("purged=%d, want only the globally unreferenced old article", purged)
	}
	var globalCount int
	if err := s.DB().QueryRow(`SELECT COUNT(*) FROM articles WHERE id=?`, old.ID).Scan(&globalCount); err != nil {
		t.Fatal(err)
	}
	if globalCount != 0 {
		t.Fatal("orphan article was not physically removed")
	}

	// A later feed copy with the same GUID must not bypass the hidden record.
	reborn := createArticleAt(t, s, subA.SourceID, "old", "Old again", now.Add(-30*24*time.Hour), "new body")
	if articleIDs(t, s, admin.ID)[reborn.ID] {
		t.Fatal("re-ingested hidden GUID became visible")
	}
}

func TestMaxArticlesKeepsNewestAndZeroMeansUnlimited(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/max.xml"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	var ids []string
	for i := 0; i < 4; i++ {
		res := createArticleAt(t, s, sub.SourceID, "g"+string(rune('a'+i)), "A", now.Add(time.Duration(i)*time.Hour), "body")
		ids = append(ids, res.ID)
	}
	if _, err := s.DB().Exec(`UPDATE subscriptions SET max_articles=2 WHERE id=?`, sub.ID); err != nil {
		t.Fatal(err)
	}
	report, err := s.EnforceUserPolicies(u.ID)
	if err != nil || report.Hidden != 2 {
		t.Fatalf("report=%+v err=%v", report, err)
	}
	visible := articleIDs(t, s, u.ID)
	if len(visible) != 2 || !visible[ids[2]] || !visible[ids[3]] || visible[ids[0]] || visible[ids[1]] {
		t.Fatalf("max_articles kept wrong rows: %v", visible)
	}

	zero := 0
	updateSubscriptionPolicy(t, s, u.ID, sub.ID, nil, &zero)
	if _, err := s.EnforceUserPolicies(u.ID); err != nil {
		t.Fatal(err)
	}
	if len(articleIDs(t, s, u.ID)) != 2 {
		t.Fatal("unlimited setting must not resurrect or further hide rows")
	}
	invalid := -1
	if _, err := s.UpdateSubscription(u.ID, sub.ID, UpdateSubscriptionParams{MaxArticles: &invalid}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("negative max accepted: %v", err)
	}
}

func TestMaxArticlesUsesFullWindowButKeepsStarred(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/max-starred.xml"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	old := createArticleAt(t, s, sub.SourceID, "old-unstarred", "Old", now, "body")
	newerStar := createArticleAt(t, s, sub.SourceID, "newer-star", "Star", now.Add(time.Hour), "body")
	newestStar := createArticleAt(t, s, sub.SourceID, "newest-star", "Star", now.Add(2*time.Hour), "body")
	star := true
	for _, id := range []string{newerStar.ID, newestStar.ID} {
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
	visible := articleIDs(t, s, u.ID)
	if visible[old.ID] || !visible[newerStar.ID] || !visible[newestStar.ID] {
		t.Fatalf("full-window max policy produced wrong visibility: %v", visible)
	}
}

func TestQuotaEvictsOldestUnstarredUntilBelowLimit(t *testing.T) {
	s, admin := testStore(t)
	sub, err := s.CreateSubscription(admin.ID, CreateSubscriptionParams{URL: "https://example.com/quota.xml"})
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	updateSubscriptionPolicy(t, s, admin.ID, sub.ID, &zero, &zero)
	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		createArticleAt(t, s, sub.SourceID, "q"+string(rune('a'+i)), "Q", now.Add(time.Duration(i)*time.Hour), "0123456789")
	}
	usedBefore, err := s.UserUsage(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if usedBefore == 0 {
		t.Fatal("expected measurable body usage")
	}
	batch, err := s.usersUsage([]string{admin.ID})
	if err != nil {
		t.Fatal(err)
	}
	if batch[admin.ID] != usedBefore {
		t.Fatalf("batch usage=%d, single usage=%d", batch[admin.ID], usedBefore)
	}
	quota := usedBefore * 2 / 3
	if _, err := s.UpdateUser(admin.ID, UserUpdate{QuotaBytes: &quota}); err != nil {
		// Admin self-update of quota is allowed at the store layer; this assertion
		// also documents that the last-admin guard is unrelated to quota.
		t.Fatal(err)
	}
	usedAfter, err := s.UserUsage(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if usedAfter > quota {
		t.Fatalf("usage=%d still exceeds quota=%d", usedAfter, quota)
	}
	if len(articleIDs(t, s, admin.ID)) >= 3 {
		t.Fatalf("quota did not evict anything; usage=%d", usedAfter)
	}
}
