package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

type BulkChange struct {
	Scope           string    `json:"scope"`
	FolderID        *string   `json:"folder_id"`
	SubscriptionID  *string   `json:"subscription_id"`
	EffectiveBefore time.Time `json:"effective_before"`
	Updated         int       `json:"updated"`
}

type Change struct {
	Seq          int64           `json:"seq"`
	Type         string          `json:"type"`
	ID           string          `json:"id"`
	Op           string          `json:"op"`
	Article      *ArticleSummary `json:"article,omitempty"`
	State        *ArticleState   `json:"state,omitempty"`
	Subscription *Subscription   `json:"subscription,omitempty"`
	Folder       *Folder         `json:"folder,omitempty"`
	Bulk         *BulkChange     `json:"bulk,omitempty"`
}

type ChangePage struct {
	SinceSeq          int64     `json:"since_seq"`
	NextSeq           int64     `json:"next_seq"`
	HasMore           bool      `json:"has_more"`
	Changes           []Change  `json:"changes"`
	ServerTime        time.Time `json:"server_time"`
	OldestRetainedSeq int64     `json:"oldest_retained_seq"`
}

type Bootstrap struct {
	SnapshotID        string           `json:"snapshot_id"`
	Seq               int64            `json:"seq"`
	GeneratedAt       time.Time        `json:"generated_at"`
	OldestRetainedSeq int64            `json:"oldest_retained_seq"`
	Folders           []Folder         `json:"folders"`
	Subscriptions     []Subscription   `json:"subscriptions"`
	Articles          []ArticleSummary `json:"articles"`
	NextCursor        *string          `json:"next_cursor"`
}

func (s *Store) Changes(userID string, since int64, limit int) (ChangePage, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	status, err := s.SyncStatus(userID)
	if err != nil {
		return ChangePage{}, err
	}
	if since > status.CurrentSeq {
		return ChangePage{}, ErrCursorAhead
	}
	if since < status.OldestRetainedSeq-1 {
		return ChangePage{}, ErrSyncReset
	}
	rows, err := s.db.Query(`SELECT seq,entity_type,entity_id,op,COALESCE(payload,'') FROM sync_changes
		WHERE user_id=? AND seq>? ORDER BY seq LIMIT ?`, userID, since, limit+1)
	if err != nil {
		return ChangePage{}, err
	}
	defer closeRows(rows)
	raw := make([]struct {
		seq  int64
		typ  string
		id   string
		op   string
		body string
	}, 0, limit+1)
	for rows.Next() {
		var x struct {
			seq  int64
			typ  string
			id   string
			op   string
			body string
		}
		if err := rows.Scan(&x.seq, &x.typ, &x.id, &x.op, &x.body); err != nil {
			return ChangePage{}, err
		}
		raw = append(raw, x)
	}
	if err := rows.Err(); err != nil {
		return ChangePage{}, err
	}
	hasMore := len(raw) > limit
	if hasMore {
		raw = raw[:limit]
	}
	out := ChangePage{SinceSeq: since, NextSeq: since, HasMore: hasMore, Changes: make([]Change, 0, len(raw)),
		ServerTime: s.now().UTC(), OldestRetainedSeq: status.OldestRetainedSeq}
	// Hydrate one entity type per query. The previous version issued a point
	// query per change row, so a 500-row page cost 500 round trips.
	idsByType := make(map[string][]string, 4)
	for _, x := range raw {
		idsByType[x.typ] = append(idsByType[x.typ], x.id)
	}
	articles, err := s.articleSummariesByIDs(userID, idsByType["article"])
	if err != nil {
		return ChangePage{}, err
	}
	states, err := s.articleStatesByIDs(userID, idsByType["article_state"])
	if err != nil {
		return ChangePage{}, err
	}
	subscriptions, err := s.subscriptionsByIDs(userID, idsByType["subscription"])
	if err != nil {
		return ChangePage{}, err
	}
	folders := map[string]Folder{}
	if len(idsByType["folder"]) > 0 {
		list, err := s.ListFolders(userID)
		if err != nil {
			return ChangePage{}, err
		}
		for _, f := range list {
			folders[f.ID] = f
		}
	}
	for _, x := range raw {
		c := Change{Seq: x.seq, Type: x.typ, ID: x.id, Op: x.op}
		switch x.typ {
		case "article":
			if a, ok := articles[x.id]; ok {
				c.Article = &a
			} else {
				c.Op = "delete"
			}
		case "article_state":
			st, ok := states[x.id]
			if !ok {
				st = ArticleState{ArticleID: x.id, Version: 1}
			}
			c.State = &st
		case "bulk_article_state":
			var b BulkChange
			if x.body != "" && json.Unmarshal([]byte(x.body), &b) == nil {
				c.Bulk = &b
			}
		case "subscription":
			if x.op == "upsert" {
				if sub, ok := subscriptions[x.id]; ok {
					c.Subscription = &sub
				} else {
					c.Op = "delete"
				}
			}
		case "folder":
			if x.op == "upsert" {
				if f, ok := folders[x.id]; ok {
					c.Folder = &f
				} else {
					c.Op = "delete"
				}
			}
		}
		out.Changes = append(out.Changes, c)
		out.NextSeq = x.seq
	}
	return out, nil
}

// articleSummariesByIDs loads the visible articles among ids in one query.
func (s *Store) articleSummariesByIDs(userID string, ids []string) (map[string]ArticleSummary, error) {
	out := make(map[string]ArticleSummary, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids)+2)
	args = append(args, userID, userID)
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.Query(`SELECT a.id,s.id,a.source_id,s.folder_id,a.title,a.author,a.canonical_url,a.published_at,a.fetched_at,
		COALESCE(NULLIF(a.published_at,0),a.fetched_at),
		COALESCE(b.summary,''),COALESCE(st.is_read,0),COALESCE(st.is_starred,0),COALESCE(st.version,1),a.content_version,
		EXISTS(SELECT 1 FROM article_media am WHERE am.article_id=a.id)
		FROM articles a
		LEFT JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
		LEFT JOIN article_bodies b ON b.article_id=a.id
		LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
		WHERE a.id IN (`+placeholders(len(ids))+`) AND a.deleted_at IS NULL AND (s.id IS NOT NULL OR st.is_starred=1) AND `+notHiddenForUser,
		append(args, userID)...)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	for rows.Next() {
		var a ArticleSummary
		var subID, folderID sql.NullString
		var pub, fetch, sortTS int64
		var read, starred, has int
		if err := rows.Scan(&a.ID, &subID, &a.SourceID, &folderID, &a.Title, &a.Author, &a.URL, &pub, &fetch, &sortTS,
			&a.Summary, &read, &starred, &a.StateVersion, &a.ContentVersion, &has); err != nil {
			return nil, err
		}
		if subID.Valid {
			v := subID.String
			a.SubscriptionID = &v
		}
		if folderID.Valid {
			v := folderID.String
			a.FolderID = &v
		}
		a.PublishedAt, a.FetchedAt, a.SortAt = fromUnix(pub), fromUnix(fetch), fromUnix(sortTS)
		a.IsRead, a.IsStarred, a.HasAssets = read != 0, starred != 0, has != 0
		out[a.ID] = a
	}
	return out, rows.Err()
}

// articleStatesByIDs loads the stored state rows among ids in one query.
func (s *Store) articleStatesByIDs(userID string, ids []string) (map[string]ArticleState, error) {
	out := make(map[string]ArticleState, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, userID)
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.Query(`SELECT article_id,is_read,is_starred,version,updated_at FROM user_article_states
		WHERE user_id=? AND article_id IN (`+placeholders(len(ids))+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	for rows.Next() {
		var st ArticleState
		var read, starred int
		var updated int64
		if err := rows.Scan(&st.ArticleID, &read, &starred, &st.Version, &updated); err != nil {
			return nil, err
		}
		st.IsRead, st.IsStarred, st.UpdatedAt = read != 0, starred != 0, fromUnix(updated)
		out[st.ArticleID] = st
	}
	return out, rows.Err()
}

// subscriptionsByIDs loads the visible subscriptions among ids in one query.
func (s *Store) subscriptionsByIDs(userID string, ids []string) (map[string]Subscription, error) {
	out := make(map[string]Subscription, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, userID)
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.Query(`SELECT s.id,s.source_id,s.folder_id,
		COALESCE(NULLIF(s.custom_title,''), NULLIF(f.title,''), f.canonical_url),
		f.canonical_url,f.site_url,f.kind,COALESCE(st.unread_count,0),
		s.paused,s.ttl_seconds,s.retention_days,s.max_articles,s.version,
		s.created_at,s.updated_at,f.last_fetch_at,f.status,COALESCE(w.status,'')
		FROM subscriptions s
		JOIN feed_sources f ON f.id=s.source_id
		LEFT JOIN subscription_stats st ON st.user_id=s.user_id AND st.subscription_id=s.id
		LEFT JOIN websub_subscriptions w ON w.topic_url=COALESCE(NULLIF(f.self_url,''),f.canonical_url)
		WHERE s.user_id=? AND s.deleted_at IS NULL AND s.id IN (`+placeholders(len(ids))+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	for rows.Next() {
		sub, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		out[sub.ID] = sub
	}
	return out, rows.Err()
}

func (s *Store) Bootstrap(userID, snapshotID, cursor string) (Bootstrap, error) {
	now := s.now().UTC()
	status, err := s.SyncStatus(userID)
	if err != nil {
		return Bootstrap{}, err
	}
	first := snapshotID == ""
	var snapSeq, snapCreated, snapExpires int64
	if first {
		snapshotID = uuid.Must(uuid.NewV7()).String()
		snapSeq = status.CurrentSeq
		snapCreated = unix(now)
		snapExpires = unix(now.Add(10 * time.Minute))
		if _, err := s.db.Exec(`INSERT INTO sync_snapshots(id,user_id,seq,payload_ref,created_at,expires_at) VALUES(?,?,?,?,?,?)`,
			snapshotID, userID, snapSeq, "inline", snapCreated, snapExpires); err != nil {
			return Bootstrap{}, err
		}
	} else {
		err := s.db.QueryRow(`SELECT seq,created_at,expires_at FROM sync_snapshots WHERE id=? AND user_id=?`, snapshotID, userID).
			Scan(&snapSeq, &snapCreated, &snapExpires)
		if err != nil {
			if err == sql.ErrNoRows {
				return Bootstrap{}, ErrSnapshotExpired
			}
			return Bootstrap{}, err
		}
		if snapExpires <= unix(now) {
			return Bootstrap{}, ErrSnapshotExpired
		}
	}
	snapTime := fromUnix(snapCreated)
	page, err := s.ListArticles(ArticleFilter{UserID: userID, Limit: 100, Cursor: cursor, UpdatedBefore: &snapTime})
	if err != nil {
		return Bootstrap{}, err
	}
	b := Bootstrap{
		SnapshotID:        snapshotID,
		Seq:               snapSeq,
		GeneratedAt:       snapTime,
		OldestRetainedSeq: status.OldestRetainedSeq,
		Folders:           []Folder{},
		Subscriptions:     []Subscription{},
		Articles:          page.Items,
		NextCursor:        page.NextCursor,
	}
	if first {
		b.Folders, err = s.ListFolders(userID)
		if err != nil {
			return Bootstrap{}, err
		}
		b.Subscriptions, err = s.ListSubscriptions(userID)
		if err != nil {
			return Bootstrap{}, err
		}
	}
	return b, nil
}

func (s *Store) articleSummaryByID(userID, id string) (ArticleSummary, error) {
	var a ArticleSummary
	var subID, folderID sql.NullString
	var pub, fetch, sortTS int64
	var read, starred, has int
	err := s.db.QueryRow(`SELECT a.id,s.id,a.source_id,s.folder_id,a.title,a.author,a.canonical_url,a.published_at,a.fetched_at,
		COALESCE(NULLIF(a.published_at,0),a.fetched_at),
		COALESCE(b.summary,''),COALESCE(st.is_read,0),COALESCE(st.is_starred,0),COALESCE(st.version,1),a.content_version,
		EXISTS(SELECT 1 FROM article_media am WHERE am.article_id=a.id)
		FROM articles a
		LEFT JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
		LEFT JOIN article_bodies b ON b.article_id=a.id
		LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
		WHERE a.id=? AND a.deleted_at IS NULL AND (s.id IS NOT NULL OR st.is_starred=1) AND `+notHiddenForUser,
		userID, userID, id, userID).
		Scan(&a.ID, &subID, &a.SourceID, &folderID, &a.Title, &a.Author, &a.URL, &pub, &fetch, &sortTS,
			&a.Summary, &read, &starred, &a.StateVersion, &a.ContentVersion, &has)
	if errors.Is(err, sql.ErrNoRows) {
		return ArticleSummary{}, ErrNotFound
	}
	if err != nil {
		return ArticleSummary{}, err
	}
	if subID.Valid {
		v := subID.String
		a.SubscriptionID = &v
	}
	if folderID.Valid {
		v := folderID.String
		a.FolderID = &v
	}
	a.PublishedAt, a.FetchedAt, a.SortAt = fromUnix(pub), fromUnix(fetch), fromUnix(sortTS)
	a.IsRead, a.IsStarred, a.HasAssets = read != 0, starred != 0, has != 0
	return a, nil
}

// MarkAllRead is intentionally implemented as a single bulk change plus
// per-article exception events, matching the sync protocol.
func (s *Store) MarkAllRead(userID string, folderID, subscriptionID *string, before time.Time) (BulkChange, int64, error) {
	now := s.now()
	if before.IsZero() || before.After(now) {
		before = now
	}
	if before.Before(now.AddDate(-10, 0, 0)) {
		before = now.AddDate(-10, 0, 0)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return BulkChange{}, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	scope := "folder"
	var scopeID string
	if subscriptionID != nil {
		scope, scopeID = "subscription", *subscriptionID
	} else if folderID != nil {
		scopeID = *folderID
	} else {
		return BulkChange{}, 0, fmt.Errorf("%w: folder_id or subscription_id is required", ErrInvalid)
	}
	// Collect visible article IDs in the scope, then upsert read state.
	query := `SELECT a.id FROM articles a
		JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
		WHERE a.deleted_at IS NULL AND COALESCE(NULLIF(a.published_at,0),a.fetched_at)<=? AND ` + notHiddenForUser
	args := []any{userID, unix(before), userID}
	if scope == "subscription" {
		query += ` AND s.id=?`
		args = append(args, scopeID)
	} else {
		query += ` AND s.folder_id=?`
		args = append(args, scopeID)
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		return BulkChange{}, 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			closeRows(rows)
			return BulkChange{}, 0, err
		}
		ids = append(ids, id)
	}
	closeRows(rows)
	for _, id := range ids {
		if _, err := tx.Exec(`INSERT INTO user_article_states(user_id,article_id,is_read,is_starred,read_at,version,updated_at)
			VALUES(?,?,1,0,?,1,?)
			ON CONFLICT(user_id,article_id) DO UPDATE SET is_read=1,read_at=excluded.read_at,version=version+1,updated_at=excluded.updated_at`,
			userID, id, unix(now), unix(now)); err != nil {
			return BulkChange{}, 0, err
		}
	}
	b := BulkChange{Scope: scope, FolderID: folderID, SubscriptionID: subscriptionID, EffectiveBefore: before, Updated: len(ids)}
	if err := s.emitWithPayload(tx, userID, "bulk_article_state", uuid.Must(uuid.NewV7()).String(), "upsert", unix(now), b); err != nil {
		return BulkChange{}, 0, err
	}
	var seq int64
	_ = tx.QueryRow(`SELECT MAX(seq) FROM sync_changes WHERE user_id=?`, userID).Scan(&seq)
	if err := tx.Commit(); err != nil {
		return BulkChange{}, 0, err
	}
	return b, seq, nil
}
