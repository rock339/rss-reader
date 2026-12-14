package server

import (
	"context"
	"log/slog"
	"time"
)

// Mailer delivers password reset links. The default implementation writes to
// the server log, which keeps single-binary deployments functional without an
// SMTP dependency; production installs should plug in a real sender.
type Mailer interface {
	SendPasswordReset(ctx context.Context, to, token string, expires time.Time) error
}

// LogMailer is the default Mailer. The token is a short-lived credential and
// is logged deliberately so a self-hosted admin can hand it to the user.
type LogMailer struct {
	Logger *slog.Logger
}

func NewLogMailer() *LogMailer {
	return &LogMailer{Logger: slog.Default()}
}

func (m *LogMailer) SendPasswordReset(_ context.Context, to, token string, expires time.Time) error {
	logger := m.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.Info("password reset link issued",
		"to", to,
		"token", token,
		"expires_at", expires.UTC().Format(time.RFC3339),
		"note", "configure a Mailer to deliver this by email")
	return nil
}
