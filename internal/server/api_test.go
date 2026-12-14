package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testApp(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.DBPath = filepath.Join(dir, "rss.db")
	cfg.DataDir = dir
	cfg.AllowPrivate = true
	cfg.SecretKey = bytes.Repeat([]byte{7}, 32)
	cfg.FetchInterval = time.Hour
	cfg.AdminEmail = "admin@example.com"
	cfg.AdminPassword = "admin12345"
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

func token(t *testing.T, ts *httptest.Server) string {
	t.Helper()
	body := `{"email":"admin@example.com","password":"admin12345","name":"test"}`
	res, err := http.Post(ts.URL+"/api/v1/auth/tokens", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, res.Body)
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

func call(t *testing.T, ts *httptest.Server, method, path, tok string, body any, headers ...string) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, ts.URL+"/api/v1"+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(res.Body)
	closeBody(t, res.Body)
	return res, data
}

func mockFeed(t *testing.T) (*httptest.Server, *int32) {
	t.Helper()
	var hits int32
	body := `<?xml version="1.0"?><rss version="2.0"><channel><title>Test Feed</title><link>https://example.com</link>
	<item><title>First</title><link>https://example.com/a</link><guid>a1</guid><pubDate>Mon, 14 Dec 2026 10:00:00 GMT</pubDate>
	<description><![CDATA[<p>hello</p><img src="{{BASE}}/img.png">]]></description></item>
	<item><title>Second</title><link>https://example.com/b</link><guid>b1</guid><pubDate>Mon, 14 Dec 2026 11:00:00 GMT</pubDate>
	<description><![CDATA[<p>second</p>]]></description></item>
	</channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if r.URL.Path == "/img.png" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n"))
			return
		}
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(strings.ReplaceAll(body, "{{BASE}}", "http://"+r.Host)))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func TestAPISingleUserFlow(t *testing.T) {
	_, ts := testApp(t)
	feedSrv, _ := mockFeed(t)
	tok := token(t, ts)

	res, _ := call(t, ts, "GET", "/articles", "", nil)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", res.StatusCode)
	}

	res, data := call(t, ts, "POST", "/folders", tok, map[string]any{"name": "Tech"})
	if res.StatusCode != 201 {
		t.Fatalf("folder: %d %s", res.StatusCode, data)
	}
	var folder struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &folder)

	res, data = call(t, ts, "POST", "/subscriptions", tok, map[string]any{"url": feedSrv.URL, "folder_id": folder.ID})
	if res.StatusCode != 201 {
		t.Fatalf("subscription: %d %s", res.StatusCode, data)
	}
	var articles struct {
		Items []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"items"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		res, data = call(t, ts, "GET", "/articles?limit=10", tok, nil)
		if res.StatusCode != 200 {
			t.Fatalf("articles: %d %s", res.StatusCode, data)
		}
		_ = json.Unmarshal(data, &articles)
		if len(articles.Items) == 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(articles.Items) != 2 {
		t.Fatalf("expected 2 articles, got %d: %s", len(articles.Items), data)
	}
	firstID := ""
	for _, a := range articles.Items {
		if a.Title == "First" {
			firstID = a.ID
		}
	}
	if firstID == "" {
		t.Fatal("first article missing")
	}

	res, data = call(t, ts, "GET", "/articles/"+firstID, tok, nil)
	if res.StatusCode != 200 || !bytes.Contains(data, []byte("/api/v1/assets/")) {
		t.Fatalf("article detail: %d %s", res.StatusCode, data)
	}
	etag := res.Header.Get("ETag")
	res, _ = call(t, ts, "GET", "/articles/"+firstID, tok, nil, "If-None-Match", etag)
	if res.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304, got %d", res.StatusCode)
	}

	stateBody := map[string]any{"mutation_id": "00000000-0000-7000-8000-000000000001", "is_read": true}
	res, data = call(t, ts, "PATCH", "/articles/"+firstID+"/state", tok, stateBody, "Idempotency-Key", "idem-1")
	if res.StatusCode != 200 {
		t.Fatalf("state: %d %s", res.StatusCode, data)
	}
	var st struct {
		Version int   `json:"version"`
		Seq     int64 `json:"seq"`
	}
	_ = json.Unmarshal(data, &st)
	if st.Version != 1 || st.Seq == 0 {
		t.Fatalf("state response: %+v", st)
	}
	res, data = call(t, ts, "PATCH", "/articles/"+firstID+"/state", tok, stateBody, "Idempotency-Key", "idem-1")
	if res.StatusCode != 200 || res.Header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("idempotent replay: %d %s headers=%v", res.StatusCode, data, res.Header)
	}
	res, data = call(t, ts, "PATCH", "/articles/"+firstID+"/state", tok, map[string]any{"mutation_id": "00000000-0000-7000-8000-000000000001", "is_starred": true}, "Idempotency-Key", "idem-1")
	if res.StatusCode != http.StatusConflict || !bytes.Contains(data, []byte("idempotency_key_reused")) {
		t.Fatalf("idempotency mismatch: %d %s", res.StatusCode, data)
	}
	res, data = call(t, ts, "GET", "/articles?ids="+firstID, tok, nil)
	if res.StatusCode != 200 || !bytes.Contains(data, []byte(firstID)) {
		t.Fatalf("ids filter: %d %s", res.StatusCode, data)
	}

	// The batch endpoint applies everything in one transaction and reports
	// per-item failures without failing the whole request.
	secondID := ""
	for _, a := range articles.Items {
		if a.Title == "Second" {
			secondID = a.ID
		}
	}
	res, data = call(t, ts, "POST", "/articles/state:batch", tok, map[string]any{
		"mutation_id": "00000000-0000-7000-8000-000000000002",
		"items": []map[string]any{
			{"article_id": secondID, "is_read": true},
			{"article_id": "00000000-0000-7000-8000-00000000dead", "is_read": true},
			{},
		},
	})
	if res.StatusCode != 200 {
		t.Fatalf("batch state: %d %s", res.StatusCode, data)
	}
	var batch struct {
		Seq     int64 `json:"seq"`
		Results []struct {
			OK    bool `json:"ok"`
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		} `json:"results"`
	}
	_ = json.Unmarshal(data, &batch)
	if len(batch.Results) != 3 || batch.Seq == 0 {
		t.Fatalf("batch results: %s", data)
	}
	if !batch.Results[0].OK {
		t.Fatalf("existing article should succeed: %s", data)
	}
	if batch.Results[1].OK || batch.Results[1].Error.Code != "not_found" {
		t.Fatalf("unknown article should be not_found: %s", data)
	}
	if batch.Results[2].OK || batch.Results[2].Error.Code != "validation_failed" {
		t.Fatalf("empty item should be validation_failed: %s", data)
	}

	res, data = call(t, ts, "GET", "/sync/changes?since_seq=0", tok, nil)
	if res.StatusCode != 200 || !bytes.Contains(data, []byte(`"type":"article"`)) || !bytes.Contains(data, []byte(`"type":"article_state"`)) {
		t.Fatalf("changes: %d %s", res.StatusCode, data)
	}

	res, data = call(t, ts, "GET", "/articles/"+firstID+"/assets", tok, nil)
	if res.StatusCode != 200 || !bytes.Contains(data, []byte(`"items"`)) {
		t.Fatalf("assets: %d %s", res.StatusCode, data)
	}
	var al struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	_ = json.Unmarshal(data, &al)
	if len(al.Items) == 0 {
		t.Fatal("no assets")
	}
	req, _ := http.NewRequest("GET", ts.URL+"/api/v1/assets/"+al.Items[0].ID, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	assetRes, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	assetBody, _ := io.ReadAll(assetRes.Body)
	closeBody(t, assetRes.Body)
	if assetRes.StatusCode != 200 || len(assetBody) != 8 || assetRes.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("asset: %d %q %v", assetRes.StatusCode, assetBody, assetRes.Header)
	}
}

func TestOPMLImportExport(t *testing.T) {
	_, ts := testApp(t)
	feedSrv, _ := mockFeed(t)
	tok := token(t, ts)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("folder_id", "")
	fw, _ := mw.CreateFormFile("file", "subs.opml")
	if _, err := fmt.Fprintf(fw, `<?xml version="1.0"?><opml version="2.0"><body><outline text="Tech"><outline text="Test" type="rss" xmlUrl="%s"/></outline></body></opml>`, feedSrv.URL); err != nil {
		t.Fatal(err)
	}
	_ = mw.Close()
	req, _ := http.NewRequest("POST", ts.URL+"/api/v1/subscriptions/import", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(res.Body)
	closeBody(t, res.Body)
	if res.StatusCode != 200 || !bytes.Contains(data, []byte(`"imported":1`)) {
		t.Fatalf("import: %d %s", res.StatusCode, data)
	}
	res, data = call(t, ts, "GET", "/subscriptions/export", tok, nil)
	if res.StatusCode != 200 || !bytes.Contains(data, []byte("xmlUrl")) {
		t.Fatalf("export: %d %s", res.StatusCode, data)
	}
}

func TestLongPollWakesOnChange(t *testing.T) {
	_, ts := testApp(t)
	tok := token(t, ts)
	res, data := call(t, ts, "GET", "/sync/status", tok, nil)
	if res.StatusCode != 200 {
		t.Fatalf("status: %d %s", res.StatusCode, data)
	}
	var st struct {
		CurrentSeq int64 `json:"current_seq"`
	}
	_ = json.Unmarshal(data, &st)
	done := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest("GET", fmt.Sprintf("%s/api/v1/sync/changes?since_seq=%d&wait=5", ts.URL, st.CurrentSeq), nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		res, err := ts.Client().Do(req)
		if err != nil {
			done <- 0
			return
		}
		defer closeBody(t, res.Body)
		body, _ := io.ReadAll(res.Body)
		if bytes.Contains(body, []byte(`"type":"folder"`)) {
			done <- 1
		} else {
			done <- 0
		}
	}()
	time.Sleep(100 * time.Millisecond)
	call(t, ts, "POST", "/folders", tok, map[string]any{"name": "Wake"})
	select {
	case ok := <-done:
		if ok != 1 {
			t.Fatal("long poll did not return the folder change")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("long poll did not wake")
	}
}

func TestSyncStatusUTC(t *testing.T) {
	_, ts := testApp(t)
	tok := token(t, ts)
	res, data := call(t, ts, "GET", "/sync/status", tok, nil)
	if res.StatusCode != 200 {
		t.Fatalf("status: %d %s", res.StatusCode, data)
	}
	var out struct {
		ServerTime time.Time `json:"server_time"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if out.ServerTime.Location() != time.UTC {
		t.Fatalf("server_time is not UTC: %v (%s)", out.ServerTime, out.ServerTime.Location())
	}
}

func TestBootstrapPaginationAPI(t *testing.T) {
	app, ts := testApp(t)
	seedAPIArticles(t, app, 120)
	tok := token(t, ts)

	type page struct {
		SnapshotID string `json:"snapshot_id"`
		Articles   []struct {
			ID string `json:"id"`
		} `json:"articles"`
		NextCursor *string `json:"next_cursor"`
	}
	var first page
	res, data := call(t, ts, "GET", "/sync/bootstrap", tok, nil)
	if res.StatusCode != 200 {
		t.Fatalf("bootstrap: %d %s", res.StatusCode, data)
	}
	if err := json.Unmarshal(data, &first); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, a := range first.Articles {
		seen[a.ID] = true
	}
	cursor := ""
	if first.NextCursor != nil {
		cursor = *first.NextCursor
	}
	for cursor != "" {
		res, data = call(t, ts, "GET", "/sync/bootstrap?snapshot_id="+first.SnapshotID+"&cursor="+cursor, tok, nil)
		if res.StatusCode != 200 {
			t.Fatalf("bootstrap page: %d %s", res.StatusCode, data)
		}
		var p page
		if err := json.Unmarshal(data, &p); err != nil {
			t.Fatal(err)
		}
		for _, a := range p.Articles {
			if seen[a.ID] {
				t.Fatalf("duplicate bootstrap article %s", a.ID)
			}
			seen[a.ID] = true
		}
		if p.NextCursor == nil {
			break
		}
		cursor = *p.NextCursor
	}
	if len(seen) != 120 {
		t.Fatalf("expected 120 articles, got %d", len(seen))
	}

	if _, err := app.store.DB().Exec(`UPDATE sync_snapshots SET expires_at=0 WHERE id=?`, first.SnapshotID); err != nil {
		t.Fatal(err)
	}
	res, data = call(t, ts, "GET", "/sync/bootstrap?snapshot_id="+first.SnapshotID+"&cursor="+cursor, tok, nil)
	if res.StatusCode != http.StatusGone || !bytes.Contains(data, []byte("snapshot_expired")) {
		t.Fatalf("expired snapshot: %d %s", res.StatusCode, data)
	}
}

func TestStateArrivesInServerOrder(t *testing.T) {
	app, ts := testApp(t)
	seedAPIArticles(t, app, 1)
	tok1 := token(t, ts)
	res, data := call(t, ts, "GET", "/articles?limit=1", tok1, nil)
	var page struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if res.StatusCode != 200 {
		t.Fatalf("list: %d %s", res.StatusCode, data)
	}
	_ = json.Unmarshal(data, &page)
	if len(page.Items) != 1 {
		t.Fatal("missing article")
	}
	id := page.Items[0].ID
	tok2 := token(t, ts)

	call(t, ts, "PATCH", "/articles/"+id+"/state", tok1, map[string]any{"mutation_id": "00000000-0000-7000-8000-000000000101", "is_read": true})
	res, data = call(t, ts, "PATCH", "/articles/"+id+"/state", tok2, map[string]any{"mutation_id": "00000000-0000-7000-8000-000000000102", "is_read": false})
	if res.StatusCode != 200 || !bytes.Contains(data, []byte(`"is_read":false`)) {
		t.Fatalf("last arrival should win: %d %s", res.StatusCode, data)
	}
	res, data = call(t, ts, "GET", "/articles/"+id, tok1, nil)
	if res.StatusCode != 200 || !bytes.Contains(data, []byte(`"is_read":false`)) {
		t.Fatalf("server state not converged: %d %s", res.StatusCode, data)
	}
}
