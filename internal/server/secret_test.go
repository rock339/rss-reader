package server

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestSecretBoxRoundTripAndTamper(t *testing.T) {
	box, err := NewSecretBox(bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.Seal("hub-secret")
	if err != nil {
		t.Fatal(err)
	}
	if sealed == "hub-secret" {
		t.Fatal("secret not encrypted")
	}
	plain, err := box.Open(sealed)
	if err != nil || plain != "hub-secret" {
		t.Fatalf("open: %q %v", plain, err)
	}
	bad := []byte(sealed)
	idx := 5 // inside the base64 payload, avoid unused trailing bits
	if bad[idx] == 'A' {
		bad[idx] = 'B'
	} else {
		bad[idx] = 'A'
	}
	if _, err := box.Open(string(bad)); err == nil {
		t.Fatal("tampered secret accepted")
	}
}

func TestLoadSecretKey(t *testing.T) {
	key := bytes.Repeat([]byte{5}, 32)
	if got, err := LoadSecretKey(string(key), ""); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("raw: %v %v", got, err)
	}
	enc := base64.StdEncoding.EncodeToString(key)
	if got, err := LoadSecretKey(enc, ""); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("base64: %v %v", got, err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "key")
	if err := os.WriteFile(path, []byte(enc), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadSecretKey("", path); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("file: %v %v", got, err)
	}
	if _, err := LoadSecretKey("not-a-key", ""); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestWebSubRequiresKey(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DBPath = filepath.Join(t.TempDir(), "rss.db")
	cfg.DataDir = t.TempDir()
	cfg.BaseURL = "https://rss.example.com"
	if _, err := New(cfg); err == nil {
		t.Fatal("WebSub enabled without a key should fail")
	}
	cfg.SecretKey = bytes.Repeat([]byte{1}, 32)
	app, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_ = app.Close()
}
