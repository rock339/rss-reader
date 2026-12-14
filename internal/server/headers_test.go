package server

import (
	"net/http"
	"testing"
)

func TestSecurityHeaders(t *testing.T) {
	_, ts := testApp(t)
	res, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	closeBody(t, res.Body)
	for _, h := range []string{"Content-Security-Policy", "X-Content-Type-Options", "Referrer-Policy", "X-Frame-Options", "Permissions-Policy", "Cross-Origin-Opener-Policy"} {
		if res.Header.Get(h) == "" {
			t.Fatalf("missing %s", h)
		}
	}
	if res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("nosniff: %q", res.Header.Get("X-Content-Type-Options"))
	}

	req, _ := http.NewRequest("GET", ts.URL+"/api/v1/meta", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	ar, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	closeBody(t, ar.Body)
	if ar.Header.Get("Strict-Transport-Security") == "" {
		t.Fatal("missing HSTS for forwarded https")
	}
	if ar.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("api cache: %q", ar.Header.Get("Cache-Control"))
	}
	if ar.Header.Get("Content-Security-Policy") == "" {
		t.Fatal("missing API CSP")
	}
}
