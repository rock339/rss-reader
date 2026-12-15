package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSubscriptionVersionConflictOverHTTP(t *testing.T) {
	_, ts := testApp(t)
	tok := token(t, ts)

	res, data := call(t, ts, "POST", "/subscriptions", tok, map[string]any{
		"url": "https://example.com/policy.xml", "retention_days": 0, "max_articles": 0,
	})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", res.StatusCode, data)
	}
	var created struct {
		ID            string `json:"id"`
		RetentionDays int    `json:"retention_days"`
		MaxArticles   int    `json:"max_articles"`
	}
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatal(err)
	}
	if created.RetentionDays != 0 || created.MaxArticles != 0 {
		t.Fatalf("explicit zero must mean unlimited: %+v", created)
	}

	res, data = call(t, ts, "PATCH", "/subscriptions/"+created.ID, tok,
		map[string]any{"title": "renamed"}, "If-Match", "1")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("first patch: %d %s", res.StatusCode, data)
	}
	res, data = call(t, ts, "PATCH", "/subscriptions/"+created.ID, tok,
		map[string]any{"title": "stale"}, "If-Match", "1")
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("stale patch: %d %s", res.StatusCode, data)
	}
	var problem map[string]any
	if err := json.Unmarshal(data, &problem); err != nil {
		t.Fatal(err)
	}
	if code, _ := problem["code"].(string); code != "version_conflict" {
		t.Fatalf("code=%v, want version_conflict", problem["code"])
	}
}

func TestCloseWaitsForDetachedWork(t *testing.T) {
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
	close(release)
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not finish after release")
	}
	select {
	case <-finished:
	default:
		t.Fatal("background task did not run")
	}
	if app.startBackground(func(context.Context) {}) {
		t.Fatal("new work accepted after Close")
	}
}

func TestIntQueryRejectsTrailingGarbage(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/?limit=10abc&offset=7&big=9999", nil)
	if got := intQuery(req, "limit", 50, 1, 200); got != 50 {
		t.Fatalf("limit=10abc parsed as %d, want default 50", got)
	}
	if got := intQuery(req, "offset", 50, 1, 200); got != 7 {
		t.Fatalf("offset=%d, want 7", got)
	}
	if got := intQuery(req, "big", 50, 1, 200); got != 200 {
		t.Fatalf("big=%d, want clamp 200", got)
	}
}

func TestETagMatches(t *testing.T) {
	const etag = `"v1"`
	cases := []struct {
		header string
		want   bool
	}{
		{"", false},
		{etag, true},
		{`W/"v1"`, true},
		{`"v0", "v1"`, true},
		{"*", true},
		{`"v2"`, false},
	}
	for _, c := range cases {
		if got := etagMatches(c.header, etag); got != c.want {
			t.Fatalf("etagMatches(%q)=%v, want %v", c.header, got, c.want)
		}
	}
}
