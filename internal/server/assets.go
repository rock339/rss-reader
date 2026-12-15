package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"rssreader/internal/store"
)

const maxAssetBytes = 10 << 20

func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	rec, err := s.store.AssetForServe(userFrom(r).ID, r.PathValue("asset_id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	etag := `"` + rec.ETag + `"`
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.Header().Set("ETag", etag)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if rec.StorageKey == "" {
		rec, err = s.materializeAssetOnce(r.Context(), rec)
		if err != nil {
			writeProblem(w, r, http.StatusBadGateway, "asset_fetch_failed", err.Error(), nil)
			return
		}
	}
	path, err := s.safeAssetPath(rec.StorageKey)
	if err != nil {
		writeProblem(w, r, http.StatusNotFound, "not_found", "asset not found", nil)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeProblem(w, r, http.StatusNotFound, "not_found", "asset not found", nil)
		return
	}
	defer func() { _ = f.Close() }() // ServeContent owns the read; a close error cannot change the response
	info, err := f.Stat()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", rec.ContentType)
	w.Header().Set("Content-Disposition", "inline")
	// The asset is only served to authenticated users who can see the article,
	// so shared caches must not reuse it across accounts.
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, rec.ID, info.ModTime().UTC(), f)
}

// materializeAssetOnce serialises downloads per asset so a page with many
// concurrent image requests does not fetch and write the same bytes twice.
func (s *Server) materializeAssetOnce(ctx context.Context, rec store.AssetRecord) (store.AssetRecord, error) {
	v, _ := s.assetMu.LoadOrStore(rec.ID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	if fresh, err := s.store.AssetRecordByID(rec.ID); err == nil && fresh.StorageKey != "" {
		return fresh, nil
	}
	return s.materializeAsset(ctx, rec)
}

func (s *Server) materializeAsset(ctx context.Context, rec store.AssetRecord) (store.AssetRecord, error) {
	if err := s.fetcher.ValidateURL(rec.OriginalURL); err != nil {
		return rec, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rec.OriginalURL, nil)
	if err != nil {
		return rec, err
	}
	req.Header.Set("User-Agent", s.fetcher.UserAgent)
	req.Header.Set("Accept", "image/avif,image/webp,image/png,image/jpeg,image/gif,image/*;q=0.8")
	resp, err := s.fetcher.Client.Do(req)
	if err != nil {
		return rec, err
	}
	defer func() { _ = resp.Body.Close() }() // body is copied to the asset store; close errors are not actionable
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return rec, fmt.Errorf("image HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAssetBytes+1))
	if err != nil {
		return rec, err
	}
	if len(body) > maxAssetBytes {
		return rec, errors.New("image exceeds size limit")
	}
	ct := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	if ct == "" {
		ct = http.DetectContentType(body)
	}
	if !allowedImageType(ct) {
		return rec, fmt.Errorf("unsupported image type %q", ct)
	}
	rel := filepath.Join("assets", rec.ID)
	full, err := s.safeAssetPath(rel)
	if err != nil {
		return rec, err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return rec, err
	}
	tmp := full + ".part"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return rec, err
	}
	if err := os.Rename(tmp, full); err != nil {
		return rec, err
	}
	if err := s.store.SaveAssetBytes(rec.ID, rel, ct, int64(len(body))); err != nil {
		return rec, err
	}
	rec.StorageKey, rec.ContentType, rec.Bytes = rel, ct, int64(len(body))
	return rec, nil
}

func allowedImageType(ct string) bool {
	switch ct {
	case "image/jpeg", "image/png", "image/gif", "image/webp", "image/avif", "image/x-icon", "image/vnd.microsoft.icon":
		return true
	default:
		return false
	}
}

func (s *Server) safeAssetPath(rel string) (string, error) {
	root, err := filepath.Abs(s.cfg.DataDir)
	if err != nil {
		return "", err
	}
	full, err := filepath.Abs(filepath.Join(root, rel))
	if err != nil {
		return "", err
	}
	if full != root && !strings.HasPrefix(full, root+string(os.PathSeparator)) {
		return "", errors.New("path escapes data dir")
	}
	return full, nil
}
