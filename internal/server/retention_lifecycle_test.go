package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestSubscriptionVersionConflictAndUnlimitedPolicy(t *testing.T) {
	_, ts := testApp(t)
	tok := token(t, ts)

	res, data := call(t, ts, "POST", "/subscriptions", tok, map[string]any{
		"url": "https://example.com/policy.xml", "retention_days": 0, "max_articles": 0,
	})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create subscription: %d %s", res.StatusCode, data)
	}
	var created struct {
		ID            string `json:"id"`
		Version       int    `json:"version"`
		RetentionDays int    `json:"retention_days"`
		MaxArticles   int    `json:"max_articles"`
	}
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatal(err)
	}
	if created.RetentionDays != 0 || created.MaxArticles != 0 {
		t.Fatalf("explicit zero must mean unlimited: %+v", created)
	}

	title := "renamed"
	res, data = call(t, ts, "PATCH", "/subscriptions/"+created.ID, tok,
		map[string]any{"title": title}, "If-Match", "1")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("first update: %d %s", res.StatusCode, data)
	}
	res, data = call(t, ts, "PATCH", "/subscriptions/"+created.ID, tok,
		map[string]any{"title": "stale"}, "If-Match", "1")
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("stale update status=%d body=%s", res.StatusCode, data)
	}
	var problem map[string]any
	if err := json.Unmarshal(data, &problem); err != nil {
		t.Fatal(err)
	}
	if code, _ := problem["code"].(string); code != "version_conflict" {
		t.Fatalf("code=%v, want version_conflict", problem["code"])
	}
}

func TestCloseWaitsForDetachedBackgroundWork(t *testing.T) {
	app, _ := testApp(t)
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	if !app.startBackground(func(context.Context) {
		close(started)
		<-release
		close(finished)
	}) {
		t.Fatal("background task rejected")
	}
	<-started
	closed := make(chan error, 1)
	go func() { closed <- app.Close() }()
	select {
	case err := <-closed:
		t.Fatalf("Close returned before background work finished: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	select {
	case <-finished:
		t.Fatal("task finished before release")
	default:
	}
	close(release)
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not finish after task release")
	}
	if app.startBackground(func(context.Context) {}) {
		t.Fatal("new background work accepted after Close")
	}
}
