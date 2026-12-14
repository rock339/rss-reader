package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

var (
	// ErrResetTokenExpired covers unknown, expired and never-issued tokens so
	// callers can return one generic response.
	ErrResetTokenExpired = errors.New("password reset token is invalid or expired")
	// ErrResetTokenUsed marks a replay of an already consumed token.
	ErrResetTokenUsed = errors.New("password reset token was already used")
)

const PasswordResetTTL = 30 * time.Minute

// IssuePasswordReset creates a single-use token for userID. Any previous unused
// token for the same user is invalidated, so only the newest link works.
func (s *Store) IssuePasswordReset(userID, createdBy string, ttl time.Duration) (string, time.Time, error) {
	if ttl <= 0 {
		ttl = PasswordResetTTL
	}
	var deleted sql.NullInt64
	err := s.db.QueryRow(`SELECT deleted_at FROM users WHERE id=?`, userID).Scan(&deleted)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && deleted.Valid) {
		return "", time.Time{}, ErrNotFound
	}
	if err != nil {
		return "", time.Time{}, err
	}
	token, hash, err := randomToken()
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.now()
	expires := now.Add(ttl)
	tx, err := s.db.Begin()
	if err != nil {
		return "", time.Time{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE password_resets SET used_at=? WHERE user_id=? AND used_at IS NULL`,
		unix(now), userID); err != nil {
		return "", time.Time{}, err
	}
	if _, err := tx.Exec(`INSERT INTO password_resets(id,user_id,token_hash,created_by,expires_at,created_at)
		VALUES(?,?,?,?,?,?)`,
		uuid.Must(uuid.NewV7()).String(), userID, hash, nullIfEmpty(createdBy), unix(expires), unix(now)); err != nil {
		return "", time.Time{}, err
	}
	if err := tx.Commit(); err != nil {
		return "", time.Time{}, err
	}
	return token, expires, nil
}

// ResetPasswordWithToken consumes a token exactly once, sets the new password
// and revokes every existing session and device token.
func (s *Store) ResetPasswordWithToken(token, newPassword string) (string, error) {
	if token == "" {
		return "", ErrResetTokenExpired
	}
	var id, userID string
	var expires int64
	var used sql.NullInt64
	err := s.db.QueryRow(`SELECT id,user_id,expires_at,used_at FROM password_resets WHERE token_hash=?`,
		hashToken(token)).Scan(&id, &userID, &expires, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrResetTokenExpired
	}
	if err != nil {
		return "", err
	}
	if used.Valid {
		return "", ErrResetTokenUsed
	}
	now := s.now()
	if expires <= unix(now) {
		return "", ErrResetTokenExpired
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	// Consume atomically: a concurrent reset with the same token loses here.
	res, err := tx.Exec(`UPDATE password_resets SET used_at=? WHERE id=? AND used_at IS NULL`, unix(now), id)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", ErrResetTokenUsed
	}
	res, err = tx.Exec(`UPDATE users SET password_hash=?, updated_at=? WHERE id=? AND deleted_at IS NULL`,
		string(hash), unix(now), userID)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", ErrNotFound
	}
	if err := revokeCredentials(tx, userID, unix(now)); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit password reset: %w", err)
	}
	return userID, nil
}
