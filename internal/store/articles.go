package store

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/net/html"
)

type ArticleSummary struct {
	ID             string    `json:"id"`
	SubscriptionID *string   `json:"subscription_id"`
	SourceID       string    `json:"source_id"`
	FolderID       *string   `json:"folder_id"`
	Title          string    `json:"title"`
	Author         string    `json:"author"`
	URL            string    `json:"url"`
	PublishedAt    time.Time `json:"published_at"`
	FetchedAt      time.Time `json:"fetched_at"`
	Summary        string    `json:"summary"`
	IsRead         bool      `json:"is_read"`
	IsStarred      bool      `json:"is_starred"`
	StateVersion   int       `json:"state_version"`
	ContentVersion int       `json:"content_version"`
	HasAssets      bool      `json:"has_assets"`
	SortAt         time.Time `json:"-"`
}

type Article struct {
	ArticleSummary
	ContentHTML    string  `json:"content_html"`
	ContentText    string  `json:"content_text"`
	ContentETag    string  `json:"content_etag"`
	FulltextStatus string  `json:"fulltext_status"`
	Assets         []Asset `json:"assets,omitempty"`
}

type ArticleState struct {
	ArticleID string    `json:"article_id"`
	IsRead    bool      `json:"is_read"`
	IsStarred bool      `json:"is_starred"`
	Version   int       `json:"version"`
	Seq       int64     `json:"seq"`
	UpdatedAt time.Time `json:"updated_at"`
}

// notHiddenForUser excludes articles evicted by this user's retention or quota
// policy. The query must alias articles as a and pass the user ID.
const notHiddenForUser = `NOT EXISTS (
	SELECT 1 FROM hidden_articles h
	WHERE h.user_id=? AND h.source_id=a.source_id AND h.guid_hash=a.guid_hash
)`

type ArticleFilter struct {
	UserID         string
	FolderID       string
	SubscriptionID string
	State          string
	Query          string
	PublishedAfter *time.Time
	Before         *time.Time
	UpdatedBefore  *time.Time
	IDs            []string
	Cursor         string
	Limit          int
}

type ArticlePage struct {
	Items      []ArticleSummary `json:"items"`
	NextCursor *string          `json:"next_cursor"`
	HasMore    bool             `json:"has_more"`
	ServerSeq  int64            `json:"server_seq"`
}

type ArticleInput struct {
	GUID        string
	GUIDPolicy  string
	URL         string
	Title       string
	Author      string
	PublishedAt time.Time
	FetchedAt   time.Time
	ContentHTML string
	ContentText string
	Summary     string
	ContentHash string
	Images      []ImageInput
}

type ImageInput struct {
	URL      string
	Role     string
	Position int
}

type UpsertResult struct {
	ID             string
	Created        bool
	Updated        bool
	ContentVersion int
}

func (s *Store) UpsertArticle(sourceID string, in ArticleInput) (UpsertResult, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return UpsertResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := s.upsertArticleTx(tx, sourceID, in)
	if err != nil {
		return UpsertResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return UpsertResult{}, err
	}
	return res, nil
}

// UpsertArticles ingests a feed batch in one transaction. This is the hot path
// for fetching; per-article transactions are kept only for one-off callers.
func (s *Store) UpsertArticles(sourceID string, ins []ArticleInput) ([]UpsertResult, error) {
	if len(ins) == 0 {
		return nil, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	out := make([]UpsertResult, 0, len(ins))
	for _, in := range ins {
		res, err := s.upsertArticleTx(tx, sourceID, in)
		if err != nil {
			return nil, err
		}
		out = append(out, res)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) upsertArticleTx(tx *sql.Tx, sourceID string, in ArticleInput) (UpsertResult, error) {
	now := unix(s.now())
	if in.FetchedAt.IsZero() {
		in.FetchedAt = s.now()
	}
	if in.GUID == "" {
		return UpsertResult{}, fmt.Errorf("%w: guid is required", ErrInvalid)
	}
	guidHash := sha256Hex(in.GUID)

	var err error
	var id, oldHash, oldTitle, oldAuthor, oldURL string
	var oldVersion int
	var deleted sql.NullInt64
	err = tx.QueryRow(`SELECT id,content_hash,title,author,canonical_url,content_version,deleted_at FROM articles WHERE source_id=? AND guid_hash=?`, sourceID, guidHash).
		Scan(&id, &oldHash, &oldTitle, &oldAuthor, &oldURL, &oldVersion, &deleted)
	created := errors.Is(err, sql.ErrNoRows)
	if err != nil && !created {
		return UpsertResult{}, err
	}
	contentChanged := created || deleted.Valid || oldHash != in.ContentHash
	metadataChanged := !created && !deleted.Valid &&
		(oldTitle != in.Title || oldAuthor != in.Author || oldURL != in.URL)
	version := 1
	updated := contentChanged || metadataChanged
	if created {
		id = uuid.Must(uuid.NewV7()).String()
		if _, err := tx.Exec(`INSERT INTO articles(id,source_id,guid,guid_hash,guid_policy,canonical_url,title,author,published_at,fetched_at,content_hash,content_version,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,1,?,?)`,
			id, sourceID, in.GUID, guidHash, in.GUIDPolicy, in.URL, in.Title, in.Author,
			unixOrZero(in.PublishedAt), unix(in.FetchedAt), in.ContentHash, now, now); err != nil {
			return UpsertResult{}, err
		}
	} else if deleted.Valid {
		// Resurrect a soft-deleted article if the feed re-publishes it.
		version = 1
		if _, err := tx.Exec(`UPDATE articles SET deleted_at=NULL,guid_policy=?,canonical_url=?,title=?,author=?,published_at=?,fetched_at=?,content_hash=?,content_version=1,updated_at=?
			WHERE id=?`,
			in.GUIDPolicy, in.URL, in.Title, in.Author, unixOrZero(in.PublishedAt), unix(in.FetchedAt), in.ContentHash, now, id); err != nil {
			return UpsertResult{}, err
		}
	} else if contentChanged {
		version = oldVersion + 1
		if _, err := tx.Exec(`UPDATE articles SET guid_policy=?,canonical_url=?,title=?,author=?,published_at=?,fetched_at=?,content_hash=?,content_version=?,updated_at=?
			WHERE id=?`,
			in.GUIDPolicy, in.URL, in.Title, in.Author, unixOrZero(in.PublishedAt), unix(in.FetchedAt), in.ContentHash, version, now, id); err != nil {
			return UpsertResult{}, err
		}
	} else {
		version = oldVersion
		// Metadata-only refresh: keep the content version stable.
		if _, err := tx.Exec(`UPDATE articles SET title=?,author=?,canonical_url=?,fetched_at=?,updated_at=? WHERE id=?`,
			in.Title, in.Author, in.URL, unix(in.FetchedAt), now, id); err != nil {
			return UpsertResult{}, err
		}
	}

	if contentChanged {
		html, err := s.rewriteImages(tx, id, in.ContentHTML, in.URL, in.Images, now)
		if err != nil {
			return UpsertResult{}, err
		}
		if _, err := tx.Exec(`INSERT INTO article_bodies(article_id,html,text,summary,source,extractor_version,word_count,image_count,updated_at)
			VALUES(?,?,?,?, 'feed',0,?,?,?)
			ON CONFLICT(article_id) DO UPDATE SET html=excluded.html,text=excluded.text,summary=excluded.summary,
				source='feed',extractor_version=0,word_count=excluded.word_count,image_count=excluded.image_count,updated_at=excluded.updated_at`,
			id, html, in.ContentText, in.Summary, len(strings.Fields(in.ContentText)), len(in.Images), now); err != nil {
			return UpsertResult{}, err
		}
		if err := s.updateFTS(tx, id, in.Title, in.ContentText); err != nil {
			return UpsertResult{}, err
		}
	}

	if updated {
		rows, err := tx.Query(`SELECT s.user_id FROM subscriptions s WHERE s.source_id=? AND s.deleted_at IS NULL AND s.paused=0
			AND NOT EXISTS (SELECT 1 FROM hidden_articles h WHERE h.user_id=s.user_id AND h.source_id=? AND h.guid_hash=?)`,
			sourceID, sourceID, guidHash)
		if err != nil {
			return UpsertResult{}, err
		}
		var users []string
		for rows.Next() {
			var u string
			if err := rows.Scan(&u); err != nil {
				_ = rows.Close() // the scan error is the failure we report
				return UpsertResult{}, err
			}
			users = append(users, u)
		}
		_ = rows.Close() // read-only cursor; close errors cannot change the result
		for _, u := range users {
			if err := s.emit(tx, u, "article", id, "upsert", now); err != nil {
				return UpsertResult{}, err
			}
		}
	}

	return UpsertResult{ID: id, Created: created, Updated: updated, ContentVersion: version}, nil
}

func (s *Store) rewriteImages(tx *sql.Tx, articleID, htmlText, baseURL string, images []ImageInput, now int64) (string, error) {
	if strings.TrimSpace(htmlText) == "" {
		return htmlText, nil
	}
	base, _ := url.Parse(baseURL)
	root, err := html.Parse(strings.NewReader("<body>" + htmlText + "</body>"))
	if err != nil {
		return htmlText, nil
	}
	body := findBody(root)
	if body == nil {
		return htmlText, nil
	}
	// Replace the previous media set; decrement old refs first.
	if err := s.clearArticleMedia(tx, articleID); err != nil {
		return "", err
	}
	var out bytes.Buffer
	// position numbers every <img> in document order. It must be unique per
	// (article, asset, role): the same URL may legitimately appear twice in one
	// body, and a constant position made the whole ingest batch fail on the
	// article_media unique constraint.
	position := 0
	for n := body.FirstChild; n != nil; n = n.NextSibling {
		if err := walkRewrite(tx, s, n, articleID, base, now, &position); err != nil {
			return "", err
		}
		if err := html.Render(&out, n); err != nil {
			return "", err
		}
	}
	_ = images // Images are derived from the sanitized HTML; the slice is kept for future enrichment.
	return out.String(), nil
}

func findBody(n *html.Node) *html.Node {
	if n.Type == html.ElementNode && n.Data == "body" {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if body := findBody(c); body != nil {
			return body
		}
	}
	return nil
}

func walkRewrite(tx *sql.Tx, s *Store, n *html.Node, articleID string, base *url.URL, now int64, position *int) error {
	if n.Type == html.ElementNode && n.Data == "img" {
		var src string
		for _, a := range n.Attr {
			if a.Key == "src" {
				src = a.Val
			}
		}
		if src != "" && base != nil {
			if ref, err := url.Parse(src); err == nil {
				abs := base.ResolveReference(ref)
				if abs.Scheme == "http" || abs.Scheme == "https" {
					assetID, err := s.ensureAssetURL(tx, abs.String(), now)
					if err != nil {
						return err
					}
					if _, err := tx.Exec(`INSERT INTO article_media(id,article_id,asset_id,original_url,role,position,status,created_at)
						VALUES(?,?,?,?, 'inline',?,'pending',?)
						ON CONFLICT(article_id,asset_id,role,position) DO NOTHING`,
						uuid.Must(uuid.NewV7()).String(), articleID, assetID, abs.String(), *position, now); err != nil {
						return err
					}
					*position = *position + 1
					setAttr(n, "src", "/api/v1/assets/"+assetID)
					removeAttr(n, "srcset")
				}
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if err := walkRewrite(tx, s, c, articleID, base, now, position); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ensureAssetURL(tx *sql.Tx, original string, now int64) (string, error) {
	placeholder := sha256Hex("url:" + original)
	id := uuid.Must(uuid.NewV7()).String()
	err := tx.QueryRow(`INSERT INTO media_assets(id,sha256,content_type,bytes,storage_key,ref_count,created_at,updated_at)
		VALUES(?,?, 'application/octet-stream',0,'',1,?,?)
		ON CONFLICT(sha256) DO UPDATE SET ref_count=ref_count+1,deleted_at=NULL,updated_at=excluded.updated_at
		RETURNING id`, id, placeholder, now, now).Scan(&id)
	return id, err
}

func (s *Store) clearArticleMedia(tx *sql.Tx, articleID string) error {
	rows, err := tx.Query(`SELECT asset_id FROM article_media WHERE article_id=?`, articleID)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close() // the scan error is the failure we report
			return err
		}
		ids = append(ids, id)
	}
	_ = rows.Close() // read-only cursor; close errors cannot change the result
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE media_assets SET ref_count=MAX(ref_count-1,0) WHERE id=?`, id); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`DELETE FROM article_media WHERE article_id=?`, articleID)
	return err
}

func setAttr(n *html.Node, key, val string) {
	for i := range n.Attr {
		if n.Attr[i].Key == key {
			n.Attr[i].Val = val
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: key, Val: val})
}

func removeAttr(n *html.Node, key string) {
	out := n.Attr[:0]
	for _, a := range n.Attr {
		if a.Key != key {
			out = append(out, a)
		}
	}
	n.Attr = out
}

func (s *Store) ListArticles(f ArticleFilter) (ArticlePage, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	args := []any{f.UserID, f.UserID}
	where := []string{"a.deleted_at IS NULL", "(s.id IS NOT NULL OR st.is_starred=1)", notHiddenForUser}
	// The visibility fragment's user placeholder follows the two JOIN user IDs.
	args = append(args, f.UserID)
	if f.FolderID != "" {
		where = append(where, "s.folder_id=?")
		args = append(args, f.FolderID)
	}
	if f.SubscriptionID != "" {
		where = append(where, "s.id=?")
		args = append(args, f.SubscriptionID)
	}
	switch f.State {
	case "unread":
		where = append(where, "(st.is_read IS NULL OR st.is_read=0)")
	case "read":
		where = append(where, "st.is_read=1")
	case "starred":
		where = append(where, "st.is_starred=1")
	}
	if len(f.IDs) > 0 {
		for _, id := range f.IDs {
			args = append(args, id)
		}
		where = append(where, "a.id IN ("+placeholders(len(f.IDs))+")")
	}
	if f.Query != "" {
		query := strings.TrimSpace(f.Query)
		if len([]rune(query)) >= 3 {
			where = append(where, "a.id IN (SELECT article_id FROM article_fts WHERE article_fts MATCH ?)")
			args = append(args, ftsPhrase(query))
		} else {
			like := "%" + strings.ToLower(query) + "%"
			where = append(where, "(LOWER(a.title) LIKE ? OR LOWER(a.author) LIKE ? OR LOWER(a.canonical_url) LIKE ?)")
			args = append(args, like, like, like)
		}
	}
	if f.PublishedAfter != nil {
		where = append(where, "COALESCE(NULLIF(a.published_at,0),a.fetched_at)>=?")
		args = append(args, unix(*f.PublishedAfter))
	}
	if f.Before != nil {
		where = append(where, "COALESCE(NULLIF(a.published_at,0),a.fetched_at)<=?")
		args = append(args, unix(*f.Before))
	}
	if f.UpdatedBefore != nil {
		where = append(where, "a.updated_at<=?")
		args = append(args, unix(*f.UpdatedBefore))
	}
	if f.Cursor != "" {
		ts, id, err := decodeCursor(f.Cursor)
		if err != nil {
			return ArticlePage{}, fmt.Errorf("%w: bad cursor", ErrInvalid)
		}
		where = append(where, "(COALESCE(NULLIF(a.published_at,0),a.fetched_at)<? OR (COALESCE(NULLIF(a.published_at,0),a.fetched_at)=? AND a.id<?))")
		args = append(args, ts, ts, id)
	}
	args = append(args, f.Limit+1)
	q := `SELECT a.id,s.id,a.source_id,s.folder_id,a.title,a.author,a.canonical_url,a.published_at,a.fetched_at,
		COALESCE(NULLIF(a.published_at,0),a.fetched_at) AS sort_ts,
		COALESCE(b.summary,''),COALESCE(st.is_read,0),COALESCE(st.is_starred,0),COALESCE(st.version,1),a.content_version,
		EXISTS(SELECT 1 FROM article_media am WHERE am.article_id=a.id)
		FROM articles a
		LEFT JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
		LEFT JOIN article_bodies b ON b.article_id=a.id
		LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY COALESCE(NULLIF(a.published_at,0),a.fetched_at) DESC, a.id DESC
		LIMIT ?`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return ArticlePage{}, err
	}
	defer func() { _ = rows.Close() }() // read-only cursor; close errors cannot change the page
	page := ArticlePage{Items: make([]ArticleSummary, 0, f.Limit)}
	for rows.Next() {
		var a ArticleSummary
		var subID, folderID sql.NullString
		var pub, fetch, sortTS int64
		var read, starred, has int
		if err := rows.Scan(&a.ID, &subID, &a.SourceID, &folderID, &a.Title, &a.Author, &a.URL, &pub, &fetch, &sortTS,
			&a.Summary, &read, &starred, &a.StateVersion, &a.ContentVersion, &has); err != nil {
			return ArticlePage{}, err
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
		page.Items = append(page.Items, a)
	}
	if err := rows.Err(); err != nil {
		return ArticlePage{}, err
	}
	if len(page.Items) > f.Limit {
		page.Items = page.Items[:f.Limit]
		page.HasMore = true
		last := page.Items[len(page.Items)-1]
		c := encodeCursor(last.SortAt.Unix(), last.ID)
		page.NextCursor = &c
	}
	st, err := s.SyncStatus(f.UserID)
	if err == nil {
		page.ServerSeq = st.CurrentSeq
	}
	return page, nil
}

func encodeCursor(ts int64, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d|%s", ts, id)))
}

func decodeCursor(c string) (int64, string, error) {
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return 0, "", err
	}
	parts := strings.SplitN(string(b), "|", 2)
	if len(parts) != 2 {
		return 0, "", errors.New("invalid cursor")
	}
	ts, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, "", err
	}
	return ts, parts[1], nil
}

func (s *Store) GetArticle(userID, id string) (Article, error) {
	row := s.db.QueryRow(`SELECT a.id,s.id,a.source_id,s.folder_id,a.title,a.author,a.canonical_url,a.published_at,a.fetched_at,
		COALESCE(b.summary,''),COALESCE(st.is_read,0),COALESCE(st.is_starred,0),COALESCE(st.version,1),a.content_version,
		EXISTS(SELECT 1 FROM article_media am WHERE am.article_id=a.id),
		COALESCE(b.html,''),COALESCE(b.text,''),a.content_hash,COALESCE(b.source,'feed')
		FROM articles a
		LEFT JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
		LEFT JOIN article_bodies b ON b.article_id=a.id
		LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
		WHERE a.id=? AND a.deleted_at IS NULL AND (s.id IS NOT NULL OR st.is_starred=1) AND `+notHiddenForUser,
		userID, userID, id, userID)
	var a Article
	var subID, folderID sql.NullString
	var pub, fetch int64
	var read, starred, has int
	var bodySource, contentHash string
	err := row.Scan(&a.ID, &subID, &a.SourceID, &folderID, &a.Title, &a.Author, &a.URL, &pub, &fetch,
		&a.Summary, &read, &starred, &a.StateVersion, &a.ContentVersion, &has,
		&a.ContentHTML, &a.ContentText, &contentHash, &bodySource)
	if errors.Is(err, sql.ErrNoRows) {
		return Article{}, ErrNotFound
	}
	if err != nil {
		return Article{}, err
	}
	if subID.Valid {
		v := subID.String
		a.SubscriptionID = &v
	}
	if folderID.Valid {
		v := folderID.String
		a.FolderID = &v
	}
	a.PublishedAt, a.FetchedAt = fromUnix(pub), fromUnix(fetch)
	a.IsRead, a.IsStarred, a.HasAssets = read != 0, starred != 0, has != 0
	a.ContentETag = contentHash + ":" + strconv.Itoa(a.ContentVersion)
	if bodySource == "fulltext" {
		a.FulltextStatus = "available"
	} else {
		a.FulltextStatus = "none"
	}
	a.Assets, _ = s.ArticleAssets(userID, id)
	return a, nil
}

func (s *Store) ArticleIDByGUID(sourceID, guid string) (string, error) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM articles WHERE source_id=? AND guid_hash=? AND deleted_at IS NULL`,
		sourceID, sha256Hex(guid)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// GetArticlesByIDs hydrates a batch in three queries instead of one point
// query per article, preserving the caller's order.
func (s *Store) GetArticlesByIDs(userID string, ids []string) ([]Article, []string, error) {
	if len(ids) == 0 {
		return []Article{}, []string{}, nil
	}
	args := []any{userID, userID}
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, userID)
	rows, err := s.db.Query(`SELECT a.id,s.id,a.source_id,s.folder_id,a.title,a.author,a.canonical_url,a.published_at,a.fetched_at,
		COALESCE(b.summary,''),COALESCE(st.is_read,0),COALESCE(st.is_starred,0),COALESCE(st.version,1),a.content_version,
		EXISTS(SELECT 1 FROM article_media am WHERE am.article_id=a.id),
		COALESCE(b.html,''),COALESCE(b.text,''),a.content_hash,COALESCE(b.source,'feed')
		FROM articles a
		LEFT JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
		LEFT JOIN article_bodies b ON b.article_id=a.id
		LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
		WHERE a.id IN (`+placeholders(len(ids))+`) AND a.deleted_at IS NULL AND (s.id IS NOT NULL OR st.is_starred=1) AND `+notHiddenForUser,
		args...)
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[string]Article, len(ids))
	for rows.Next() {
		var a Article
		var subID, folderID sql.NullString
		var pub, fetch int64
		var read, starred, has int
		var bodySource, contentHash string
		if err := rows.Scan(&a.ID, &subID, &a.SourceID, &folderID, &a.Title, &a.Author, &a.URL, &pub, &fetch,
			&a.Summary, &read, &starred, &a.StateVersion, &a.ContentVersion, &has,
			&a.ContentHTML, &a.ContentText, &contentHash, &bodySource); err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		if subID.Valid {
			v := subID.String
			a.SubscriptionID = &v
		}
		if folderID.Valid {
			v := folderID.String
			a.FolderID = &v
		}
		a.PublishedAt, a.FetchedAt = fromUnix(pub), fromUnix(fetch)
		a.IsRead, a.IsStarred, a.HasAssets = read != 0, starred != 0, has != 0
		a.ContentETag = contentHash + ":" + strconv.Itoa(a.ContentVersion)
		if bodySource == "fulltext" {
			a.FulltextStatus = "available"
		} else {
			a.FulltextStatus = "none"
		}
		byID[a.ID] = a
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, nil, err
	}
	assets, err := s.assetsByArticleIDs(ids)
	if err != nil {
		return nil, nil, err
	}
	items := make([]Article, 0, len(byID))
	missing := make([]string, 0)
	for _, id := range ids {
		a, ok := byID[id]
		if !ok {
			missing = append(missing, id)
			continue
		}
		a.Assets = assets[id]
		items = append(items, a)
	}
	return items, missing, nil
}

// assetsByArticleIDs loads media for many articles in one query.
func (s *Store) assetsByArticleIDs(ids []string) (map[string][]Asset, error) {
	out := make(map[string][]Asset, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.Query(`SELECT am.article_id,m.id,COALESCE(m.content_type,''),m.bytes,m.sha256,am.role
		FROM article_media am JOIN media_assets m ON m.id=am.asset_id
		WHERE am.article_id IN (`+placeholders(len(ids))+`) AND m.deleted_at IS NULL
		ORDER BY am.article_id, am.position, am.id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var articleID string
		var a Asset
		if err := rows.Scan(&articleID, &a.ID, &a.ContentType, &a.Bytes, &a.ETag, &a.Role); err != nil {
			return nil, err
		}
		a.URL = "/api/v1/assets/" + a.ID
		out[articleID] = append(out[articleID], a)
	}
	return out, rows.Err()
}

func (s *Store) GetArticleState(userID, articleID string) (ArticleState, error) {
	var st ArticleState
	var read, starred int
	var updated int64
	err := s.db.QueryRow(`SELECT article_id,is_read,is_starred,version,updated_at FROM user_article_states WHERE user_id=? AND article_id=?`, userID, articleID).
		Scan(&st.ArticleID, &read, &starred, &st.Version, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return ArticleState{ArticleID: articleID, Version: 1}, nil
	}
	if err != nil {
		return ArticleState{}, err
	}
	st.IsRead, st.IsStarred, st.UpdatedAt = read != 0, starred != 0, fromUnix(updated)
	return st, nil
}

// StateInput is one mutation of a batch state request.
type StateInput struct {
	ArticleID string
	IsRead    *bool
	IsStarred *bool
}

// StateOutcome is the result of applying one StateInput.
type StateOutcome struct {
	State ArticleState
	Err   error
}

// SetArticleStates applies many read/star mutations in a single transaction.
// A rejected item (unknown or invisible article) is reported in its own outcome
// and does not roll back the rest of the batch; only a storage failure aborts
// the whole call.
func (s *Store) SetArticleStates(userID string, items []StateInput) ([]StateOutcome, int64, error) {
	now := unix(s.now())
	tx, err := s.db.Begin()
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	out := make([]StateOutcome, 0, len(items))
	var maxSeq int64
	for _, item := range items {
		if item.ArticleID == "" || (item.IsRead == nil && item.IsStarred == nil) {
			out = append(out, StateOutcome{Err: fmt.Errorf("%w: article_id and at least one state field are required", ErrInvalid)})
			continue
		}
		visible, err := s.articleVisibleTx(tx, userID, item.ArticleID)
		if err != nil {
			return nil, 0, err
		}
		if !visible {
			out = append(out, StateOutcome{Err: ErrNotFound})
			continue
		}
		st, seq, err := s.setArticleStateTx(tx, userID, item.ArticleID, item.IsRead, item.IsStarred, now)
		if err != nil {
			return nil, 0, err
		}
		if seq > maxSeq {
			maxSeq = seq
		}
		out = append(out, StateOutcome{State: st})
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	return out, maxSeq, nil
}

func (s *Store) SetArticleState(userID, articleID string, isRead, isStarred *bool) (ArticleState, int64, error) {
	now := unix(s.now())
	tx, err := s.db.Begin()
	if err != nil {
		return ArticleState{}, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	visible, err := s.articleVisibleTx(tx, userID, articleID)
	if err != nil {
		return ArticleState{}, 0, err
	}
	if !visible {
		return ArticleState{}, 0, ErrNotFound
	}
	st, seq, err := s.setArticleStateTx(tx, userID, articleID, isRead, isStarred, now)
	if err != nil {
		return ArticleState{}, 0, err
	}
	if err := tx.Commit(); err != nil {
		return ArticleState{}, 0, err
	}
	return st, seq, nil
}

// articleVisibleTx reports whether the article is reachable by the user, i.e.
// it belongs to one of their subscriptions or they starred it.
func (s *Store) articleVisibleTx(tx *sql.Tx, userID, articleID string) (bool, error) {
	var visible int
	err := tx.QueryRow(`SELECT COUNT(*) FROM articles a
		LEFT JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
		LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
		WHERE a.id=? AND a.deleted_at IS NULL AND (s.id IS NOT NULL OR st.is_starred=1) AND `+notHiddenForUser,
		userID, userID, articleID, userID).Scan(&visible)
	if err != nil {
		return false, err
	}
	return visible > 0, nil
}

// setArticleStateTx upserts one state row inside an existing transaction. The
// state version stays at 1 for the first write and increments on every later
// one, so clients can detect history without an extra round trip.
func (s *Store) setArticleStateTx(tx *sql.Tx, userID, articleID string, isRead, isStarred *bool, now int64) (ArticleState, int64, error) {
	var storedRead, storedStarred, version int
	err := tx.QueryRow(`SELECT is_read,is_starred,version FROM user_article_states WHERE user_id=? AND article_id=?`,
		userID, articleID).Scan(&storedRead, &storedStarred, &version)
	exists := true
	if errors.Is(err, sql.ErrNoRows) {
		exists = false
		version = 1
		storedRead, storedStarred = 0, 0
	} else if err != nil {
		return ArticleState{}, 0, err
	}
	read, starred := storedRead != 0, storedStarred != 0
	if isRead != nil {
		read = *isRead
	}
	if isStarred != nil {
		starred = *isStarred
	}
	readAt := any(nil)
	if read {
		readAt = now
	}
	if exists {
		version++
		if _, err := tx.Exec(`UPDATE user_article_states SET is_read=?,is_starred=?,read_at=?,version=?,updated_at=?
			WHERE user_id=? AND article_id=?`, boolInt(read), boolInt(starred), readAt, version, now, userID, articleID); err != nil {
			return ArticleState{}, 0, err
		}
	} else if _, err := tx.Exec(`INSERT INTO user_article_states(user_id,article_id,is_read,is_starred,read_at,version,updated_at)
		VALUES(?,?,?,?,?,?,?)`, userID, articleID, boolInt(read), boolInt(starred), readAt, version, now); err != nil {
		return ArticleState{}, 0, err
	}
	if err := s.emitWithPayload(tx, userID, "article_state", articleID, "upsert", now, nil); err != nil {
		return ArticleState{}, 0, err
	}
	seq, err := s.lastSeq(tx, userID)
	if err != nil {
		return ArticleState{}, 0, err
	}
	return ArticleState{ArticleID: articleID, IsRead: read, IsStarred: starred, Version: version, Seq: seq, UpdatedAt: fromUnix(now)}, seq, nil
}

func (s *Store) lastSeq(tx *sql.Tx, userID string) (int64, error) {
	var seq int64
	err := tx.QueryRow(`SELECT MAX(seq) FROM sync_changes WHERE user_id=?`, userID).Scan(&seq)
	return seq, err
}

func (s *Store) emitWithPayload(tx *sql.Tx, userID, typ, id, op string, now int64, payload any) error {
	seq, err := s.nextSeq(tx, userID, now)
	if err != nil {
		return err
	}
	var raw any
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	_, err = tx.Exec(`INSERT INTO sync_changes(user_id,seq,entity_type,entity_id,op,payload,changed_at) VALUES(?,?,?,?,?,?,?)`,
		userID, seq, typ, id, op, raw, now)
	return err
}

// ---------------------------------------------------------------------------
// Assets (lazy proxy)
// ---------------------------------------------------------------------------

type Asset struct {
	ID          string `json:"id"`
	URL         string `json:"url"`
	ContentType string `json:"content_type"`
	Bytes       int64  `json:"bytes"`
	Width       *int   `json:"width"`
	Height      *int   `json:"height"`
	ETag        string `json:"etag"`
	Role        string `json:"role"`
}

type AssetRecord struct {
	ID          string
	OriginalURL string
	ContentType string
	StorageKey  string
	Bytes       int64
	ETag        string
}

func (s *Store) ArticleAssets(userID, articleID string) ([]Asset, error) {
	if _, err := s.articleSummaryByID(userID, articleID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT m.id,COALESCE(m.content_type,''),m.bytes,m.sha256,am.role
		FROM article_media am JOIN media_assets m ON m.id=am.asset_id
		WHERE am.article_id=? AND m.deleted_at IS NULL ORDER BY am.position, am.id`, articleID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }() // read-only cursor; close errors cannot change the result
	out := make([]Asset, 0)
	for rows.Next() {
		var a Asset
		if err := rows.Scan(&a.ID, &a.ContentType, &a.Bytes, &a.ETag, &a.Role); err != nil {
			return nil, err
		}
		a.URL = "/api/v1/assets/" + a.ID
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) AssetForServe(userID, id string) (AssetRecord, error) {
	var a AssetRecord
	err := s.db.QueryRow(`SELECT m.id,am.original_url,COALESCE(m.content_type,''),COALESCE(m.storage_key,''),m.bytes,m.sha256
		FROM media_assets m JOIN article_media am ON am.asset_id=m.id
		WHERE m.id=? AND m.deleted_at IS NULL AND EXISTS (
			SELECT 1 FROM articles a
			LEFT JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
			LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
			WHERE a.id=am.article_id AND a.deleted_at IS NULL AND (s.id IS NOT NULL OR st.is_starred=1) AND `+notHiddenForUser+`
		) LIMIT 1`, id, userID, userID, userID).
		Scan(&a.ID, &a.OriginalURL, &a.ContentType, &a.StorageKey, &a.Bytes, &a.ETag)
	if errors.Is(err, sql.ErrNoRows) {
		return AssetRecord{}, ErrNotFound
	}
	return a, err
}

// AssetRecordByID loads a media row regardless of user visibility. Callers
// must already have authorized access; it is used to re-check a cached copy.
func (s *Store) AssetRecordByID(id string) (AssetRecord, error) {
	var a AssetRecord
	err := s.db.QueryRow(`SELECT m.id,am.original_url,COALESCE(m.content_type,''),COALESCE(m.storage_key,''),m.bytes,m.sha256
		FROM media_assets m JOIN article_media am ON am.asset_id=m.id
		WHERE m.id=? AND m.deleted_at IS NULL LIMIT 1`, id).
		Scan(&a.ID, &a.OriginalURL, &a.ContentType, &a.StorageKey, &a.Bytes, &a.ETag)
	if errors.Is(err, sql.ErrNoRows) {
		return AssetRecord{}, ErrNotFound
	}
	return a, err
}

func (s *Store) SaveAssetBytes(id, storageKey, contentType string, bytes int64) error {
	_, err := s.db.Exec(`UPDATE media_assets SET storage_key=?,content_type=?,bytes=?,updated_at=? WHERE id=?`,
		storageKey, contentType, bytes, unix(s.now()), id)
	return err
}
