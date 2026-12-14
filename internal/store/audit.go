package store

import (
	"time"

	"github.com/google/uuid"
)

type AuthAudit struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	UserID    string    `json:"user_id,omitempty"`
	IPHash    string    `json:"ip_hash"`
	Success   bool      `json:"success"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Store) RecordAuthAttempt(email, userID, ipHash string, success bool, reason string) error {
	_, err := s.db.Exec(`INSERT INTO auth_audit(id,email,user_id,ip_hash,success,reason,created_at) VALUES(?,?,?,?,?,?,?)`,
		uuid.Must(uuid.NewV7()).String(), email, nullIfEmpty(userID), ipHash, boolInt(success), reason, unix(s.now()))
	return err
}

func (s *Store) ListAuthAudit(limit int) ([]AuthAudit, error) {
	items, _, err := s.ListAuthAuditPage("", limit)
	return items, err
}

// ListAuthAuditPage returns login attempts newest-first with keyset pagination.
func (s *Store) ListAuthAuditPage(cursor string, limit int) ([]AuthAudit, string, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	where := "1=1"
	args := []any{}
	if cursor != "" {
		created, id, err := decodeCursor(cursor)
		if err != nil || id == "" {
			return nil, "", ErrInvalid
		}
		where = "(created_at < ? OR (created_at = ? AND id < ?))"
		args = append(args, created, created, id)
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(`SELECT id,email,COALESCE(user_id,''),ip_hash,success,reason,created_at
		FROM auth_audit WHERE `+where+` ORDER BY created_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = rows.Close() }()
	out := make([]AuthAudit, 0, limit)
	for rows.Next() {
		var a AuthAudit
		var success int
		var created int64
		if err := rows.Scan(&a.ID, &a.Email, &a.UserID, &a.IPHash, &success, &a.Reason, &created); err != nil {
			return nil, "", err
		}
		a.Success = success != 0
		a.CreatedAt = fromUnix(created)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		last := out[limit-1]
		next = encodeCursor(last.CreatedAt.Unix(), last.ID)
		out = out[:limit]
	}
	return out, next, nil
}
