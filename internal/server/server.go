package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"rssreader/internal/feed"
	"rssreader/internal/store"
)

type Config struct {
	Addr                    string
	DBPath                  string
	DataDir                 string
	AdminEmail              string
	AdminPassword           string
	FetchInterval           time.Duration
	DefaultTTL              int
	AllowPrivate            bool
	SessionTTL              time.Duration
	ChangeRetention         time.Duration
	CleanupInterval         time.Duration
	BaseURL                 string
	SecretKey               []byte
	RateLimitPerMinute      int
	RateLimitBurst          int
	LoginRateLimitPerMinute int
	LoginRateLimitBurst     int
	Mailer                  Mailer
}

func DefaultConfig() Config {
	return Config{
		Addr:                    ":8080",
		DBPath:                  "./data/rss.db",
		DataDir:                 "./data",
		AdminEmail:              "admin@example.com",
		AdminPassword:           "",
		FetchInterval:           30 * time.Second,
		DefaultTTL:              3600,
		SessionTTL:              30 * 24 * time.Hour,
		ChangeRetention:         30 * 24 * time.Hour,
		CleanupInterval:         time.Hour,
		RateLimitPerMinute:      6000,
		RateLimitBurst:          1000,
		LoginRateLimitPerMinute: 30,
		LoginRateLimitBurst:     10,
	}
}

type Server struct {
	cfg          Config
	store        *store.Store
	fetcher      *feed.Fetcher
	mux          *http.ServeMux
	notify       *Notifier
	secretBox    *SecretBox
	apiLimiter   *rateLimiter
	loginLimiter *rateLimiter
	mailer       Mailer
	admin        store.User
	sourceMu     sync.Map
	assetMu      sync.Map
	waitMu       sync.Mutex
	waiters      map[string]int
	lifecycleMu  sync.Mutex
	baseCtx      context.Context
	cancel       context.CancelFunc
	background   sync.WaitGroup
	closing      bool
	closeOnce    sync.Once
	closeErr     error
}

func New(cfg Config) (*Server, error) {
	if cfg.DBPath == "" {
		return nil, fmt.Errorf("db path is required")
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return nil, err
	}
	// Bootstrap admin only when an explicit password is configured. Otherwise
	// the first visitor completes the setup wizard at /setup.
	var admin store.User
	if strings.TrimSpace(cfg.AdminPassword) != "" {
		if len([]rune(cfg.AdminPassword)) < 8 {
			_ = st.Close()
			return nil, fmt.Errorf("admin password must be at least 8 characters")
		}
		admin, err = st.EnsureAdmin(cfg.AdminEmail, cfg.AdminPassword)
		if err != nil {
			_ = st.Close()
			return nil, err
		}
	}
	var box *SecretBox
	if len(cfg.SecretKey) > 0 {
		box, err = NewSecretBox(cfg.SecretKey)
		if err != nil {
			_ = st.Close()
			return nil, err
		}
	}
	if cfg.BaseURL != "" && box == nil {
		_ = st.Close()
		return nil, fmt.Errorf("WebSub requires a 32-byte secret key")
	}
	if cfg.Mailer == nil {
		cfg.Mailer = NewLogMailer()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		cfg:          cfg,
		store:        st,
		fetcher:      feed.NewFetcher(cfg.AllowPrivate),
		mux:          http.NewServeMux(),
		notify:       NewNotifier(),
		secretBox:    box,
		apiLimiter:   newRateLimiter(cfg.RateLimitPerMinute, cfg.RateLimitBurst),
		loginLimiter: newRateLimiter(cfg.LoginRateLimitPerMinute, cfg.LoginRateLimitBurst),
		mailer:       cfg.Mailer,
		admin:        admin,
		waiters:      make(map[string]int),
		baseCtx:      ctx,
		cancel:       cancel,
	}
	s.routes()
	for i := 0; i < 2; i++ {
		s.startBackground(s.jobWorker)
	}
	return s, nil
}

func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.lifecycleMu.Lock()
		s.closing = true
		s.cancel()
		s.notify.Close()
		s.lifecycleMu.Unlock()
		s.background.Wait()
		if err := s.store.RequeueRunningJobs(); err != nil && s.closeErr == nil {
			s.closeErr = err
		}
		if err := s.store.Close(); err != nil && s.closeErr == nil {
			s.closeErr = err
		}
	})
	return s.closeErr
}

func (s *Server) beginWork() bool {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.closing || s.baseCtx.Err() != nil {
		return false
	}
	s.background.Add(1)
	return true
}

func (s *Server) startBackground(fn func(context.Context)) bool {
	if !s.beginWork() {
		return false
	}
	go func() {
		defer s.background.Done()
		fn(s.baseCtx)
	}()
	return true
}

func (s *Server) Store() *store.Store { return s.store }
func (s *Server) AdminEmail() string  { return s.cfg.AdminEmail }

// FetchSource is used by the migration CLI and maintenance tooling. It is
// intentionally a thin wrapper around the scheduler's fetch path.
func (s *Server) FetchSource(ctx context.Context, sourceID string) (int, error) {
	return s.fetchSource(ctx, sourceID)
}
func (s *Server) Handler() http.Handler {
	h := s.recoverer(s.requestID(s.accessLog(s.securityHeaders(s.rateLimit(s.mux)))))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.beginWork() {
			writeProblem(w, r, http.StatusServiceUnavailable, "shutting_down", "server is shutting down", nil)
			return
		}
		defer s.background.Done()
		h.ServeHTTP(w, r)
	})
}

func (s *Server) routes() {
	mux := s.mux
	mux.HandleFunc("GET /api/v1/meta", s.handleMeta)
	mux.HandleFunc("POST /api/v1/setup", s.handleSetup)
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/register", s.handleRegister)
	mux.HandleFunc("POST /api/v1/auth/password-reset/request", s.handleRequestPasswordReset)
	mux.HandleFunc("POST /api/v1/auth/password-reset", s.handleResetPassword)
	mux.HandleFunc("POST /api/v1/auth/logout", s.auth(s.handleLogout))
	mux.HandleFunc("POST /api/v1/auth/tokens", s.handleCreateToken)
	mux.HandleFunc("DELETE /api/v1/auth/tokens/{token_id}", s.auth(s.handleRevokeToken))
	mux.HandleFunc("GET /api/v1/me", s.auth(s.handleMe))
	mux.HandleFunc("PATCH /api/v1/me", s.auth(s.handleUpdateMe))
	mux.HandleFunc("DELETE /api/v1/me", s.auth(s.handleDeleteMe))
	mux.HandleFunc("POST /api/v1/me/password", s.auth(s.handleChangePassword))
	mux.HandleFunc("GET /api/v1/me/sessions", s.auth(s.handleListSessions))
	mux.HandleFunc("DELETE /api/v1/me/sessions", s.auth(s.handleRevokeOtherSessions))
	mux.HandleFunc("DELETE /api/v1/me/sessions/{session_id}", s.auth(s.handleRevokeSession))
	mux.HandleFunc("GET /api/v1/me/tokens", s.auth(s.handleListTokens))
	mux.HandleFunc("GET /api/v1/admin/auth-audit", s.auth(s.handleAuthAudit))
	mux.HandleFunc("GET /api/v1/admin/audit-log", s.auth(s.handleAuditLog))
	mux.HandleFunc("GET /api/v1/admin/users", s.auth(s.handleListUsers))
	mux.HandleFunc("POST /api/v1/admin/users", s.auth(s.handleCreateUser))
	mux.HandleFunc("PATCH /api/v1/admin/users/{user_id}", s.auth(s.handleUpdateUser))
	mux.HandleFunc("DELETE /api/v1/admin/users/{user_id}", s.auth(s.handleDeleteUser))
	mux.HandleFunc("POST /api/v1/admin/users/{user_id}/password-reset", s.auth(s.handleAdminPasswordReset))
	mux.HandleFunc("GET /api/v1/admin/settings", s.auth(s.handleGetSettings))
	mux.HandleFunc("PATCH /api/v1/admin/settings", s.auth(s.handleUpdateSettings))

	mux.HandleFunc("GET /api/v1/folders", s.auth(s.handleListFolders))
	mux.HandleFunc("POST /api/v1/folders", s.auth(s.handleCreateFolder))
	mux.HandleFunc("PATCH /api/v1/folders/{folder_id}", s.auth(s.handleUpdateFolder))
	mux.HandleFunc("DELETE /api/v1/folders/{folder_id}", s.auth(s.handleDeleteFolder))

	mux.HandleFunc("GET /api/v1/subscriptions", s.auth(s.handleListSubscriptions))
	mux.HandleFunc("POST /api/v1/subscriptions", s.auth(s.handleCreateSubscription))
	mux.HandleFunc("GET /api/v1/subscriptions/{subscription_id}", s.auth(s.handleGetSubscription))
	mux.HandleFunc("PATCH /api/v1/subscriptions/{subscription_id}", s.auth(s.handleUpdateSubscription))
	mux.HandleFunc("DELETE /api/v1/subscriptions/{subscription_id}", s.auth(s.handleDeleteSubscription))
	mux.HandleFunc("POST /api/v1/subscriptions/import", s.auth(s.handleImportOPML))
	mux.HandleFunc("GET /api/v1/subscriptions/export", s.auth(s.handleExportOPML))
	mux.HandleFunc("POST /api/v1/subscriptions/{subscription_id}/refresh", s.auth(s.handleRefreshSubscription))

	mux.HandleFunc("GET /api/v1/articles", s.auth(s.handleListArticles))
	mux.HandleFunc("POST /api/v1/articles/batch", s.auth(s.handleBatchArticles))
	mux.HandleFunc("GET /api/v1/articles/{article_id}", s.auth(s.handleGetArticle))
	mux.HandleFunc("PATCH /api/v1/articles/{article_id}/state", s.auth(s.handleUpdateState))
	mux.HandleFunc("POST /api/v1/articles/state:batch", s.auth(s.handleBatchState))
	mux.HandleFunc("POST /api/v1/articles/mark-all-read", s.auth(s.handleMarkAllRead))
	mux.HandleFunc("GET /api/v1/articles/{article_id}/assets", s.auth(s.handleArticleAssets))
	mux.HandleFunc("POST /api/v1/articles/{article_id}/fulltext", s.auth(s.handleFulltext))

	mux.HandleFunc("GET /api/v1/sync/bootstrap", s.auth(s.handleBootstrap))
	mux.HandleFunc("GET /api/v1/sync/changes", s.auth(s.handleChanges))
	mux.HandleFunc("GET /api/v1/sync/status", s.auth(s.handleSyncStatus))

	mux.HandleFunc("GET /api/v1/assets/{asset_id}", s.auth(s.handleAsset))
	mux.HandleFunc("GET /api/v1/jobs/{job_id}", s.auth(s.handleJob))
	mux.HandleFunc("POST /accounts/ClientLogin", s.handleGReaderClientLogin)
	mux.HandleFunc("GET /reader/api/0/token", s.auth(s.handleGReaderToken))
	mux.HandleFunc("GET /reader/api/0/subscription/list", s.auth(s.handleGReaderSubscriptions))
	mux.HandleFunc("GET /reader/api/0/unread-count", s.auth(s.handleGReaderUnreadCount))
	mux.HandleFunc("POST /reader/api/0/edit-tag", s.auth(s.handleGReaderEditTag))
	mux.HandleFunc("POST /api/v1/accounts/ClientLogin", s.handleGReaderClientLogin)
	mux.HandleFunc("GET /api/v1/reader/api/0/token", s.auth(s.handleGReaderToken))
	mux.HandleFunc("GET /api/v1/reader/api/0/subscription/list", s.auth(s.handleGReaderSubscriptions))
	mux.HandleFunc("GET /api/v1/reader/api/0/unread-count", s.auth(s.handleGReaderUnreadCount))
	mux.HandleFunc("POST /api/v1/reader/api/0/edit-tag", s.auth(s.handleGReaderEditTag))
	mux.HandleFunc("GET /api/v1/websub/callback", s.handleWebSubVerify)
	mux.HandleFunc("POST /api/v1/websub/callback", s.handleWebSubPush)

	mux.Handle("/", s.staticHandler())
}

func (s *Server) acquireWaiter(userID string) bool {
	s.waitMu.Lock()
	defer s.waitMu.Unlock()
	if s.waiters[userID] >= 2 {
		return false
	}
	s.waiters[userID]++
	return true
}

func (s *Server) releaseWaiter(userID string) {
	s.waitMu.Lock()
	defer s.waitMu.Unlock()
	if s.waiters[userID] > 0 {
		s.waiters[userID]--
	}
	if s.waiters[userID] == 0 {
		delete(s.waiters, userID)
	}
}

func (s *Server) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.baseCtx, cancel)
	defer stop()
	s.startBackground(func(ctx context.Context) { s.scheduler(runCtx) })
	s.startBackground(func(ctx context.Context) { s.maintenance(runCtx) })
	s.startBackground(func(ctx context.Context) { s.webSubLoop(runCtx) })
	select {
	case <-ctx.Done():
	case <-s.baseCtx.Done():
	}
	return nil
}

// ---------------------------------------------------------------------------
// Middleware and auth
// ---------------------------------------------------------------------------

type ctxKey int

const (
	userKey ctxKey = iota
	viaCookieKey
	requestIDKey
	authMetaKey
)

// authMeta records how the request authenticated so account endpoints can mark
// the current session/token and revoke everything else.
type authMeta struct {
	SessionID string
	TokenID   string
	Scopes    string
	ViaCookie bool
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, meta, err := s.authenticate(r)
		if err != nil {
			writeProblem(w, r, http.StatusUnauthorized, "unauthorized", "missing or invalid credentials", nil)
			return
		}
		if meta.TokenID != "" && !tokenScopeAllows(meta.Scopes, r.Method) {
			writeProblem(w, r, http.StatusForbidden, "insufficient_scope", "API token lacks the required scope", nil)
			return
		}
		if meta.ViaCookie && isMutating(r.Method) && !s.sameOrigin(r) {
			writeProblem(w, r, http.StatusForbidden, "csrf_origin_mismatch", "cross-origin cookie request denied", nil)
			return
		}
		ctx := context.WithValue(r.Context(), userKey, u)
		ctx = context.WithValue(ctx, viaCookieKey, meta.ViaCookie)
		ctx = context.WithValue(ctx, authMetaKey, meta)
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) authenticate(r *http.Request) (store.User, authMeta, error) {
	if h := r.Header.Get("Authorization"); h != "" {
		if strings.HasPrefix(h, "GoogleLogin ") {
			t := strings.TrimSpace(strings.TrimPrefix(h, "GoogleLogin "))
			t = strings.TrimPrefix(t, "auth=")
			u, tokenID, scopes, err := s.store.UserAndTokenByAPIToken(strings.TrimSpace(t))
			return u, authMeta{TokenID: tokenID, Scopes: scopes}, err
		}
		parts := strings.SplitN(h, " ", 2)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			return store.User{}, authMeta{}, store.ErrNotFound
		}
		u, tokenID, scopes, err := s.store.UserAndTokenByAPIToken(strings.TrimSpace(parts[1]))
		return u, authMeta{TokenID: tokenID, Scopes: scopes}, err
	}
	if strings.HasSuffix(r.URL.Path, "/edit-tag") {
		_ = r.ParseForm()
		if t := r.FormValue("T"); t != "" {
			u, tokenID, scopes, err := s.store.UserAndTokenByAPIToken(t)
			return u, authMeta{TokenID: tokenID, Scopes: scopes}, err
		}
	}
	if c, err := r.Cookie("rss_session"); err == nil && c.Value != "" {
		u, sessionID, err := s.store.UserAndSessionByToken(c.Value)
		return u, authMeta{SessionID: sessionID, ViaCookie: true}, err
	}
	return store.User{}, authMeta{}, store.ErrNotFound
}

func metaFrom(r *http.Request) authMeta {
	m, _ := r.Context().Value(authMetaKey).(authMeta)
	return m
}

func userFrom(r *http.Request) store.User {
	u, _ := r.Context().Value(userKey).(store.User)
	return u
}

func isMutating(method string) bool {
	return method == http.MethodPost || method == http.MethodPatch || method == http.MethodPut || method == http.MethodDelete
}

func tokenScopeAllows(scopes, method string) bool {
	set := make(map[string]bool)
	for _, scope := range strings.Fields(scopes) {
		set[scope] = true
	}
	// Tokens created before scope enforcement may have an empty legacy value;
	// treat it as the historical read/write default.
	if len(set) == 0 {
		return true
	}
	required := "read"
	if isMutating(method) {
		required = "write"
	}
	return set[required]
}

func etagMatches(header, etag string) bool {
	etag = strings.TrimSpace(etag)
	for _, raw := range strings.Split(header, ",") {
		candidate := strings.TrimSpace(raw)
		if candidate == "*" {
			return true
		}
		candidate = strings.TrimPrefix(candidate, "W/")
		candidate = strings.TrimSpace(candidate)
		if candidate == etag {
			return true
		}
	}
	return false
}

func (s *Server) sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func (s *Server) requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if id == "" {
			id = uuid.Must(uuid.NewV7()).String()
		}
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey, id)))
	})
}

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r)
		slog.Info("http", "method", r.Method, "path", r.URL.Path, "status", sw.status, "duration_ms", time.Since(start).Milliseconds())
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("panic", "error", rec, "path", r.URL.Path)
				writeProblem(w, r, http.StatusInternalServerError, "internal_error", "internal server error", nil)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-XSS-Protection", "0")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
			h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		} else {
			// The Web client has no inline scripts. Inline styles are allowed for
			// article HTML produced by the server-side sanitizer.
			h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'")
		}
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// ---------------------------------------------------------------------------
// JSON, errors, helpers
// ---------------------------------------------------------------------------

type problem struct {
	Type      string         `json:"type"`
	Title     string         `json:"title"`
	Status    int            `json:"status"`
	Detail    string         `json:"detail,omitempty"`
	Instance  string         `json:"instance,omitempty"`
	Code      string         `json:"code"`
	RequestID string         `json:"request_id,omitempty"`
	Meta      map[string]any `json:"meta,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v != nil {
		if err := json.NewEncoder(w).Encode(v); err != nil {
			slog.Warn("json encode", "error", err)
		}
	}
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, detail string, meta map[string]any) {
	reqID, _ := r.Context().Value(requestIDKey).(string)
	p := problem{
		Type:      "https://rss.example.com/problems/" + strings.ReplaceAll(code, "_", "-"),
		Title:     http.StatusText(status),
		Status:    status,
		Detail:    detail,
		Instance:  r.URL.Path,
		Code:      code,
		RequestID: reqID,
		Meta:      meta,
	}
	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(p)
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeProblem(w, r, http.StatusNotFound, "not_found", "resource not found", nil)
	case errors.Is(err, store.ErrExists):
		writeProblem(w, r, http.StatusConflict, "already_exists", "resource already exists", nil)
	case errors.Is(err, store.ErrConflict):
		writeProblem(w, r, http.StatusConflict, "version_conflict", "resource was modified", nil)
	case errors.Is(err, store.ErrCursorAhead):
		writeProblem(w, r, http.StatusConflict, "cursor_ahead", "since_seq is ahead of the server", nil)
	case errors.Is(err, store.ErrLastAdmin):
		writeProblem(w, r, http.StatusConflict, "last_admin_protected", "at least one active admin must remain", nil)
	case errors.Is(err, store.ErrPasswordMismatch):
		writeProblem(w, r, http.StatusForbidden, "invalid_password", "current password is incorrect", nil)
	case errors.Is(err, store.ErrResetTokenExpired):
		writeProblem(w, r, http.StatusGone, "reset_token_invalid", "reset token is invalid or expired", nil)
	case errors.Is(err, store.ErrResetTokenUsed):
		writeProblem(w, r, http.StatusConflict, "reset_token_used", "reset token has already been used", nil)
	case errors.Is(err, store.ErrSyncReset):
		writeProblem(w, r, http.StatusGone, "sync_reset_required", "cursor is older than the retention window", nil)
	case errors.Is(err, store.ErrInvalid):
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_failed", err.Error(), nil)
	case errors.Is(err, feed.ErrGone):
		writeProblem(w, r, http.StatusGone, "feed_gone", "feed returned HTTP 410", nil)
	default:
		var he *feed.HTTPError
		if errors.As(err, &he) {
			status := http.StatusBadGateway
			if he.Status == http.StatusTooManyRequests {
				status = http.StatusTooManyRequests
			}
			if he.RetryAfter > 0 {
				w.Header().Set("Retry-After", fmt.Sprintf("%d", int(he.RetryAfter.Seconds())))
			}
			writeProblem(w, r, status, "feed_http_error", he.Error(), nil)
			return
		}
		slog.Error("request failed", "path", r.URL.Path, "error", err)
		writeProblem(w, r, http.StatusInternalServerError, "internal_error", "internal server error", nil)
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	defer func() { _ = r.Body.Close() }() // request body is fully decoded; close errors are not actionable
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "invalid_request", "invalid JSON: "+err.Error(), nil)
		return false
	}
	return true
}

func noContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}

func intQuery(r *http.Request, key string, def, min, max int) int {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	if n < min {
		n = min
	}
	if n > max {
		n = max
	}
	return n
}

// parseQuery validates all numeric/time filters before invoking handlers that
// would otherwise interpret malformed input as "filter absent".
func parseQuery(r *http.Request, values ...string) error {
	q := r.URL.Query()
	for _, key := range values {
		v := q.Get(key)
		if v == "" {
			continue
		}
		switch key {
		case "published_after", "published_before":
			if _, err := time.Parse(time.RFC3339, v); err != nil {
				return fmt.Errorf("%s must be RFC3339", key)
			}
		default:
			if _, err := strconv.Atoi(v); err != nil {
				return fmt.Errorf("%s must be an integer", key)
			}
		}
	}
	return nil
}

func timePtr(r *http.Request, key string) *time.Time {
	v := r.URL.Query().Get(key)
	if v == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return nil
	}
	return &t
}
