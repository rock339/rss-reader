package feed

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

func newDialTestFeedServer(t *testing.T, requests *atomic.Int64) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests != nil {
			requests.Add(1)
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(`<?xml version="1.0"?><rss version="2.0"><channel><title>T</title></channel></rss>`))
	}))
}

func TestFetchPrivateURLAndAllowPrivate(t *testing.T) {
	var requests atomic.Int64
	srv := newDialTestFeedServer(t, &requests)
	defer srv.Close()

	blocked := NewFetcher(false)
	if _, err := blocked.Fetch(context.Background(), Source{URL: srv.URL}); err == nil ||
		!strings.Contains(err.Error(), "private address") {
		t.Fatalf("private URL should be rejected, got %v", err)
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("blocked private URL reached server %d times", got)
	}

	allowed := NewFetcher(true)
	t.Cleanup(allowed.Client.CloseIdleConnections)
	res, err := allowed.Fetch(context.Background(), Source{URL: srv.URL})
	if err != nil {
		t.Fatalf("AllowPrivate should fetch private URL: %v", err)
	}
	if res.Title != "T" || requests.Load() != 1 {
		t.Fatalf("unexpected result title=%q requests=%d", res.Title, requests.Load())
	}
}

func TestFetchDialChecksEveryResolvedIP(t *testing.T) {
	tests := []struct {
		name         string
		allowPrivate bool
		ips          []net.IP
		wantErr      string
		wantDialHost string
	}{
		{
			name:         "public address",
			ips:          []net.IP{net.ParseIP("8.8.8.8")},
			wantDialHost: "8.8.8.8",
		},
		{
			name:    "rebound loopback",
			ips:     []net.IP{net.ParseIP("127.0.0.1")},
			wantErr: "private address is not allowed",
		},
		{
			name:    "one private candidate among public addresses",
			ips:     []net.IP{net.ParseIP("8.8.8.8"), net.ParseIP("10.0.0.1")},
			wantErr: "private address is not allowed",
		},
		{
			name:         "allow private at dial time",
			allowPrivate: true,
			ips:          []net.IP{net.ParseIP("127.0.0.1")},
			wantDialHost: "127.0.0.1",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newDialTestFeedServer(t, nil)
			defer srv.Close()
			_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			// The URL itself is public, so ValidateURL performs no DNS and the
			// request reaches the second resolution performed by dialChecked.
			publicURL := "http://8.8.8.8:" + port + "/feed"

			var dialedAddress string
			f := newFetcher(
				tc.allowPrivate,
				func(ctx context.Context, host string) ([]net.IPAddr, error) {
					ips := make([]net.IPAddr, 0, len(tc.ips))
					for _, ip := range tc.ips {
						ips = append(ips, net.IPAddr{IP: ip})
					}
					return ips, nil
				},
				func(ctx context.Context, network, address string) (net.Conn, error) {
					dialedAddress = address
					_, dialPort, err := net.SplitHostPort(address)
					if err != nil {
						return nil, err
					}
					// Only the test dialer redirects the validated public IP to
					// the local server; no request goes to the real public IP.
					target := net.JoinHostPort("127.0.0.1", dialPort)
					return (&net.Dialer{}).DialContext(ctx, network, target)
				},
			)
			t.Cleanup(f.Client.CloseIdleConnections)

			res, err := f.Fetch(context.Background(), Source{URL: publicURL})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
				}
				if dialedAddress != "" {
					t.Fatalf("dial attempted for rejected address %q", dialedAddress)
				}
				return
			}
			if err != nil {
				t.Fatalf("fetch failed: %v", err)
			}
			if res.Title != "T" {
				t.Fatalf("unexpected feed result: %+v", res)
			}
			wantAddress := net.JoinHostPort(tc.wantDialHost, port)
			if dialedAddress != wantAddress {
				t.Fatalf("dialed %q, want validated IP %q", dialedAddress, wantAddress)
			}
		})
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

// data: links are removed from article HTML: a data:text/html payload survives
// every other filter and would execute inside the iOS WKWebView. Images are
// proxied through /api/v1/assets instead, so data: is not needed there either.
func TestSanitizeDropsDataScheme(t *testing.T) {
	cases := []struct{ name, in string }{
		{"data-href", `<a href="data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==">x</a>`},
		{"data-img", `<img src="data:image/png;base64,iVBORw0KGgo=">`},
		{"data-svg", `<img src="data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=">`},
		{"javascript", `<a href="javascript:alert(1)">x</a>`},
		{"onerror", `<img src="https://example.com/a.png" onerror="alert(1)">`},
		{"srcset", `<img src="https://example.com/a.png" srcset="data:text/html,<script>alert(1)</script> 2x">`},
	}
	for _, c := range cases {
		out := SanitizeHTML(c.in)
		lower := strings.ToLower(out)
		if strings.Contains(lower, "data:") {
			t.Errorf("%s: data: URI survived: %s", c.name, out)
		}
		if strings.Contains(lower, "javascript:") || strings.Contains(lower, "onerror") ||
			strings.Contains(lower, "script") {
			t.Errorf("%s: active content survived: %s", c.name, out)
		}
	}

	out := SanitizeHTML(`<a href="https://example.com/a">a</a><img src="https://example.com/b.png">`)
	if !strings.Contains(out, "https://example.com/a") || !strings.Contains(out, "https://example.com/b.png") {
		t.Fatalf("http(s) links and images must be kept: %s", out)
	}
}

// Parse already scans the body for WebSub links; Fetch must only fall back to
// the HTTP Link header for whatever the body did not declare.
func TestFetchMergesBodyAndHeaderLinks(t *testing.T) {
	body := `<?xml version="1.0"?><rss version="2.0"><channel>
	<atom:link xmlns:atom="http://www.w3.org/2005/Atom" rel="hub" href="https://hub.body/"/>
	<title>T</title><item><title>A</title><guid>1</guid></item></channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		w.Header().Set("Link", `<https://hub.header/>; rel="hub", <https://example.com/feed.xml>; rel="self"`)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	res, err := NewFetcher(true).Fetch(context.Background(), Source{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if res.HubURL != "https://hub.body/" {
		t.Fatalf("body hub must win, got %q", res.HubURL)
	}
	if res.SelfURL != "https://example.com/feed.xml" {
		t.Fatalf("header self must fill the gap, got %q", res.SelfURL)
	}
}

// buildItems must produce the same summary/text as two independent plainText
// passes while only parsing the HTML once for description-only feeds.
func TestBuildItemsSummaryMatchesContentText(t *testing.T) {
	now := time.Now().UTC()
	feed := &gofeed.Feed{Items: []*gofeed.Item{
		{GUID: "a", Link: "https://example.com/a", Title: "A", Description: "<p>hello <b>world</b></p>"},
		{GUID: "b", Link: "https://example.com/b", Title: "B", Description: "<p>desc</p>", Content: "<p>full body</p>"},
	}}
	items, _, _ := buildItems(feed, "id", now)
	if items[0].Summary != items[0].ContentText || items[0].ContentText != "hello world" {
		t.Fatalf("description-only item: summary=%q text=%q", items[0].Summary, items[0].ContentText)
	}
	if items[1].Summary != "desc" || items[1].ContentText != "full body" {
		t.Fatalf("content+description item: summary=%q text=%q", items[1].Summary, items[1].ContentText)
	}
}
