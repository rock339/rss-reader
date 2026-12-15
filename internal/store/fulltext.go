package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// SetFulltext replaces the feed excerpt with readability content. The original
// body stays untouched until the caller has a successful extraction, so a
// failed job naturally falls back to the feed body.
func (s *Store) SetFulltext(userID, articleID, title, html, text string) (Article, error) {
	text = strings.TrimSpace(text)
	if text == "" || strings.TrimSpace(html) == "" {
		return Article{}, fmt.Errorf("%w: empty fulltext", ErrInvalid)
	}
	now := unix(s.now())
	tx, err := s.db.Begin()
	if err != nil {
		return Article{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var sourceID, guidHash, pageURL, currentTitle string
	err = tx.QueryRow(`SELECT a.source_id,a.guid_hash,a.canonical_url,a.title FROM articles a
		LEFT JOIN subscriptions s ON s.source_id=a.source_id AND s.user_id=? AND s.deleted_at IS NULL
		LEFT JOIN user_article_states st ON st.user_id=? AND st.article_id=a.id
		WHERE a.id=? AND a.deleted_at IS NULL AND (s.id IS NOT NULL OR st.is_starred=1) AND `+notHiddenForUser,
		userID, userID, articleID, userID).Scan(&sourceID, &guidHash, &pageURL, &currentTitle)
	if errors.Is(err, sql.ErrNoRows) {
		return Article{}, ErrNotFound
	}
	if err != nil {
		return Article{}, err
	}
	bodyHTML, err := s.rewriteImages(tx, articleID, html, pageURL, nil, now)
	if err != nil {
		return Article{}, err
	}
	if title == "" {
		title = currentTitle
	}
	summary := text
	if r := []rune(summary); len(r) > 240 {
		summary = string(r[:240])
	}
	images := strings.Count(bodyHTML, "<img")
	if _, err := tx.Exec(`INSERT INTO article_bodies(article_id,html,text,summary,source,extractor,extractor_version,word_count,image_count,updated_at)
		VALUES(?,?,?,?, 'fulltext','readability',1,?,?,?)
		ON CONFLICT(article_id) DO UPDATE SET html=excluded.html,text=excluded.text,summary=excluded.summary,
			source='fulltext',extractor='readability',extractor_version=1,word_count=excluded.word_count,
			image_count=excluded.image_count,updated_at=excluded.updated_at`,
		articleID, bodyHTML, text, summary, len(strings.Fields(text)), images, now); err != nil {
		return Article{}, err
	}
	if _, err := tx.Exec(`UPDATE articles SET content_version=content_version+1,title=CASE WHEN ?<>'' THEN ? ELSE title END,updated_at=? WHERE id=?`,
		title, title, now, articleID); err != nil {
		return Article{}, err
	}
	if err := s.updateFTS(tx, articleID, title, text); err != nil {
		return Article{}, err
	}
	rows, err := tx.Query(`SELECT s.user_id FROM subscriptions s WHERE s.source_id=? AND s.deleted_at IS NULL AND s.paused=0
		AND NOT EXISTS (SELECT 1 FROM hidden_articles h WHERE h.user_id=s.user_id AND h.source_id=? AND h.guid_hash=?)`, sourceID, sourceID, guidHash)
	if err != nil {
		return Article{}, err
	}
	var users []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			_ = rows.Close() // the scan error is the failure we report
			return Article{}, err
		}
		users = append(users, u)
	}
	_ = rows.Close() // read-only cursor; close errors cannot change the result
	for _, u := range users {
		if err := s.emit(tx, u, "article", articleID, "upsert", now); err != nil {
			return Article{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Article{}, err
	}
	return s.GetArticle(userID, articleID)
}
