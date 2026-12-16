package store

import (
	"errors"
	"net/url"
	"testing"
)

func TestCanonicalURLPreservesInvalidAndUnderlyingErrors(t *testing.T) {
	_, err := CanonicalURL("http://example.com/%zz")
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("error = %v, want ErrInvalid", err)
	}
	var parseErr *url.Error
	if !errors.As(err, &parseErr) {
		t.Fatalf("error = %v (%T), want wrapped *url.Error", err, err)
	}
}

func TestDuplicateSubscriptionWrapsExistsAndDatabaseError(t *testing.T) {
	s, u := testStore(t)
	params := CreateSubscriptionParams{URL: "https://example.com/duplicate.xml"}
	if _, err := s.CreateSubscription(u.ID, params); err != nil {
		t.Fatal(err)
	}
	_, err := s.CreateSubscription(u.ID, params)
	if !errors.Is(err, ErrExists) {
		t.Fatalf("error = %v, want ErrExists", err)
	}
	if err == ErrExists {
		t.Fatal("duplicate error is bare ErrExists; expected database cause in chain")
	}
}
