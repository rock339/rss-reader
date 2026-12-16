package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"rssreader/internal/store"
)

func testAdminUser(t *testing.T, app *Server) store.User {
	t.Helper()
	u, err := app.Store().Authenticate("admin@example.com", "admin12345")
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func createServerArticle(t *testing.T, app *Server, url, guid string) (articleID, subscriptionID string) {
	t.Helper()
	u := testAdminUser(t, app)
	sub, err := app.Store().CreateSubscription(u.ID, store.CreateSubscriptionParams{URL: url})
	if errors.Is(err, store.ErrExists) {
		subs, listErr := app.Store().ListSubscriptions(u.ID)
		if listErr != nil {
			t.Fatal(listErr)
		}
		for _, x := range subs {
			if x.URL == url {
				sub = x
				break
			}
		}
	} else if err != nil {
		t.Fatal(err)
	}
	res, err := app.Store().UpsertArticle(sub.SourceID, store.ArticleInput{
		GUID: guid, GUIDPolicy: "id", URL: url + "/" + guid, Title: guid, ContentHash: "hash-" + guid,
		PublishedAt: time.Unix(1000, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	return res.ID, sub.ID
}

func TestReadOnlyTokenCannotWrite(t *testing.T) {
	_, ts := testApp(t)
	body := `{"email":"admin@example.com","password":"admin12345","name":"readonly","scopes":["read"]}`
	res, err := http.Post(ts.URL+"/api/v1/auth/tokens", "application/json", bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, res.Body)
	var created struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create read token status=%d", res.StatusCode)
	}
	if res, data := call(t, ts, http.MethodGet, "/articles", created.Token, nil); res.StatusCode != http.StatusOK {
		t.Fatalf("read request status=%d body=%s", res.StatusCode, data)
	}
	res, data := call(t, ts, http.MethodPost, "/folders", created.Token, map[string]any{"name": "Denied"})
	if res.StatusCode != http.StatusForbidden || !bytes.Contains(data, []byte("insufficient_scope")) {
		t.Fatalf("write with read-only token status=%d body=%s", res.StatusCode, data)
	}
}

func TestArticleIdempotencyIsResourceScopedAndConcurrentSafe(t *testing.T) {
	app, ts := testApp(t)
	id1, _ := createServerArticle(t, app, "https://example.com/idem.xml", "one")
	id2, _ := createServerArticle(t, app, "https://example.com/idem.xml", "two")
	tok := token(t, ts)
	payload := map[string]any{"mutation_id": "m1", "is_read": true}

	res, first := call(t, ts, http.MethodPatch, "/articles/"+id1+"/state", tok, payload, "Idempotency-Key", "shared-key")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("first patch status=%d body=%s", res.StatusCode, first)
	}
	res, second := call(t, ts, http.MethodPatch, "/articles/"+id2+"/state", tok, payload, "Idempotency-Key", "shared-key")
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("cross-resource key status=%d want 409, body=%s", res.StatusCode, second)
	}
	u := testAdminUser(t, app)
	a2, err := app.Store().GetArticle(u.ID, id2)
	if err != nil {
		t.Fatal(err)
	}
	if a2.IsRead {
		t.Fatal("cross-resource idempotency replay changed article 2")
	}
	res, replay := call(t, ts, http.MethodPatch, "/articles/"+id1+"/state", tok, payload, "Idempotency-Key", "shared-key")
	if res.StatusCode != http.StatusOK || !bytes.Equal(first, replay) {
		t.Fatalf("replay status=%d body=%s first=%s", res.StatusCode, replay, first)
	}

	const n = 6
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() {
			req, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/articles/"+id1+"/state",
				bytes.NewReader([]byte(`{"mutation_id":"concurrent","is_starred":true}`)))
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", "concurrent-key")
			res, err := ts.Client().Do(req)
			if err != nil {
				errs <- err
				return
			}
			defer closeBody(t, res.Body)
			_, _ = io.Copy(io.Discard, res.Body)
			if res.StatusCode != http.StatusOK {
				errs <- fmt.Errorf("status %d", res.StatusCode)
				return
			}
			errs <- nil
		}()
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	a1, err := app.Store().GetArticle(u.ID, id1)
	if err != nil {
		t.Fatal(err)
	}
	if a1.StateVersion != 2 {
		t.Fatalf("state version=%d want 2 (read + one starred execution)", a1.StateVersion)
	}
}

func TestMarkAllReadIdempotentRetryReturnsSameJob(t *testing.T) {
	app, ts := testApp(t)
	_, subID := createServerArticle(t, app, "https://example.com/bulk-idem.xml", "one")
	tok := token(t, ts)
	body := map[string]any{"subscription_id": subID, "mutation_id": "bulk-1"}
	res, first := call(t, ts, http.MethodPost, "/articles/mark-all-read", tok, body, "Idempotency-Key", "bulk-key")
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("mark all status=%d body=%s", res.StatusCode, first)
	}
	res, second := call(t, ts, http.MethodPost, "/articles/mark-all-read", tok, body, "Idempotency-Key", "bulk-key")
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("retry status=%d body=%s", res.StatusCode, second)
	}
	var j1, j2 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(first, &j1)
	_ = json.Unmarshal(second, &j2)
	if j1.ID == "" || j1.ID != j2.ID {
		t.Fatalf("job ids %q / %q", j1.ID, j2.ID)
	}
}

func TestArticleETagChangesWithReadState(t *testing.T) {
	app, ts := testApp(t)
	id, _ := createServerArticle(t, app, "https://example.com/etag.xml", "one")
	tok := token(t, ts)
	res, first := call(t, ts, http.MethodGet, "/articles/"+id, tok, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("get status=%d", res.StatusCode)
	}
	var article struct {
		ContentETag string `json:"content_etag"`
	}
	_ = json.Unmarshal(first, &article)
	etag := `"` + article.ContentETag + `"`
	read := true
	if res, body := call(t, ts, http.MethodPatch, "/articles/"+id+"/state", tok, map[string]any{"mutation_id": "read", "is_read": read}); res.StatusCode != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", res.StatusCode, body)
	}
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/articles/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("If-None-Match", etag)
	res, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, res.Body)
	_, _ = io.Copy(io.Discard, res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("stale content-only ETag returned %d after state change", res.StatusCode)
	}
}

func TestMalformedQueryRejected(t *testing.T) {
	_, ts := testApp(t)
	tok := token(t, ts)
	for _, path := range []string{"/articles?limit=50junk", "/articles?published_before=not-a-time", "/sync/changes?wait=1x"} {
		res, body := call(t, ts, http.MethodGet, path, tok, nil)
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s status=%d want 400 body=%s", path, res.StatusCode, body)
		}
	}
}

func TestCloseWaitsForBackgroundWork(t *testing.T) {
	app, _ := testApp(t)
	started := make(chan struct{})
	release := make(chan struct{})
	if !app.startBackground(func(context.Context) {
		close(started)
		<-release
	}) {
		t.Fatal("background rejected before close")
	}
	<-started
	done := make(chan struct{})
	go func() { _ = app.Close(); close(done) }()
	select {
	case <-done:
		t.Fatal("Close returned while background work was still running")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not finish after work released")
	}
	if app.startBackground(func(context.Context) {}) {
		t.Fatal("new background work accepted after close")
	}
}
