package store

import (
	"database/sql"
	"errors"
	"fmt"
)

type RetentionReport struct {
	Hidden int
	Used   int64
	Quota  int64
}

// EnforceUserPolicies applies per-subscription retention/article limits and
// then the user's logical storage quota. Hidden state is per user: shared rows
// and other users' visibility are never changed by eviction.
func (s *Store) EnforceUserPolicies(userID string) (RetentionReport, error) {
	now := unix(s.now())
	tx, err := s.db.Begin()
	if err != nil {
		return RetentionReport{}, err
	}
	defer func() { _ = tx.Rollback() }()
	hidden, articleIDs, err := applyRetentionTx(tx, userID, now)
	if err != nil {
		return RetentionReport{}, err
	}
	quota, err := userQuotaTx(tx, userID)
	if err != nil {
		return RetentionReport{}, err
	}
	quotaHidden, quotaIDs, err := applyQuotaTx(tx, userID, quota, now)
	if err != nil {
		return RetentionReport{}, err
	}
	hidden += quotaHidden
	articleIDs = append(articleIDs, quotaIDs...)
	used, err := userUsageTx(tx, userID)
	if err != nil {
		return RetentionReport{}, err
	}
	if hidden > 0 {
		for _, id := range articleIDs {
			if err := s.emit(tx, userID, "article", id, "delete", now); err != nil {
				return RetentionReport{}, err
			}
		}
		if err := s.refreshAllSubscriptionStatsTx(tx, userID, now); err != nil {
			return RetentionReport{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return RetentionReport{}, err
	}
	if hidden > 0 {
		_ = s.purgeOrphanArticles()
	}
	return RetentionReport{Hidden: hidden, Used: used, Quota: quota}, nil
}

func (s *Store) EnforceAllPolicies() error {
	rows, err := s.db.Query(`SELECT id FROM users WHERE deleted_at IS NULL AND status='active'`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			closeRows(rows)
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		closeRows(rows)
		return err
	}
	closeRows(rows)
	var errs []error
	for _, id := range ids {
		if _, err := s.EnforceUserPolicies(id); err != nil {
			errs = append(errs, fmt.Errorf("user %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

func applyRetentionTx(tx *sql.Tx, userID string, now int64) (int, []string, error) {
	rows, err := tx.Query(`SELECT s.id,s.source_id,s.retention_days,s.max_articles
		FROM subscriptions s WHERE s.user_id=? AND s.deleted_at IS NULL`, userID)
	if err != nil {
		return 0, nil, err
	}
	type policy struct {
		id            string
		sourceID      string
		retentionDays int
		maxArticles   int
	}
	var policies []policy
	for rows.Next() {
		var p policy
		if err := rows.Scan(&p.id, &p.sourceID, &p.retentionDays, &p.maxArticles); err != nil {
			closeRows(rows)
			return 0, nil, err
		}
		policies = append(policies, p)
	}
	if err := rows.Err(); err != nil {
		closeRows(rows)
		return 0, nil, err
	}
	closeRows(rows)
	ids := make([]string, 0)
	for _, p := range policies {
		if p.retentionDays > 0 {
			cutoff := now - int64(p.retentionDays)*86400
			candidates, err := tx.Query(`SELECT a.id FROM articles a
				LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
				WHERE a.source_id=? AND a.deleted_at IS NULL AND COALESCE(st.is_starred,0)=0
				  AND COALESCE(st.hidden_at,0)=0
				  AND COALESCE(NULLIF(a.published_at,0),a.fetched_at)<?`, userID, p.sourceID, cutoff)
			if err != nil {
				return 0, nil, err
			}
			for candidates.Next() {
				var id string
				if err := candidates.Scan(&id); err != nil {
					closeRows(candidates)
					return 0, nil, err
				}
				ids = append(ids, id)
			}
			if err := candidates.Err(); err != nil {
				closeRows(candidates)
				return 0, nil, err
			}
			closeRows(candidates)
		}
		if p.maxArticles > 0 {
			candidates, err := tx.Query(`SELECT id FROM (
				SELECT a.id,ROW_NUMBER() OVER (ORDER BY COALESCE(NULLIF(a.published_at,0),a.fetched_at) DESC,a.id DESC) AS rn
				FROM articles a WHERE a.source_id=? AND a.deleted_at IS NULL
			) ranked WHERE rn>?`, p.sourceID, p.maxArticles)
			if err != nil {
				return 0, nil, err
			}
			for candidates.Next() {
				var id string
				if err := candidates.Scan(&id); err != nil {
					closeRows(candidates)
					return 0, nil, err
				}
				ids = append(ids, id)
			}
			if err := candidates.Err(); err != nil {
				closeRows(candidates)
				return 0, nil, err
			}
			closeRows(candidates)
		}
	}
	ids = uniqueStrings(ids)
	hidden := 0
	hiddenIDs := make([]string, 0, len(ids))
	for _, id := range ids {
		res, err := tx.Exec(`INSERT INTO user_article_states(user_id,article_id,is_read,is_starred,hidden_at,version,updated_at)
			VALUES(?,? ,0,0,?,1,?)
			ON CONFLICT(user_id,article_id) DO UPDATE SET hidden_at=excluded.hidden_at,updated_at=excluded.updated_at
			WHERE user_article_states.hidden_at IS NULL AND user_article_states.is_starred=0`, userID, id, now, now)
		if err != nil {
			return hidden, hiddenIDs, err
		}
		n, _ := res.RowsAffected()
		if n > 0 {
			hidden += int(n)
			hiddenIDs = append(hiddenIDs, id)
		}
	}
	return hidden, hiddenIDs, nil
}

func uniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := in[:0]
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func userQuotaTx(q rowQuerier, userID string) (int64, error) {
	var quota int64
	err := q.QueryRow(`SELECT quota_bytes FROM users WHERE id=?`, userID).Scan(&quota)
	return quota, err
}

// applyQuotaTx hides oldest unstarred visible articles until usage is at or
// below quota. The loop bounds each batch and relies on the same visibility
// predicate as ListArticles.
func applyQuotaTx(tx *sql.Tx, userID string, quota, now int64) (int, []string, error) {
	if quota <= 0 {
		return 0, nil, nil
	}
	used, err := userUsageTx(tx, userID)
	if err != nil || used <= quota {
		return 0, nil, err
	}
	total := 0
	hiddenIDs := make([]string, 0)
	for used > quota {
		rows, err := tx.Query(`SELECT a.id
			FROM articles a
			JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
			LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
			WHERE a.deleted_at IS NULL AND st.hidden_at IS NULL AND COALESCE(st.is_starred,0)=0
			GROUP BY a.id
			ORDER BY COALESCE(NULLIF(a.published_at,0),a.fetched_at) ASC,a.id ASC LIMIT 100`, userID, userID)
		if err != nil {
			return total, hiddenIDs, err
		}
		var batch []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				closeRows(rows)
				return total, hiddenIDs, err
			}
			batch = append(batch, id)
		}
		if err := rows.Err(); err != nil {
			closeRows(rows)
			return total, hiddenIDs, err
		}
		closeRows(rows)
		if len(batch) == 0 {
			break
		}
		for _, id := range batch {
			res, err := tx.Exec(`INSERT INTO user_article_states(user_id,article_id,is_read,is_starred,hidden_at,version,updated_at)
				VALUES(?,? ,0,0,?,1,?)
				ON CONFLICT(user_id,article_id) DO UPDATE SET hidden_at=excluded.hidden_at,updated_at=excluded.updated_at
				WHERE user_article_states.hidden_at IS NULL AND user_article_states.is_starred=0`, userID, id, now, now)
			if err != nil {
				return total, hiddenIDs, err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				total++
				hiddenIDs = append(hiddenIDs, id)
			}
		}
		used, err = userUsageTx(tx, userID)
		if err != nil {
			return total, hiddenIDs, err
		}
	}
	return total, hiddenIDs, nil
}

func userUsageTx(q rowQuerier, userID string) (int64, error) {
	var body, media int64
	if err := q.QueryRow(`SELECT COALESCE(SUM(size),0) FROM (
		SELECT DISTINCT a.id,length(CAST(b.html AS BLOB)) AS size
		FROM articles a
		LEFT JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
		LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
		JOIN article_bodies b ON b.article_id=a.id
		WHERE a.deleted_at IS NULL AND (s.id IS NOT NULL AND st.hidden_at IS NULL OR st.is_starred=1)
	)`, userID, userID).Scan(&body); err != nil {
		return 0, err
	}
	if err := q.QueryRow(`SELECT COALESCE(SUM(bytes),0) FROM (
		SELECT DISTINCT m.id,m.bytes
		FROM media_assets m JOIN article_media am ON am.asset_id=m.id
		JOIN articles a ON a.id=am.article_id
		LEFT JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
		LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
		WHERE a.deleted_at IS NULL AND (s.id IS NOT NULL AND st.hidden_at IS NULL OR st.is_starred=1)
	)`, userID, userID).Scan(&media); err != nil {
		return 0, err
	}
	return body + media, nil
}

func (s *Store) UserUsage(userID string) (int64, error) {
	return userUsageTx(s.db, userID)
}

// purgeOrphanArticles physically removes only articles that no non-deleted
// subscription can see and no user has starred. This is global garbage
// collection, never a per-user retention action.
func (s *Store) purgeOrphanArticles() error {
	now := unix(s.now())
	rows, err := s.db.Query(`SELECT a.id FROM articles a WHERE a.deleted_at IS NOT NULL OR (NOT EXISTS (
		SELECT 1 FROM subscriptions s WHERE s.source_id=a.source_id AND s.deleted_at IS NULL
	) AND NOT EXISTS (
		SELECT 1 FROM user_article_states st WHERE st.article_id=a.id AND st.is_starred=1
	) AND NOT EXISTS (
		SELECT 1 FROM sync_snapshot_articles sa JOIN sync_snapshots ss ON ss.id=sa.snapshot_id
		WHERE sa.article_id=a.id AND ss.expires_at>?
	)) LIMIT 500`, now)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			closeRows(rows)
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		closeRows(rows)
		return err
	}
	closeRows(rows)
	for _, id := range ids {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		var sourceID string
		err = tx.QueryRow(`SELECT source_id FROM articles a WHERE a.id=? AND NOT EXISTS (
			SELECT 1 FROM subscriptions s WHERE s.source_id=a.source_id AND s.deleted_at IS NULL
		) AND NOT EXISTS (SELECT 1 FROM user_article_states st WHERE st.article_id=a.id AND st.is_starred=1)
		AND NOT EXISTS (SELECT 1 FROM sync_snapshot_articles sa JOIN sync_snapshots ss ON ss.id=sa.snapshot_id
			WHERE sa.article_id=a.id AND ss.expires_at>?)`, id, now).Scan(&sourceID)
		if errors.Is(err, sql.ErrNoRows) {
			_ = tx.Rollback()
			continue
		}
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := s.clearArticleMedia(tx, id); err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.Exec(`DELETE FROM article_fts WHERE article_id=?`, id); err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.Exec(`DELETE FROM articles WHERE id=?`, id); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	_, err = s.db.Exec(`UPDATE media_assets SET deleted_at=? WHERE ref_count<=0 AND deleted_at IS NULL`, unix(s.now()))
	return err
}

func (s *Store) refreshAllSubscriptionStatsTx(tx *sql.Tx, userID string, now int64) error {
	return s.refreshSubscriptionStatsAt(tx, now, userID, nil)
}
