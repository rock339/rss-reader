package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"modernc.org/sqlite"
)

var errRowsInjected = errors.New("injected rows failure")

var faultDriverSequence atomic.Uint64

type rowsFault struct {
	queryPart string
	armed     atomic.Bool
	hits      atomic.Int32
}

type faultSQLiteDriver struct {
	base  *sqlite.Driver
	fault *rowsFault
}

func (d *faultSQLiteDriver) Open(name string) (driver.Conn, error) {
	conn, err := d.base.Open(name)
	if err != nil {
		return nil, err
	}
	return &faultConn{Conn: conn, fault: d.fault}, nil
}

type faultConn struct {
	driver.Conn
	fault *rowsFault
}

func (c *faultConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	queryer, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, errors.New("sqlite connection does not implement QueryerContext")
	}
	rows, err := queryer.QueryContext(ctx, query, args)
	if err != nil {
		return nil, err
	}
	if strings.Contains(query, c.fault.queryPart) && c.fault.armed.CompareAndSwap(true, false) {
		c.fault.hits.Add(1)
		return &faultRows{Rows: rows, err: errRowsInjected}, nil
	}
	return rows, nil
}

func (c *faultConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	execer, ok := c.Conn.(driver.ExecerContext)
	if !ok {
		return nil, errors.New("sqlite connection does not implement ExecerContext")
	}
	return execer.ExecContext(ctx, query, args)
}

func (c *faultConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if beginner, ok := c.Conn.(driver.ConnBeginTx); ok {
		return beginner.BeginTx(ctx, opts)
	}
	return c.Conn.Begin()
}

// faultRows yields one real row, then fails on the following Next call. This
// lets callers accumulate a partial result before their rows.Err check.
type faultRows struct {
	driver.Rows
	err    error
	primed bool
}

func (r *faultRows) Next(dest []driver.Value) error {
	if r.primed {
		_ = r.Rows.Close()
		return r.err
	}
	if err := r.Rows.Next(dest); err != nil {
		return err
	}
	r.primed = true
	return nil
}

func useFaultyRows(t *testing.T, s *Store, queryPart string) *rowsFault {
	t.Helper()
	fault := &rowsFault{queryPart: queryPart}
	fault.armed.Store(true)
	name := fmt.Sprintf("sqlite-rows-fault-%d", faultDriverSequence.Add(1))
	sql.Register(name, &faultSQLiteDriver{base: &sqlite.Driver{}, fault: fault})

	path := s.Path()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate"
	db, err := sql.Open(name, dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	s.db = db
	return fault
}

func TestDeleteFolderRowsErrorRollsBack(t *testing.T) {
	s, u := testStore(t)
	folder, err := s.CreateFolder(u.ID, "Tech", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, rawURL := range []string{"https://example.com/one.xml", "https://example.com/two.xml"} {
		if _, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: rawURL, FolderID: &folder.ID}); err != nil {
			t.Fatal(err)
		}
	}

	fault := useFaultyRows(t, s, "SELECT id FROM subscriptions WHERE user_id=? AND folder_id=?")
	err = s.DeleteFolder(u.ID, folder.ID)
	if !errors.Is(err, errRowsInjected) {
		t.Fatalf("DeleteFolder error = %v, want injected rows error", err)
	}
	if got := fault.hits.Load(); got != 1 {
		t.Fatalf("fault hits = %d, want 1", got)
	}

	var deletedAt sql.NullInt64
	if err := s.db.QueryRow(`SELECT deleted_at FROM folders WHERE id=?`, folder.ID).Scan(&deletedAt); err != nil {
		t.Fatal(err)
	}
	if deletedAt.Valid {
		t.Fatalf("folder was deleted despite cursor failure: deleted_at=%d", deletedAt.Int64)
	}
	var folderID sql.NullString
	if err := s.db.QueryRow(`SELECT folder_id FROM subscriptions WHERE user_id=? AND folder_id=?`, u.ID, folder.ID).Scan(&folderID); err != nil {
		t.Fatal(err)
	}
	if !folderID.Valid || folderID.String != folder.ID {
		t.Fatalf("subscriptions were moved despite cursor failure: folder_id=%v", folderID)
	}
}

func TestClearArticleMediaRowsErrorPreventsMediaWrites(t *testing.T) {
	s, u := testStore(t)
	sub, err := s.CreateSubscription(u.ID, CreateSubscriptionParams{URL: "https://example.com/media.xml"})
	if err != nil {
		t.Fatal(err)
	}
	in := ArticleInput{
		GUID: "media-1", GUIDPolicy: "id", URL: "https://example.com/post",
		Title: "Media", ContentHTML: `<p><img src="/image.png"></p>`, ContentText: "image",
		ContentHash: "hash-1",
	}
	article, err := s.UpsertArticle(sub.SourceID, in)
	if err != nil {
		t.Fatal(err)
	}

	fault := useFaultyRows(t, s, "SELECT asset_id FROM article_media WHERE article_id=?")
	in.ContentHash = "hash-2"
	_, err = s.UpsertArticle(sub.SourceID, in)
	if !errors.Is(err, errRowsInjected) {
		t.Fatalf("UpsertArticle error = %v, want injected rows error", err)
	}
	if got := fault.hits.Load(); got != 1 {
		t.Fatalf("fault hits = %d, want 1", got)
	}

	var hash string
	if err := s.db.QueryRow(`SELECT content_hash FROM articles WHERE id=?`, article.ID).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if hash != "hash-1" {
		t.Fatalf("article hash = %q, want rollback to %q", hash, "hash-1")
	}
	var mediaCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM article_media WHERE article_id=?`, article.ID).Scan(&mediaCount); err != nil {
		t.Fatal(err)
	}
	if mediaCount != 1 {
		t.Fatalf("article_media count = %d, want original row preserved", mediaCount)
	}
}
