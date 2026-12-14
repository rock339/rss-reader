package feed

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mmcdole/gofeed"
)

func TestSanitizeHTML(t *testing.T) {
	in := `<p onclick="x">hello<script>alert(1)</script><img src="https://example.com/a.png" onerror="x"></p><iframe src="x"></iframe>`
	out := SanitizeHTML(in)
	for _, bad := range []string{"script", "onclick", "onerror", "iframe"} {
		if strings.Contains(strings.ToLower(out), bad) {
			t.Fatalf("sanitize left %q in %s", bad, out)
		}
	}
	if !strings.Contains(out, "img") {
		t.Fatalf("image should be kept: %s", out)
	}
}

func TestBuildItemsFallsBackAndDegrades(t *testing.T) {
	now := time.Now().UTC()
	feed := &gofeed.Feed{Items: []*gofeed.Item{
		{GUID: "same", Link: "https://example.com/a", Title: "A", Description: "a"},
		{GUID: "same", Link: "https://example.com/b", Title: "B", Description: "b"},
	}}
	items, policy, degraded := buildItems(feed, "id", now)
	if !degraded || policy != "sha1:link_published" {
		t.Fatalf("expected degradation, got policy=%s degraded=%v", policy, degraded)
	}
	if len(items) != 2 || items[0].GUID == "" || items[0].GUID == items[1].GUID {
		t.Fatalf("guids not unique after fallback: %+v", items)
	}
}

func TestFetchConditionalAndSanitize(t *testing.T) {
	body := `<?xml version="1.0"?><rss version="2.0"><channel><title>T</title><link>https://example.com</link>
	<item><title>A</title><link>https://example.com/a</link><guid>a1</guid><description><![CDATA[<p>ok<script>x</script></p>]]></description></item>
	</channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	f := NewFetcher(true)
	res, err := f.Fetch(context.Background(), Source{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if res.Title != "T" || len(res.Items) != 1 || res.ETag != `"v1"` {
		t.Fatalf("fetch result: %+v", res)
	}
	if strings.Contains(strings.ToLower(res.Items[0].ContentHTML), "script") {
		t.Fatalf("script not sanitized: %s", res.Items[0].ContentHTML)
	}
	res2, err := f.Fetch(context.Background(), Source{URL: srv.URL, ETag: res.ETag})
	if err != nil {
		t.Fatal(err)
	}
	if !res2.NotModified {
		t.Fatal("expected 304")
	}
}

func TestValidateURLBlocksPrivate(t *testing.T) {
	f := NewFetcher(false)
	if err := f.ValidateURL("http://127.0.0.1/feed"); err == nil {
		t.Fatal("loopback should be rejected")
	}
	if err := f.ValidateURL("file:///etc/passwd"); err == nil {
		t.Fatal("file scheme should be rejected")
	}
	allow := NewFetcher(true)
	if err := allow.ValidateURL("http://127.0.0.1/feed"); err != nil {
		t.Fatalf("allow-private should pass: %v", err)
	}
}

func BenchmarkParse1000Items(b *testing.B) {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0"?><rss version="2.0"><channel><title>T</title><link>https://example.com</link>`)
	for i := 0; i < 1000; i++ {
		fmt.Fprintf(&sb, `<item><title>Item %d</title><link>https://example.com/%d</link><guid>g%d</guid><description><![CDATA[<p>body %d</p>]]></description></item>`, i, i, i, i)
	}
	sb.WriteString(`</channel></rss>`)
	raw := sb.String()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		feed, err := gofeed.NewParser().ParseString(raw)
		if err != nil {
			b.Fatal(err)
		}
		items, _, _ := buildItems(feed, "id", time.Now())
		if len(items) != 1000 {
			b.Fatalf("got %d", len(items))
		}
	}
}

func BenchmarkReadabilityExtract(b *testing.B) {
	body := []byte(`<!doctype html><html><head><title>Full article</title></head><body><article><h1>Full article</h1>` +
		strings.Repeat(`<p>This is a long paragraph with enough words for the readability extractor to keep it. The quick brown fox jumps over the lazy dog.</p>`, 20) +
		`<img src="/pic.png"></article></body></html>`)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ft, err := ExtractFulltext(body, "https://example.com/post")
		if err != nil {
			b.Fatal(err)
		}
		if len(ft.Text) < 80 {
			b.Fatal("short extraction")
		}
	}
}

func TestDiscoverWebSubLinks(t *testing.T) {
	body := []byte(`<?xml version="1.0"?><rss version="2.0"><channel>
	<atom:link xmlns:atom="http://www.w3.org/2005/Atom" rel="hub" href="https://hub.example/sub"/>
	<atom:link xmlns:atom="http://www.w3.org/2005/Atom" rel="self" href="https://example.com/feed.xml"/>
	<item><title>A</title><guid>1</guid></item></channel></rss>`)
	hub, self := DiscoverLinks(body, "")
	if hub != "https://hub.example/sub" || self != "https://example.com/feed.xml" {
		t.Fatalf("hub=%q self=%q", hub, self)
	}
	hub, self = DiscoverLinks([]byte(`<rss><channel></channel></rss>`), `<https://hub.example/h>; rel="hub", <https://example.com/f>; rel="self"`)
	if hub != "https://hub.example/h" || self != "https://example.com/f" {
		t.Fatalf("header hub=%q self=%q", hub, self)
	}
}
