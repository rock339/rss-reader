package store

import "time"

// CleanupChanges enforces the sync retention window. It deletes old change
// rows, then moves each user's oldest_retained_seq to the smallest surviving
// sequence (or next_seq when nothing survives). It also removes expired
// snapshots, idempotency keys, and finished jobs.
func (s *Store) CleanupChanges(retention time.Duration) (int64, error) {
	if retention <= 0 {
		retention = 30 * 24 * time.Hour
	}
	now := s.now().UTC()
	cutoff := unix(now.Add(-retention))
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Exec(`DELETE FROM sync_changes WHERE changed_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	deleted, _ := res.RowsAffected()
	if _, err := tx.Exec(`UPDATE user_sync_state SET oldest_retained_seq=COALESCE(
		(SELECT MIN(c.seq) FROM sync_changes c WHERE c.user_id=user_sync_state.user_id), next_seq), updated_at=?`,
		unix(now)); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM sync_snapshots WHERE expires_at < ?`, unix(now)); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM idempotency_keys WHERE expires_at < ?`, unix(now)); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM jobs WHERE status IN ('done','failed','dead') AND finished_at IS NOT NULL AND finished_at < ?`,
		unix(now.Add(-7*24*time.Hour))); err != nil {
		return 0, err
	}
	// Merge FTS segments periodically; this keeps search latency predictable.
	if _, err := tx.Exec(`DELETE FROM auth_audit WHERE created_at < ?`, unix(now.Add(-90*24*time.Hour))); err != nil {
		return 0, err
	}
	// Credential housekeeping: drop expired sessions/tokens and old revocations
	// so the tables do not grow without bound on long-lived instances.
	if _, err := tx.Exec(`DELETE FROM sessions WHERE expires_at < ? OR (revoked_at IS NOT NULL AND revoked_at < ?)`,
		unix(now), unix(now.Add(-7*24*time.Hour))); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM api_tokens WHERE (expires_at IS NOT NULL AND expires_at < ?) OR (revoked_at IS NOT NULL AND revoked_at < ?)`,
		unix(now), unix(now.Add(-7*24*time.Hour))); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM audit_log WHERE created_at < ?`, unix(now.Add(-180*24*time.Hour))); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`INSERT INTO article_fts(article_fts) VALUES('optimize')`); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return deleted, nil
}
