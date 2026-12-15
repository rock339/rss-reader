package feed

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The dial guard must reject private addresses even when a caller bypasses the
// pre-flight ValidateURL check. This closes the DNS-rebinding window.
func TestDialGuardRejectsPrivateAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	f := NewFetcher(false)
	if _, err := f.Client.Get(srv.URL); err == nil {
		t.Fatal("dial guard allowed a loopback connection")
	}
}

func TestAllowPrivatePermitsLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	f := NewFetcher(true)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := f.Client.Do(req)
	if err != nil {
		t.Fatalf("allow-private fetch failed: %v", err)
	}
	_ = resp.Body.Close()
}
