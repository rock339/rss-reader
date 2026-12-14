package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFulltextJob(t *testing.T) {
	_, ts := testApp(t)
	var site *httptest.Server
	site = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed.xml":
			feed := fmt.Sprintf(`<?xml version="1.0"?><rss version="2.0"><channel><title>Full</title><link>%s</link>
			<item><title>Short</title><link>%s/post</link><guid>f1</guid><description><![CDATA[<p>feed excerpt</p>]]></description></item>
			</channel></rss>`, site.URL, site.URL)
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = w.Write([]byte(feed))
		case "/post":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Readable title</title></head><body><article>
			<h1>Readable title</h1><p>` + strings.Repeat("This is the full article body with enough text for readability. ", 8) + `</p>
			<img src="/pic.png"><script>alert(1)</script></article></body></html>`))
		case "/pic.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()

	tok := token(t, ts)
	res, data := call(t, ts, "POST", "/subscriptions", tok, map[string]any{"url": site.URL + "/feed.xml"})
	if res.StatusCode != 201 {
		t.Fatalf("sub: %d %s", res.StatusCode, data)
	}
	var arts struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, data = call(t, ts, "GET", "/articles?limit=10", tok, nil)
		_ = json.Unmarshal(data, &arts)
		if len(arts.Items) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(arts.Items) == 0 {
		t.Fatal("no article")
	}
	id := arts.Items[0].ID
	res, data = call(t, ts, "POST", "/articles/"+id+"/fulltext", tok, nil)
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("fulltext: %d %s", res.StatusCode, data)
	}
	var job struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &job)
	deadline = time.Now().Add(5 * time.Second)
	status := ""
	for time.Now().Before(deadline) {
		_, data = call(t, ts, "GET", "/jobs/"+job.ID, tok, nil)
		var j struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal(data, &j)
		status = j.Status
		if status == "done" || status == "failed" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if status != "done" {
		t.Fatalf("job status=%s body=%s", status, data)
	}
	res, data = call(t, ts, "GET", "/articles/"+id, tok, nil)
	if res.StatusCode != 200 {
		t.Fatalf("article: %d %s", res.StatusCode, data)
	}
	if !bytes.Contains(data, []byte(`"fulltext_status":"available"`)) ||
		!bytes.Contains(data, []byte("full article body")) ||
		!bytes.Contains(data, []byte("/api/v1/assets/")) {
		t.Fatalf("fulltext not applied: %s", data)
	}
	if bytes.Contains(data, []byte("<script")) {
		t.Fatal("script leaked")
	}
}

func TestFulltextFailureKeepsFeedBody(t *testing.T) {
	_, ts := testApp(t)
	var site *httptest.Server
	site = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/feed.xml" {
			_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>Fail</title>
			<item><title>Keep</title><link>%s/missing</link><guid>k1</guid><description><![CDATA[<p>keep this feed body</p>]]></description></item>
			</channel></rss>`, site.URL)
			return
		}
		http.NotFound(w, r)
	}))
	defer site.Close()
	tok := token(t, ts)
	call(t, ts, "POST", "/subscriptions", tok, map[string]any{"url": site.URL + "/feed.xml"})
	var arts struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, data := call(t, ts, "GET", "/articles?limit=10", tok, nil)
		_ = json.Unmarshal(data, &arts)
		if len(arts.Items) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(arts.Items) == 0 {
		t.Fatal("no article")
	}
	id := arts.Items[0].ID
	res, data := call(t, ts, "POST", "/articles/"+id+"/fulltext", tok, nil)
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("fulltext: %d %s", res.StatusCode, data)
	}
	var job struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &job)
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, data = call(t, ts, "GET", "/jobs/"+job.ID, tok, nil)
		var j struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal(data, &j)
		if j.Status == "failed" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	_, data = call(t, ts, "GET", "/articles/"+id, tok, nil)
	if !bytes.Contains(data, []byte("keep this feed body")) {
		t.Fatalf("fallback body lost: %s", data)
	}
}
