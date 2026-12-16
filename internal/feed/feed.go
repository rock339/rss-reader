package feed

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/microcosm-cc/bluemonday"
	"github.com/mmcdole/gofeed"
	"golang.org/x/net/html"
)

const (
	DefaultUserAgent = "rss-reader/0.1 (+https://example.invalid/)"
	MaxFeedBytes     = 10 << 20
	MaxImageBytes    = 10 << 20
)

type HTTPError struct {
	Status     int
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string { return fmt.Sprintf("feed HTTP %d", e.Status) }

type Fetcher struct {
	Client       *http.Client
	UserAgent    string
	AllowPrivate bool
	MaxBytes     int64
}

func NewFetcher(allowPrivate bool) *Fetcher {
	return newFetcher(allowPrivate, net.DefaultResolver.LookupIPAddr, nil)
}

func newFetcher(
	allowPrivate bool,
	lookupIPAddr func(context.Context, string) ([]net.IPAddr, error),
	dialContext func(context.Context, string, string) (net.Conn, error),
) *Fetcher {
	f := &Fetcher{UserAgent: DefaultUserAgent, AllowPrivate: allowPrivate, MaxBytes: MaxFeedBytes}

	var transport *http.Transport
	if defaultTransport, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = defaultTransport.Clone()
	} else {
		transport = &http.Transport{
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: time.Second,
		}
	}
	baseDialContext := dialContext
	if baseDialContext == nil {
		baseDialContext = transport.DialContext
	}
	if baseDialContext == nil {
		dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
		baseDialContext = dialer.DialContext
	}
	// Do not let environment proxy settings or alternate TLS dial hooks route
	// requests around the address checks in dialChecked.
	transport.Proxy = nil
	transport.DialTLS = nil
	transport.DialTLSContext = nil
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		return dialChecked(ctx, network, address, f.AllowPrivate, lookupIPAddr, baseDialContext)
	}
	f.Client = &http.Client{
		Transport: transport,
		Timeout:   20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			return f.ValidateURL(req.URL.String())
		},
	}
	return f
}

type Source struct {
	URL          string
	ETag         string
	LastModified string
	GUIDPolicy   string
}

type Result struct {
	NotModified  bool
	Title        string
	SiteURL      string
	Kind         string
	ETag         string
	LastModified string
	GUIDPolicy   string
	Degraded     bool
	HubURL       string
	SelfURL      string
	Items        []Item
}

type Item struct {
	GUID        string
	URL         string
	Title       string
	Author      string
	PublishedAt time.Time
	FetchedAt   time.Time
	ContentHTML string
	ContentText string
	Summary     string
	ContentHash string
}

func (f *Fetcher) Fetch(ctx context.Context, src Source) (Result, error) {
	if err := f.ValidateURL(src.URL); err != nil {
		return Result{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("User-Agent", f.UserAgent)
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/feed+json, application/xml;q=0.9, text/xml;q=0.8, */*;q=0.5")
	if src.ETag != "" {
		req.Header.Set("If-None-Match", src.ETag)
	}
	if src.LastModified != "" {
		req.Header.Set("If-Modified-Since", src.LastModified)
	}
	resp, err := f.Client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = resp.Body.Close() }() // response body is already consumed; close errors are not actionable
	if resp.StatusCode == http.StatusNotModified {
		return Result{NotModified: true, ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified")}, nil
	}
	if resp.StatusCode == http.StatusGone {
		return Result{}, ErrGone
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		return Result{}, &HTTPError{Status: resp.StatusCode, RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, &HTTPError{Status: resp.StatusCode}
	}
	limit := f.MaxBytes
	if limit <= 0 {
		limit = MaxFeedBytes
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return Result{}, err
	}
	if int64(len(body)) > limit {
		return Result{}, fmt.Errorf("feed body exceeds %d bytes", limit)
	}
	policy := src.GUIDPolicy
	if policy == "" {
		policy = "id"
	}
	res, err := Parse(body, policy)
	if err != nil {
		return Result{}, err
	}
	res.ETag = resp.Header.Get("ETag")
	res.LastModified = resp.Header.Get("Last-Modified")
	// Parse already scanned the body for <link rel="hub|self">. Only fall back
	// to the HTTP Link header when the body did not declare one, so a fetch does
	// not decode the same XML document twice.
	if res.HubURL == "" || res.SelfURL == "" {
		hub, self := linkHeaderLinks(resp.Header.Get("Link"))
		if res.HubURL == "" {
			res.HubURL = hub
		}
		if res.SelfURL == "" {
			res.SelfURL = self
		}
	}
	return res, nil
}

// Parse parses a feed body without performing HTTP. It is shared by polling and
// WebSub push delivery so both paths apply the same GUID/dedupe rules.
func Parse(body []byte, policy string) (Result, error) {
	feed, err := gofeed.NewParser().ParseString(string(body))
	if err != nil {
		return Result{}, fmt.Errorf("parse feed: %w", err)
	}
	if policy == "" {
		policy = "id"
	}
	now := time.Now().UTC()
	items, degradedPolicy, degraded := buildItems(feed, policy, now)
	hub, self := DiscoverLinks(body, "")
	return Result{
		Title:      strings.TrimSpace(feed.Title),
		SiteURL:    strings.TrimSpace(feed.Link),
		Kind:       normalizeKind(feed.FeedType),
		GUIDPolicy: degradedPolicy,
		Degraded:   degraded,
		HubURL:     hub,
		SelfURL:    self,
		Items:      items,
	}, nil
}

// DiscoverLinks reads WebSub hub/self links from an XML body and the HTTP Link
// header. Body links win; the header is used as a fallback.
func DiscoverLinks(body []byte, httpLink string) (hub, self string) {
	hub, self = bodyLinks(body)
	if hub != "" && self != "" {
		return hub, self
	}
	headerHub, headerSelf := linkHeaderLinks(httpLink)
	if hub == "" {
		hub = headerHub
	}
	if self == "" {
		self = headerSelf
	}
	return hub, self
}

// bodyLinks scans the feed document for <link rel="hub"> / <link rel="self">.
func bodyLinks(body []byte) (hub, self string) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		start, ok := tok.(xml.StartElement)
		if !ok || strings.ToLower(start.Name.Local) != "link" {
			continue
		}
		var rel, href string
		for _, a := range start.Attr {
			switch strings.ToLower(a.Name.Local) {
			case "rel":
				rel = strings.ToLower(strings.TrimSpace(a.Value))
			case "href":
				href = strings.TrimSpace(a.Value)
			}
		}
		if href == "" {
			continue
		}
		switch rel {
		case "hub":
			if hub == "" {
				hub = href
			}
		case "self":
			if self == "" {
				self = href
			}
		}
	}
	return hub, self
}

// linkHeaderLinks parses RFC 8288 Link headers such as
// `<https://hub.example/>; rel="hub"` without touching the body.
func linkHeaderLinks(httpLink string) (hub, self string) {
	if httpLink == "" {
		return "", ""
	}
	for _, part := range strings.Split(httpLink, ",") {
		lower := strings.ToLower(part)
		start := strings.Index(part, "<")
		end := strings.Index(part, ">")
		if start < 0 || end <= start {
			continue
		}
		href := strings.TrimSpace(part[start+1 : end])
		if hub == "" && strings.Contains(lower, `rel="hub"`) {
			hub = href
		}
		if self == "" && strings.Contains(lower, `rel="self"`) {
			self = href
		}
	}
	return hub, self
}

var ErrGone = errors.New("feed gone")

func normalizeKind(k string) string {
	switch strings.ToLower(k) {
	case "atom":
		return "atom"
	case "json":
		return "jsonfeed"
	default:
		return "rss"
	}
}

func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil {
		if n < 0 {
			return 0
		}
		if n > 172800 {
			n = 172800
		}
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		d := time.Until(t)
		if d < 0 {
			return 0
		}
		if d > 48*time.Hour {
			d = 48 * time.Hour
		}
		return d
	}
	return 0
}

func (f *Fetcher) ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("only http/https URLs are allowed")
	}
	if u.Hostname() == "" {
		return errors.New("url host is required")
	}
	if f.AllowPrivate {
		return nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(context.Background(), u.Hostname())
	if err != nil {
		return fmt.Errorf("resolve host: %w", err)
	}
	for _, ip := range ips {
		if isPrivateIP(ip.IP) {
			return fmt.Errorf("private address is not allowed: %s", ip.IP)
		}
	}
	return nil
}

// dialChecked resolves the host again at connection time and checks every
// candidate before dialing. Connecting to the already-validated IP (rather
// than resolving the hostname again in the underlying dialer) closes the
// DNS-rebinding window between URL validation and the actual connection.
func dialChecked(
	ctx context.Context,
	network, address string,
	allowPrivate bool,
	lookupIPAddr func(context.Context, string) ([]net.IPAddr, error),
	dialContext func(context.Context, string, string) (net.Conn, error),
) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("invalid dial address %q: %w", address, err)
	}
	ips, err := lookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve host: %w", err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("resolve host: no addresses for %s", host)
	}
	if !allowPrivate {
		for _, ip := range ips {
			if isPrivateIP(ip.IP) {
				return nil, fmt.Errorf("private address is not allowed: %s", ip.IP)
			}
		}
	}

	var dialErrs []error
	for _, ip := range ips {
		if ctx.Err() != nil {
			break
		}
		switch network {
		case "tcp4":
			if ip.IP.To4() == nil {
				continue
			}
		case "tcp6":
			if ip.IP.To4() != nil {
				continue
			}
		}
		dialHost := ip.IP.String()
		if ip.Zone != "" {
			dialHost += "%" + ip.Zone
		}
		dialAddr := net.JoinHostPort(dialHost, port)
		conn, err := dialContext(ctx, network, dialAddr)
		if err == nil {
			return conn, nil
		}
		dialErrs = append(dialErrs, fmt.Errorf("dial %s: %w", dialAddr, err))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(dialErrs) == 0 {
		return nil, fmt.Errorf("dial %s: no compatible addresses for %s", address, network)
	}
	return nil, fmt.Errorf("dial %s: %w", address, errors.Join(dialErrs...))
}

func isPrivateIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	// Carrier-grade NAT and documentation ranges are not routable.
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return true
		}
	}
	return false
}

// The policy is configured once. bluemonday policies are read-only during
// Sanitize, so sharing one avoids rebuilding the allowlist for every item.
var sanitizer = func() *bluemonday.Policy {
	p := bluemonday.UGCPolicy()
	p.AllowImages()
	p.AllowAttrs("src", "alt", "title", "width", "height").OnElements("img")
	// Only network schemes. `data:` is deliberately absent: a data:text/html
	// (or data:image/svg+xml) link survives every other filter and executes in
	// the iOS WKWebView that renders article HTML. Images are already rewritten
	// to the authenticated /api/v1/assets/{id} proxy before they reach a client.
	p.AllowURLSchemes("http", "https")
	return p
}()

// SanitizeHTML removes scripts/forms/iframes and dangerous URL schemes.
func SanitizeHTML(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	return sanitizer.Sanitize(raw)
}

func PlainText(raw string) string { return plainText(raw) }

func plainText(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	doc, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return strings.TrimSpace(raw)
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style") {
			return
		}
		if n.Type == html.TextNode {
			t := strings.TrimSpace(n.Data)
			if t != "" {
				if b.Len() > 0 {
					b.WriteByte(' ')
				}
				b.WriteString(t)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return strings.TrimSpace(b.String())
}

func buildItems(feed *gofeed.Feed, policy string, now time.Time) ([]Item, string, bool) {
	invalid := 0
	seen := map[string]bool{}
	items := make([]Item, 0, len(feed.Items))
	for _, it := range feed.Items {
		guid := decideGUID(it, policy)
		if guid == "" || seen[guid] {
			invalid++
		}
		seen[guid] = true
		pub := time.Time{}
		if it.PublishedParsed != nil {
			pub = it.PublishedParsed.UTC()
		} else if it.UpdatedParsed != nil {
			pub = it.UpdatedParsed.UTC()
		}
		content := it.Content
		if strings.TrimSpace(content) == "" {
			content = it.Description
		}
		content = SanitizeHTML(content)
		// plainText runs a full HTML parse, so derive both the body text and the
		// summary from a single pass when the description *is* the content (the
		// common case for feeds without <content:encoded>).
		contentText := plainText(content)
		summary := ""
		if strings.TrimSpace(it.Description) == content {
			summary = contentText
		} else {
			summary = plainText(it.Description)
		}
		if summary == "" {
			summary = contentText
		}
		author := ""
		if it.Author != nil {
			author = strings.TrimSpace(it.Author.Name)
		}
		if author == "" && len(it.Authors) > 0 && it.Authors[0] != nil {
			author = strings.TrimSpace(it.Authors[0].Name)
		}
		items = append(items, Item{
			GUID:        guid,
			URL:         strings.TrimSpace(it.Link),
			Title:       strings.TrimSpace(it.Title),
			Author:      author,
			PublishedAt: pub,
			FetchedAt:   now,
			ContentHTML: content,
			ContentText: contentText,
			Summary:     summary,
			ContentHash: contentHash(it.Title, author, it.Link, content, summary),
		})
	}
	degraded := false
	if len(items) > 0 && invalid > len(items)/20 && policy == "id" {
		degraded = true
		policy = "sha1:link_published"
		for i, it := range feed.Items {
			g := decideGUID(it, policy)
			if g == "" {
				g = fallbackGUID(it)
			}
			items[i].GUID = g
		}
	}
	// Never emit duplicate identities, even after policy degradation.
	seen = make(map[string]bool, len(items))
	for i := range items {
		if items[i].GUID == "" || seen[items[i].GUID] {
			items[i].GUID = sha1hex(items[i].GUID + items[i].URL + items[i].Title + items[i].ContentHTML + strconv.Itoa(i))
		}
		seen[items[i].GUID] = true
	}
	return items, policy, degraded
}

func contentHash(title, author, link, content, summary string) string {
	sum := sha256.Sum256([]byte(title + "\x00" + author + "\x00" + link + "\x00" + content + "\x00" + summary))
	return hex.EncodeToString(sum[:])
}

func decideGUID(it *gofeed.Item, policy string) string {
	id := strings.TrimSpace(it.GUID)
	link := strings.TrimSpace(it.Link)
	pub := ""
	if it.PublishedParsed != nil {
		pub = strconv.FormatInt(it.PublishedParsed.Unix(), 10)
	} else if it.UpdatedParsed != nil {
		pub = strconv.FormatInt(it.UpdatedParsed.Unix(), 10)
	}
	title := strings.TrimSpace(it.Title)
	content := it.Content
	if content == "" {
		content = it.Description
	}
	switch policy {
	case "link":
		return link
	case "sha1:link_published":
		return sha1hex(link + pub)
	case "sha1:link_published_title":
		return sha1hex(link + pub + title)
	case "sha1:link_published_title_content":
		return sha1hex(link + pub + title + content)
	case "sha1:title":
		return sha1hex(title)
	case "sha1:title_published":
		return sha1hex(title + pub)
	case "sha1:title_published_content":
		return sha1hex(title + pub + content)
	case "sha1:content":
		return sha1hex(content)
	case "sha1:content_published":
		return sha1hex(content + pub)
	case "sha1:published":
		return sha1hex(pub)
	default:
		if id != "" {
			return id
		}
		return fallbackGUID(it)
	}
}

func fallbackGUID(it *gofeed.Item) string {
	if it.Link != "" {
		pub := ""
		if it.PublishedParsed != nil {
			pub = strconv.FormatInt(it.PublishedParsed.Unix(), 10)
		}
		return sha1hex(it.Link + pub)
	}
	if it.Title != "" {
		return sha1hex(it.Title + it.Link + it.Content)
	}
	return sha1hex(it.Description + it.Link)
}

func sha1hex(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}
