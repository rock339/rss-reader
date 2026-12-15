package store

import (
	"database/sql"
	"errors"
	"fmt"
)

// RetentionReport summarizes one maintenance pass. Hidden counts are per-user
// visibility evictions; PurgedArticles are global rows that no user can see.
type RetentionReport struct {
	Hidden         int   `json:"hidden"`
	PurgedArticles int   `json:"purged_articles"`
	QuotaBytes     int64 `json:"quota_bytes"`
	UsedBytes      int64 `json:"used_bytes"`
}

type eviction struct {
	ArticleID      string
	SourceID       string
	GUIDHash       string
	SubscriptionID string
}

// EnforceUserPolicies applies retention, article-count and quota limits for
// one user. It is safe to call repeatedly; already hidden rows are excluded.
func (s *Store) EnforceUserPolicies(userID string) (RetentionReport, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return RetentionReport{}, err
	}
	defer func() { _ = tx.Rollback() }()
	now := unix(s.now())
	hidden, err := s.applyRetentionTx(tx, userID, now)
	if err != nil {
		return RetentionReport{}, err
	}
	quota, err := userQuotaTx(tx, userID)
	if err != nil {
		return RetentionReport{}, err
	}
	quotaHidden, err := s.applyQuotaTx(tx, userID, quota, now)
	if err != nil {
		return RetentionReport{}, err
	}
	hidden += quotaHidden
	used, err := userUsageTx(tx, userID)
	if err != nil {
		return RetentionReport{}, err
	}
	if err := tx.Commit(); err != nil {
		return RetentionReport{}, err
	}
	return RetentionReport{Hidden: hidden, QuotaBytes: quota, UsedBytes: used}, nil
}

// EnforceAllPolicies is the periodic maintenance entry point. One user's
// invalid data must not prevent other users' policies from being applied.
func (s *Store) EnforceAllPolicies() (RetentionReport, error) {
	rows, err := s.db.Query(`SELECT id FROM users WHERE status='active' AND deleted_at IS NULL`)
	if err != nil {
		return RetentionReport{}, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return RetentionReport{}, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return RetentionReport{}, err
	}
	var total RetentionReport
	var errs []error
	for _, id := range ids {
		report, err := s.EnforceUserPolicies(id)
		if err != nil {
			errs = append(errs, fmt.Errorf("enforce retention for %s: %w", id, err))
			continue
		}
		total.Hidden += report.Hidden
	}
	purged, err := s.purgeOrphanArticles()
	if err != nil {
		errs = append(errs, err)
	}
	total.PurgedArticles = purged
	return total, errors.Join(errs...)
}

const retentionCandidateSelect = `SELECT a.id,a.source_id,a.guid_hash,s.id
	FROM articles a
	JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
	LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
	WHERE a.deleted_at IS NULL AND COALESCE(st.is_starred,0)=0 AND ` + notHiddenForUser + `
	AND s.retention_days>0
	AND COALESCE(NULLIF(a.published_at,0),a.fetched_at) < ? - s.retention_days*86400`

const maxArticlesCandidateSelect = `WITH ranked AS (
	SELECT a.id,a.source_id,a.guid_hash,s.id AS subscription_id,s.max_articles,
		COALESCE(st.is_starred,0) AS starred,
		ROW_NUMBER() OVER (
			PARTITION BY s.id
			ORDER BY COALESCE(NULLIF(a.published_at,0),a.fetched_at) DESC,a.id DESC
		) AS row_num
	FROM articles a
	JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
	LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
	WHERE a.deleted_at IS NULL AND ` + notHiddenForUser + `
)
SELECT id,source_id,guid_hash,subscription_id FROM ranked
WHERE max_articles>0 AND row_num>max_articles AND starred=0`

func (s *Store) applyRetentionTx(tx *sql.Tx, userID string, now int64) (int, error) {
	rows, err := tx.Query(retentionCandidateSelect, userID, userID, userID, now)
	if err != nil {
		return 0, err
	}
	expired, err := scanEvictions(rows)
	if err != nil {
		return 0, err
	}
	rows, err = tx.Query(maxArticlesCandidateSelect, userID, userID, userID)
	if err != nil {
		return 0, err
	}
	overLimit, err := scanEvictions(rows)
	if err != nil {
		return 0, err
	}
	n, err := s.hideEvictionsTx(tx, userID, expired, "retention", now)
	if err != nil {
		return n, err
	}
	m, err := s.hideEvictionsTx(tx, userID, overLimit, "max_articles", now)
	return n + m, err
}

func scanEvictions(rows *sql.Rows) ([]eviction, error) {
	defer func() { _ = rows.Close() }()
	var out []eviction
	for rows.Next() {
		var e eviction
		if err := rows.Scan(&e.ArticleID, &e.SourceID, &e.GUIDHash, &e.SubscriptionID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, rows.Close()
}

func (s *Store) hideEvictionsTx(tx *sql.Tx, userID string, items []eviction, reason string, now int64) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	hidden := 0
	affectedSources := make(map[string]struct{})
	affectedSubs := make(map[string]struct{})
	for _, e := range items {
		res, err := tx.Exec(`INSERT INTO hidden_articles(user_id,source_id,guid_hash,reason,hidden_at)
			VALUES(?,?,?,?,?) ON CONFLICT(user_id,source_id,guid_hash) DO NOTHING`,
			userID, e.SourceID, e.GUIDHash, reason, now)
		if err != nil {
			return hidden, err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			continue
		}
		hidden++
		affectedSources[e.SourceID] = struct{}{}
		affectedSubs[e.SubscriptionID] = struct{}{}
		if err := s.emit(tx, userID, "article", e.ArticleID, "delete", now); err != nil {
			return hidden, err
		}
	}
	for sourceID := range affectedSources {
		if err := refreshSubscriptionStatsAt(tx, s.now(), userID, &sourceID); err != nil {
			return hidden, err
		}
	}
	for subID := range affectedSubs {
		if err := s.emit(tx, userID, "subscription", subID, "upsert", now); err != nil {
			return hidden, err
		}
	}
	return hidden, nil
}

func userQuotaTx(q interface {
	QueryRow(query string, args ...any) *sql.Row
}, userID string) (int64, error) {
	var quota int64
	err := q.QueryRow(`SELECT quota_bytes FROM users WHERE id=?`, userID).Scan(&quota)
	return quota, err
}

// userUsageTx counts the user's visible article bodies (UTF-8 bytes) and the
// cached bytes of media attached to those articles. Shared feeds are counted
// once per user because this is a logical per-user quota, not disk occupancy.
func userUsageTx(q interface {
	QueryRow(query string, args ...any) *sql.Row
}, userID string) (int64, error) {
	visibilityArgs := []any{userID, userID, userID}
	var bodyBytes int64
	err := q.QueryRow(`SELECT COALESCE(SUM(length(CAST(COALESCE(b.html,'') AS BLOB))),0)
		FROM articles a
		LEFT JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
		LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
		LEFT JOIN article_bodies b ON b.article_id=a.id
		WHERE a.deleted_at IS NULL AND (s.id IS NOT NULL OR st.is_starred=1) AND `+notHiddenForUser,
		visibilityArgs...).Scan(&bodyBytes)
	if err != nil {
		return 0, err
	}
	var mediaBytes int64
	err = q.QueryRow(`SELECT COALESCE(SUM(m.bytes),0) FROM media_assets m
		WHERE m.id IN (
			SELECT am.asset_id FROM article_media am
			JOIN articles a ON a.id=am.article_id
			LEFT JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
			LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
			WHERE a.deleted_at IS NULL AND (s.id IS NOT NULL OR st.is_starred=1) AND `+notHiddenForUser+`
		)`, visibilityArgs...).Scan(&mediaBytes)
	if err != nil {
		return 0, err
	}
	return bodyBytes + mediaBytes, nil
}

// UserUsage returns the current logical storage usage for /me and admin
// account views.
func (s *Store) UserUsage(userID string) (int64, error) {
	return userUsageTx(s.db, userID)
}

// usersUsage returns logical usage for many accounts in two aggregate queries.
func (s *Store) usersUsage(userIDs []string) (map[string]int64, error) {
	out := make(map[string]int64, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	in := placeholders(len(userIDs))
	args := make([]any, len(userIDs))
	for i, id := range userIDs {
		args[i] = id
	}
	visibleFrom := `FROM users u
		JOIN articles a ON a.deleted_at IS NULL
		LEFT JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=u.id AND s.deleted_at IS NULL
		LEFT JOIN user_article_states st ON st.user_id=u.id AND st.article_id=a.id`
	visibleWhere := `u.id IN (` + in + `) AND (s.id IS NOT NULL OR st.is_starred=1) AND ` + notHiddenForUserColumn("u.id")
	rows, err := s.db.Query(`SELECT u.id,COALESCE(SUM(length(CAST(COALESCE(b.html,'') AS BLOB))),0)
		`+visibleFrom+`
		LEFT JOIN article_bodies b ON b.article_id=a.id
		WHERE `+visibleWhere+`
		GROUP BY u.id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		var n int64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] += n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	mediaRows, err := s.db.Query(`SELECT visible.user_id,COALESCE(SUM(m.bytes),0) FROM (
			SELECT DISTINCT u.id AS user_id,am.asset_id
			`+visibleFrom+`
			JOIN article_media am ON am.article_id=a.id
			WHERE `+visibleWhere+`
		) visible JOIN media_assets m ON m.id=visible.asset_id
		GROUP BY visible.user_id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = mediaRows.Close() }()
	for mediaRows.Next() {
		var id string
		var n int64
		if err := mediaRows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] += n
	}
	return out, mediaRows.Err()
}

const quotaCandidateSelect = `SELECT a.id,a.source_id,a.guid_hash,s.id,
		length(CAST(COALESCE(b.html,'') AS BLOB)) + COALESCE((
			SELECT SUM(m.bytes) FROM media_assets m
			WHERE m.id IN (SELECT am.asset_id FROM article_media am WHERE am.article_id=a.id)
		),0) AS footprint
	FROM articles a
	JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
	LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
	LEFT JOIN article_bodies b ON b.article_id=a.id
	WHERE a.deleted_at IS NULL AND COALESCE(st.is_starred,0)=0 AND ` + notHiddenForUser + `
	ORDER BY COALESCE(NULLIF(a.published_at,0),a.fetched_at) ASC,a.id ASC
	LIMIT 500`

func (s *Store) applyQuotaTx(tx *sql.Tx, userID string, quota int64, now int64) (int, error) {
	if quota <= 0 {
		return 0, nil
	}
	hidden := 0
	for {
		used, err := userUsageTx(tx, userID)
		if err != nil {
			return hidden, err
		}
		if used <= quota {
			return hidden, nil
		}
		rows, err := tx.Query(quotaCandidateSelect, userID, userID, userID)
		if err != nil {
			return hidden, err
		}
		var candidates []eviction
		var freed int64
		need := used - quota
		for rows.Next() {
			var e eviction
			var footprint int64
			if err := rows.Scan(&e.ArticleID, &e.SourceID, &e.GUIDHash, &e.SubscriptionID, &footprint); err != nil {
				_ = rows.Close()
				return hidden, err
			}
			candidates = append(candidates, e)
			freed += footprint
			if freed >= need {
				break
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return hidden, err
		}
		if err := rows.Close(); err != nil {
			return hidden, err
		}
		if len(candidates) == 0 {
			// Everything left is starred or has no measurable body/media bytes.
			return hidden, nil
		}
		n, err := s.hideEvictionsTx(tx, userID, candidates, "quota", now)
		hidden += n
		if err != nil {
			return hidden, err
		}
		if n == 0 {
			return hidden, nil
		}
	}
}

// purgeOrphanArticles removes global rows only after no active subscriber can
// see them and no user starred them. Hidden GUID records intentionally remain.
func (s *Store) purgeOrphanArticles() (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	// Re-check visibility after acquiring the write transaction. A new
	// subscription may have committed since the candidate list was built.
	ids, err := orphanArticleIDsTx(tx, 500)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	in := placeholders(len(ids))
	mediaArgs := make([]any, 0, 2*len(args)+1)
	mediaArgs = append(mediaArgs, args...) // article IDs in the ref-count subquery
	mediaArgs = append(mediaArgs, unix(s.now()))
	mediaArgs = append(mediaArgs, args...) // article IDs in the target selection
	if _, err := tx.Exec(`UPDATE media_assets SET ref_count=MAX(ref_count-(
			SELECT COUNT(*) FROM article_media am
			WHERE am.asset_id=media_assets.id AND am.article_id IN (`+in+`)
		),0), updated_at=?
		WHERE id IN (SELECT DISTINCT asset_id FROM article_media WHERE article_id IN (`+in+`))`,
		mediaArgs...); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM article_fts WHERE article_id IN (`+in+`)`, args...); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM articles WHERE id IN (`+in+`)`, args...); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE media_assets SET deleted_at=?,updated_at=? WHERE ref_count=0 AND deleted_at IS NULL`,
		unix(s.now()), unix(s.now())); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(ids), nil
}

func orphanArticleIDsTx(q interface {
	Query(query string, args ...any) (*sql.Rows, error)
}, limit int) ([]string, error) {
	rows, err := q.Query(`SELECT a.id FROM articles a
		WHERE a.deleted_at IS NULL
		AND NOT EXISTS (
			SELECT 1 FROM subscriptions s
			WHERE s.source_id=a.source_id AND s.deleted_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM hidden_articles h
				WHERE h.user_id=s.user_id AND h.source_id=a.source_id AND h.guid_hash=a.guid_hash)
		)
		AND NOT EXISTS (SELECT 1 FROM user_article_states st
			JOIN users u ON u.id=st.user_id AND u.deleted_at IS NULL
			WHERE st.article_id=a.id AND st.is_starred=1)
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
