package feed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	readability "github.com/go-shiori/go-readability"
)

const MaxPageBytes = 10 << 20

type Fulltext struct {
	Title   string
	HTML    string
	Text    string
	Excerpt string
}

// FetchPage fetches an article HTML page with the same SSRF and redirect rules
// as feed fetching.
func (f *Fetcher) FetchPage(ctx context.Context, rawURL string) ([]byte, string, error) {
	if err := f.ValidateURL(rawURL); err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", f.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.5")
	resp, err := f.Client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }() // response body is already consumed; close errors are not actionable
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", &HTTPError{Status: resp.StatusCode, RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	ct := strings.ToLower(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if ct != "" && ct != "text/html" && ct != "application/xhtml+xml" && ct != "application/octet-stream" {
		return nil, ct, fmt.Errorf("unsupported article content type %q", ct)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxPageBytes+1))
	if err != nil {
		return nil, ct, err
	}
	if len(body) > MaxPageBytes {
		return nil, ct, errors.New("article page exceeds size limit")
	}
	return body, ct, nil
}

// ExtractFulltext runs readability and returns sanitized HTML plus plain text.
// A near-empty extraction is treated as failure so the caller can keep the
// original feed content.
func ExtractFulltext(raw []byte, pageURL string) (Fulltext, error) {
	u, err := url.Parse(pageURL)
	if err != nil {
		return Fulltext{}, fmt.Errorf("parse article URL: %w", err)
	}
	art, err := readability.FromReader(bytes.NewReader(raw), u)
	if err != nil {
		return Fulltext{}, fmt.Errorf("readability: %w", err)
	}
	html := SanitizeHTML(art.Content)
	text := strings.TrimSpace(art.TextContent)
	if text == "" {
		text = PlainText(html)
	}
	if len([]rune(text)) < 80 || strings.TrimSpace(html) == "" {
		return Fulltext{}, errors.New("readability returned an empty or too-short article")
	}
	title := strings.TrimSpace(art.Title)
	if title == "" {
		title = strings.TrimSpace(art.SiteName)
	}
	return Fulltext{Title: title, HTML: html, Text: text, Excerpt: strings.TrimSpace(art.Excerpt)}, nil
}
