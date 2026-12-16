package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaFS embed.FS

var (
	ErrNotFound        = errors.New("not found")
	ErrConflict        = errors.New("conflict")
	ErrExists          = errors.New("already exists")
	ErrInvalid         = errors.New("invalid input")
	ErrCursorAhead     = errors.New("cursor ahead of server")
	ErrSyncReset       = errors.New("sync reset required")
	ErrSnapshotExpired = errors.New("snapshot expired")
)

type Store struct {
	db   *sql.DB
	path string
	now  func() time.Time
}

func Open(path string) (*Store, error) {
	if path == "" {
		return nil, fmt.Errorf("database path is required")
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create database dir: %w", err)
		}
	}
	// _txlock=immediate avoids SQLite deferred-transaction upgrade deadlocks
	// when two writers race from read to write.
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	db.SetConnMaxLifetime(0)

	s := &Store{db: db, path: path, now: time.Now}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error   { return s.db.Close() }
func (s *Store) Path() string   { return s.path }
func (s *Store) DB() *sql.DB    { return s.db }
func (s *Store) Now() time.Time { return s.now() }

func (s *Store) migrate() error {
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='schema_migrations'`).Scan(&exists); err != nil {
		return fmt.Errorf("inspect schema: %w", err)
	}
	if exists > 0 {
		var version int
		if err := s.db.QueryRow(`SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&version); err != nil {
			return fmt.Errorf("read schema version: %w", err)
		}
		// Steps run in order and each one records its own version, so an older
		// database is upgraded through every intermediate step (v5 must reach
		// v7 instead of stopping at v6).
		steps := []struct {
			version int
			run     func() error
		}{
			{2, s.migrateV2},
			{3, s.migrateV3},
			{4, s.migrateV4},
			{5, s.migrateV5},
			{6, s.migrateV6},
			{7, s.migrateV7},
			{8, s.migrateV8},
			{9, s.migrateV9},
		}
		for _, step := range steps {
			if version >= step.version {
				continue
			}
			if err := step.run(); err != nil {
				return err
			}
			version = step.version
		}
		return nil
	}
	body, err := schemaFS.ReadFile("schema.sql")
	if err != nil {
		return fmt.Errorf("read embedded schema: %w", err)
	}
	// The embedded schema includes PRAGMAs and BEGIN/COMMIT for the sqlite3
	// CLI. Strip them and run the statements in one database/sql transaction.
	stmts, err := splitStatements(string(body))
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin schema transaction: %w", err)
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply schema statement %q: %w", firstLine(stmt), err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit schema: %w", err)
	}
	return nil
}

func (s *Store) migrateV2() error {
	columns := []struct{ table, column, def string }{
		{"feed_sources", "title", "TEXT NOT NULL DEFAULT ''"},
		{"feed_sources", "site_url", "TEXT"},
		{"feed_sources", "last_fetch_at", "INTEGER"},
		{"media_assets", "updated_at", "INTEGER NOT NULL DEFAULT 0"},
		{"sync_changes", "payload", "TEXT"},
		{"jobs", "result", "TEXT"},
		{"jobs", "user_id", "TEXT NOT NULL DEFAULT ''"},
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, c := range columns {
		ok, err := s.columnExists(tx, c.table, c.column)
		if err != nil {
			return err
		}
		if ok {
			continue
		}
		if _, err := tx.Exec("ALTER TABLE " + c.table + " ADD COLUMN " + c.column + " " + c.def); err != nil {
			return fmt.Errorf("migrate %s.%s: %w", c.table, c.column, err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations(version,applied_at) VALUES(2,?)`, unix(s.now())); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) migrateV3() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS article_fts USING fts5(
		article_id UNINDEXED, title, body, tokenize='trigram')`); err != nil {
		return fmt.Errorf("create article_fts: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO article_fts(article_id,title,body)
		SELECT a.id,a.title,COALESCE(b.text,'') FROM articles a
		LEFT JOIN article_bodies b ON b.article_id=a.id WHERE a.deleted_at IS NULL`); err != nil {
		return fmt.Errorf("backfill article_fts: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations(version,applied_at) VALUES(3,?)`, unix(s.now())); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) migrateV6() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS password_resets (
		id TEXT PRIMARY KEY, user_id TEXT NOT NULL, token_hash TEXT NOT NULL,
		created_by TEXT, expires_at INTEGER NOT NULL, used_at INTEGER,
		created_at INTEGER NOT NULL
	) STRICT`); err != nil {
		return fmt.Errorf("create password_resets: %w", err)
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS password_resets_token_uq ON password_resets(token_hash)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS password_resets_user_idx ON password_resets(user_id, created_at DESC)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations(version,applied_at) VALUES(6,?)`, unix(s.now())); err != nil {
		return err
	}
	return tx.Commit()
}

// migrateV7 repairs the zero-published-date sentinel and adds the source-
// agnostic sort index used by the global article list.
//
// Before this version a missing feed date was stored as the zero time.Time in
// Unix seconds (-62135596800), so the COALESCE(NULLIF(published_at,0),...) sort
// expression never fell back to fetched_at. Rows are normalised to 0 so the
// existing NULLIF sentinel works again.
func (s *Store) migrateV7() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE articles SET published_at=0 WHERE published_at<0`); err != nil {
		return fmt.Errorf("normalise published_at: %w", err)
	}
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS articles_global_sort_idx
		ON articles((COALESCE(NULLIF(published_at,0),fetched_at)) DESC, id DESC)`); err != nil {
		return fmt.Errorf("create articles_global_sort_idx: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations(version,applied_at) VALUES(7,?)`, unix(s.now())); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) migrateV9() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS websub_subscriptions_topic_url_idx ON websub_subscriptions(topic_url)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations(version,applied_at) VALUES(9,?)`, unix(s.now())); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) migrateV8() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS sync_snapshot_articles (
		snapshot_id TEXT NOT NULL REFERENCES sync_snapshots(id) ON DELETE CASCADE,
		article_id TEXT NOT NULL,
		sort_ts INTEGER NOT NULL,
		PRIMARY KEY(snapshot_id,article_id)
	) STRICT`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS sync_snapshot_articles_page_idx
		ON sync_snapshot_articles(snapshot_id,sort_ts DESC,article_id DESC)`); err != nil {
		return err
	}
	if ok, err := s.columnExists(tx, "user_article_states", "hidden_at"); err != nil {
		return err
	} else if !ok {
		if _, err := tx.Exec(`ALTER TABLE user_article_states ADD COLUMN hidden_at INTEGER`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations(version,applied_at) VALUES(8,?)`, unix(s.now())); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) migrateV5() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	hasLastSeen, err := s.columnExists(tx, "sessions", "last_seen_at")
	if err != nil {
		return err
	}
	if !hasLastSeen {
		if _, err := tx.Exec(`ALTER TABLE sessions ADD COLUMN last_seen_at INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add sessions.last_seen_at: %w", err)
		}
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS settings (
		key TEXT PRIMARY KEY, value TEXT NOT NULL DEFAULT '', updated_at INTEGER NOT NULL
	) STRICT`); err != nil {
		return fmt.Errorf("create settings: %w", err)
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS audit_log (
		id TEXT PRIMARY KEY, actor_id TEXT, action TEXT NOT NULL,
		target_type TEXT NOT NULL DEFAULT '', target_id TEXT NOT NULL DEFAULT '',
		detail TEXT NOT NULL DEFAULT '', ip_hash TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL
	) STRICT`); err != nil {
		return fmt.Errorf("create audit_log: %w", err)
	}
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS audit_log_created_idx ON audit_log(created_at DESC, id DESC)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS audit_log_actor_idx ON audit_log(actor_id, created_at DESC)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations(version,applied_at) VALUES(5,?)`, unix(s.now())); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) migrateV4() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS auth_audit (
		id TEXT PRIMARY KEY, email TEXT NOT NULL DEFAULT '', user_id TEXT,
		ip_hash TEXT NOT NULL DEFAULT '', success INTEGER NOT NULL CHECK (success IN (0,1)),
		reason TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL
	) STRICT`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS auth_audit_created_idx ON auth_audit(created_at DESC)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations(version,applied_at) VALUES(4,?)`, unix(s.now())); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) columnExists(tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }() // read-only PRAGMA cursor
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var def sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &def, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func splitStatements(sqlText string) ([]string, error) {
	var out []string
	var b strings.Builder
	for _, line := range strings.Split(sqlText, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(trimmed), "PRAGMA ") ||
			strings.EqualFold(trimmed, "BEGIN;") || strings.EqualFold(trimmed, "COMMIT;") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
		if strings.HasSuffix(trimmed, ";") {
			stmt := strings.TrimSpace(b.String())
			if stmt != "" {
				out = append(out, stmt)
			}
			b.Reset()
		}
	}
	if strings.TrimSpace(b.String()) != "" {
		return nil, fmt.Errorf("schema has an unterminated statement near %q", firstLine(b.String()))
	}
	return out, nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

func randomToken() (string, string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(token))
	return token, hex.EncodeToString(sum[:]), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func unix(t time.Time) int64 { return t.UTC().Unix() }

// placeholders returns "?,?,?" for an IN (...) clause holding n values.
func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}

// unixOrZero maps an unknown timestamp to the 0 sentinel. A zero time.Time in
// Unix seconds is -62135596800, which would never match NULLIF(col,0), so any
// caller that stores an optional timestamp must use this helper.
func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	if v := t.UTC().Unix(); v > 0 {
		return v
	}
	return 0
}

// closeRows intentionally ignores Close errors on read-only cursors: rows have
// already been consumed and a close failure cannot change the outcome.
func closeRows(rows *sql.Rows) { _ = rows.Close() }

func truncate(v string, n int) string {
	runes := []rune(v)
	if len(runes) <= n {
		return v
	}
	return string(runes[:n])
}
func fromUnix(v int64) time.Time {
	if v <= 0 {
		return time.Time{}
	}
	return time.Unix(v, 0).UTC()
}

// ---------------------------------------------------------------------------
// Users and auth
// ---------------------------------------------------------------------------

type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	Status    string    `json:"status"`
	Quota     int64     `json:"quota_bytes"`
	Used      int64     `json:"used_bytes"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Store) EnsureAdmin(email, password string) (User, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	if email == "" || password == "" {
		return User{}, fmt.Errorf("%w: admin email and password are required", ErrInvalid)
	}
	var u User
	var created int64
	err := s.db.QueryRow(`SELECT id, email, role, status, quota_bytes, created_at FROM users WHERE email_normalized=? AND deleted_at IS NULL`, email).
		Scan(&u.ID, &u.Email, &u.Role, &u.Status, &u.Quota, &created)
	if err == nil {
		u.CreatedAt = fromUnix(created)
		return u, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return User{}, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return User{}, err
	}
	now := unix(s.now())
	id := uuid.Must(uuid.NewV7()).String()
	tx, err := s.db.Begin()
	if err != nil {
		return User{}, err
	}
	defer func() { _ = tx.Rollback() }()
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

// CreateUser creates a non-admin user. It is used by admin tooling and tests;
// the HTTP layer intentionally has no public registration endpoint in Phase 0.
func (s *Store) CreateUser(email, password, role string) (User, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	role = strings.TrimSpace(role)
	if role != "admin" && role != "user" {
		return User{}, fmt.Errorf("%w: role must be admin or user", ErrInvalid)
	}
	if email == "" || password == "" {
		return User{}, fmt.Errorf("%w: email and password are required", ErrInvalid)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return User{}, err
	}
	now := unix(s.now())
	id := uuid.Must(uuid.NewV7()).String()
	tx, err := s.db.Begin()
	if err != nil {
		return User{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT INTO users(id,email,email_normalized,password_hash,role,status,quota_bytes,created_at,updated_at)
		VALUES(?,?,?,?,?,'active',0,?,?)`, id, email, email, string(hash), role, now, now); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return User{}, ErrExists
		}
		return User{}, err
	}
	if _, err := tx.Exec(`INSERT INTO user_sync_state(user_id,next_seq,oldest_retained_seq,updated_at) VALUES(?,1,1,?)`, id, now); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return User{ID: id, Email: email, Role: role, Status: "active", CreatedAt: fromUnix(now)}, nil
}

func (s *Store) Authenticate(email, password string) (User, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	var u User
	var hash string
	var created int64
	err := s.db.QueryRow(`SELECT id,email,password_hash,role,status,quota_bytes,created_at FROM users
		WHERE email_normalized=? AND deleted_at IS NULL`, email).
		Scan(&u.ID, &u.Email, &hash, &u.Role, &u.Status, &u.Quota, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	if u.Status != "active" {
		return User{}, ErrNotFound
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return User{}, ErrNotFound
	}
	u.CreatedAt = fromUnix(created)
	return u, nil
}

func (s *Store) UserByEmail(email string) (User, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	var u User
	var created int64
	err := s.db.QueryRow(`SELECT id,email,role,status,quota_bytes,created_at FROM users WHERE email_normalized=? AND deleted_at IS NULL`, email).
		Scan(&u.ID, &u.Email, &u.Role, &u.Status, &u.Quota, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	u.CreatedAt = fromUnix(created)
	return u, err
}

func (s *Store) UserByID(id string) (User, error) {
	var u User
	var created int64
	err := s.db.QueryRow(`SELECT id,email,role,status,quota_bytes,created_at FROM users WHERE id=? AND deleted_at IS NULL`, id).
		Scan(&u.ID, &u.Email, &u.Role, &u.Status, &u.Quota, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	u.CreatedAt = fromUnix(created)
	return u, err
}

func (s *Store) CreateSession(userID, userAgent, ipHash string, ttl time.Duration) (string, string, time.Time, error) {
	token, hash, err := randomToken()
	if err != nil {
		return "", "", time.Time{}, err
	}
	now := unix(s.now())
	expires := s.now().Add(ttl)
	id := uuid.Must(uuid.NewV7()).String()
	_, err = s.db.Exec(`INSERT INTO sessions(id,user_id,token_hash,expires_at,user_agent,ip_hash,created_at,last_seen_at)
		VALUES(?,?,?,?,?,?,?,?)`, id, userID, hash, unix(expires), truncate(userAgent, 255), ipHash, now, now)
	if err != nil {
		return "", "", time.Time{}, err
	}
	return token, id, expires, nil
}

// UserBySessionToken resolves a cookie session token. Disabled or deleted
// users are rejected even when the session itself is still valid.
func (s *Store) UserBySessionToken(token string) (User, error) {
	u, _, err := s.UserAndSessionByToken(token)
	return u, err
}

// UserAndSessionByToken also returns the session id so handlers can mark the
// current session and support "revoke other sessions".
func (s *Store) UserAndSessionByToken(token string) (User, string, error) {
	var u User
	var created, lastSeen int64
	var sessionID string
	err := s.db.QueryRow(`SELECT u.id,u.email,u.role,u.status,u.quota_bytes,u.created_at,s.id,COALESCE(s.last_seen_at,0)
		FROM sessions s JOIN users u ON u.id=s.user_id
		WHERE s.token_hash=? AND s.revoked_at IS NULL AND s.expires_at>?
		  AND u.deleted_at IS NULL AND u.status='active'`,
		hashToken(token), unix(s.now())).
		Scan(&u.ID, &u.Email, &u.Role, &u.Status, &u.Quota, &created, &sessionID, &lastSeen)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, "", ErrNotFound
	}
	if err != nil {
		return User{}, "", err
	}
	u.CreatedAt = fromUnix(created)
	// Best-effort activity tracking, at most once per five minutes.
	now := unix(s.now())
	if now-lastSeen > 300 {
		_, _ = s.db.Exec(`UPDATE sessions SET last_seen_at=? WHERE id=?`, now, sessionID)
	}
	return u, sessionID, nil
}

func (s *Store) CreateAPIToken(userID, name string, scopes string, ttl time.Duration) (string, string, time.Time, error) {
	token, hash, err := randomToken()
	if err != nil {
		return "", "", time.Time{}, err
	}
	id := uuid.Must(uuid.NewV7()).String()
	var expires *int64
	if ttl > 0 {
		v := unix(s.now().Add(ttl))
		expires = &v
	}
	_, err = s.db.Exec(`INSERT INTO api_tokens(id,user_id,name,token_hash,scopes,expires_at,created_at) VALUES(?,?,?,?,?,?,?)`,
		id, userID, name, hash, scopes, expires, unix(s.now()))
	if err != nil {
		return "", "", time.Time{}, err
	}
	var exp time.Time
	if expires != nil {
		exp = fromUnix(*expires)
	}
	return token, id, exp, nil
}

func (s *Store) UserByAPIToken(token string) (User, error) {
	u, _, _, err := s.UserAndTokenByAPIToken(token)
	return u, err
}

// UserAndTokenByAPIToken also returns the token id, used to keep the current
// device signed in when the password changes.
func (s *Store) UserAndTokenByAPIToken(token string) (User, string, string, error) {
	var u User
	var created, lastUsed int64
	var tokenID, scopes string
	err := s.db.QueryRow(`SELECT u.id,u.email,u.role,u.status,u.quota_bytes,u.created_at,t.id,COALESCE(t.last_used_at,0),t.scopes
		FROM api_tokens t JOIN users u ON u.id=t.user_id
		WHERE t.token_hash=? AND t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at>?)
		  AND u.deleted_at IS NULL AND u.status='active'`,
		hashToken(token), unix(s.now())).
		Scan(&u.ID, &u.Email, &u.Role, &u.Status, &u.Quota, &created, &tokenID, &lastUsed, &scopes)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, "", "", ErrNotFound
	}
	if err != nil {
		return User{}, "", "", err
	}
	u.CreatedAt = fromUnix(created)
	now := unix(s.now())
	if now-lastUsed > 300 {
		_, _ = s.db.Exec(`UPDATE api_tokens SET last_used_at=? WHERE id=?`, now, tokenID)
	}
	return u, tokenID, scopes, nil
}

func (s *Store) RevokeToken(userID, tokenID string) error {
	res, err := s.db.Exec(`UPDATE api_tokens SET revoked_at=? WHERE id=? AND user_id=? AND revoked_at IS NULL`, unix(s.now()), tokenID, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------------------------------------------------------------------------
// Folders
// ---------------------------------------------------------------------------

type Folder struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Position  int       `json:"position"`
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (s *Store) CreateFolder(userID, name string, position int) (Folder, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Folder{}, fmt.Errorf("%w: folder name is required", ErrInvalid)
	}
	now := unix(s.now())
	id := uuid.Must(uuid.NewV7()).String()
	tx, err := s.db.Begin()
	if err != nil {
		return Folder{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT INTO folders(id,user_id,name,position,version,created_at,updated_at) VALUES(?,?,?,?,1,?,?)`,
		id, userID, name, position, now, now); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return Folder{}, ErrExists
		}
		return Folder{}, err
	}
	if err := s.emit(tx, userID, "folder", id, "upsert", now); err != nil {
		return Folder{}, err
	}
	if err := tx.Commit(); err != nil {
		return Folder{}, err
	}
	return Folder{ID: id, Name: name, Position: position, Version: 1, CreatedAt: fromUnix(now), UpdatedAt: fromUnix(now)}, nil
}

func (s *Store) ListFolders(userID string) ([]Folder, error) {
	return listFoldersTx(s.db, userID)
}

func listFoldersTx(q queryer, userID string) ([]Folder, error) {
	rows, err := q.Query(`SELECT id,name,position,version,created_at,updated_at FROM folders
		WHERE user_id=? AND deleted_at IS NULL ORDER BY position, name`, userID)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	out := make([]Folder, 0)
	for rows.Next() {
		var f Folder
		var c, u int64
		if err := rows.Scan(&f.ID, &f.Name, &f.Position, &f.Version, &c, &u); err != nil {
			return nil, err
		}
		f.CreatedAt, f.UpdatedAt = fromUnix(c), fromUnix(u)
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) UpdateFolder(userID, id string, name *string, position *int, expectedVersion *int) (Folder, error) {
	now := unix(s.now())
	tx, err := s.db.Begin()
	if err != nil {
		return Folder{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var f Folder
	var c, u int64
	err = tx.QueryRow(`SELECT id,name,position,version,created_at,updated_at FROM folders
		WHERE id=? AND user_id=? AND deleted_at IS NULL`, id, userID).
		Scan(&f.ID, &f.Name, &f.Position, &f.Version, &c, &u)
	if errors.Is(err, sql.ErrNoRows) {
		return Folder{}, ErrNotFound
	}
	if err != nil {
		return Folder{}, err
	}
	if expectedVersion != nil && *expectedVersion != f.Version {
		return Folder{}, ErrConflict
	}
	if name != nil {
		f.Name = strings.TrimSpace(*name)
		if f.Name == "" {
			return Folder{}, fmt.Errorf("%w: folder name is required", ErrInvalid)
		}
	}
	if position != nil {
		f.Position = *position
	}
	expected := f.Version
	f.Version++
	res, err := tx.Exec(`UPDATE folders SET name=?,position=?,version=?,updated_at=?
		WHERE id=? AND user_id=? AND deleted_at IS NULL AND version=?`,
		f.Name, f.Position, f.Version, now, id, userID, expected)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return Folder{}, ErrExists
		}
		return Folder{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Folder{}, err
	}
	if n == 0 {
		return Folder{}, ErrConflict
	}
	if err := s.emit(tx, userID, "folder", id, "upsert", now); err != nil {
		return Folder{}, err
	}
	if err := tx.Commit(); err != nil {
		return Folder{}, err
	}
	f.CreatedAt, f.UpdatedAt = fromUnix(c), fromUnix(now)
	return f, nil
}

func (s *Store) DeleteFolder(userID, id string) error {
	now := unix(s.now())
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.Exec(`UPDATE folders SET deleted_at=?,updated_at=?,version=version+1 WHERE id=? AND user_id=? AND deleted_at IS NULL`,
		now, now, id, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	// Move subscriptions to uncategorized and emit their new state.
	rows, err := tx.Query(`SELECT id FROM subscriptions WHERE user_id=? AND folder_id=? AND deleted_at IS NULL`, userID, id)
	if err != nil {
		return err
	}
	var subIDs []string
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err != nil {
			closeRows(rows)
			return err
		}
		subIDs = append(subIDs, sid)
	}
	if err := rows.Err(); err != nil {
		closeRows(rows)
		return err
	}
	closeRows(rows)
	if _, err := tx.Exec(`UPDATE subscriptions SET folder_id=NULL,updated_at=?,version=version+1 WHERE user_id=? AND folder_id=? AND deleted_at IS NULL`, now, userID, id); err != nil {
		return err
	}
	if err := s.emit(tx, userID, "folder", id, "delete", now); err != nil {
		return err
	}
	for _, sid := range subIDs {
		if err := s.emit(tx, userID, "subscription", sid, "upsert", now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---------------------------------------------------------------------------
// Transactions and sync primitives
// ---------------------------------------------------------------------------

func (s *Store) nextSeq(tx *sql.Tx, userID string, now int64) (int64, error) {
	var seq int64
	err := tx.QueryRow(`UPDATE user_sync_state SET next_seq=next_seq+1,updated_at=? WHERE user_id=? RETURNING next_seq-1`,
		now, userID).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		if _, e := tx.Exec(`INSERT INTO user_sync_state(user_id,next_seq,oldest_retained_seq,updated_at) VALUES(?,2,1,?)`, userID, now); e != nil {
			return 0, e
		}
		return 1, nil
	}
	return seq, err
}

func (s *Store) emit(tx *sql.Tx, userID, typ, id, op string, now int64) error {
	seq, err := s.nextSeq(tx, userID, now)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO sync_changes(user_id,seq,entity_type,entity_id,op,changed_at) VALUES(?,?,?,?,?,?)`,
		userID, seq, typ, id, op, now)
	return err
}

type SyncStatus struct {
	CurrentSeq        int64     `json:"current_seq"`
	OldestRetainedSeq int64     `json:"oldest_retained_seq"`
	ServerTime        time.Time `json:"server_time"`
}

func (s *Store) SyncStatus(userID string) (SyncStatus, error) {
	status, err := syncStatusTx(s.db, userID)
	if err != nil {
		return SyncStatus{}, err
	}
	status.ServerTime = s.now().UTC()
	return status, nil
}

type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

func syncStatusTx(q rowQuerier, userID string) (SyncStatus, error) {
	var next, oldest int64
	err := q.QueryRow(`SELECT next_seq,oldest_retained_seq FROM user_sync_state WHERE user_id=?`, userID).Scan(&next, &oldest)
	if errors.Is(err, sql.ErrNoRows) {
		return SyncStatus{CurrentSeq: 0, OldestRetainedSeq: 1}, nil
	}
	if err != nil {
		return SyncStatus{}, err
	}
	return SyncStatus{CurrentSeq: next - 1, OldestRetainedSeq: oldest}, nil
}
