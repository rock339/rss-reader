package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestMultiUserIsolation(t *testing.T) {
	app, ts := testApp(t)
	feedSrv, _ := mockFeed(t)
	aTok := token(t, ts)

	res, data := call(t, ts, "POST", "/subscriptions", aTok, map[string]any{"url": feedSrv.URL})
	if res.StatusCode != 201 {
		t.Fatalf("A subscription: %d %s", res.StatusCode, data)
	}
	var aSub struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &aSub)

	var arts struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		res, data = call(t, ts, "GET", "/articles?limit=10", aTok, nil)
		_ = json.Unmarshal(data, &arts)
		if res.StatusCode == 200 && len(arts.Items) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(arts.Items) == 0 {
		t.Fatal("A has no articles")
	}
	var aArticle, aAsset string
	for _, a := range arts.Items {
		res, data = call(t, ts, "GET", "/articles/"+a.ID+"/assets", aTok, nil)
		var al struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		_ = json.Unmarshal(data, &al)
		if res.StatusCode == 200 && len(al.Items) > 0 {
			aArticle, aAsset = a.ID, al.Items[0].ID
			break
		}
	}
	if aArticle == "" || aAsset == "" {
		t.Fatal("A has no article with assets")
	}

	aJob, err := app.store.CreateJob(app.admin.ID, "refresh", map[string]any{"subscription_id": aSub.ID})
	if err != nil {
		t.Fatal(err)
	}

	b, err := app.store.CreateUser("b@example.com", "b12345678", "user")
	if err != nil {
		t.Fatal(err)
	}
	_ = b
	loginBody := `{"email":"b@example.com","password":"b12345678","name":"b"}`
	breq, _ := http.NewRequest("POST", ts.URL+"/api/v1/auth/tokens", bytes.NewReader([]byte(loginBody)))
	breq.Header.Set("Content-Type", "application/json")
	bres, err := ts.Client().Do(breq)
	if err != nil {
		t.Fatal(err)
	}
	var bt struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(bres.Body).Decode(&bt)
	closeBody(t, bres.Body)
	if bt.Token == "" {
		t.Fatal("B token empty")
	}

	checks := []struct {
		method, path string
		body         any
	}{
		{"GET", "/articles/" + aArticle, nil},
		{"PATCH", "/articles/" + aArticle + "/state", map[string]any{"mutation_id": "00000000-0000-7000-8000-000000000099", "is_read": true}},
		{"GET", "/articles/" + aArticle + "/assets", nil},
		{"GET", "/assets/" + aAsset, nil},
		{"GET", "/jobs/" + aJob.ID, nil},
		{"GET", "/subscriptions/" + aSub.ID, nil},
		{"DELETE", "/subscriptions/" + aSub.ID, nil},
	}
	for _, c := range checks {
		res, data := call(t, ts, c.method, c.path, bt.Token, c.body)
		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("B %s %s: got %d want 404 (%s)", c.method, c.path, res.StatusCode, data)
		}
	}
	res, data = call(t, ts, "GET", "/articles?subscription_id="+aSub.ID, bt.Token, nil)
	if res.StatusCode != 200 || bytes.Contains(data, []byte(aArticle)) {
		t.Fatalf("B list leaked A article: %d %s", res.StatusCode, data)
	}

	// A still has access.
	res, data = call(t, ts, "GET", "/assets/"+aAsset, aTok, nil)
	if res.StatusCode != 200 {
		t.Fatalf("A asset: %d %s", res.StatusCode, data)
	}
	res, data = call(t, ts, "GET", "/jobs/"+aJob.ID, aTok, nil)
	if res.StatusCode != 200 {
		t.Fatalf("A job: %d %s", res.StatusCode, data)
	}
}
