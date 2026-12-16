package migrate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"strings"

	_ "modernc.org/sqlite"

	"rssreader/internal/server"
	"rssreader/internal/store"
)

type Stats struct {
	Folders       int `json:"folders"`
	Subscriptions int `json:"subscriptions"`
	Fetched       int `json:"fetched"`
	Read          int `json:"read"`
	Starred       int `json:"starred"`
	Unmatched     int `json:"unmatched"`
	SkippedStates int `json:"skipped_states"`
}

// FreshRSS imports folders/feeds from a FreshRSS SQLite database. Read/favorite
// state is applied only when -fetch is enabled and the GUID matches exactly
// after the feed is ingested. OPML has no read state; use the API/Web importer
// for folders/feeds only.
// closeQuietly releases a read-only migration cursor. Close errors cannot
// change rows that were already scanned, so they are intentionally ignored.
func closeQuietly(c io.Closer) { _ = c.Close() }

func FreshRSS(ctx context.Context, app *server.Server, path string, fetch bool) (Stats, error) {
	var st Stats
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return st, err
	}
	defer closeQuietly(db)
	u, err := app.Store().UserByEmail(app.AdminEmail())
	if err != nil {
		return st, fmt.Errorf("target user: %w", err)
	}

	cats, err := db.Query(`SELECT id,name FROM category`)
	if err != nil {
		return st, fmt.Errorf("read FreshRSS category: %w", err)
	}
	folderByOld := map[int64]string{}
	for cats.Next() {
		var oldID int64
		var name string
		if err := cats.Scan(&oldID, &name); err != nil {
			closeQuietly(cats)
			return st, err
		}
		name = strings.TrimSpace(html.UnescapeString(name))
		if name == "" {
			continue
		}
		f, err := app.Store().CreateFolder(u.ID, name, st.Folders)
		if err != nil && !errors.Is(err, store.ErrExists) {
			closeQuietly(cats)
			return st, err
		}
		if err == nil {
			folderByOld[oldID] = f.ID
			st.Folders++
		} else {
			existing, err := app.Store().ListFolders(u.ID)
			if err != nil {
				closeQuietly(cats)
				return st, err
			}
			for _, x := range existing {
				if x.Name == name {
					folderByOld[oldID] = x.ID
					break
				}
			}
		}
	}
	if err := cats.Err(); err != nil {
		closeQuietly(cats)
		return st, fmt.Errorf("read FreshRSS categories: %w", err)
	}
	closeQuietly(cats)

	feeds, err := db.Query(`SELECT id,url,name,category FROM feed`)
	if err != nil {
		return st, fmt.Errorf("read FreshRSS feed: %w", err)
	}
	type oldFeed struct {
		id       int64
		url      string
		sourceID string
	}
	var list []oldFeed
	for feeds.Next() {
		var id, category int64
		var url, name string
		if err := feeds.Scan(&id, &url, &name, &category); err != nil {
			closeQuietly(feeds)
			return st, err
		}
		url = html.UnescapeString(strings.TrimSpace(url))
		name = strings.TrimSpace(html.UnescapeString(name))
		if url == "" {
			continue
		}
		var folder *string
		if fid, ok := folderByOld[category]; ok {
			folder = &fid
		}
		sub, err := app.Store().CreateSubscription(u.ID, store.CreateSubscriptionParams{URL: url, FolderID: folder, Title: name})
		if err != nil && !errors.Is(err, store.ErrExists) {
			closeQuietly(feeds)
			return st, fmt.Errorf("subscribe %s: %w", url, err)
		}
		sourceID := ""
		if err == nil {
			sourceID = sub.SourceID
			st.Subscriptions++
		} else {
			all, err := app.Store().ListSubscriptions(u.ID)
			if err != nil {
				closeQuietly(feeds)
				return st, err
			}
			canonical, canonicalErr := store.CanonicalURL(url)
			for _, x := range all {
				xCanonical, xErr := store.CanonicalURL(x.URL)
				if x.URL == url || (canonicalErr == nil && xErr == nil && xCanonical == canonical) {
					sourceID = x.SourceID
					break
				}
			}
		}
		list = append(list, oldFeed{id: id, url: url, sourceID: sourceID})
	}
	if err := feeds.Err(); err != nil {
		closeQuietly(feeds)
		return st, fmt.Errorf("read FreshRSS feeds: %w", err)
	}
	closeQuietly(feeds)

	for _, f := range list {
		if f.sourceID == "" {
			continue
		}
		if !fetch {
			var n int
			_ = db.QueryRow(`SELECT COUNT(*) FROM entry WHERE id_feed=? AND (is_read=1 OR is_favorite=1)`, f.id).Scan(&n)
			st.SkippedStates += n
			continue
		}
		if n, err := app.FetchSource(ctx, f.sourceID); err != nil {
			return st, fmt.Errorf("fetch %s: %w", f.url, err)
		} else {
			st.Fetched += n
		}
		rows, err := db.Query(`SELECT guid,is_read,is_favorite FROM entry WHERE id_feed=?`, f.id)
		if err != nil {
			return st, err
		}
		for rows.Next() {
			var guid string
			var read, fav int
			if err := rows.Scan(&guid, &read, &fav); err != nil {
				closeQuietly(rows)
				return st, err
			}
			guid = html.UnescapeString(strings.TrimSpace(guid))
			if guid == "" || (read == 0 && fav == 0) {
				continue
			}
			articleID, err := app.Store().ArticleIDByGUID(f.sourceID, guid)
			if err != nil {
				st.Unmatched++
				continue
			}
			var r, s *bool
			if read != 0 {
				v := true
				r = &v
			}
			if fav != 0 {
				v := true
				s = &v
			}
			if _, _, err := app.Store().SetArticleState(u.ID, articleID, r, s); err != nil {
				st.Unmatched++
				continue
			}
			if read != 0 {
				st.Read++
			}
			if fav != 0 {
				st.Starred++
			}
		}
		if err := rows.Err(); err != nil {
			closeQuietly(rows)
			return st, fmt.Errorf("read FreshRSS entries for feed %d: %w", f.id, err)
		}
		closeQuietly(rows)
	}
	return st, nil
}

func (st Stats) JSON() string {
	b, _ := json.Marshal(st)
	return string(b)
}
