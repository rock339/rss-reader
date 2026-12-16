package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"rssreader/internal/feed"
	"rssreader/internal/store"
)

const webSubLease = 24 * time.Hour

func (s *Server) webSubLoop(ctx context.Context) {
	if strings.TrimSpace(s.cfg.BaseURL) == "" {
		return
	}
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	s.renewWebSub(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.renewWebSub(ctx)
		}
	}
}

func (s *Server) renewWebSub(ctx context.Context) {
	due, err := s.store.DueWebSubRenewals(time.Now(), 10*time.Minute)
	if err != nil {
		slog.Error("websub renew query", "error", err)
		return
	}
	for _, w := range due {
		if s.secretBox == nil {
			continue
		}
		plain, err := s.secretBox.Open(w.Secret)
		if err != nil {
			_ = s.store.MarkWebSubStatus(w.TopicURL, "failed")
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = s.sendWebSub(ctx, w.HubURL, w.TopicURL, plain)
		cancel()
		if err != nil {
			slog.Warn("websub renew", "topic", w.TopicURL, "error", err)
			_ = s.store.MarkWebSubStatus(w.TopicURL, "failed")
		} else {
			_ = s.store.MarkWebSubStatus(w.TopicURL, "pending")
		}
	}
}

func (s *Server) ensureWebSub(ctx context.Context, sourceID string) {
	if strings.TrimSpace(s.cfg.BaseURL) == "" {
		return
	}
	src, err := s.store.SourceByID(sourceID)
	if err != nil || strings.TrimSpace(src.HubURL) == "" {
		return
	}
	topic := firstNonEmpty(src.SelfURL, src.URL)
	if topic == "" {
		return
	}
	if existing, err := s.store.WebSubByTopic(topic); err == nil &&
		existing.Status == "active" && existing.LeaseExpiresAt != nil &&
		existing.LeaseExpiresAt.After(time.Now().Add(10*time.Minute)) {
		return
	}
	secret := randomSecret()
	if existing, err := s.store.WebSubByTopic(topic); err == nil && existing.Secret != "" && s.secretBox != nil {
		if plain, err := s.secretBox.Open(existing.Secret); err == nil {
			secret = plain
		}
	}
	if s.secretBox == nil {
		return
	}
	sealed, err := s.secretBox.Seal(secret)
	if err != nil {
		slog.Warn("websub seal", "topic", topic, "error", err)
		return
	}
	sub, err := s.store.UpsertWebSub(topic, src.HubURL, sealed)
	if err != nil {
		slog.Warn("websub upsert", "topic", topic, "error", err)
		return
	}
	subs, err := s.store.ActiveSubscribers(sourceID)
	if err != nil {
		return
	}
	for _, x := range subs {
		_ = s.store.AddWebSubUser(sub.ID, x.UserID)
	}
	if err := s.sendWebSub(ctx, src.HubURL, topic, secret); err != nil {
		slog.Warn("websub subscribe", "topic", topic, "error", err)
		_ = s.store.MarkWebSubStatus(topic, "failed")
	}
}

func (s *Server) sendWebSub(ctx context.Context, hubURL, topic, secret string) error {
	if err := s.fetcher.ValidateURL(hubURL); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hubURL, strings.NewReader(url.Values{
		"hub.mode":          {"subscribe"},
		"hub.topic":         {topic},
		"hub.callback":      {strings.TrimRight(s.cfg.BaseURL, "/") + "/api/v1/websub/callback"},
		"hub.verify":        {"async"},
		"hub.secret":        {secret},
		"hub.lease_seconds": {strconv.Itoa(int(webSubLease.Seconds()))},
	}.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", s.fetcher.UserAgent)
	resp, err := s.fetcher.Client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }() // body is unused; close errors are not actionable
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("hub subscribe HTTP %d", resp.StatusCode)
	}
	return nil
}

func randomSecret() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func (s *Server) handleWebSubVerify(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	mode := q.Get("hub.mode")
	topic := q.Get("hub.topic")
	challenge := q.Get("hub.challenge")
	if topic == "" || challenge == "" {
		http.Error(w, "missing topic or challenge", http.StatusBadRequest)
		return
	}
	switch mode {
	case "subscribe":
		if _, err := s.store.WebSubByTopic(topic); err != nil {
			http.Error(w, "unknown topic", http.StatusGone)
			return
		}
		lease := webSubLease
		if n, err := strconv.Atoi(q.Get("hub.lease_seconds")); err == nil && n > 0 {
			lease = time.Duration(n) * time.Second
		}
		if err := s.store.ActivateWebSub(topic, lease); err != nil {
			http.Error(w, "activate failed", http.StatusInternalServerError)
			return
		}
	case "unsubscribe":
		_ = s.store.MarkWebSubStatus(topic, "expired")
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, challenge)
}

func (s *Server) handleWebSubPush(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 10<<20))
	if err != nil || len(body) == 0 {
		http.Error(w, "empty payload", http.StatusBadRequest)
		return
	}
	_, self := feed.DiscoverLinks(body, r.Header.Get("Link"))
	if self == "" {
		http.Error(w, "missing self link", http.StatusBadRequest)
		return
	}
	sub, err := s.store.WebSubByTopic(self)
	if err != nil {
		http.Error(w, "unknown topic", http.StatusGone)
		return
	}
	signature := r.Header.Get("X-Hub-Signature")
	if signature == "" {
		signature = r.Header.Get("X-Hub-Signature-256")
	}
	if s.secretBox == nil {
		http.Error(w, "websub secret unavailable", http.StatusInternalServerError)
		return
	}
	secret, err := s.secretBox.Open(sub.Secret)
	if err != nil {
		http.Error(w, "websub secret invalid", http.StatusInternalServerError)
		return
	}
	ok := verifyWebSubSignature(secret, body, signature)
	payloadHash := sha256HexBytes(body)
	if !ok {
		if _, err := s.store.RecordWebSubDelivery(sub.ID, payloadHash, false, "rejected"); err != nil {
			http.Error(w, "record delivery", http.StatusInternalServerError)
			return
		}
		http.Error(w, "invalid signature", http.StatusForbidden)
		return
	}
	duplicate, err := s.store.HasAcceptedWebSubDelivery(sub.ID, payloadHash)
	if err != nil {
		http.Error(w, "check delivery", http.StatusInternalServerError)
		return
	}
	if duplicate {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	src, err := s.store.SourceByTopic(self)
	if err != nil {
		http.Error(w, "unknown source", http.StatusGone)
		return
	}
	res, err := feed.Parse(body, src.GUIDPolicy)
	if err != nil {
		http.Error(w, "invalid feed", http.StatusBadRequest)
		return
	}
	inputs := make([]store.ArticleInput, 0, len(res.Items))
	for _, item := range res.Items {
		inputs = append(inputs, store.ArticleInput{
			GUID: item.GUID, GUIDPolicy: res.GUIDPolicy, URL: item.URL, Title: item.Title, Author: item.Author,
			PublishedAt: item.PublishedAt, FetchedAt: item.FetchedAt, ContentHTML: item.ContentHTML,
			ContentText: item.ContentText, Summary: item.Summary, ContentHash: item.ContentHash,
		})
	}
	if _, err := s.store.UpsertArticles(src.ID, inputs); err != nil {
		http.Error(w, "store failed", http.StatusInternalServerError)
		return
	}
	// Record success only after articles are committed. A transient failure
	// above therefore remains retryable with the same hub payload hash.
	if _, err := s.store.RecordWebSubDelivery(sub.ID, payloadHash, true, "accepted"); err != nil {
		http.Error(w, "record delivery", http.StatusInternalServerError)
		return
	}
	subs, _ := s.store.ActiveSubscribers(src.ID)
	next := s.nextPoll(subs, time.Now())
	_ = s.store.UpdateSourceAfterFetch(src.ID, res.Title, res.SiteURL, res.Kind, src.ETag, src.LastModified, res.GUIDPolicy, "active", "", unixTime(next), 0)
	_ = s.store.SetSourceWebSub(src.ID, firstNonEmpty(res.HubURL, src.HubURL), firstNonEmpty(res.SelfURL, self))
	refreshed := make(map[string]struct{}, len(subs))
	for _, x := range subs {
		if _, ok := refreshed[x.UserID]; ok {
			continue
		}
		refreshed[x.UserID] = struct{}{}
		_ = s.store.RefreshSubscriptionStatsForSource(x.UserID, src.ID)
		s.notify.Notify(x.UserID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func verifyWebSubSignature(secret string, body []byte, header string) bool {
	if secret == "" || header == "" {
		return false
	}
	parts := strings.SplitN(header, "=", 2)
	if len(parts) != 2 {
		return false
	}
	var mac hash.Hash
	switch strings.ToLower(parts[0]) {
	case "sha1":
		mac = hmac.New(sha1.New, []byte(secret))
	case "sha256":
		mac = hmac.New(sha256.New, []byte(secret))
	default:
		return false
	}
	_, _ = mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(strings.ToLower(parts[1])))
}

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
