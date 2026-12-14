package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"rssreader/internal/server"
	"rssreader/internal/store"
)

func TestFreshRSSImportFoldersFeedsAndState(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>Legacy</title><link>%s</link>
		<item><title>One</title><link>%s/one</link><guid>legacy-g1</guid><description><![CDATA[<p>one</p>]]></description></item>
		</channel></rss>`, siteURL(r), siteURL(r))
	}))
	defer site.Close()

	dir := t.TempDir()
	freshPath := filepath.Join(dir, "freshrss.db")
	fdb, err := sql.Open("sqlite", freshPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE category(id INTEGER PRIMARY KEY,name TEXT)`,
		`CREATE TABLE feed(id INTEGER PRIMARY KEY,url TEXT,name TEXT,category INTEGER)`,
		`CREATE TABLE entry(id INTEGER PRIMARY KEY,guid TEXT,is_read INTEGER,is_favorite INTEGER,id_feed INTEGER)`,
		`INSERT INTO category(id,name) VALUES(1,'Tech')`,
	} {
		if _, err := fdb.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := fdb.Exec(`INSERT INTO feed(id,url,name,category) VALUES(10,?,'Legacy',1)`, site.URL+"/feed.xml"); err != nil {
		t.Fatal(err)
	}
	if _, err := fdb.Exec(`INSERT INTO entry(id,guid,is_read,is_favorite,id_feed) VALUES(1,'legacy-g1',1,1,10)`); err != nil {
		t.Fatal(err)
	}
	_ = fdb.Close() // fixture connection; close error cannot affect assertions

	cfg := server.DefaultConfig()
	cfg.DBPath = filepath.Join(dir, "target.db")
	cfg.DataDir = dir
	cfg.AdminEmail = "migrate@example.com"
	cfg.AdminPassword = "migrate12345"
	cfg.AllowPrivate = true
	app, err := server.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.Close() }() // test server; close errors are not actionable

	st, err := FreshRSS(context.Background(), app, freshPath, true)
	if err != nil {
		t.Fatal(err)
	}
	if st.Folders != 1 || st.Subscriptions != 1 || st.Read != 1 || st.Starred != 1 || st.Unmatched != 0 {
		t.Fatalf("stats: %+v", st)
	}
	u, _ := app.Store().UserByEmail("migrate@example.com")
	page, err := app.Store().ListArticles(store.ArticleFilter{UserID: u.ID, Limit: 10})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("articles: %v %d", err, len(page.Items))
	}
	if !page.Items[0].IsRead || !page.Items[0].IsStarred {
		t.Fatalf("state not migrated: %+v", page.Items[0])
	}
}

func siteURL(r *http.Request) string { return "http://" + r.Host }
