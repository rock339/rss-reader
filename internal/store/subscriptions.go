package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Subscription struct {
	ID            string     `json:"id"`
	SourceID      string     `json:"source_id"`
	FolderID      *string    `json:"folder_id"`
	Title         string     `json:"title"`
	URL           string     `json:"url"`
	SiteURL       *string    `json:"site_url"`
	Kind          string     `json:"kind"`
	UnreadCount   int        `json:"unread_count"`
	Paused        bool       `json:"paused"`
	TTLSeconds    int        `json:"ttl_seconds"`
	RetentionDays int        `json:"retention_days"`
	MaxArticles   int        `json:"max_articles"`
	Version       int        `json:"version"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	LastFetchAt   *time.Time `json:"last_fetch_at"`
	FetchStatus   string     `json:"fetch_status"`
	WebSubStatus  string     `json:"websub_status,omitempty"`
}

type CreateSubscriptionParams struct {
	URL        string
	FolderID   *string
	Title      string
	TTLSeconds int
	Paused     bool
	// Nil selects the defaults (90 days / 1000 articles). An explicit zero
	// means unlimited and must not be replaced by the default.
	RetentionDays *int
	MaxArticles   *int
}

type UpdateSubscriptionParams struct {
	FolderID      **string
	Title         **string
	TTLSeconds    *int
	Paused        *bool
	RetentionDays *int
	MaxArticles   *int
	Version       *int
}

type Source struct {
	ID           string
	URL          string
	Title        string
	SiteURL      string
	Kind         string
	ETag         string
	LastModified string
	GUIDPolicy   string
	PollInterval int
	FailureCount int
	NextPollAt   int64
	LastFetchAt  int64
	Status       string
	HubURL       string
	SelfURL      string
}

type Subscriber struct {
	UserID         string
	SubscriptionID string
	FolderID       *string
	TTLSeconds     int
}

func CanonicalURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("%w: url is required", ErrInvalid)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("%w: only http/https feeds are supported", ErrInvalid)
	}
	if u.Host == "" {
		return "", fmt.Errorf("%w: url host is required", ErrInvalid)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	if (u.Scheme == "http" && u.Port() == "80") || (u.Scheme == "https" && u.Port() == "443") {
		u.Host = u.Hostname()
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), nil
}

func (s *Store) CreateSubscription(userID string, p CreateSubscriptionParams) (Subscription, error) {
	canonical, err := CanonicalURL(p.URL)
	if err != nil {
		return Subscription{}, err
	}
	if p.TTLSeconds != 0 && p.TTLSeconds < 900 {
		return Subscription{}, fmt.Errorf("%w: ttl_seconds must be 0 or >= 900", ErrInvalid)
	}
	retentionDays := 90
	if p.RetentionDays != nil {
		retentionDays = *p.RetentionDays
	}
	maxArticles := 1000
	if p.MaxArticles != nil {
		maxArticles = *p.MaxArticles
	}
	if retentionDays < 0 || retentionDays > 3650 {
		return Subscription{}, fmt.Errorf("%w: retention_days must be between 0 and 3650", ErrInvalid)
	}
	if maxArticles < 0 || maxArticles > 1000000 {
		return Subscription{}, fmt.Errorf("%w: max_articles must be between 0 and 1000000", ErrInvalid)
	}
	now := unix(s.now())
	tx, err := s.db.Begin()
	if err != nil {
		return Subscription{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if p.FolderID != nil {
		if err := requireFolderTx(tx, userID, *p.FolderID); err != nil {
			return Subscription{}, err
		}
	}

	sourceID, err := s.ensureSource(tx, canonical, p.TTLSeconds)
	if err != nil {
		return Subscription{}, err
	}
	id := uuid.Must(uuid.NewV7()).String()
	if _, err := tx.Exec(`INSERT INTO subscriptions(id,user_id,source_id,folder_id,custom_title,ttl_seconds,paused,retention_days,max_articles,version,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,1,?,?)`,
		id, userID, sourceID, p.FolderID, nullIfEmpty(p.Title), p.TTLSeconds, boolInt(p.Paused), retentionDays, maxArticles, now, now); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return Subscription{}, fmt.Errorf("%w: %w", ErrExists, err)
		}
		return Subscription{}, err
	}
	// A fresh subscription starts a new retention window. Clearing hidden_at
	// restores previously evicted items from this source.
	rows, err := tx.Query(`SELECT article_id FROM user_article_states
		WHERE user_id=? AND hidden_at IS NOT NULL AND article_id IN (
			SELECT id FROM articles WHERE source_id=?
		)`, userID, sourceID)
	if err != nil {
		return Subscription{}, err
	}
	var restored []string
	for rows.Next() {
		var articleID string
		if err := rows.Scan(&articleID); err != nil {
			closeRows(rows)
			return Subscription{}, err
		}
		restored = append(restored, articleID)
	}
	if err := rows.Err(); err != nil {
		closeRows(rows)
		return Subscription{}, err
	}
	closeRows(rows)
	if _, err := tx.Exec(`UPDATE user_article_states SET hidden_at=NULL,updated_at=?
		WHERE user_id=? AND hidden_at IS NOT NULL AND article_id IN (
			SELECT id FROM articles WHERE source_id=?
		)`, now, userID, sourceID); err != nil {
		return Subscription{}, err
	}
	for _, articleID := range restored {
		if err := s.emit(tx, userID, "article", articleID, "upsert", now); err != nil {
			return Subscription{}, err
		}
	}
	if err := s.refreshSubscriptionStatsTx(tx, now, userID, &sourceID); err != nil {
		return Subscription{}, err
	}
	if err := s.emit(tx, userID, "subscription", id, "upsert", now); err != nil {
		return Subscription{}, err
	}
	if err := tx.Commit(); err != nil {
		return Subscription{}, err
	}
	return s.GetSubscription(userID, id)
}

func (s *Store) ensureSource(tx *sql.Tx, canonical string, ttl int) (string, error) {
	hash := sha256Hex(canonical)
	var id string
	err := tx.QueryRow(`SELECT id FROM feed_sources WHERE url_hash=? AND owner_scope='public'`, hash).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	interval := ttl
	if interval == 0 {
		interval = 3600
	}
	if interval < 900 {
		interval = 900
	}
	id = uuid.Must(uuid.NewV7()).String()
	now := unix(s.now())
	_, err = tx.Exec(`INSERT INTO feed_sources(id,canonical_url,url_hash,kind,title,owner_scope,next_poll_at,poll_interval,status,created_at,updated_at)
		VALUES(?,?,?,'rss','','public',0,?,'active',?,?)`,
		id, canonical, hash, interval, now, now)
	return id, err
}

func (s *Store) ListSubscriptions(userID string) ([]Subscription, error) {
	return listSubscriptionsTx(s.db, userID)
}

type queryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

func listSubscriptionsTx(q queryer, userID string) ([]Subscription, error) {
	rows, err := q.Query(`SELECT s.id,s.source_id,s.folder_id,
		COALESCE(NULLIF(s.custom_title,''), NULLIF(f.title,''), f.canonical_url),
		f.canonical_url,f.site_url,f.kind,COALESCE(st.unread_count,0),
		s.paused,s.ttl_seconds,s.retention_days,s.max_articles,s.version,
		s.created_at,s.updated_at,f.last_fetch_at,f.status,COALESCE(w.status,'')
		FROM subscriptions s
		JOIN feed_sources f ON f.id=s.source_id
		LEFT JOIN subscription_stats st ON st.user_id=s.user_id AND st.subscription_id=s.id
		LEFT JOIN websub_subscriptions w ON w.topic_url=COALESCE(NULLIF(f.self_url,''),f.canonical_url)
		WHERE s.user_id=? AND s.deleted_at IS NULL
		ORDER BY COALESCE(NULLIF(s.custom_title,''), f.title, f.canonical_url)`, userID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	out := make([]Subscription, 0)
	for rows.Next() {
		sub, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

func (s *Store) GetSubscription(userID, id string) (Subscription, error) {
	row := s.db.QueryRow(`SELECT s.id,s.source_id,s.folder_id,
		COALESCE(NULLIF(s.custom_title,''), NULLIF(f.title,''), f.canonical_url),
		f.canonical_url,f.site_url,f.kind,COALESCE(st.unread_count,0),
		s.paused,s.ttl_seconds,s.retention_days,s.max_articles,s.version,
		s.created_at,s.updated_at,f.last_fetch_at,f.status,COALESCE(w.status,'')
		FROM subscriptions s
		JOIN feed_sources f ON f.id=s.source_id
		LEFT JOIN subscription_stats st ON st.user_id=s.user_id AND st.subscription_id=s.id
		LEFT JOIN websub_subscriptions w ON w.topic_url=COALESCE(NULLIF(f.self_url,''),f.canonical_url)
		WHERE s.user_id=? AND s.id=? AND s.deleted_at IS NULL`, userID, id)
	sub, err := scanSubscription(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Subscription{}, ErrNotFound
	}
	return sub, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSubscription(row rowScanner) (Subscription, error) {
	var sub Subscription
	var folder, site sql.NullString
	var paused int
	var created, updated int64
	var lastFetch sql.NullInt64
	if err := row.Scan(&sub.ID, &sub.SourceID, &folder, &sub.Title, &sub.URL, &site, &sub.Kind, &sub.UnreadCount,
		&paused, &sub.TTLSeconds, &sub.RetentionDays, &sub.MaxArticles, &sub.Version,
		&created, &updated, &lastFetch, &sub.FetchStatus, &sub.WebSubStatus); err != nil {
		return Subscription{}, err
	}
	if folder.Valid {
		v := folder.String
		sub.FolderID = &v
	}
	if site.Valid && site.String != "" {
		v := site.String
		sub.SiteURL = &v
	}
	sub.Paused = paused != 0
	sub.CreatedAt, sub.UpdatedAt = fromUnix(created), fromUnix(updated)
	if lastFetch.Valid && lastFetch.Int64 > 0 {
		v := fromUnix(lastFetch.Int64)
		sub.LastFetchAt = &v
	}
	return sub, nil
}

func (s *Store) UpdateSubscription(userID, id string, p UpdateSubscriptionParams) (Subscription, error) {
	now := unix(s.now())
	tx, err := s.db.Begin()
	if err != nil {
		return Subscription{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var cur Subscription
	var customTitle sql.NullString
	err = tx.QueryRow(`SELECT s.id,s.source_id,s.folder_id,s.custom_title,s.ttl_seconds,s.paused,
		s.retention_days,s.max_articles,s.version
		FROM subscriptions s WHERE s.id=? AND s.user_id=? AND s.deleted_at IS NULL`, id, userID).
		Scan(&cur.ID, &cur.SourceID, &cur.FolderID, &customTitle, &cur.TTLSeconds, &cur.Paused,
			&cur.RetentionDays, &cur.MaxArticles, &cur.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return Subscription{}, ErrNotFound
	}
	if err != nil {
		return Subscription{}, err
	}
	if p.Version != nil && *p.Version != cur.Version {
		return Subscription{}, ErrConflict
	}
	folderID := cur.FolderID
	if p.FolderID != nil {
		folderID = *p.FolderID
		if folderID != nil {
			if err := requireFolderTx(tx, userID, *folderID); err != nil {
				return Subscription{}, err
			}
		}
	}
	title := customTitle
	if p.Title != nil {
		title = sql.NullString{}
		if *p.Title != nil {
			v := strings.TrimSpace(**p.Title)
			if v != "" {
				title = sql.NullString{String: v, Valid: true}
			}
		}
	}
	if p.TTLSeconds != nil {
		if *p.TTLSeconds != 0 && *p.TTLSeconds < 900 {
			return Subscription{}, fmt.Errorf("%w: ttl_seconds must be 0 or >= 900", ErrInvalid)
		}
		cur.TTLSeconds = *p.TTLSeconds
	}
	if p.Paused != nil {
		cur.Paused = *p.Paused
	}
	if p.RetentionDays != nil {
		if *p.RetentionDays < 0 || *p.RetentionDays > 3650 {
			return Subscription{}, fmt.Errorf("%w: retention_days must be between 0 and 3650", ErrInvalid)
		}
		cur.RetentionDays = *p.RetentionDays
	}
	if p.MaxArticles != nil {
		if *p.MaxArticles < 0 || *p.MaxArticles > 1000000 {
			return Subscription{}, fmt.Errorf("%w: max_articles must be between 0 and 1000000", ErrInvalid)
		}
		cur.MaxArticles = *p.MaxArticles
	}
	expectedVersion := cur.Version
	cur.Version++
	res, err := tx.Exec(`UPDATE subscriptions SET folder_id=?,custom_title=?,ttl_seconds=?,paused=?,retention_days=?,max_articles=?,version=?,updated_at=?
		WHERE id=? AND user_id=? AND deleted_at IS NULL AND version=?`,
		folderID, title, cur.TTLSeconds, boolInt(cur.Paused), cur.RetentionDays, cur.MaxArticles, cur.Version, now, id, userID, expectedVersion)
	if err != nil {
		return Subscription{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Subscription{}, err
	}
	if n == 0 {
		return Subscription{}, ErrConflict
	}
	if err := s.emit(tx, userID, "subscription", id, "upsert", now); err != nil {
		return Subscription{}, err
	}
	if err := tx.Commit(); err != nil {
		return Subscription{}, err
	}
	return s.GetSubscription(userID, id)
}

func requireFolderTx(tx *sql.Tx, userID, id string) error {
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM folders WHERE id=? AND user_id=? AND deleted_at IS NULL`, id, userID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteSubscription(userID, id string) error {
	now := unix(s.now())
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.Exec(`UPDATE subscriptions SET deleted_at=?,updated_at=?,version=version+1 WHERE id=? AND user_id=? AND deleted_at IS NULL`,
		now, now, id, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	if err := s.emit(tx, userID, "subscription", id, "delete", now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DueSources(now time.Time, limit int) ([]Source, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT id,canonical_url,title,COALESCE(site_url,''),kind,COALESCE(etag,''),COALESCE(last_modified,''),
		guid_policy,poll_interval,failure_count,next_poll_at,COALESCE(last_fetch_at,0),status,
		COALESCE(hub_url,''),COALESCE(self_url,'')
		FROM feed_sources
		WHERE status IN ('active','error') AND next_poll_at<=?
		ORDER BY next_poll_at LIMIT ?`, unix(now), limit)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	out := make([]Source, 0, limit)
	for rows.Next() {
		var x Source
		if err := rows.Scan(&x.ID, &x.URL, &x.Title, &x.SiteURL, &x.Kind, &x.ETag, &x.LastModified,
			&x.GUIDPolicy, &x.PollInterval, &x.FailureCount, &x.NextPollAt, &x.LastFetchAt, &x.Status,
			&x.HubURL, &x.SelfURL); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) SourceByID(id string) (Source, error) {
	var x Source
	err := s.db.QueryRow(`SELECT id,canonical_url,title,COALESCE(site_url,''),kind,COALESCE(etag,''),COALESCE(last_modified,''),
		guid_policy,poll_interval,failure_count,next_poll_at,COALESCE(last_fetch_at,0),status,
		COALESCE(hub_url,''),COALESCE(self_url,'')
		FROM feed_sources WHERE id=?`, id).
		Scan(&x.ID, &x.URL, &x.Title, &x.SiteURL, &x.Kind, &x.ETag, &x.LastModified,
			&x.GUIDPolicy, &x.PollInterval, &x.FailureCount, &x.NextPollAt, &x.LastFetchAt, &x.Status,
			&x.HubURL, &x.SelfURL)
	if errors.Is(err, sql.ErrNoRows) {
		return Source{}, ErrNotFound
	}
	return x, err
}

func (s *Store) ActiveSubscribers(sourceID string) ([]Subscriber, error) {
	rows, err := s.db.Query(`SELECT user_id,id,folder_id,CASE WHEN ttl_seconds=0 THEN 3600 ELSE ttl_seconds END
		FROM subscriptions WHERE source_id=? AND deleted_at IS NULL AND paused=0`, sourceID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []Subscriber
	for rows.Next() {
		var x Subscriber
		var folder sql.NullString
		if err := rows.Scan(&x.UserID, &x.SubscriptionID, &folder, &x.TTLSeconds); err != nil {
			return nil, err
		}
		if folder.Valid {
			v := folder.String
			x.FolderID = &v
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) UpdateSourceAfterFetch(id, title, siteURL, kind, etag, lastModified, guidPolicy, status, lastError string, nextPoll, failureCount int64) error {
	_, err := s.db.Exec(`UPDATE feed_sources SET title=CASE WHEN ?<>'' THEN ? ELSE title END,
		site_url=CASE WHEN ?<>'' THEN ? ELSE site_url END,
		kind=CASE WHEN ?<>'' THEN ? ELSE kind END,
		etag=NULLIF(?,''),last_modified=NULLIF(?,''),guid_policy=CASE WHEN ?<>'' THEN ? ELSE guid_policy END,
		status=?,last_error=NULLIF(?,''),next_poll_at=?,last_fetch_at=?,failure_count=?,updated_at=?
		WHERE id=?`,
		title, title, siteURL, siteURL, kind, kind, etag, lastModified, guidPolicy, guidPolicy,
		status, lastError, nextPoll, unix(s.now()), failureCount, unix(s.now()), id)
	return err
}

func (s *Store) SetSourceNextPoll(id string, next time.Time, status string) error {
	_, err := s.db.Exec(`UPDATE feed_sources SET next_poll_at=?,status=?,updated_at=? WHERE id=?`, unix(next), status, unix(s.now()), id)
	return err
}

func (s *Store) RefreshSubscriptionStats(userID string) error {
	return s.refreshSubscriptionStats(userID, nil)
}

// RefreshSubscriptionStatsForSource recomputes the cached counters only for the
// subscriptions that point at one source. A fetch changes exactly one source,
// so recomputing every subscription of every subscriber is wasted work (it made
// a fetch with N subscribers do N full-user aggregations).
func (s *Store) RefreshSubscriptionStatsForSource(userID, sourceID string) error {
	return s.refreshSubscriptionStats(userID, &sourceID)
}

func (s *Store) refreshSubscriptionStats(userID string, sourceID *string) error {
	return s.refreshSubscriptionStatsAt(s.db, unix(s.now()), userID, sourceID)
}

type sqlExecutor interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func (s *Store) refreshSubscriptionStatsTx(tx *sql.Tx, now int64, userID string, sourceID *string) error {
	return s.refreshSubscriptionStatsAt(tx, now, userID, sourceID)
}

type affectedSubscription struct {
	sourceID       string
	subscriptionID string
}

// refreshStatsForArticlesTx rebuilds counters only for active subscriptions
// that can see the changed articles, then notifies sync clients that those
// subscription representations changed.
func (s *Store) refreshStatsForArticlesTx(tx *sql.Tx, now int64, userID string, articleIDs []string) error {
	if len(articleIDs) == 0 {
		return nil
	}
	args := make([]any, 0, len(articleIDs)+1)
	args = append(args, userID)
	for _, id := range articleIDs {
		args = append(args, id)
	}
	rows, err := tx.Query(`SELECT DISTINCT s.source_id,s.id FROM subscriptions s
		JOIN articles a ON a.source_id=s.source_id
		WHERE s.user_id=? AND s.deleted_at IS NULL AND a.id IN (`+placeholders(len(articleIDs))+`)`, args...)
	if err != nil {
		return err
	}
	var affected []affectedSubscription
	for rows.Next() {
		var x affectedSubscription
		if err := rows.Scan(&x.sourceID, &x.subscriptionID); err != nil {
			closeRows(rows)
			return err
		}
		affected = append(affected, x)
	}
	if err := rows.Err(); err != nil {
		closeRows(rows)
		return err
	}
	closeRows(rows)
	refreshed := make(map[string]struct{})
	for _, x := range affected {
		if _, ok := refreshed[x.sourceID]; !ok {
			if err := s.refreshSubscriptionStatsTx(tx, now, userID, &x.sourceID); err != nil {
				return err
			}
			refreshed[x.sourceID] = struct{}{}
		}
		if err := s.emit(tx, userID, "subscription", x.subscriptionID, "upsert", now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) refreshSubscriptionStatsAt(exec sqlExecutor, now int64, userID string, sourceID *string) error {
	where := "s.deleted_at IS NULL"
	args := []any{now}
	if userID != "" {
		where += " AND s.user_id=?"
		args = append(args, userID)
	}
	if sourceID != nil {
		where += " AND s.source_id=?"
		args = append(args, *sourceID)
	}
	_, err := exec.Exec(`INSERT INTO subscription_stats(user_id,subscription_id,unread_count,newest_article_at,updated_at)
		SELECT s.user_id,s.id,
			COALESCE(SUM(CASE WHEN a.id IS NOT NULL AND (st.is_read IS NULL OR st.is_read=0)
				AND (st.hidden_at IS NULL OR st.is_starred=1) THEN 1 ELSE 0 END),0),
			MAX(CASE WHEN a.id IS NOT NULL AND (st.hidden_at IS NULL OR st.is_starred=1)
				THEN COALESCE(NULLIF(a.published_at,0),a.fetched_at) ELSE NULL END),?
		FROM subscriptions s
		LEFT JOIN articles a ON a.source_id=s.source_id AND a.deleted_at IS NULL
		LEFT JOIN user_article_states st ON st.user_id=s.user_id AND st.article_id=a.id
		WHERE `+where+`
		GROUP BY s.user_id,s.id
		ON CONFLICT(user_id,subscription_id) DO UPDATE SET
			unread_count=excluded.unread_count,newest_article_at=excluded.newest_article_at,updated_at=excluded.updated_at`,
		args...)
	return err
}

func nullIfEmpty(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
