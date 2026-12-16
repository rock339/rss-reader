package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// Account lifecycle, sessions, admin user management, settings and the
// administrative audit trail. Login attempts stay in auth_audit (see audit.go).

var (
	// ErrLastAdmin blocks demoting, disabling or deleting the final active admin.
	ErrLastAdmin = errors.New("last active admin must be preserved")
	// ErrPasswordMismatch means the supplied current password is wrong.
	ErrPasswordMismatch = errors.New("current password is incorrect")
	// ErrSetupDone means the instance already has at least one user.
	ErrSetupDone = errors.New("setup already completed")
)

const (
	SettingSiteName          = "site_name"
	SettingAllowRegistration = "allow_registration"

	defaultSiteName = "RSS Reader"
)

type Settings struct {
	SiteName          string `json:"site_name"`
	AllowRegistration bool   `json:"allow_registration"`
}

// Settings reads instance-wide settings, falling back to safe defaults when a
// key has never been written.
func (s *Store) Settings() (Settings, error) {
	out := Settings{SiteName: defaultSiteName, AllowRegistration: false}
	rows, err := s.db.Query(`SELECT key,value FROM settings WHERE key IN (?,?)`, SettingSiteName, SettingAllowRegistration)
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return out, err
		}
		switch key {
		case SettingSiteName:
			if strings.TrimSpace(value) != "" {
				out.SiteName = value
			}
		case SettingAllowRegistration:
			out.AllowRegistration = value == "true"
		}
	}
	return out, rows.Err()
}

// UpdateSettings applies partial updates and returns the effective settings.
func (s *Store) UpdateSettings(siteName *string, allowRegistration *bool) (Settings, error) {
	now := unix(s.now())
	tx, err := s.db.Begin()
	if err != nil {
		return Settings{}, err
	}
	defer func() { _ = tx.Rollback() }()
	upsert := func(key, value string) error {
		_, err := tx.Exec(`INSERT INTO settings(key,value,updated_at) VALUES(?,?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, key, value, now)
		return err
	}
	if siteName != nil {
		name := strings.TrimSpace(*siteName)
		if name == "" {
			name = defaultSiteName
		}
		if len([]rune(name)) > 80 {
			return Settings{}, fmt.Errorf("%w: site name must be at most 80 characters", ErrInvalid)
		}
		if err := upsert(SettingSiteName, name); err != nil {
			return Settings{}, err
		}
	}
	if allowRegistration != nil {
		if err := upsert(SettingAllowRegistration, strconv.FormatBool(*allowRegistration)); err != nil {
			return Settings{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Settings{}, err
	}
	return s.Settings()
}

func (s *Store) CountUsers() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE deleted_at IS NULL`).Scan(&n)
	return n, err
}

// CreateInitialAdmin is the first-run setup path. The user count check and the
// insert share one transaction so two concurrent setup requests cannot both
// create an admin.
func (s *Store) CreateInitialAdmin(email, password string) (User, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	if email == "" || password == "" {
		return User{}, fmt.Errorf("%w: email and password are required", ErrInvalid)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return User{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return User{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var users int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE deleted_at IS NULL`).Scan(&users); err != nil {
		return User{}, err
	}
	if users > 0 {
		return User{}, ErrSetupDone
	}
	now := unix(s.now())
	id := uuid.Must(uuid.NewV7()).String()
	if _, err := tx.Exec(`INSERT INTO users(id,email,email_normalized,password_hash,role,status,quota_bytes,created_at,updated_at)
		VALUES(?,?,?,?, 'admin','active',0,?,?)`, id, email, email, string(hash), now, now); err != nil {
		return User{}, err
	}
	if _, err := tx.Exec(`INSERT INTO user_sync_state(user_id,next_seq,oldest_retained_seq,updated_at) VALUES(?,1,1,?)`, id, now); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return User{ID: id, Email: email, Role: "admin", Status: "active", CreatedAt: fromUnix(now)}, nil
}

func (s *Store) CountActiveAdmins() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users
		WHERE role='admin' AND status='active' AND deleted_at IS NULL`).Scan(&n)
	return n, err
}

// UserAccount is the admin-facing user row (includes activity counters).
type UserAccount struct {
	User
	UpdatedAt      time.Time `json:"updated_at"`
	ActiveSessions int       `json:"active_sessions"`
}

// ListUsers returns one page ordered by created_at DESC, id DESC. The cursor is
// opaque to clients; an empty next cursor means there are no more rows.
func (s *Store) ListUsers(query, status, cursor string, limit int) ([]UserAccount, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where := []string{"u.deleted_at IS NULL"}
	args := []any{}
	if status != "" {
		where = append(where, "u.status=?")
		args = append(args, status)
	}
	if q := strings.TrimSpace(query); q != "" {
		where = append(where, "u.email_normalized LIKE ?")
		args = append(args, "%"+strings.ToLower(q)+"%")
	}
	if cursor != "" {
		created, id, err := decodeCursor(cursor)
		if err != nil || id == "" {
			return nil, "", fmt.Errorf("%w: invalid cursor", ErrInvalid)
		}
		where = append(where, "(u.created_at < ? OR (u.created_at = ? AND u.id < ?))")
		args = append(args, created, created, id)
	}
	// The COUNT subquery placeholder precedes the WHERE placeholders.
	queryArgs := make([]any, 0, len(args)+2)
	queryArgs = append(queryArgs, unix(s.now()))
	queryArgs = append(queryArgs, args...)
	queryArgs = append(queryArgs, limit+1)
	rows, err := s.db.Query(`SELECT u.id,u.email,u.role,u.status,u.quota_bytes,u.created_at,u.updated_at,
		(SELECT COUNT(*) FROM sessions se WHERE se.user_id=u.id AND se.revoked_at IS NULL AND se.expires_at>?)
		FROM users u WHERE `+strings.Join(where, " AND ")+`
		ORDER BY u.created_at DESC, u.id DESC LIMIT ?`, queryArgs...)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = rows.Close() }()
	out := make([]UserAccount, 0, limit)
	for rows.Next() {
		var u UserAccount
		var created, updated int64
		if err := rows.Scan(&u.ID, &u.Email, &u.Role, &u.Status, &u.Quota, &created, &updated, &u.ActiveSessions); err != nil {
			return nil, "", err
		}
		u.CreatedAt, u.UpdatedAt = fromUnix(created), fromUnix(updated)
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	for i := range out {
		used, err := userUsageTx(s.db, out[i].ID)
		if err != nil {
			return nil, "", err
		}
		out[i].Used = used
	}
	next := ""
	if len(out) > limit {
		last := out[limit-1]
		next = encodeCursor(last.CreatedAt.Unix(), last.ID)
		out = out[:limit]
	}
	return out, next, nil
}

type UserUpdate struct {
	Role       *string
	Status     *string
	QuotaBytes *int64
}

// UpdateUser applies an admin edit. The final active admin cannot be demoted or
// disabled, and status changes revoke the target's sessions and device tokens.
func (s *Store) UpdateUser(targetID string, up UserUpdate) (UserAccount, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return UserAccount{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var current struct {
		role, status string
	}
	var deleted sql.NullInt64
	err = tx.QueryRow(`SELECT role,status,deleted_at FROM users WHERE id=?`, targetID).
		Scan(&current.role, &current.status, &deleted)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && deleted.Valid) {
		return UserAccount{}, ErrNotFound
	}
	if err != nil {
		return UserAccount{}, err
	}
	role, status := current.role, current.status
	if up.Role != nil {
		if *up.Role != "admin" && *up.Role != "user" {
			return UserAccount{}, fmt.Errorf("%w: role must be admin or user", ErrInvalid)
		}
		role = *up.Role
	}
	if up.Status != nil {
		if *up.Status != "active" && *up.Status != "disabled" {
			return UserAccount{}, fmt.Errorf("%w: status must be active or disabled", ErrInvalid)
		}
		status = *up.Status
	}
	if current.role == "admin" && current.status == "active" && (role != "admin" || status != "active") {
		var admins int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE role='admin' AND status='active' AND deleted_at IS NULL`).Scan(&admins); err != nil {
			return UserAccount{}, err
		}
		if admins <= 1 {
			return UserAccount{}, ErrLastAdmin
		}
	}
	set := []string{"role=?", "status=?", "updated_at=?"}
	args := []any{role, status, unix(s.now())}
	if up.QuotaBytes != nil {
		if *up.QuotaBytes < 0 {
			return UserAccount{}, fmt.Errorf("%w: quota must be non-negative", ErrInvalid)
		}
		set = append(set, "quota_bytes=?")
		args = append(args, *up.QuotaBytes)
		if _, err := tx.Exec(`UPDATE users SET quota_bytes=? WHERE id=?`, *up.QuotaBytes, targetID); err != nil {
			return UserAccount{}, err
		}
		hidden, hiddenIDs, err := applyQuotaTx(tx, targetID, *up.QuotaBytes, unix(s.now()))
		if err != nil {
			return UserAccount{}, err
		}
		if hidden > 0 {
			for _, articleID := range hiddenIDs {
				if err := s.emit(tx, targetID, "article", articleID, "delete", unix(s.now())); err != nil {
					return UserAccount{}, err
				}
			}
		}
		if err := s.refreshAllSubscriptionStatsTx(tx, targetID, unix(s.now())); err != nil {
			return UserAccount{}, err
		}
	}
	args = append(args, targetID)
	if _, err := tx.Exec(`UPDATE users SET `+strings.Join(set, ",")+` WHERE id=?`, args...); err != nil {
		return UserAccount{}, err
	}
	if status != "active" {
		if err := revokeCredentials(tx, targetID, unix(s.now())); err != nil {
			return UserAccount{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return UserAccount{}, err
	}
	return s.userAccount(targetID)
}

// DeleteUser soft-deletes an account, revoking all credentials. The final
// active admin is protected; history and audit rows are retained.
func (s *Store) DeleteUser(targetID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var role, status string
	var deleted sql.NullInt64
	err = tx.QueryRow(`SELECT role,status,deleted_at FROM users WHERE id=?`, targetID).Scan(&role, &status, &deleted)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && deleted.Valid) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if role == "admin" && status == "active" {
		var admins int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE role='admin' AND status='active' AND deleted_at IS NULL`).Scan(&admins); err != nil {
			return err
		}
		if admins <= 1 {
			return ErrLastAdmin
		}
	}
	now := unix(s.now())
	if _, err := tx.Exec(`UPDATE users SET status='deleted', deleted_at=?, updated_at=? WHERE id=?`, now, now, targetID); err != nil {
		return err
	}
	if err := revokeCredentials(tx, targetID, unix(s.now())); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) userAccount(userID string) (UserAccount, error) {
	var u UserAccount
	var created, updated int64
	err := s.db.QueryRow(`SELECT id,email,role,status,quota_bytes,created_at,updated_at,
		(SELECT COUNT(*) FROM sessions se WHERE se.user_id=users.id AND se.revoked_at IS NULL AND se.expires_at>?)
		FROM users WHERE id=? AND deleted_at IS NULL`, unix(s.now()), userID).
		Scan(&u.ID, &u.Email, &u.Role, &u.Status, &u.Quota, &created, &updated, &u.ActiveSessions)
	if errors.Is(err, sql.ErrNoRows) {
		return UserAccount{}, ErrNotFound
	}
	if err != nil {
		return UserAccount{}, err
	}
	u.CreatedAt, u.UpdatedAt = fromUnix(created), fromUnix(updated)
	u.Used, err = UserUsageFor(s.db, userID)
	if err != nil {
		return UserAccount{}, err
	}
	return u, nil
}

func UserUsageFor(q rowQuerier, userID string) (int64, error) {
	return userUsageTx(q, userID)
}

// VerifyPassword checks the current password of an authenticated user.
func (s *Store) VerifyPassword(userID, password string) error {
	var hash string
	err := s.db.QueryRow(`SELECT password_hash FROM users WHERE id=? AND deleted_at IS NULL`, userID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return ErrPasswordMismatch
	}
	return nil
}

// ChangePassword updates the hash, keeps the current session and device token
// signed in, and revokes every other session/token.
func (s *Store) ChangePassword(userID, current, next, keepSessionID, keepTokenID string) error {
	if err := s.VerifyPassword(userID, current); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(next), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := unix(s.now())
	if _, err := tx.Exec(`UPDATE users SET password_hash=?, updated_at=? WHERE id=?`, string(hash), now, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sessions SET revoked_at=? WHERE user_id=? AND revoked_at IS NULL AND id<>?`, now, userID, keepSessionID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE api_tokens SET revoked_at=? WHERE user_id=? AND revoked_at IS NULL AND id<>?`, now, userID, keepTokenID); err != nil {
		return err
	}
	return tx.Commit()
}

// DisableSelf is the self-service "停用账户" path. It is refused when the actor
// is the final active admin.
func (s *Store) DisableSelf(userID string) error {
	return s.setSelfStatus(userID, "disabled", false)
}

// DeleteSelf is the self-service "删除账户" path (soft delete + revocation).
func (s *Store) DeleteSelf(userID string) error {
	return s.setSelfStatus(userID, "deleted", true)
}

func (s *Store) setSelfStatus(userID, status string, tombstone bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var role, current string
	err = tx.QueryRow(`SELECT role,status FROM users WHERE id=? AND deleted_at IS NULL`, userID).Scan(&role, &current)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if role == "admin" && current == "active" {
		var admins int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE role='admin' AND status='active' AND deleted_at IS NULL`).Scan(&admins); err != nil {
			return err
		}
		if admins <= 1 {
			return ErrLastAdmin
		}
	}
	now := unix(s.now())
	if tombstone {
		if _, err := tx.Exec(`UPDATE users SET status='deleted', deleted_at=?, updated_at=? WHERE id=?`, now, now, userID); err != nil {
			return err
		}
	} else if _, err := tx.Exec(`UPDATE users SET status=?, updated_at=? WHERE id=?`, status, now, userID); err != nil {
		return err
	}
	if err := revokeCredentials(tx, userID, unix(s.now())); err != nil {
		return err
	}
	return tx.Commit()
}

func revokeCredentials(tx *sql.Tx, userID string, now int64) error {
	if _, err := tx.Exec(`UPDATE sessions SET revoked_at=? WHERE user_id=? AND revoked_at IS NULL`, now, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE api_tokens SET revoked_at=? WHERE user_id=? AND revoked_at IS NULL`, now, userID); err != nil {
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------
// Sessions
// ---------------------------------------------------------------------------

type SessionInfo struct {
	ID         string    `json:"id"`
	UserAgent  string    `json:"user_agent"`
	IPHash     string    `json:"ip_hash"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Current    bool      `json:"current"`
}

func (s *Store) ListSessions(userID, currentID string) ([]SessionInfo, error) {
	rows, err := s.db.Query(`SELECT id,user_agent,ip_hash,created_at,COALESCE(last_seen_at,0),expires_at
		FROM sessions WHERE user_id=? AND revoked_at IS NULL AND expires_at>?
		ORDER BY created_at DESC`, userID, unix(s.now()))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]SessionInfo, 0, 8)
	for rows.Next() {
		var item SessionInfo
		var created, lastSeen, expires int64
		if err := rows.Scan(&item.ID, &item.UserAgent, &item.IPHash, &created, &lastSeen, &expires); err != nil {
			return nil, err
		}
		item.CreatedAt = fromUnix(created)
		if lastSeen > 0 {
			item.LastSeenAt = fromUnix(lastSeen)
		}
		item.ExpiresAt = fromUnix(expires)
		item.Current = item.ID == currentID
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) RevokeSession(userID, sessionID string) error {
	res, err := s.db.Exec(`UPDATE sessions SET revoked_at=? WHERE id=? AND user_id=? AND revoked_at IS NULL`,
		unix(s.now()), sessionID, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) RevokeOtherSessions(userID, keepID string) (int64, error) {
	res, err := s.db.Exec(`UPDATE sessions SET revoked_at=? WHERE user_id=? AND revoked_at IS NULL AND id<>?`,
		unix(s.now()), userID, keepID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---------------------------------------------------------------------------
// Device tokens
// ---------------------------------------------------------------------------

type APITokenInfo struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Scopes     string     `json:"scopes"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
}

func (s *Store) ListAPITokens(userID string) ([]APITokenInfo, error) {
	rows, err := s.db.Query(`SELECT id,name,scopes,created_at,last_used_at,expires_at
		FROM api_tokens WHERE user_id=? AND revoked_at IS NULL ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]APITokenInfo, 0, 4)
	for rows.Next() {
		var item APITokenInfo
		var created int64
		var lastUsed, expires sql.NullInt64
		if err := rows.Scan(&item.ID, &item.Name, &item.Scopes, &created, &lastUsed, &expires); err != nil {
			return nil, err
		}
		item.CreatedAt = fromUnix(created)
		if lastUsed.Valid {
			t := fromUnix(lastUsed.Int64)
			item.LastUsedAt = &t
		}
		if expires.Valid {
			t := fromUnix(expires.Int64)
			item.ExpiresAt = &t
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// RevokeAllTokens invalidates every device token for a user (logout everywhere).
func (s *Store) RevokeAllTokens(userID string) (int64, error) {
	res, err := s.db.Exec(`UPDATE api_tokens SET revoked_at=? WHERE user_id=? AND revoked_at IS NULL`,
		unix(s.now()), userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---------------------------------------------------------------------------
// Audit trail
// ---------------------------------------------------------------------------

type AuditEntry struct {
	ID         string    `json:"id"`
	ActorID    string    `json:"actor_id,omitempty"`
	Action     string    `json:"action"`
	TargetType string    `json:"target_type,omitempty"`
	TargetID   string    `json:"target_id,omitempty"`
	Detail     string    `json:"detail,omitempty"`
	IPHash     string    `json:"ip_hash,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

func (s *Store) RecordAudit(actorID, action, targetType, targetID, detail, ipHash string) error {
	_, err := s.db.Exec(`INSERT INTO audit_log(id,actor_id,action,target_type,target_id,detail,ip_hash,created_at)
		VALUES(?,?,?,?,?,?,?,?)`,
		uuid.Must(uuid.NewV7()).String(), nullIfEmpty(actorID), action, targetType, targetID, detail, ipHash, unix(s.now()))
	return err
}

func (s *Store) ListAudit(cursor string, limit int) ([]AuditEntry, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where := "1=1"
	args := []any{}
	if cursor != "" {
		created, id, err := decodeCursor(cursor)
		if err != nil || id == "" {
			return nil, "", fmt.Errorf("%w: invalid cursor", ErrInvalid)
		}
		where = "(created_at < ? OR (created_at = ? AND id < ?))"
		args = append(args, created, created, id)
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(`SELECT id,COALESCE(actor_id,''),action,target_type,target_id,detail,ip_hash,created_at
		FROM audit_log WHERE `+where+` ORDER BY created_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = rows.Close() }()
	out := make([]AuditEntry, 0, limit)
	for rows.Next() {
		var e AuditEntry
		var created int64
		if err := rows.Scan(&e.ID, &e.ActorID, &e.Action, &e.TargetType, &e.TargetID, &e.Detail, &e.IPHash, &created); err != nil {
			return nil, "", err
		}
		e.CreatedAt = fromUnix(created)
		out = append(out, e)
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
