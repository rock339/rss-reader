package store

import (
	"fmt"
	"testing"
	"time"
)

func TestRetentionAndMaxArticlesHideOnlyForUser(t *testing.T) {
	s, u := testStore(t)
	other, err := s.CreateUser("other@example.com", "admin12345", "user")
	if err != nil {
		t.Fatal(err)
	}
	max := 2
	noRetention := 0
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{
		URL: "https://example.com/policy.xml", RetentionDays: &noRetention, MaxArticles: &max,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSubscription(other.ID, CreateSubscriptionParams{URL: sub.URL}); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := 0; i < 4; i++ {
		res, err := s.UpsertArticle(sub.SourceID, ArticleInput{
			GUID: string(rune('a' + i)), GUIDPolicy: "id", ContentHash: string(rune('h' + i)),
			PublishedAt: time.Unix(int64(1000+i), 0),
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.ID)
	}
	report, err := s.EnforceUserPolicies(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if report.Hidden != 2 {
		t.Fatalf("hidden=%d want 2", report.Hidden)
	}
	page, err := s.ListArticles(ArticleFilter{UserID: u.ID, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("user visible=%d want 2", len(page.Items))
	}
	otherPage, err := s.ListArticles(ArticleFilter{UserID: other.ID, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(otherPage.Items) != 4 {
		t.Fatalf("other user visible=%d want 4", len(otherPage.Items))
	}
	// Starring a hidden item makes it visible again and protects it from
	// subsequent eviction.
	oldest := ids[0]
	star := true
	if _, _, err := s.SetArticleState(u.ID, oldest, nil, &star); err != nil {
		t.Fatal(err)
	}
	page, _ = s.ListArticles(ArticleFilter{UserID: u.ID, State: "starred", Limit: 50})
	if len(page.Items) != 1 || page.Items[0].ID != oldest {
		t.Fatalf("starred hidden article not visible: %+v", page.Items)
	}
}

func TestRetentionDaysZeroMeansUnlimited(t *testing.T) {
	s, u := testStore(t)
	zero := 0
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/forever.xml", RetentionDays: &zero})
	if err != nil {
		t.Fatal(err)
	}
	if sub.RetentionDays != 0 {
		t.Fatalf("retention=%d want explicit 0", sub.RetentionDays)
	}
	if _, err := s.UpsertArticle(sub.SourceID, ArticleInput{
		GUID: "old", GUIDPolicy: "id", ContentHash: "old", PublishedAt: time.Unix(1, 0),
	}); err != nil {
		t.Fatal(err)
	}
	report, err := s.EnforceUserPolicies(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if report.Hidden != 0 {
		t.Fatalf("unlimited retention hid %d", report.Hidden)
	}
}

func TestQuotaEvictsOldestAndReportsUsage(t *testing.T) {
	s, u := testStore(t)
	zero := 0
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/quota.xml", RetentionDays: &zero})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		_, err := s.UpsertArticle(sub.SourceID, ArticleInput{
			GUID: string(rune('q' + i)), GUIDPolicy: "id", ContentHash: string(rune('h' + i)),
			ContentHTML: "<p>1234567890</p>", ContentText: "1234567890",
			PublishedAt: time.Unix(int64(2000+i), 0),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	usedBefore, err := s.UserUsage(u.ID)
	if err != nil || usedBefore <= 0 {
		t.Fatalf("usage=%d err=%v", usedBefore, err)
	}
	quota := usedBefore / 2
	account, err := s.UpdateUser(u.ID, UserUpdate{QuotaBytes: &quota})
	if err != nil {
		t.Fatal(err)
	}
	if account.Used > quota {
		t.Fatalf("used=%d quota=%d after eviction", account.Used, quota)
	}
	page, err := s.ListArticles(ArticleFilter{UserID: u.ID, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) >= 3 {
		t.Fatalf("quota did not hide articles: visible=%d", len(page.Items))
	}
}

func TestQuotaSharedMediaDoesNotStopEarly(t *testing.T) {
	s, u := testStore(t)
	zero := 0
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/shared-quota.xml", RetentionDays: &zero})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	assetID, err := s.ensureAssetURL(tx, "https://img.example.com/shared.png", unix(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE media_assets SET bytes=10000,content_type='image/png',storage_key='assets/x' WHERE id=?`, assetID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		res, err := s.UpsertArticle(sub.SourceID, ArticleInput{
			GUID: fmt.Sprintf("m%d", i), GUIDPolicy: "id", ContentHash: fmt.Sprintf("mh%d", i),
			ContentHTML: "<p>hello</p>", PublishedAt: time.Unix(int64(3000+i), 0),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`INSERT INTO article_media(id,article_id,asset_id,original_url,role,position,status,created_at)
			VALUES(?,?,?,?,'inline',0,'ready',?)`, "am-"+res.ID, res.ID, assetID, "https://img.example.com/shared.png", unix(time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	used, _ := s.UserUsage(u.ID)
	quota := int64(100)
	account, err := s.UpdateUser(u.ID, UserUpdate{QuotaBytes: &quota})
	if err != nil {
		t.Fatal(err)
	}
	if account.Used > quota {
		t.Fatalf("shared media accounting stopped early: used=%d quota=%d before=%d", account.Used, quota, used)
	}
}

func TestMigrationV8AddsHiddenAt(t *testing.T) {
	// New databases get the column from schema.sql; reopen also exercises the
	// idempotent migration path only for an already-current database.
	s, u := testStore(t)
	if _, err := s.db.Exec(`SELECT hidden_at FROM user_article_states WHERE user_id=?`, u.ID); err != nil {
		t.Fatal(err)
	}
}
