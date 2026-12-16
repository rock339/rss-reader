package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"testing"

	"rssreader/internal/store"
)

func TestOPMLImportDuplicateWithWrappedErrExistsIsSkipped(t *testing.T) {
	app, ts := testApp(t)
	tok := token(t, ts)
	u := app.admin
	if u.ID == "" {
		var err error
		u, err = app.store.UserByEmail(app.AdminEmail())
		if err != nil {
			t.Fatal(err)
		}
	}
	const feedURL = "https://example.com/opml-duplicate.xml"
	if _, err := app.store.CreateSubscription(u.ID, store.CreateSubscriptionParams{URL: feedURL}); err != nil {
		t.Fatal(err)
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "duplicate.opml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(`<?xml version="1.0"?><opml version="2.0"><body>` +
		`<outline text="Duplicate" type="rss" xmlUrl="` + feedURL + `"/>` +
		`</body></opml>`)); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/subscriptions/import", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var result opmlImportResult
	if err := json.NewDecoder(res.Body).Decode(&result); err != nil {
		closeBody(t, res.Body)
		t.Fatal(err)
	}
	closeBody(t, res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if result.Skipped != 1 || result.Imported != 0 || len(result.Errors) != 0 {
		t.Fatalf("result = %+v, want one skip and no errors", result)
	}
}
