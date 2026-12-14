package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"rssreader/internal/server"
)

func main() {
	cfg := server.DefaultConfig()
	flag.StringVar(&cfg.Addr, "addr", env("RSS_ADDR", cfg.Addr), "HTTP listen address")
	flag.StringVar(&cfg.DBPath, "db", env("RSS_DB", cfg.DBPath), "SQLite database path")
	flag.StringVar(&cfg.DataDir, "data", env("RSS_DATA_DIR", cfg.DataDir), "data directory (assets)")
	flag.StringVar(&cfg.AdminEmail, "admin-email", env("RSS_ADMIN_EMAIL", cfg.AdminEmail), "initial admin email (optional; empty password uses /setup)")
	flag.StringVar(&cfg.AdminPassword, "admin-password", env("RSS_ADMIN_PASSWORD", cfg.AdminPassword), "initial admin password (empty: first-run setup wizard)")
	allowPrivate := flag.Bool("allow-private", envBool("RSS_ALLOW_PRIVATE", false), "allow private/loopback feed URLs (tests only)")
	changeRetention := flag.Duration("change-retention", envDuration("RSS_CHANGE_RETENTION", cfg.ChangeRetention), "sync change retention window")
	cleanupInterval := flag.Duration("cleanup-interval", envDuration("RSS_CLEANUP_INTERVAL", cfg.CleanupInterval), "maintenance interval")
	baseURL := flag.String("base-url", env("RSS_BASE_URL", cfg.BaseURL), "public base URL for WebSub callbacks (empty disables WebSub)")
	secretKeyFile := flag.String("secret-key-file", env("RSS_SECRET_KEY_FILE", ""), "file containing a 32-byte/base64 secret key")
	flag.Parse()
	cfg.AllowPrivate = *allowPrivate
	cfg.ChangeRetention = *changeRetention
	cfg.CleanupInterval = *cleanupInterval
	cfg.BaseURL = strings.TrimRight(*baseURL, "/")
	key, err := server.LoadSecretKey(os.Getenv("RSS_SECRET_KEY"), *secretKeyFile)
	if err != nil {
		slog.Error("secret key", "error", err)
		os.Exit(1)
	}
	cfg.SecretKey = key

	if cfg.AdminPassword == "" {
		slog.Info("no admin password configured; complete the first-run wizard at /setup")
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		slog.Error("create data dir", "error", err)
		os.Exit(1)
	}
	app, err := server.New(cfg)
	if err != nil {
		slog.Error("start", "error", err)
		os.Exit(1)
	}
	defer func() {
		if err := app.Close(); err != nil {
			slog.Warn("close store", "error", err)
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		if err := app.Run(ctx); err != nil {
			slog.Error("scheduler", "error", err)
		}
	}()

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           app.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		slog.Info("listening", "addr", cfg.Addr, "db", cfg.DBPath)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("listen", "error", err)
			stop()
		}
	}()
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdown)
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}
	return d
}

func envBool(key string, def bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}
