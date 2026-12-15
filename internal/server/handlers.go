package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"rssreader/internal/feed"
	"rssreader/internal/store"
)

func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.CountUsers()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	settings, err := s.store.Settings()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"api_version":  "v1",
		"server_time":  time.Now().UTC(),
		"needs_setup":  users == 0,
		"registration": settings.AllowRegistration,
		"site_name":    settings.SiteName,
		"features": map[string]bool{
			"long_poll":      true,
			"sync_bootstrap": true,
			"assets":         true,
			"opml":           true,
			"fulltext":       true,
			"websub":         s.cfg.BaseURL != "",
			"search":         true,
			"registration":   settings.AllowRegistration,
			"admin_console":  true,
			"password_reset": true,
		},
		"limits": map[string]int{
			"max_batch_state":       200,
			"max_article_batch":     50,
			"sync_changes_max":      1000,
			"long_poll_max_seconds": 25,
			"asset_max_bytes":       10 << 20,
			"opml_max_entries":      1000,
			"max_page_size":         200,
		},
	})
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	u, err := s.store.Authenticate(req.Email, req.Password)
	if err != nil {
		s.recordAuth(r, req.Email, "", false, "invalid_credentials")
		writeProblem(w, r, http.StatusUnauthorized, "unauthorized", "invalid email or password", nil)
		return
	}
	s.recordAuth(r, req.Email, u.ID, true, "ok")
	token, _, expires, err := s.store.CreateSession(u.ID, r.UserAgent(), hashIP(clientIP(r)), s.cfg.SessionTTL)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.setSessionCookie(w, r, token, expires)
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "expires_at": expires.UTC()})
}

// setSessionCookie issues the HttpOnly session cookie used by the Web client.
func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     "rss_session",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(s.cfg.SessionTTL.Seconds()),
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     "rss_session",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}

type tokenRequest struct {
	Email    string   `json:"email"`
	Password string   `json:"password"`
	Name     string   `json:"name"`
	Scopes   []string `json:"scopes"`
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	var req tokenRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	u, err := s.store.Authenticate(req.Email, req.Password)
	if err != nil {
		s.recordAuth(r, req.Email, "", false, "invalid_credentials")
		writeProblem(w, r, http.StatusUnauthorized, "unauthorized", "invalid email or password", nil)
		return
	}
	s.recordAuth(r, req.Email, u.ID, true, "ok")
	if strings.TrimSpace(req.Name) == "" {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_failed", "name is required", nil)
		return
	}
	scopes := strings.Join(req.Scopes, " ")
	if scopes == "" {
		scopes = "read write"
	}
	token, id, expires, err := s.store.CreateAPIToken(u.ID, req.Name, scopes, 180*24*time.Hour)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, u.ID, "token_create", "token", id, req.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"token": token, "token_id": id, "expires_at": expires.UTC(), "scopes": req.Scopes})
}

func (s *Server) recordAuth(r *http.Request, email, userID string, success bool, reason string) {
	if err := s.store.RecordAuthAttempt(strings.ToLower(strings.TrimSpace(email)), userID, hashIP(clientIP(r)), success, reason); err != nil {
		slog.Warn("audit login", "error", err)
	}
}

func (s *Server) handleAuthAudit(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	items, next, err := s.store.ListAuthAuditPage(r.URL.Query().Get("cursor"), intQuery(r, "limit", 100, 1, 500))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
}

func (s *Server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	if err := s.store.RevokeToken(u.ID, r.PathValue("token_id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, u.ID, "token_revoke", "token", r.PathValue("token_id"), "")
	noContent(w)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	used, err := s.store.UserUsage(u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	u.Used = used
	writeJSON(w, http.StatusOK, u)
}

type folderCreate struct {
	Name     string `json:"name"`
	Position int    `json:"position"`
}

func (s *Server) handleListFolders(w http.ResponseWriter, r *http.Request) {
	folders, err := s.store.ListFolders(userFrom(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": folders})
}

func (s *Server) handleCreateFolder(w http.ResponseWriter, r *http.Request) {
	var req folderCreate
	if !decodeJSON(w, r, &req) {
		return
	}
	f, err := s.store.CreateFolder(userFrom(r).ID, req.Name, req.Position)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify.Notify(userFrom(r).ID)
	writeJSON(w, http.StatusCreated, f)
}

type folderUpdate struct {
	Name     *string `json:"name"`
	Position *int    `json:"position"`
}

func (s *Server) handleUpdateFolder(w http.ResponseWriter, r *http.Request) {
	var req folderUpdate
	if !decodeJSON(w, r, &req) {
		return
	}
	version, ok := parseIfMatch(r)
	if !ok {
		writeProblem(w, r, http.StatusBadRequest, "invalid_request", "If-Match must be a positive integer", nil)
		return
	}
	f, err := s.store.UpdateFolder(userFrom(r).ID, r.PathValue("folder_id"), req.Name, req.Position, version)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify.Notify(userFrom(r).ID)
	writeJSON(w, http.StatusOK, f)
}

func (s *Server) handleDeleteFolder(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteFolder(userFrom(r).ID, r.PathValue("folder_id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify.Notify(userFrom(r).ID)
	noContent(w)
}

func parseIfMatch(r *http.Request) (*int, bool) {
	v := strings.Trim(r.Header.Get("If-Match"), `"`)
	if v == "" {
		return nil, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return nil, false
	}
	return &n, true
}

type subscriptionCreate struct {
	URL           string  `json:"url"`
	FolderID      *string `json:"folder_id"`
	Title         string  `json:"title"`
	TTLSeconds    int     `json:"ttl_seconds"`
	Paused        bool    `json:"paused"`
	RetentionDays *int    `json:"retention_days"`
	MaxArticles   *int    `json:"max_articles"`
}

type subscriptionUpdate struct {
	FolderID      *string `json:"folder_id"`
	Title         *string `json:"title"`
	TTLSeconds    *int    `json:"ttl_seconds"`
	Paused        *bool   `json:"paused"`
	RetentionDays *int    `json:"retention_days"`
	MaxArticles   *int    `json:"max_articles"`
}

func (s *Server) handleListSubscriptions(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListSubscriptions(userFrom(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	folder := r.URL.Query().Get("folder_id")
	if folder != "" {
		filtered := items[:0]
		for _, it := range items {
			if it.FolderID != nil && *it.FolderID == folder {
				filtered = append(filtered, it)
			}
		}
		items = filtered
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleCreateSubscription(w http.ResponseWriter, r *http.Request) {
	var req subscriptionCreate
	if !decodeJSON(w, r, &req) {
		return
	}
	sub, err := s.store.CreateSubscription(userFrom(r).ID, store.CreateSubscriptionParams{
		URL: req.URL, FolderID: req.FolderID, Title: req.Title, TTLSeconds: req.TTLSeconds,
		Paused: req.Paused, RetentionDays: req.RetentionDays, MaxArticles: req.MaxArticles,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	u := userFrom(r)
	s.notify.Notify(u.ID)
	s.startBackground(func(ctx context.Context) { _, _ = s.refreshSubscription(ctx, u.ID, sub.ID) })
	writeJSON(w, http.StatusCreated, sub)
}

func (s *Server) handleGetSubscription(w http.ResponseWriter, r *http.Request) {
	sub, err := s.store.GetSubscription(userFrom(r).ID, r.PathValue("subscription_id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

func (s *Server) handleUpdateSubscription(w http.ResponseWriter, r *http.Request) {
	var req subscriptionUpdate
	if !decodeJSON(w, r, &req) {
		return
	}
	version, ok := parseIfMatch(r)
	if !ok {
		writeProblem(w, r, http.StatusBadRequest, "invalid_request", "If-Match must be a positive integer", nil)
		return
	}
	p := store.UpdateSubscriptionParams{
		TTLSeconds: req.TTLSeconds, Paused: req.Paused, RetentionDays: req.RetentionDays,
		MaxArticles: req.MaxArticles, Version: version,
	}
	if req.FolderID != nil {
		v := *req.FolderID
		var ptr *string
		if v != "" {
			ptr = &v
		}
		p.FolderID = &ptr
	}
	if req.Title != nil {
		v := strings.TrimSpace(*req.Title)
		var ptr *string
		if v != "" {
			ptr = &v
		}
		p.Title = &ptr
	}
	sub, err := s.store.UpdateSubscription(userFrom(r).ID, r.PathValue("subscription_id"), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify.Notify(userFrom(r).ID)
	writeJSON(w, http.StatusOK, sub)
}

func (s *Server) handleDeleteSubscription(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteSubscription(userFrom(r).ID, r.PathValue("subscription_id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify.Notify(userFrom(r).ID)
	noContent(w)
}

func (s *Server) handleRefreshSubscription(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	id := r.PathValue("subscription_id")
	if _, err := s.store.GetSubscription(u.ID, id); err != nil {
		s.fail(w, r, err)
		return
	}
	job, err := s.store.CreateJob(u.ID, "refresh", map[string]any{"subscription_id": id})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.startBackground(func(ctx context.Context) {
		n, err := s.refreshSubscription(ctx, u.ID, id)
		if err != nil {
			_ = s.store.FinishJob(job.ID, "failed", nil, err.Error())
		} else {
			_ = s.store.FinishJob(job.ID, "done", map[string]any{"updated": n}, "")
		}
		s.notify.Notify(u.ID)
	}) {
		_ = s.store.FinishJob(job.ID, "failed", nil, "server is shutting down")
	}
	writeJSON(w, http.StatusAccepted, jobView(job))
}

func (s *Server) handleListArticles(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.ArticleFilter{
		UserID:         userFrom(r).ID,
		FolderID:       q.Get("folder_id"),
		SubscriptionID: q.Get("subscription_id"),
		State:          q.Get("state"),
		Query:          q.Get("q"),
		Cursor:         q.Get("cursor"),
		Limit:          intQuery(r, "limit", 50, 1, 200),
		PublishedAfter: timePtr(r, "published_after"),
		Before:         timePtr(r, "published_before"),
	}
	if raw := strings.TrimSpace(q.Get("ids")); raw != "" {
		parts := strings.Split(raw, ",")
		if len(parts) > 50 {
			writeProblem(w, r, http.StatusUnprocessableEntity, "validation_failed", "ids accepts at most 50 values", nil)
			return
		}
		for _, part := range parts {
			if id := strings.TrimSpace(part); id != "" {
				f.IDs = append(f.IDs, id)
			}
		}
	}
	if f.State == "" {
		f.State = "all"
	}
	page, err := s.store.ListArticles(f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

type articleBatchRequest struct {
	IDs []string `json:"ids"`
}

func (s *Server) handleBatchArticles(w http.ResponseWriter, r *http.Request) {
	var req articleBatchRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 50 {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_failed", "ids must contain 1..50 items", nil)
		return
	}
	items, missing, err := s.store.GetArticlesByIDs(userFrom(r).ID, req.IDs)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "missing_ids": missing})
}

func (s *Server) handleGetArticle(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.GetArticle(userFrom(r).ID, r.PathValue("article_id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	etag := `"` + a.ContentETag + `"`
	if match := r.Header.Get("If-None-Match"); match != "" && match == etag {
		w.Header().Set("ETag", etag)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=0, must-revalidate")
	writeJSON(w, http.StatusOK, a)
}

type stateRequest struct {
	MutationID string     `json:"mutation_id"`
	IsRead     *bool      `json:"is_read"`
	IsStarred  *bool      `json:"is_starred"`
	ClientTS   *time.Time `json:"client_ts"`
}

func (s *Server) handleUpdateState(w http.ResponseWriter, r *http.Request) {
	var req stateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.MutationID == "" || (req.IsRead == nil && req.IsStarred == nil) {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_failed", "mutation_id and at least one state field are required", nil)
		return
	}
	u := userFrom(r)
	key := idempotencyKey(r, "state:"+req.MutationID)
	hash := hashJSON(req)
	if rec, ok, err := s.store.IdempotencyGet(u.ID, key); err != nil {
		s.fail(w, r, err)
		return
	} else if ok {
		if rec.RequestHash != hash {
			writeProblem(w, r, http.StatusConflict, "idempotency_key_reused", "same key with a different request body", nil)
			return
		}
		w.Header().Set("Idempotency-Replayed", "true")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body)
		return
	}
	st, _, err := s.store.SetArticleState(u.ID, r.PathValue("article_id"), req.IsRead, req.IsStarred)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	body, _ := json.Marshal(st)
	s.notify.Notify(u.ID)
	_ = s.store.IdempotencyPut(u.ID, key, hash, http.StatusOK, body)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

type batchStateRequest struct {
	MutationID string           `json:"mutation_id"`
	Items      []batchStateItem `json:"items"`
}

type batchStateItem struct {
	ArticleID string `json:"article_id"`
	IsRead    *bool  `json:"is_read"`
	IsStarred *bool  `json:"is_starred"`
}

func (s *Server) handleBatchState(w http.ResponseWriter, r *http.Request) {
	var req batchStateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.MutationID == "" || len(req.Items) == 0 || len(req.Items) > 200 {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_failed", "mutation_id and 1..200 items are required", nil)
		return
	}
	u := userFrom(r)
	key := idempotencyKey(r, "batch:"+req.MutationID)
	hash := hashJSON(req)
	if rec, ok, err := s.store.IdempotencyGet(u.ID, key); err != nil {
		s.fail(w, r, err)
		return
	} else if ok {
		if rec.RequestHash != hash {
			writeProblem(w, r, http.StatusConflict, "idempotency_key_reused", "same key with a different request body", nil)
			return
		}
		w.Header().Set("Idempotency-Replayed", "true")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body)
		return
	}
	// One transaction for the whole batch: the previous implementation opened a
	// transaction per item (200 items = 200 commits).
	inputs := make([]store.StateInput, 0, len(req.Items))
	for _, item := range req.Items {
		inputs = append(inputs, store.StateInput{ArticleID: item.ArticleID, IsRead: item.IsRead, IsStarred: item.IsStarred})
	}
	outcomes, maxSeq, err := s.store.SetArticleStates(u.ID, inputs)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	results := make([]map[string]any, 0, len(outcomes))
	for i, outcome := range outcomes {
		articleID := req.Items[i].ArticleID
		if outcome.Err != nil {
			code, title, status := "not_found", "Not found", http.StatusNotFound
			if errors.Is(outcome.Err, store.ErrInvalid) {
				code, title, status = "validation_failed", "Invalid item", http.StatusUnprocessableEntity
			}
			results = append(results, map[string]any{"article_id": articleID, "ok": false,
				"error": map[string]any{"code": code, "title": title, "status": status}})
			continue
		}
		results = append(results, map[string]any{"article_id": articleID, "ok": true, "state": outcome.State})
	}
	body, _ := json.Marshal(map[string]any{"seq": maxSeq, "results": results})
	s.notify.Notify(u.ID)
	_ = s.store.IdempotencyPut(u.ID, key, hash, http.StatusOK, body)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

type markAllReadRequest struct {
	MutationID     string     `json:"mutation_id"`
	FolderID       *string    `json:"folder_id"`
	SubscriptionID *string    `json:"subscription_id"`
	Before         *time.Time `json:"before"`
}

func (s *Server) handleMarkAllRead(w http.ResponseWriter, r *http.Request) {
	var req markAllReadRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.MutationID == "" || (req.FolderID == nil && req.SubscriptionID == nil) {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_failed", "mutation_id and one scope are required", nil)
		return
	}
	u := userFrom(r)
	before := time.Now().UTC()
	if req.Before != nil {
		before = req.Before.UTC()
	}
	job, err := s.store.CreateJob(u.ID, "mark_all_read", map[string]any{"folder_id": req.FolderID, "subscription_id": req.SubscriptionID})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.startBackground(func(context.Context) {
		b, seq, err := s.store.MarkAllRead(u.ID, req.FolderID, req.SubscriptionID, before)
		if err != nil {
			_ = s.store.FinishJob(job.ID, "failed", nil, err.Error())
		} else {
			_ = s.store.FinishJob(job.ID, "done", map[string]any{"bulk": b, "seq": seq}, "")
			s.notify.Notify(u.ID)
		}
	}) {
		_ = s.store.FinishJob(job.ID, "failed", nil, "server is shutting down")
	}
	writeJSON(w, http.StatusAccepted, jobView(job))
}

func (s *Server) handleArticleAssets(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ArticleAssets(userFrom(r).ID, r.PathValue("article_id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleFulltext(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	articleID := r.PathValue("article_id")
	article, err := s.store.GetArticle(u.ID, articleID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if strings.TrimSpace(article.URL) == "" {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_failed", "article has no source URL", nil)
		return
	}
	job, err := s.store.CreateJob(u.ID, "fulltext", map[string]any{"article_id": articleID})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.startBackground(func(parent context.Context) {
		ctx, cancel := context.WithTimeout(parent, 60*time.Second)
		defer cancel()
		raw, _, err := s.fetcher.FetchPage(ctx, article.URL)
		if err == nil {
			var ft feed.Fulltext
			ft, err = feed.ExtractFulltext(raw, article.URL)
			if err == nil {
				var updated store.Article
				updated, err = s.store.SetFulltext(u.ID, articleID, ft.Title, ft.HTML, ft.Text)
				if err == nil {
					_ = s.store.FinishJob(job.ID, "done", map[string]any{"article_id": articleID, "content_version": updated.ContentVersion}, "")
					s.notify.Notify(u.ID)
					return
				}
			}
		}
		_ = s.store.FinishJob(job.ID, "failed", nil, err.Error())
		s.notify.Notify(u.ID)
	}) {
		_ = s.store.FinishJob(job.ID, "failed", nil, "server is shutting down")
	}
	writeJSON(w, http.StatusAccepted, jobView(job))
}

func (s *Server) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	snapshotID := strings.TrimSpace(q.Get("snapshot_id"))
	cursor := strings.TrimSpace(q.Get("cursor"))
	if cursor != "" && snapshotID == "" {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_failed", "snapshot_id is required with cursor", nil)
		return
	}
	b, err := s.store.Bootstrap(userFrom(r).ID, snapshotID, cursor)
	if err != nil {
		if errors.Is(err, store.ErrSnapshotExpired) {
			writeProblem(w, r, http.StatusGone, "snapshot_expired", "bootstrap snapshot expired; restart bootstrap", nil)
			return
		}
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) handleChanges(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	sinceRaw := r.URL.Query().Get("since_seq")
	since, err := strconv.ParseInt(sinceRaw, 10, 64)
	if err != nil || since < 0 {
		writeProblem(w, r, http.StatusBadRequest, "invalid_request", "since_seq must be a non-negative integer", nil)
		return
	}
	limit := intQuery(r, "limit", 500, 1, 1000)
	wait := intQuery(r, "wait", 0, 0, 25)
	page, err := s.store.Changes(u.ID, since, limit)
	if err != nil {
		if errors.Is(err, store.ErrSyncReset) {
			st, _ := s.store.SyncStatus(u.ID)
			writeProblem(w, r, http.StatusGone, "sync_reset_required", "cursor is older than the retention window", map[string]any{"oldest_retained_seq": st.OldestRetainedSeq, "current_seq": st.CurrentSeq})
			return
		}
		s.fail(w, r, err)
		return
	}
	if len(page.Changes) == 0 && wait > 0 && !page.HasMore {
		if !s.acquireWaiter(u.ID) {
			w.Header().Set("Retry-After", "1")
			writeProblem(w, r, http.StatusTooManyRequests, "too_many_waiters", "too many concurrent long polls", nil)
			return
		}
		s.notify.Wait(r.Context(), u.ID, time.Duration(wait)*time.Second)
		s.releaseWaiter(u.ID)
		page, err = s.store.Changes(u.ID, since, limit)
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	w.Header().Set("X-Sync-Seq", strconv.FormatInt(page.NextSeq, 10))
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) handleSyncStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.store.SyncStatus(userFrom(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"current_seq": st.CurrentSeq, "oldest_retained_seq": st.OldestRetainedSeq,
		"server_time": st.ServerTime, "snapshot_ttl_seconds": 600,
	})
}

func (s *Server) handleJob(w http.ResponseWriter, r *http.Request) {
	j, err := s.store.GetJob(userFrom(r).ID, r.PathValue("job_id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, jobView(j))
}

func jobView(j store.Job) map[string]any {
	var result any
	if len(j.Result) > 0 {
		_ = json.Unmarshal(j.Result, &result)
	}
	var errObj any
	if j.Error != "" {
		errObj = map[string]any{"code": "job_failed", "title": "Job failed", "status": 500, "detail": j.Error}
	}
	return map[string]any{
		"id": j.ID, "kind": j.Kind, "status": j.Status, "created_at": j.CreatedAt,
		"updated_at": j.UpdatedAt, "finished_at": j.FinishedAt, "result": result, "error": errObj,
	}
}

func idempotencyKey(r *http.Request, fallback string) string {
	if v := strings.TrimSpace(r.Header.Get("Idempotency-Key")); v != "" {
		return v
	}
	return fallback
}

func hashJSON(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
