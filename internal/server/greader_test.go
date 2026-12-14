package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"rssreader/internal/store"
)

func TestGReaderMinimalSubset(t *testing.T) {
	app, ts := testApp(t)
	seedAPIArticles(t, app, 2)
	if err := app.store.RefreshSubscriptionStats(app.admin.ID); err != nil {
		t.Fatal(err)
	}

	form := url.Values{"Email": {"admin@example.com"}, "Passwd": {"admin12345"}}
	res, err := http.PostForm(ts.URL+"/accounts/ClientLogin", form)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(res.Body)
	closeBody(t, res.Body)
	if res.StatusCode != 200 {
		t.Fatalf("ClientLogin: %d %s", res.StatusCode, data)
	}
	var auth string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "Auth=") {
			auth = strings.TrimPrefix(line, "Auth=")
		}
	}
	if auth == "" {
		t.Fatalf("no Auth in %q", data)
	}
	header := "GoogleLogin auth=" + auth

	req, _ := http.NewRequest("GET", ts.URL+"/reader/api/0/token", nil)
	req.Header.Set("Authorization", header)
	tres, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	tbody, _ := io.ReadAll(tres.Body)
	closeBody(t, tres.Body)
	if tres.StatusCode != 200 || strings.TrimSpace(string(tbody)) != auth {
		t.Fatalf("token: %d %q", tres.StatusCode, tbody)
	}

	req, _ = http.NewRequest("GET", ts.URL+"/reader/api/0/subscription/list?output=json", nil)
	req.Header.Set("Authorization", header)
	sres, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	sbody, _ := io.ReadAll(sres.Body)
	closeBody(t, sres.Body)
	var list struct {
		Subscriptions []struct{ ID, Title string } `json:"subscriptions"`
	}
	if err := json.Unmarshal(sbody, &list); err != nil {
		t.Fatal(err)
	}
	if sres.StatusCode != 200 || len(list.Subscriptions) != 1 || !strings.HasPrefix(list.Subscriptions[0].ID, "feed/") {
		t.Fatalf("subscriptions: %d %s", sres.StatusCode, sbody)
	}

	req, _ = http.NewRequest("GET", ts.URL+"/reader/api/0/unread-count?output=json", nil)
	req.Header.Set("Authorization", header)
	ures, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	ubody, _ := io.ReadAll(ures.Body)
	closeBody(t, ures.Body)
	var unread struct {
		UnreadCounts []struct {
			ID    string `json:"id"`
			Count int    `json:"count"`
		} `json:"unreadcounts"`
	}
	if err := json.Unmarshal(ubody, &unread); err != nil {
		t.Fatal(err)
	}
	if ures.StatusCode != 200 || len(unread.UnreadCounts) < 2 {
		t.Fatalf("unread: %d %s", ures.StatusCode, ubody)
	}

	articles, _ := app.store.ListArticles(store.ArticleFilter{UserID: app.admin.ID, Limit: 10})
	articleID := articles.Items[0].ID
	edit := url.Values{
		"T": {auth},
		"i": {articleID},
		"a": {"user/-/state/com.google/read"},
	}
	eres, err := http.PostForm(ts.URL+"/reader/api/0/edit-tag", edit)
	if err != nil {
		t.Fatal(err)
	}
	ebody, _ := io.ReadAll(eres.Body)
	closeBody(t, eres.Body)
	if eres.StatusCode != 200 || strings.TrimSpace(string(ebody)) != "OK" {
		t.Fatalf("edit-tag: %d %q", eres.StatusCode, ebody)
	}
	got, err := app.store.GetArticle(app.admin.ID, articleID)
	if err != nil || !got.IsRead {
		t.Fatalf("article not read: %+v %v", got, err)
	}
}
