package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"

	"rssreader/internal/migrate"
	"rssreader/internal/server"
)

func main() {
	cfg := server.DefaultConfig()
	flag.StringVar(&cfg.DBPath, "db", cfg.DBPath, "target SQLite database")
	flag.StringVar(&cfg.DataDir, "data", cfg.DataDir, "target data directory")
	flag.StringVar(&cfg.AdminEmail, "email", cfg.AdminEmail, "target user email")
	flag.StringVar(&cfg.AdminPassword, "password", env("RSS_ADMIN_PASSWORD", "migration-only"), "target user password if the user must be created")
	fresh := flag.String("freshrss", "", "path to FreshRSS data/users/<user>/db.sqlite")
	fetch := flag.Bool("fetch", true, "fetch feeds before applying read/star state")
	flag.Parse()
	if *fresh == "" {
		fmt.Fprintln(os.Stderr, "-freshrss is required")
		os.Exit(2)
	}
	app, err := server.New(cfg)
	if err != nil {
		slog.Error("open target", "error", err)
		os.Exit(1)
	}
	defer func() {
		if err := app.Close(); err != nil {
			slog.Warn("close store", "error", err)
		}
	}()
	st, err := migrate.FreshRSS(context.Background(), app, *fresh, *fetch)
	if err != nil {
		slog.Error("migration failed", "error", err)
		os.Exit(1)
	}
	fmt.Println(st.JSON())
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
