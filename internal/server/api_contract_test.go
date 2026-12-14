package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"rssreader/internal/store"
)

// newTestApp starts an httptest server with a temporary SQLite database and
// lets the caller override configuration (rate limits, retention, ...).
func newTestApp(t *testing.T, mutate func(*Config)) (*Server, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.DBPath = filepath.Join(dir, "rss.db")
	cfg.DataDir = dir
	cfg.AllowPrivate = true
	cfg.SecretKey = bytes.Repeat([]byte{9}, 32)
	cfg.FetchInterval = time.Hour
	cfg.AdminEmail = "admin@example.com"
	cfg.AdminPassword = "admin12345"
	if mutate != nil {
		mutate(&cfg)
	}
	app, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = app.Close()
	})
	return app, ts
}

// loginToken signs a device token for an arbitrary account.
func loginToken(t *testing.T, ts *httptest.Server, email, password string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"email": email, "password": password, "name": "contract-test"})
	res, err := http.Post(ts.URL+"/api/v1/auth/tokens", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusCreated {
		data, _ := io.ReadAll(res.Body)
		t.Fatalf("token: %d %s", res.StatusCode, data)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Token == "" {
		t.Fatal("empty token")
	}
	return out.Token
}

// problemBody decodes the RFC 7807-ish error envelope used by the API.
func problemBody(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var p map[string]any
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatalf("problem body is not JSON: %v (%s)", err, data)
	}
	return p
}

func TestAuthFailures(t *testing.T) {
	app, ts := newTestApp(t, nil)
	adminTok := token(t, ts)

	t.Run("missing bearer token", func(t *testing.T) {
		res, data := call(t, ts, "GET", "/articles", "", nil)
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401 (%s)", res.StatusCode, data)
		}
		if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
			t.Fatalf("content-type = %q, want application/problem+json", ct)
		}
		if code := problemBody(t, data)["code"]; code != "unauthorized" {
			t.Fatalf("code = %v, want unauthorized", code)
		}
	})

	t.Run("garbage bearer token", func(t *testing.T) {
		res, data := call(t, ts, "GET", "/me", "not-a-real-token", nil)
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401 (%s)", res.StatusCode, data)
		}
	})

	t.Run("malformed authorization scheme", func(t *testing.T) {
		req, _ := http.NewRequest("GET", ts.URL+"/api/v1/me", nil)
		req.Header.Set("Authorization", "Basic "+adminTok)
		res, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", res.StatusCode)
		}
	})

	t.Run("revoked token is rejected", func(t *testing.T) {
		body, _ := json.Marshal(map[string]any{"email": "admin@example.com", "password": "admin12345", "name": "revoke-me"})
		res, err := http.Post(ts.URL+"/api/v1/auth/tokens", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		var issued struct {
			Token   string `json:"token"`
			TokenID string `json:"token_id"`
		}
		if err := json.NewDecoder(res.Body).Decode(&issued); err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if issued.Token == "" || issued.TokenID == "" {
			t.Fatalf("token response incomplete: %+v", issued)
		}
		if res, data := call(t, ts, "GET", "/me", issued.Token, nil); res.StatusCode != http.StatusOK {
			t.Fatalf("fresh token should work: %d %s", res.StatusCode, data)
		}
		res, data := call(t, ts, "DELETE", "/auth/tokens/"+issued.TokenID, issued.Token, nil)
		if res.StatusCode != http.StatusNoContent {
			t.Fatalf("revoke: %d %s", res.StatusCode, data)
		}
		res, data = call(t, ts, "GET", "/me", issued.Token, nil)
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("revoked token status = %d, want 401 (%s)", res.StatusCode, data)
		}
	})

	t.Run("admin-only endpoint rejects normal user", func(t *testing.T) {
		if _, err := app.store.CreateUser("member@example.com", "member12345", "user"); err != nil {
			t.Fatal(err)
		}
		memberTok := loginToken(t, ts, "member@example.com", "member12345")
		res, data := call(t, ts, "GET", "/admin/auth-audit", memberTok, nil)
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 (%s)", res.StatusCode, data)
		}
		if code := problemBody(t, data)["code"]; code != "forbidden" {
			t.Fatalf("code = %v, want forbidden", code)
		}
		// The same endpoint stays available to the admin.
		if res, data := call(t, ts, "GET", "/admin/auth-audit", adminTok, nil); res.StatusCode != http.StatusOK {
			t.Fatalf("admin audit: %d %s", res.StatusCode, data)
		}
	})

	t.Run("cookie write from foreign origin is blocked", func(t *testing.T) {
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Jar: jar}
		body := `{"email":"admin@example.com","password":"admin12345"}`
		res, err := client.Post(ts.URL+"/api/v1/auth/login", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("login: %d", res.StatusCode)
		}
		req, _ := http.NewRequest("POST", ts.URL+"/api/v1/folders", strings.NewReader(`{"name":"csrf"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://evil.example")
		blocked, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(blocked.Body)
		_ = blocked.Body.Close()
		if blocked.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 (%s)", blocked.StatusCode, data)
		}
		if code := problemBody(t, data)["code"]; code != "csrf_origin_mismatch" {
			t.Fatalf("code = %v, want csrf_origin_mismatch", code)
		}
	})
}

func TestAPIRateLimit429(t *testing.T) {
	_, ts := newTestApp(t, func(cfg *Config) {
		cfg.RateLimitPerMinute = 1
		cfg.RateLimitBurst = 2
		cfg.LoginRateLimitPerMinute = 1
		cfg.LoginRateLimitBurst = 1
	})

	first, data := call(t, ts, "GET", "/meta", "", nil)
	if first.StatusCode != http.StatusOK {
		t.Fatalf("meta: %d %s", first.StatusCode, data)
	}
	if got := first.Header.Get("X-RateLimit-Limit"); got != "1" {
		t.Fatalf("X-RateLimit-Limit = %q, want 1", got)
	}
	if _, data := call(t, ts, "GET", "/meta", "", nil); len(data) == 0 {
		t.Fatal("second request should still pass")
	}

	res, data := call(t, ts, "GET", "/meta", "", nil)
	if res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 (%s)", res.StatusCode, data)
	}
	if code := problemBody(t, data)["code"]; code != "rate_limited" {
		t.Fatalf("code = %v, want rate_limited", code)
	}
	if res.Header.Get("Retry-After") == "" {
		t.Fatal("missing Retry-After header on 429")
	}

	// Login uses a separate bucket and must not inherit the API bucket.
	login := `{"email":"admin@example.com","password":"admin12345","name":"rl"}`
	res, err := http.Post(ts.URL+"/api/v1/auth/tokens", "application/json", strings.NewReader(login))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests {
		t.Fatal("first login should not be limited")
	}
	res, err = http.Post(ts.URL+"/api/v1/auth/tokens", "application/json", strings.NewReader(login))
	if err != nil {
		t.Fatal(err)
	}
	data, _ = io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second login status = %d, want 429 (%s)", res.StatusCode, data)
	}
	if code := problemBody(t, data)["code"]; code != "rate_limited" {
		t.Fatalf("login code = %v, want rate_limited", code)
	}
}

// createFolderAndSubscription seeds one subscription for the admin account.
func createFolderAndSubscription(t *testing.T, ts *httptest.Server, tok string) (folderID, subID, sourceID string) {
	t.Helper()
	res, data := call(t, ts, "POST", "/folders", tok, map[string]any{"name": "Sync"})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("folder: %d %s", res.StatusCode, data)
	}
	var f struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &f)
	res, data = call(t, ts, "POST", "/subscriptions", tok, map[string]any{"url": "https://sync.example.com/feed.xml", "title": "Sync Feed", "folder_id": f.ID})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("subscription: %d %s", res.StatusCode, data)
	}
	var s struct {
		ID       string `json:"id"`
		SourceID string `json:"source_id"`
	}
	_ = json.Unmarshal(data, &s)
	if f.ID == "" || s.ID == "" || s.SourceID == "" {
		t.Fatalf("seed ids incomplete: folder=%q sub=%q source=%q", f.ID, s.ID, s.SourceID)
	}
	return f.ID, s.ID, s.SourceID
}

// seedSyncedArticles inserts articles through the store so that every insert
// also emits a per-user "article/upsert" sync event.
func seedSyncedArticles(t *testing.T, app *Server, sourceID string, n int) []string {
	t.Helper()
	now := time.Now().UTC()
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		res, err := app.store.UpsertArticle(sourceID, store.ArticleInput{
			GUID:        fmt.Sprintf("sync-%d", i),
			GUIDPolicy:  "guid",
			URL:         fmt.Sprintf("https://sync.example.com/%d", i),
			Title:       fmt.Sprintf("Synced %d", i),
			Author:      "Sync",
			PublishedAt: now.Add(-time.Duration(i) * time.Minute),
			FetchedAt:   now,
			ContentHTML: fmt.Sprintf("<p>body %d</p>", i),
			ContentText: fmt.Sprintf("body %d", i),
			Summary:     fmt.Sprintf("body %d", i),
			ContentHash: fmt.Sprintf("hash-%d", i),
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.ID)
	}
	return ids
}

func TestSyncCursorAndTombstones(t *testing.T) {
	app, ts := newTestApp(t, nil)
	tok := token(t, ts)
	_, subID, sourceID := createFolderAndSubscription(t, ts, tok)
	articleIDs := seedSyncedArticles(t, app, sourceID, 3)

	changeTypes := func(t *testing.T, since int64) (map[string]string, int64, *http.Response) {
		t.Helper()
		res, data := call(t, ts, "GET", "/sync/changes?since_seq="+strconv.FormatInt(since, 10)+"&limit=1000", tok, nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("changes: %d %s", res.StatusCode, data)
		}
		var page struct {
			SinceSeq int64 `json:"since_seq"`
			NextSeq  int64 `json:"next_seq"`
			Changes  []struct {
				Seq  int64  `json:"seq"`
				Type string `json:"type"`
				ID   string `json:"id"`
				Op   string `json:"op"`
			} `json:"changes"`
		}
		if err := json.Unmarshal(data, &page); err != nil {
			t.Fatal(err)
		}
		if page.SinceSeq != since {
			t.Fatalf("since_seq echo = %d, want %d", page.SinceSeq, since)
		}
		out := make(map[string]string, len(page.Changes))
		for _, c := range page.Changes {
			out[c.Type+"/"+c.ID] = c.Op
			if c.Seq <= since {
				t.Fatalf("change seq %d must be greater than since_seq %d", c.Seq, since)
			}
		}
		return out, page.NextSeq, res
	}

	ops, next, res := changeTypes(t, 0)
	if ops["subscription/"+subID] != "upsert" {
		t.Fatalf("subscription upsert event missing: %+v", ops)
	}
	for _, id := range articleIDs {
		if ops["article/"+id] != "upsert" {
			t.Fatalf("article upsert event missing for %s: %+v", id, ops)
		}
	}
	if next <= 0 {
		t.Fatalf("next_seq = %d, want > 0", next)
	}
	if got := res.Header.Get("X-Sync-Seq"); got != strconv.FormatInt(next, 10) {
		t.Fatalf("X-Sync-Seq = %q, want %d", got, next)
	}

	// Cursor at the head returns no changes but still reports the head seq.
	ops, again, _ := changeTypes(t, next)
	if len(ops) != 0 {
		t.Fatalf("expected no changes after head cursor, got %+v", ops)
	}
	if again != next {
		t.Fatalf("next_seq moved without changes: %d -> %d", next, again)
	}

	// Deleting the subscription must surface a tombstone, not vanish silently.
	if res, data := call(t, ts, "DELETE", "/subscriptions/"+subID, tok, nil); res.StatusCode != http.StatusNoContent {
		t.Fatalf("delete subscription: %d %s", res.StatusCode, data)
	}
	ops, _, _ = changeTypes(t, next)
	if ops["subscription/"+subID] != "delete" {
		t.Fatalf("subscription tombstone missing: %+v", ops)
	}

	// Articles behind the removed subscription become invisible to this user,
	// so replaying their change rows must resolve them as delete tombstones.
	ops, _, _ = changeTypes(t, 0)
	for _, id := range articleIDs {
		if ops["article/"+id] != "delete" {
			t.Fatalf("article tombstone missing for %s: %+v", id, ops)
		}
	}

	t.Run("cursor ahead of server is rejected", func(t *testing.T) {
		status, _ := app.store.SyncStatus(app.admin.ID)
		res, data := call(t, ts, "GET", "/sync/changes?since_seq="+strconv.FormatInt(status.CurrentSeq+1, 10), tok, nil)
		if res.StatusCode != http.StatusConflict {
			t.Fatalf("status = %d, want 409 (%s)", res.StatusCode, data)
		}
		if code := problemBody(t, data)["code"]; code != "cursor_ahead" {
			t.Fatalf("code = %v, want cursor_ahead", code)
		}
	})

	t.Run("cursor outside retention asks for reset", func(t *testing.T) {
		if _, err := app.store.DB().Exec(`UPDATE user_sync_state SET oldest_retained_seq=? WHERE user_id=?`, 50, app.admin.ID); err != nil {
			t.Fatal(err)
		}
		res, data := call(t, ts, "GET", "/sync/changes?since_seq=0", tok, nil)
		if res.StatusCode != http.StatusGone {
			t.Fatalf("status = %d, want 410 (%s)", res.StatusCode, data)
		}
		p := problemBody(t, data)
		if p["code"] != "sync_reset_required" {
			t.Fatalf("code = %v, want sync_reset_required", p["code"])
		}
		meta, _ := p["meta"].(map[string]any)
		if meta == nil || meta["oldest_retained_seq"] == nil {
			t.Fatalf("missing oldest_retained_seq in problem meta: %s", data)
		}
	})

	t.Run("invalid since_seq is a validation error", func(t *testing.T) {
		res, data := call(t, ts, "GET", "/sync/changes?since_seq=abc", tok, nil)
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (%s)", res.StatusCode, data)
		}
		if code := problemBody(t, data)["code"]; code != "invalid_request" {
			t.Fatalf("code = %v, want invalid_request", code)
		}
	})
}

func TestCrossUserIsolationSyncAndFolders(t *testing.T) {
	app, ts := newTestApp(t, nil)
	aTok := token(t, ts)
	folderID, subID, _ := createFolderAndSubscription(t, ts, aTok)
	seedAPIArticles(t, app, 2)

	if _, err := app.store.CreateUser("other@example.com", "other12345", "user"); err != nil {
		t.Fatal(err)
	}
	bTok := loginToken(t, ts, "other@example.com", "other12345")

	t.Run("folder and subscription writes are scoped", func(t *testing.T) {
		if res, data := call(t, ts, "PATCH", "/folders/"+folderID, bTok, map[string]any{"name": "hijacked"}); res.StatusCode != http.StatusNotFound {
			t.Fatalf("PATCH foreign folder: %d %s", res.StatusCode, data)
		}
		if res, data := call(t, ts, "DELETE", "/folders/"+folderID, bTok, nil); res.StatusCode != http.StatusNotFound {
			t.Fatalf("DELETE foreign folder: %d %s", res.StatusCode, data)
		}
		res, data := call(t, ts, "GET", "/folders", bTok, nil)
		var list struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		_ = json.Unmarshal(data, &list)
		if res.StatusCode != http.StatusOK || len(list.Items) != 0 {
			t.Fatalf("B folders leaked: %d %s", res.StatusCode, data)
		}
	})

	t.Run("sync streams do not leak across users", func(t *testing.T) {
		res, data := call(t, ts, "GET", "/sync/changes?since_seq=0", bTok, nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("B changes: %d %s", res.StatusCode, data)
		}
		if bytes.Contains(data, []byte(subID)) || bytes.Contains(data, []byte(folderID)) {
			t.Fatalf("B sync stream leaked A entities: %s", data)
		}
		var page struct {
			Changes []map[string]any `json:"changes"`
		}
		_ = json.Unmarshal(data, &page)
		if len(page.Changes) != 0 {
			t.Fatalf("B has no entities but received %d changes", len(page.Changes))
		}

		res, data = call(t, ts, "GET", "/sync/bootstrap", bTok, nil)
		var snap struct {
			Subscriptions []map[string]any `json:"subscriptions"`
			Articles      []map[string]any `json:"articles"`
		}
		if err := json.Unmarshal(data, &snap); err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusOK || len(snap.Subscriptions) != 0 || len(snap.Articles) != 0 {
			t.Fatalf("B bootstrap leaked data: %d %s", res.StatusCode, data)
		}
	})

	t.Run("A still sees its own data", func(t *testing.T) {
		res, data := call(t, ts, "GET", "/sync/status", aTok, nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("A status: %d %s", res.StatusCode, data)
		}
		var st struct {
			CurrentSeq int64 `json:"current_seq"`
		}
		if err := json.Unmarshal(data, &st); err != nil {
			t.Fatal(err)
		}
		if st.CurrentSeq == 0 {
			t.Fatal("A should have sync events")
		}
		res, data = call(t, ts, "GET", "/articles?limit=10", aTok, nil)
		var arts struct {
			Items []map[string]any `json:"items"`
		}
		_ = json.Unmarshal(data, &arts)
		if res.StatusCode != http.StatusOK || len(arts.Items) != 2 {
			t.Fatalf("A articles: %d %s", res.StatusCode, data)
		}
	})
}
