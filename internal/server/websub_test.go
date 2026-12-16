package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"rssreader/internal/store"
)

func pubFeed(base, hub, extra string) string {
	return fmt.Sprintf(`<?xml version="1.0"?><rss version="2.0"><channel><title>Push</title><link>%s</link>
	<atom:link xmlns:atom="http://www.w3.org/2005/Atom" rel="hub" href="%s"/>
	<atom:link xmlns:atom="http://www.w3.org/2005/Atom" rel="self" href="%s/feed.xml"/>
	<item><title>One</title><link>%s/one</link><guid>w1</guid><description><![CDATA[<p>one</p>]]></description></item>%s
	</channel></rss>`, base, hub, base, base, extra)
}

func TestWebSubSubscribeVerifyAndPush(t *testing.T) {
	app, ts := testApp(t)
	app.cfg.BaseURL = ts.URL
	var hubCalls int32
	hubCh := make(chan map[string][]string, 4)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		atomic.AddInt32(&hubCalls, 1)
		hubCh <- r.Form
		w.WriteHeader(http.StatusAccepted)
	}))
	defer hub.Close()

	var site *httptest.Server
	site = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(pubFeed(site.URL, hub.URL, "")))
	}))
	defer site.Close()

	sub, err := app.store.CreateSubscription(app.admin.ID, store.CreateSubscriptionParams{URL: site.URL + "/feed.xml"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.fetchSource(context.Background(), sub.SourceID); err != nil {
		t.Fatal(err)
	}
	select {
	case form := <-hubCh:
		mode := ""
		topic := ""
		secret := ""
		if len(form["hub.mode"]) > 0 {
			mode = form["hub.mode"][0]
		}
		if len(form["hub.topic"]) > 0 {
			topic = form["hub.topic"][0]
		}
		if len(form["hub.secret"]) > 0 {
			secret = form["hub.secret"][0]
		}
		if mode != "subscribe" || topic == "" || secret == "" {
			t.Fatalf("bad hub form: %v", form)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("hub subscribe not called")
	}
	w, err := app.store.WebSubByTopic(site.URL + "/feed.xml")
	if err != nil || w.Status != "pending" {
		t.Fatalf("websub row: %+v %v", w, err)
	}

	challenge := "challenge-123"
	verifyURL := ts.URL + "/api/v1/websub/callback?hub.mode=subscribe&hub.topic=" + site.URL + "%2Ffeed.xml&hub.challenge=" + challenge + "&hub.lease_seconds=3600"
	res, err := http.Get(verifyURL)
	if err != nil {
		t.Fatal(err)
	}
	body := new(bytes.Buffer)
	_, _ = body.ReadFrom(res.Body)
	closeBody(t, res.Body)
	if res.StatusCode != 200 || body.String() != challenge {
		t.Fatalf("verify: %d %q", res.StatusCode, body.String())
	}
	w, _ = app.store.WebSubByTopic(site.URL + "/feed.xml")
	if w.Status != "active" {
		t.Fatalf("not active: %+v", w)
	}
	if got, err := app.store.GetSubscription(app.admin.ID, sub.ID); err != nil || got.WebSubStatus != "active" {
		t.Fatalf("subscription websub status: %+v %v", got, err)
	}

	push := pubFeed(site.URL, hub.URL, `<item><title>Two</title><link>`+site.URL+`/two</link><guid>w2</guid><description><![CDATA[<p>two</p>]]></description></item>`)
	secret, err := app.secretBox.Open(w.Secret)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(push))
	sig := hex.EncodeToString(mac.Sum(nil))
	req, _ := http.NewRequest("POST", ts.URL+"/api/v1/websub/callback", strings.NewReader(push))
	req.Header.Set("Content-Type", "application/rss+xml")
	req.Header.Set("X-Hub-Signature", "sha256="+sig)
	req.Header.Set("Link", "<"+site.URL+"/feed.xml>; rel=\"self\"")
	// Force the article transaction to fail. The first delivery must not be
	// recorded as successfully processed.
	if _, err := app.store.DB().Exec(`CREATE TRIGGER fail_w2_insert BEFORE INSERT ON articles
		WHEN NEW.title='Two' BEGIN SELECT RAISE(ABORT, 'forced article failure'); END`); err != nil {
		t.Fatal(err)
	}
	failed, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	closeBody(t, failed.Body)
	if failed.StatusCode != http.StatusInternalServerError {
		t.Fatalf("failed push status %d", failed.StatusCode)
	}
	accepted, err := app.store.HasAcceptedWebSubDelivery(w.ID, sha256HexBytes([]byte(push)))
	if err != nil || accepted {
		t.Fatalf("failed delivery marked accepted: %v %v", accepted, err)
	}
	if _, err := app.store.DB().Exec(`DROP TRIGGER fail_w2_insert`); err != nil {
		t.Fatal(err)
	}
	req, _ = http.NewRequest("POST", ts.URL+"/api/v1/websub/callback", strings.NewReader(push))
	req.Header.Set("Content-Type", "application/rss+xml")
	req.Header.Set("X-Hub-Signature", "sha256="+sig)
	req.Header.Set("Link", "<"+site.URL+"/feed.xml>; rel=\"self\"")
	pres, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	closeBody(t, pres.Body)
	if pres.StatusCode != http.StatusNoContent {
		t.Fatalf("push status %d", pres.StatusCode)
	}
	page, err := app.store.ListArticles(store.ArticleFilter{UserID: app.admin.ID, Limit: 10})
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("articles after push: %v %d", err, len(page.Items))
	}

	// Duplicate delivery is a no-op.
	req, _ = http.NewRequest("POST", ts.URL+"/api/v1/websub/callback", strings.NewReader(push))
	req.Header.Set("Content-Type", "application/rss+xml")
	req.Header.Set("X-Hub-Signature", "sha256="+sig)
	req.Header.Set("Link", "<"+site.URL+"/feed.xml>; rel=\"self\"")
	pres, _ = http.DefaultClient.Do(req)
	closeBody(t, pres.Body)
	page, _ = app.store.ListArticles(store.ArticleFilter{UserID: app.admin.ID, Limit: 10})
	if len(page.Items) != 2 {
		t.Fatalf("duplicate changed articles: %d", len(page.Items))
	}

	// Lease renewal goes back to the hub and becomes pending until verified.
	if _, err := app.store.DB().Exec(`UPDATE websub_subscriptions SET lease_expires_at=0 WHERE topic_hash=(SELECT topic_hash FROM websub_subscriptions LIMIT 1)`); err != nil {
		t.Fatal(err)
	}
	app.renewWebSub(context.Background())
	select {
	case <-hubCh:
	case <-time.After(2 * time.Second):
		t.Fatal("renewal not sent")
	}
}
