package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRateLimitReturns429(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DBPath = t.TempDir() + "/rss.db"
	cfg.DataDir = t.TempDir()
	cfg.RateLimitPerMinute = 1
	cfg.RateLimitBurst = 1
	app, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := app.Close(); err != nil {
			t.Errorf("close app: %v", err)
		}
	}()
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	for i := 0; i < 2; i++ {
		res, err := http.Get(ts.URL + "/api/v1/meta")
		if err != nil {
			t.Fatal(err)
		}
		closeBody(t, res.Body)
		if i == 0 && res.StatusCode != 200 {
			t.Fatalf("first request: %d", res.StatusCode)
		}
		if i == 1 {
			if res.StatusCode != http.StatusTooManyRequests || res.Header.Get("Retry-After") == "" {
				t.Fatalf("second request: %d retry=%q", res.StatusCode, res.Header.Get("Retry-After"))
			}
		}
	}
}

func TestLoginFailureAudit(t *testing.T) {
	_, ts := testApp(t)
	bad := map[string]string{"email": "admin@example.com", "password": "wrong-password"}
	res, data := call(t, ts, "POST", "/auth/login", "", bad)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad login: %d %s", res.StatusCode, data)
	}
	tok := token(t, ts)
	res, data = call(t, ts, "GET", "/admin/auth-audit?limit=20", tok, nil)
	if res.StatusCode != 200 {
		t.Fatalf("audit: %d %s", res.StatusCode, data)
	}
	var out struct {
		Items []struct {
			Success bool   `json:"success"`
			Reason  string `json:"reason"`
			Email   string `json:"email"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	foundFail, foundOK := false, false
	for _, x := range out.Items {
		if x.Email == "admin@example.com" && !x.Success && x.Reason == "invalid_credentials" {
			foundFail = true
		}
		if x.Email == "admin@example.com" && x.Success {
			foundOK = true
		}
	}
	if !foundFail || !foundOK {
		t.Fatalf("audit missing entries: fail=%v ok=%v body=%s", foundFail, foundOK, bytes.TrimSpace(data))
	}
}
