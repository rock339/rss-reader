package store

import (
	"database/sql"
	"strings"
)

func (s *Store) updateFTS(tx *sql.Tx, articleID, title, body string) error {
	if _, err := tx.Exec(`DELETE FROM article_fts WHERE article_id=?`, articleID); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO article_fts(article_id,title,body) VALUES(?,?,?)`, articleID, title, body)
	return err
}

// ftsPhrase quotes user input so FTS5 operators in a query cannot change the
// search semantics or cause a SQL logic error.
func ftsPhrase(q string) string {
	q = strings.TrimSpace(q)
	return `"` + strings.ReplaceAll(q, `"`, `""`) + `"`
}
