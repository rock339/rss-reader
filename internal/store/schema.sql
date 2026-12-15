-- RSS Reader — primary database schema (SQLite 3.45+)
--
-- Why SQLite is the primary database for v1:
--   * The product is a single self-hosted binary; SQLite removes an external
--     service and makes backup/restore a file operation.
--   * Phase 0/1 targets a single instance with <= 50 users. WAL + one writer
--     plus short transactions is sufficient; every write path is batched.
--   * SQLite 3.45+ provides STRICT tables, partial/expression indexes,
--     RETURNING, JSON1, FTS5 and reliable UPSERT, which cover this schema.
--   * PostgreSQL remains the documented scale-out target (multi-instance,
--     FOR UPDATE SKIP LOCKED, LISTEN/NOTIFY). See db/README.md for mappings.
--
-- Conventions:
--   * Timestamps are Unix epoch seconds UTC (INTEGER). The API converts to RFC 3339.
--   * IDs are UUIDv7 stored as 36-character TEXT.
--   * Soft delete: deleted_at IS NOT NULL. Tombstone: sync_changes.op = 'delete'.
--   * Booleans are INTEGER 0/1 with CHECK constraints.
--   * All user-scoped reads/writes MUST include user_id in the WHERE clause.
--
-- Apply with:
--   sqlite3 rss.db < db/schema.sqlite.sql
-- Then set: PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;

PRAGMA foreign_keys = ON;
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA busy_timeout = 5000;

BEGIN;

-- ---------------------------------------------------------------------------
-- Migration bookkeeping
-- ---------------------------------------------------------------------------
CREATE TABLE schema_migrations (
    version     INTEGER PRIMARY KEY,
    applied_at  INTEGER NOT NULL
) STRICT;

INSERT INTO schema_migrations(version, applied_at)
VALUES (9, CAST(strftime('%s', 'now') AS INTEGER));

-- ---------------------------------------------------------------------------
-- Identity and tenancy
-- ---------------------------------------------------------------------------
CREATE TABLE users (
    id              TEXT PRIMARY KEY,
    email           TEXT NOT NULL,
    email_normalized TEXT NOT NULL,
    password_hash   TEXT NOT NULL,
    role            TEXT NOT NULL CHECK (role IN ('admin', 'user')),
    status          TEXT NOT NULL DEFAULT 'active'
                    CHECK (status IN ('active', 'disabled', 'deleted')),
    quota_bytes     INTEGER NOT NULL DEFAULT 0 CHECK (quota_bytes >= 0),
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    deleted_at      INTEGER
) STRICT;

CREATE UNIQUE INDEX users_email_uq
    ON users(email_normalized)
    WHERE deleted_at IS NULL;

CREATE INDEX users_role_idx ON users(role, status);

CREATE TABLE sessions (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash  TEXT NOT NULL,
    expires_at  INTEGER NOT NULL,
    user_agent  TEXT NOT NULL DEFAULT '',
    ip_hash     TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL DEFAULT 0,
    revoked_at  INTEGER
) STRICT;

CREATE UNIQUE INDEX sessions_token_uq ON sessions(token_hash);
CREATE INDEX sessions_user_idx ON sessions(user_id, expires_at);

CREATE TABLE api_tokens (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    token_hash   TEXT NOT NULL,
    scopes       TEXT NOT NULL DEFAULT 'read write',
    expires_at   INTEGER,
    last_used_at INTEGER,
    created_at   INTEGER NOT NULL,
    revoked_at   INTEGER
) STRICT;

CREATE UNIQUE INDEX api_tokens_token_uq ON api_tokens(token_hash);
CREATE INDEX api_tokens_user_idx ON api_tokens(user_id, revoked_at);

CREATE TABLE auth_audit (
    id          TEXT PRIMARY KEY,
    email       TEXT NOT NULL DEFAULT '',
    user_id     TEXT,
    ip_hash     TEXT NOT NULL DEFAULT '',
    success     INTEGER NOT NULL CHECK (success IN (0, 1)),
    reason      TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL
) STRICT;

CREATE INDEX auth_audit_created_idx ON auth_audit(created_at DESC);

-- Instance-wide settings edited from the admin console. Values are strings;
-- booleans are stored as 'true'/'false' and parsed by the store layer.
CREATE TABLE settings (
    key         TEXT PRIMARY KEY,
    value       TEXT NOT NULL DEFAULT '',
    updated_at  INTEGER NOT NULL
) STRICT;

-- Administrative and account-lifecycle audit trail (separate from login
-- attempts in auth_audit so both can be paginated independently).
CREATE TABLE audit_log (
    id           TEXT PRIMARY KEY,
    actor_id     TEXT,
    action       TEXT NOT NULL,
    target_type  TEXT NOT NULL DEFAULT '',
    target_id    TEXT NOT NULL DEFAULT '',
    detail       TEXT NOT NULL DEFAULT '',
    ip_hash      TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL
) STRICT;

CREATE INDEX audit_log_created_idx ON audit_log(created_at DESC, id DESC);
CREATE INDEX audit_log_actor_idx ON audit_log(actor_id, created_at DESC);

-- One-time password reset tokens. Only the SHA-256 hash is stored; `used_at`
-- enforces single use and `expires_at` bounds the validity window.
CREATE TABLE password_resets (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash  TEXT NOT NULL,
    created_by  TEXT,
    expires_at  INTEGER NOT NULL,
    used_at     INTEGER,
    created_at  INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX password_resets_token_uq ON password_resets(token_hash);
CREATE INDEX password_resets_user_idx ON password_resets(user_id, created_at DESC);

-- ---------------------------------------------------------------------------
-- Folders and subscriptions
-- ---------------------------------------------------------------------------
CREATE TABLE folders (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    position    INTEGER NOT NULL DEFAULT 0 CHECK (position >= 0),
    version     INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    deleted_at  INTEGER
) STRICT;

CREATE UNIQUE INDEX folders_user_name_uq
    ON folders(user_id, name)
    WHERE deleted_at IS NULL;

CREATE INDEX folders_user_position_idx
    ON folders(user_id, position)
    WHERE deleted_at IS NULL;

-- A source is the fetch unit. Public sources are shared across users;
-- private sources (credentials, custom headers, per-user proxy) are scoped
-- to one user via owner_scope = owner_user_id.
CREATE TABLE feed_sources (
    id                  TEXT PRIMARY KEY,
    canonical_url       TEXT NOT NULL,
    url_hash            TEXT NOT NULL,
    kind                TEXT NOT NULL CHECK (kind IN ('rss', 'atom', 'jsonfeed')),
    title               TEXT NOT NULL DEFAULT '',
    site_url            TEXT,
    owner_scope         TEXT NOT NULL DEFAULT 'public',
    owner_user_id       TEXT REFERENCES users(id) ON DELETE CASCADE,
    etag                TEXT,
    last_modified       TEXT,
    next_poll_at        INTEGER NOT NULL DEFAULT 0,
    last_fetch_at       INTEGER,
    poll_interval       INTEGER NOT NULL DEFAULT 3600
                        CHECK (poll_interval >= 900),
    status              TEXT NOT NULL DEFAULT 'active'
                        CHECK (status IN ('active', 'paused', 'gone', 'error')),
    failure_count       INTEGER NOT NULL DEFAULT 0 CHECK (failure_count >= 0),
    last_error          TEXT,
    hub_url             TEXT,
    self_url            TEXT,
    guid_policy         TEXT NOT NULL DEFAULT 'id'
                        CHECK (guid_policy IN (
                            'id',
                            'link',
                            'sha1:link_published',
                            'sha1:link_published_title',
                            'sha1:link_published_title_content',
                            'sha1:title',
                            'sha1:title_published',
                            'sha1:title_published_content',
                            'sha1:content',
                            'sha1:content_published',
                            'sha1:published'
                        )),
    guid_policy_forced  INTEGER NOT NULL DEFAULT 0
                        CHECK (guid_policy_forced IN (0, 1)),
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL,
    CHECK (
        (owner_scope = 'public' AND owner_user_id IS NULL)
        OR (owner_scope = owner_user_id AND owner_user_id IS NOT NULL)
    )
) STRICT;

-- url_hash avoids indexing very long URLs and avoids NULL-uniqueness issues.
CREATE UNIQUE INDEX feed_sources_url_scope_uq
    ON feed_sources(url_hash, owner_scope);

CREATE INDEX feed_sources_due_idx
    ON feed_sources(status, next_poll_at);

CREATE INDEX feed_sources_owner_idx
    ON feed_sources(owner_user_id)
    WHERE owner_user_id IS NOT NULL;

-- One credential set per private source. The secret is AES-GCM ciphertext;
-- the master key comes from the environment/KMS, never from this database.
CREATE TABLE source_credentials (
    source_id          TEXT PRIMARY KEY REFERENCES feed_sources(id) ON DELETE CASCADE,
    kind               TEXT NOT NULL CHECK (kind IN ('basic', 'header', 'cookie', 'proxy')),
    secret_ciphertext  TEXT NOT NULL,
    hint               TEXT NOT NULL DEFAULT '',
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL
) STRICT;

CREATE TABLE subscriptions (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_id       TEXT NOT NULL REFERENCES feed_sources(id) ON DELETE CASCADE,
    folder_id       TEXT REFERENCES folders(id) ON DELETE SET NULL,
    custom_title    TEXT,
    ttl_seconds     INTEGER NOT NULL DEFAULT 0
                    CHECK (ttl_seconds = 0 OR ttl_seconds >= 900),
    paused          INTEGER NOT NULL DEFAULT 0 CHECK (paused IN (0, 1)),
    -- 0 means unlimited for both; omitted create requests use 90/1000.
    retention_days  INTEGER NOT NULL DEFAULT 90
                    CHECK (retention_days BETWEEN 0 AND 3650),
    max_articles    INTEGER NOT NULL DEFAULT 1000
                    CHECK (max_articles BETWEEN 0 AND 1000000),
    version         INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    deleted_at      INTEGER
) STRICT;

-- One active subscription per user/source. Soft-deleted rows do not block
-- re-subscribing; the old row remains as history until retention cleanup.
CREATE UNIQUE INDEX subscriptions_user_source_uq
    ON subscriptions(user_id, source_id)
    WHERE deleted_at IS NULL;

CREATE INDEX subscriptions_user_folder_idx
    ON subscriptions(user_id, folder_id)
    WHERE deleted_at IS NULL;

-- ---------------------------------------------------------------------------
-- Content
-- ---------------------------------------------------------------------------
CREATE TABLE articles (
    id              TEXT PRIMARY KEY,
    source_id       TEXT NOT NULL REFERENCES feed_sources(id) ON DELETE CASCADE,
    guid            TEXT NOT NULL,
    guid_hash       TEXT NOT NULL,
    guid_policy     TEXT NOT NULL,
    canonical_url   TEXT NOT NULL DEFAULT '',
    title           TEXT NOT NULL DEFAULT '',
    author          TEXT NOT NULL DEFAULT '',
    published_at    INTEGER NOT NULL DEFAULT 0,
    fetched_at      INTEGER NOT NULL,
    content_hash    TEXT NOT NULL,
    content_version INTEGER NOT NULL DEFAULT 1 CHECK (content_version >= 1),
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    deleted_at      INTEGER
) STRICT;

-- GUID may be a long URL; index its SHA-256 instead of the raw value.
CREATE UNIQUE INDEX articles_source_guid_uq
    ON articles(source_id, guid_hash);

-- Stable list order: published date when known, otherwise fetched date.
CREATE INDEX articles_source_sort_idx
    ON articles(
        source_id,
        (COALESCE(NULLIF(published_at, 0), fetched_at)) DESC,
        id DESC
    );

CREATE INDEX articles_source_deleted_idx
    ON articles(source_id, deleted_at);

-- The list query orders across every source a user is subscribed to, so the
-- per-source index above cannot provide the order: SQLite falls back to a full
-- scan plus a temporary B-tree sort. This source-agnostic index lets the same
-- query stop after LIMIT rows (measured: 88 ms -> 0.7 ms p50 at 100k articles).
CREATE INDEX articles_global_sort_idx
    ON articles(
        (COALESCE(NULLIF(published_at, 0), fetched_at)) DESC,
        id DESC
    );

CREATE TABLE article_bodies (
    article_id       TEXT PRIMARY KEY REFERENCES articles(id) ON DELETE CASCADE,
    html             TEXT NOT NULL,
    text             TEXT NOT NULL,
    summary          TEXT NOT NULL DEFAULT '',
    source           TEXT NOT NULL CHECK (source IN ('feed', 'fulltext')),
    extractor        TEXT,
    extractor_version INTEGER NOT NULL DEFAULT 0,
    word_count       INTEGER NOT NULL DEFAULT 0 CHECK (word_count >= 0),
    image_count      INTEGER NOT NULL DEFAULT 0 CHECK (image_count >= 0),
    updated_at       INTEGER NOT NULL
) STRICT;

-- Content-addressed media. ref_count is maintained by the application; a row
-- with ref_count=0 and deleted_at set is eligible for delayed physical delete.
CREATE TABLE media_assets (
    id            TEXT PRIMARY KEY,
    sha256        TEXT NOT NULL,
    content_type  TEXT NOT NULL,
    bytes         INTEGER NOT NULL CHECK (bytes >= 0),
    width         INTEGER CHECK (width IS NULL OR width >= 0),
    height        INTEGER CHECK (height IS NULL OR height >= 0),
    storage_key   TEXT NOT NULL,
    ref_count     INTEGER NOT NULL DEFAULT 0 CHECK (ref_count >= 0),
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,
    deleted_at    INTEGER
) STRICT;

CREATE UNIQUE INDEX media_assets_sha256_uq ON media_assets(sha256);
CREATE INDEX media_assets_gc_idx
    ON media_assets(ref_count, deleted_at)
    WHERE deleted_at IS NOT NULL;

CREATE TABLE article_media (
    id            TEXT PRIMARY KEY,
    article_id    TEXT NOT NULL REFERENCES articles(id) ON DELETE CASCADE,
    asset_id      TEXT NOT NULL REFERENCES media_assets(id) ON DELETE CASCADE,
    original_url  TEXT NOT NULL,
    role          TEXT NOT NULL CHECK (role IN ('lead', 'inline', 'enclosure')),
    position      INTEGER NOT NULL DEFAULT 0 CHECK (position >= 0),
    status        TEXT NOT NULL DEFAULT 'pending'
                  CHECK (status IN ('pending', 'ready', 'failed')),
    created_at    INTEGER NOT NULL,
    UNIQUE (article_id, asset_id, role, position)
) STRICT;

CREATE INDEX article_media_article_idx
    ON article_media(article_id, position);

-- ---------------------------------------------------------------------------
-- Per-user article state (sparse: absence means unread + unstarred)
-- ---------------------------------------------------------------------------
CREATE TABLE user_article_states (
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    article_id  TEXT NOT NULL REFERENCES articles(id) ON DELETE CASCADE,
    is_read     INTEGER NOT NULL DEFAULT 0 CHECK (is_read IN (0, 1)),
    is_starred  INTEGER NOT NULL DEFAULT 0 CHECK (is_starred IN (0, 1)),
    read_at     INTEGER,
    version     INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_at  INTEGER NOT NULL,
    PRIMARY KEY (user_id, article_id)
) STRICT;

-- Per-user retention/quota eviction. This is visibility state, not global
-- article deletion: other subscribers may still legitimately see the article.
-- Keyed by (source, guid_hash) so a re-ingested GUID stays hidden for this user.
CREATE TABLE hidden_articles (
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_id   TEXT NOT NULL,
    guid_hash   TEXT NOT NULL,
    reason      TEXT NOT NULL CHECK (reason IN ('retention', 'max_articles', 'quota')),
    hidden_at   INTEGER NOT NULL,
    PRIMARY KEY (user_id, source_id, guid_hash)
) STRICT;

CREATE INDEX hidden_articles_item_idx ON hidden_articles(source_id, guid_hash, user_id);

-- Helps anti-join unread queries exclude read rows.
CREATE INDEX user_article_states_read_idx
    ON user_article_states(user_id, article_id)
    WHERE is_read = 1;

CREATE INDEX user_article_states_starred_idx
    ON user_article_states(user_id, updated_at DESC)
    WHERE is_starred = 1;

-- ---------------------------------------------------------------------------
-- Labels (Phase 1; tables are reserved now so migrations stay additive)
-- ---------------------------------------------------------------------------
CREATE TABLE labels (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    color       TEXT NOT NULL DEFAULT '',
    kind        TEXT NOT NULL DEFAULT 'manual' CHECK (kind IN ('manual', 'auto')),
    created_at  INTEGER NOT NULL,
    deleted_at  INTEGER
) STRICT;

CREATE UNIQUE INDEX labels_user_name_uq
    ON labels(user_id, name)
    WHERE deleted_at IS NULL;

CREATE TABLE article_labels (
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    article_id TEXT NOT NULL REFERENCES articles(id) ON DELETE CASCADE,
    label_id   TEXT NOT NULL REFERENCES labels(id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, article_id, label_id)
) STRICT;

CREATE INDEX article_labels_user_label_idx
    ON article_labels(user_id, label_id, created_at DESC);

-- Cached unread counts; rebuildable from articles + states + subscriptions.
CREATE TABLE subscription_stats (
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    subscription_id TEXT NOT NULL REFERENCES subscriptions(id) ON DELETE CASCADE,
    unread_count    INTEGER NOT NULL DEFAULT 0 CHECK (unread_count >= 0),
    newest_article_at INTEGER,
    updated_at      INTEGER NOT NULL,
    PRIMARY KEY (user_id, subscription_id)
) STRICT;

-- ---------------------------------------------------------------------------
-- Full-text search (FTS5, trigram tokenizer for CJK/substring matching)
-- ---------------------------------------------------------------------------
CREATE VIRTUAL TABLE IF NOT EXISTS article_fts USING fts5(
    article_id UNINDEXED,
    title,
    body,
    tokenize='trigram'
);

-- ---------------------------------------------------------------------------
-- Synchronization
-- ---------------------------------------------------------------------------
-- next_seq is the next sequence to allocate. oldest_retained_seq is the
-- smallest sequence still available in sync_changes; if the table is empty it
-- equals next_seq. A client with since_seq < oldest_retained_seq - 1 must reset.
CREATE TABLE user_sync_state (
    user_id             TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    next_seq            INTEGER NOT NULL DEFAULT 1 CHECK (next_seq >= 1),
    oldest_retained_seq INTEGER NOT NULL DEFAULT 1 CHECK (oldest_retained_seq >= 1),
    updated_at          INTEGER NOT NULL
) STRICT;

CREATE TABLE sync_changes (
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    seq         INTEGER NOT NULL CHECK (seq >= 1),
    entity_type TEXT NOT NULL
                CHECK (entity_type IN (
                    'article', 'article_state', 'bulk_article_state',
                    'subscription', 'folder', 'label', 'article_label'
                )),
    entity_id   TEXT NOT NULL,
    op          TEXT NOT NULL CHECK (op IN ('upsert', 'delete')),
    payload     TEXT,
    changed_at  INTEGER NOT NULL,
    PRIMARY KEY (user_id, seq)
) STRICT;

CREATE INDEX sync_changes_user_changed_idx
    ON sync_changes(user_id, changed_at);

CREATE INDEX sync_changes_entity_idx
    ON sync_changes(user_id, entity_type, entity_id);

CREATE TABLE sync_snapshots (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    seq         INTEGER NOT NULL CHECK (seq >= 0),
    payload_ref TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL
) STRICT;

CREATE INDEX sync_snapshots_user_exp_idx
    ON sync_snapshots(user_id, expires_at);

CREATE TABLE idempotency_keys (
    user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    key           TEXT NOT NULL,
    request_hash  TEXT NOT NULL,
    response_code INTEGER NOT NULL,
    response_body TEXT NOT NULL,
    created_at    INTEGER NOT NULL,
    expires_at    INTEGER NOT NULL,
    PRIMARY KEY (user_id, key)
) STRICT;

CREATE INDEX idempotency_keys_exp_idx ON idempotency_keys(expires_at);

-- ---------------------------------------------------------------------------
-- WebSub (Phase 2; schema is present so Phase 2 does not need a breaking
-- migration. The application can leave these tables empty until enabled.)
-- ---------------------------------------------------------------------------
CREATE TABLE websub_subscriptions (
    id                 TEXT PRIMARY KEY,
    topic_url          TEXT NOT NULL,
    topic_hash         TEXT NOT NULL,
    hub_url            TEXT NOT NULL,
    secret_ciphertext  TEXT NOT NULL,
    lease_expires_at   INTEGER,
    status             TEXT NOT NULL DEFAULT 'pending'
                       CHECK (status IN ('pending', 'active', 'failed', 'expired')),
    last_delivery_at   INTEGER,
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX websub_subscriptions_topic_uq
    ON websub_subscriptions(topic_hash);

-- Subscription listings join on topic_url; without this the join is a scan.
CREATE INDEX websub_subscriptions_topic_url_idx
    ON websub_subscriptions(topic_url);

CREATE INDEX websub_subscriptions_lease_idx
    ON websub_subscriptions(status, lease_expires_at);

CREATE TABLE websub_subscription_users (
    subscription_id TEXT NOT NULL REFERENCES websub_subscriptions(id) ON DELETE CASCADE,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at      INTEGER NOT NULL,
    PRIMARY KEY (subscription_id, user_id)
) STRICT;

CREATE TABLE websub_deliveries (
    id              TEXT PRIMARY KEY,
    subscription_id TEXT NOT NULL REFERENCES websub_subscriptions(id) ON DELETE CASCADE,
    received_at     INTEGER NOT NULL,
    payload_hash    TEXT NOT NULL,
    signature_ok    INTEGER NOT NULL CHECK (signature_ok IN (0, 1)),
    status          TEXT NOT NULL CHECK (status IN ('accepted', 'duplicate', 'rejected')),
    error_code      TEXT,
    created_at      INTEGER NOT NULL
) STRICT;

CREATE INDEX websub_deliveries_sub_idx
    ON websub_deliveries(subscription_id, received_at DESC);

CREATE UNIQUE INDEX websub_deliveries_dedupe_uq
    ON websub_deliveries(subscription_id, payload_hash)
    WHERE status = 'accepted';

-- ---------------------------------------------------------------------------
-- Jobs and fetch observability
-- ---------------------------------------------------------------------------
CREATE TABLE jobs (
    id            TEXT PRIMARY KEY,
    user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind          TEXT NOT NULL,
    payload       TEXT NOT NULL DEFAULT '{}',
    result        TEXT,
    status        TEXT NOT NULL DEFAULT 'queued'
                  CHECK (status IN ('queued', 'running', 'done', 'failed', 'dead')),
    run_at        INTEGER NOT NULL,
    attempts      INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    max_attempts  INTEGER NOT NULL DEFAULT 5 CHECK (max_attempts >= 1),
    locked_until  INTEGER,
    last_error    TEXT,
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,
    finished_at   INTEGER
) STRICT;

CREATE INDEX jobs_due_idx ON jobs(user_id, status, run_at);
CREATE INDEX jobs_locked_idx ON jobs(status, locked_until);

CREATE TABLE feed_fetch_log (
    id          TEXT PRIMARY KEY,
    source_id   TEXT NOT NULL REFERENCES feed_sources(id) ON DELETE CASCADE,
    at          INTEGER NOT NULL,
    http_status INTEGER,
    duration_ms INTEGER NOT NULL CHECK (duration_ms >= 0),
    bytes       INTEGER NOT NULL DEFAULT 0 CHECK (bytes >= 0),
    error_code  TEXT,
    created_at  INTEGER NOT NULL
) STRICT;

CREATE INDEX feed_fetch_log_source_idx
    ON feed_fetch_log(source_id, at DESC);

COMMIT;
