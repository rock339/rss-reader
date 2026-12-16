package store

import (
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

type WebSubSub struct {
	ID             string
	TopicURL       string
	HubURL         string
	Secret         string
	Status         string
	LeaseExpiresAt *time.Time
}

func (s *Store) SetSourceWebSub(sourceID, hub, self string) error {
	_, err := s.db.Exec(`UPDATE feed_sources SET hub_url=NULLIF(?,''),self_url=NULLIF(?,''),updated_at=? WHERE id=?`,
		hub, self, unix(s.now()), sourceID)
	return err
}

func (s *Store) UpsertWebSub(topic, hub, secret string) (WebSubSub, error) {
	now := unix(s.now())
	hash := sha256Hex(topic)
	id := uuid.Must(uuid.NewV7()).String()
	err := s.db.QueryRow(`INSERT INTO websub_subscriptions(id,topic_url,topic_hash,hub_url,secret_ciphertext,status,created_at,updated_at)
		VALUES(?,?,?,?,?,'pending',?,?)
		ON CONFLICT(topic_hash) DO UPDATE SET hub_url=excluded.hub_url,secret_ciphertext=excluded.secret_ciphertext,
			status='pending',lease_expires_at=NULL,updated_at=excluded.updated_at
		RETURNING id`, id, topic, hash, hub, secret, now, now).Scan(&id)
	if err != nil {
		return WebSubSub{}, err
	}
	return s.WebSubByTopic(topic)
}

func (s *Store) WebSubByTopic(topic string) (WebSubSub, error) {
	var w WebSubSub
	var lease sql.NullInt64
	err := s.db.QueryRow(`SELECT id,topic_url,hub_url,secret_ciphertext,status,lease_expires_at
		FROM websub_subscriptions WHERE topic_hash=?`, sha256Hex(topic)).
		Scan(&w.ID, &w.TopicURL, &w.HubURL, &w.Secret, &w.Status, &lease)
	if errors.Is(err, sql.ErrNoRows) {
		return WebSubSub{}, ErrNotFound
	}
	if lease.Valid {
		v := fromUnix(lease.Int64)
		w.LeaseExpiresAt = &v
	}
	return w, err
}

func (s *Store) WebSubForSource(sourceID string) (WebSubSub, error) {
	var topic string
	err := s.db.QueryRow(`SELECT COALESCE(NULLIF(self_url,''),canonical_url) FROM feed_sources WHERE id=?`, sourceID).Scan(&topic)
	if err != nil {
		return WebSubSub{}, err
	}
	return s.WebSubByTopic(topic)
}

func (s *Store) ActivateWebSub(topic string, lease time.Duration) error {
	if lease < time.Minute {
		lease = time.Hour
	}
	now := s.now()
	_, err := s.db.Exec(`UPDATE websub_subscriptions SET status='active',lease_expires_at=?,updated_at=? WHERE topic_hash=?`,
		unix(now.Add(lease)), unix(now), sha256Hex(topic))
	return err
}

func (s *Store) MarkWebSubStatus(topic, status string) error {
	_, err := s.db.Exec(`UPDATE websub_subscriptions SET status=?,updated_at=? WHERE topic_hash=?`, status, unix(s.now()), sha256Hex(topic))
	return err
}

func (s *Store) AddWebSubUser(subID, userID string) error {
	_, err := s.db.Exec(`INSERT INTO websub_subscription_users(subscription_id,user_id,created_at) VALUES(?,?,?)
		ON CONFLICT(subscription_id,user_id) DO NOTHING`, subID, userID, unix(s.now()))
	return err
}

func (s *Store) DueWebSubRenewals(now time.Time, within time.Duration) ([]WebSubSub, error) {
	rows, err := s.db.Query(`SELECT id,topic_url,hub_url,secret_ciphertext,status,lease_expires_at
		FROM websub_subscriptions
		WHERE status IN ('active','pending','failed','expired')
		AND (lease_expires_at IS NULL OR lease_expires_at < ?)
		ORDER BY COALESCE(lease_expires_at,0) LIMIT 20`, unix(now.Add(within)))
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	var out []WebSubSub
	for rows.Next() {
		var w WebSubSub
		var lease sql.NullInt64
		if err := rows.Scan(&w.ID, &w.TopicURL, &w.HubURL, &w.Secret, &w.Status, &lease); err != nil {
			return nil, err
		}
		if lease.Valid {
			v := fromUnix(lease.Int64)
			w.LeaseExpiresAt = &v
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) SourceByTopic(topic string) (Source, error) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM feed_sources WHERE self_url=? OR canonical_url=? LIMIT 1`, topic, topic).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Source{}, ErrNotFound
	}
	if err != nil {
		return Source{}, err
	}
	return s.SourceByID(id)
}

func (s *Store) HasAcceptedWebSubDelivery(subID, payloadHash string) (bool, error) {
	var exists int
	err := s.db.QueryRow(`SELECT 1 FROM websub_deliveries WHERE subscription_id=? AND payload_hash=? AND status='accepted' LIMIT 1`,
		subID, payloadHash).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) RecordWebSubDelivery(subID, payloadHash string, signatureOK bool, status string) (bool, error) {
	if status != "accepted" {
		_, err := s.db.Exec(`INSERT INTO websub_deliveries(id,subscription_id,received_at,payload_hash,signature_ok,status,created_at)
			VALUES(?,?,?,?,?,?,?)`, uuid.Must(uuid.NewV7()).String(), subID, unix(s.now()), payloadHash, boolInt(signatureOK), status, unix(s.now()))
		return false, err
	}
	now := unix(s.now())
	res, err := s.db.Exec(`INSERT INTO websub_deliveries(id,subscription_id,received_at,payload_hash,signature_ok,status,created_at)
		SELECT ?,?,?,?,1,'accepted',? WHERE NOT EXISTS (
			SELECT 1 FROM websub_deliveries WHERE subscription_id=? AND payload_hash=? AND status='accepted'
		)`, uuid.Must(uuid.NewV7()).String(), subID, now, payloadHash, now, subID, payloadHash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 0, err
}
