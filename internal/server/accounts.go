package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"rssreader/internal/store"
)

var emailPattern = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

// requireAdmin centralises the admin-only guard used by the console endpoints.
func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) (store.User, bool) {
	u := userFrom(r)
	if u.Role != "admin" {
		writeProblem(w, r, http.StatusForbidden, "forbidden", "admin only", nil)
		return u, false
	}
	return u, true
}

func (s *Server) audit(r *http.Request, actorID, action, targetType, targetID, detail string) {
	if err := s.store.RecordAudit(actorID, action, targetType, targetID, detail, hashIP(clientIP(r))); err != nil {
		slog.Warn("audit", "action", action, "error", err)
	}
}

func validateEmailPassword(email, password string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if !emailPattern.MatchString(normalized) || len(normalized) > 254 {
		return "", fmt.Errorf("%w: a valid email is required", store.ErrInvalid)
	}
	if n := len([]rune(password)); n < 8 || n > 200 {
		return "", fmt.Errorf("%w: password must be 8..200 characters", store.ErrInvalid)
	}
	return normalized, nil
}

func validateNewPassword(password string) error {
	if n := len([]rune(password)); n < 8 || n > 200 {
		return fmt.Errorf("%w: password must be 8..200 characters", store.ErrInvalid)
	}
	return nil
}

func (s *Server) startUserSession(w http.ResponseWriter, r *http.Request, userID string) (time.Time, error) {
	token, _, expires, err := s.store.CreateSession(userID, r.UserAgent(), hashIP(clientIP(r)), s.cfg.SessionTTL)
	if err != nil {
		return time.Time{}, err
	}
	s.setSessionCookie(w, r, token, expires)
	return expires, nil
}

// ---------------------------------------------------------------------------
// First-run setup and self-service registration
// ---------------------------------------------------------------------------

type setupRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	SiteName string `json:"site_name"`
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	var req setupRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	email, err := validateEmailPassword(req.Email, req.Password)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := s.store.CreateInitialAdmin(email, req.Password)
	if errors.Is(err, store.ErrSetupDone) {
		writeProblem(w, r, http.StatusConflict, "setup_already_completed", "this instance is already initialised", nil)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if name := strings.TrimSpace(req.SiteName); name != "" {
		if _, err := s.store.UpdateSettings(&name, nil); err != nil {
			slog.Warn("setup site name", "error", err)
		}
	}
	expires, err := s.startUserSession(w, r, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, u.ID, "setup", "user", u.ID, "initial admin")
	writeJSON(w, http.StatusCreated, map[string]any{"user": u, "expires_at": expires.UTC()})
}

type registerRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.Settings()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !settings.AllowRegistration {
		writeProblem(w, r, http.StatusForbidden, "registration_disabled", "self-service registration is disabled", nil)
		return
	}
	users, err := s.store.CountUsers()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if users == 0 {
		writeProblem(w, r, http.StatusConflict, "setup_required", "complete the setup wizard first", nil)
		return
	}
	var req registerRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	email, err := validateEmailPassword(req.Email, req.Password)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := s.store.CreateUser(email, req.Password, "user")
	if errors.Is(err, store.ErrExists) {
		writeProblem(w, r, http.StatusConflict, "already_exists", "an account with this email already exists", nil)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	expires, err := s.startUserSession(w, r, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, u.ID, "register", "user", u.ID, "")
	writeJSON(w, http.StatusCreated, map[string]any{"user": u, "expires_at": expires.UTC()})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	meta := metaFrom(r)
	if meta.SessionID != "" {
		if err := s.store.RevokeSession(u.ID, meta.SessionID); err != nil && !errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, err)
			return
		}
	}
	if meta.TokenID != "" {
		if err := s.store.RevokeToken(u.ID, meta.TokenID); err != nil && !errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, err)
			return
		}
	}
	s.clearSessionCookie(w)
	s.audit(r, u.ID, "logout", "user", u.ID, "")
	noContent(w)
}

// ---------------------------------------------------------------------------
// Account self-service
// ---------------------------------------------------------------------------

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	items, err := s.store.ListSessions(u.ID, metaFrom(r).SessionID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleRevokeSession(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	sessionID := r.PathValue("session_id")
	if err := s.store.RevokeSession(u.ID, sessionID); err != nil {
		s.fail(w, r, err)
		return
	}
	if sessionID == metaFrom(r).SessionID {
		s.clearSessionCookie(w)
	}
	s.audit(r, u.ID, "session_revoke", "session", sessionID, "")
	noContent(w)
}

func (s *Server) handleRevokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	n, err := s.store.RevokeOtherSessions(u.ID, metaFrom(r).SessionID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, u.ID, "session_revoke_others", "user", u.ID, fmt.Sprintf("revoked=%d", n))
	writeJSON(w, http.StatusOK, map[string]any{"revoked": n})
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListAPITokens(userFrom(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

type passwordChangeRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req passwordChangeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := validateNewPassword(req.NewPassword); err != nil {
		s.fail(w, r, err)
		return
	}
	u := userFrom(r)
	meta := metaFrom(r)
	if err := s.store.ChangePassword(u.ID, req.CurrentPassword, req.NewPassword, meta.SessionID, meta.TokenID); err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, u.ID, "password_change", "user", u.ID, "")
	noContent(w)
}

type meUpdateRequest struct {
	Status   string `json:"status"`
	Password string `json:"password"`
}

func (s *Server) handleUpdateMe(w http.ResponseWriter, r *http.Request) {
	var req meUpdateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Status != "disabled" {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_failed", "status must be 'disabled'", nil)
		return
	}
	u := userFrom(r)
	if err := s.store.VerifyPassword(u.ID, req.Password); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.DisableSelf(u.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, u.ID, "account_disable", "user", u.ID, "")
	s.clearSessionCookie(w)
	noContent(w)
}

type meDeleteRequest struct {
	Password string `json:"password"`
}

func (s *Server) handleDeleteMe(w http.ResponseWriter, r *http.Request) {
	var req meDeleteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	u := userFrom(r)
	if err := s.store.VerifyPassword(u.ID, req.Password); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.DeleteSelf(u.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, u.ID, "account_delete", "user", u.ID, u.Email)
	s.clearSessionCookie(w)
	noContent(w)
}

// ---------------------------------------------------------------------------
// Admin console: users
// ---------------------------------------------------------------------------

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	q := r.URL.Query()
	items, next, err := s.store.ListUsers(
		q.Get("q"),
		q.Get("status"),
		q.Get("cursor"),
		intQuery(r, "limit", 50, 1, 200),
	)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
}

type adminUserCreateRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req adminUserCreateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	email, err := validateEmailPassword(req.Email, req.Password)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	role := strings.TrimSpace(req.Role)
	if role == "" {
		role = "user"
	}
	u, err := s.store.CreateUser(email, req.Password, role)
	if errors.Is(err, store.ErrExists) {
		writeProblem(w, r, http.StatusConflict, "already_exists", "an account with this email already exists", nil)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, actor.ID, "user_create", "user", u.ID, "role="+u.Role)
	writeJSON(w, http.StatusCreated, u)
}

type adminUserUpdateRequest struct {
	Role       *string `json:"role"`
	Status     *string `json:"status"`
	QuotaBytes *int64  `json:"quota_bytes"`
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	target := r.PathValue("user_id")
	var req adminUserUpdateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if target == actor.ID && (req.Role != nil || req.Status != nil) {
		writeProblem(w, r, http.StatusConflict, "self_action_forbidden", "use the account page to change your own role or status", nil)
		return
	}
	u, err := s.store.UpdateUser(target, store.UserUpdate{
		Role:       req.Role,
		Status:     req.Status,
		QuotaBytes: req.QuotaBytes,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	detail := fmt.Sprintf("role=%s status=%s", u.Role, u.Status)
	s.audit(r, actor.ID, "user_update", "user", u.ID, detail)
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	target := r.PathValue("user_id")
	if target == actor.ID {
		writeProblem(w, r, http.StatusConflict, "self_action_forbidden", "use the account page to delete your own account", nil)
		return
	}
	email := ""
	if u, err := s.store.UserByID(target); err == nil {
		email = u.Email
	}
	if err := s.store.DeleteUser(target); err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, actor.ID, "user_delete", "user", target, email)
	noContent(w)
}

// ---------------------------------------------------------------------------
// Password reset (one-time token)
// ---------------------------------------------------------------------------

func (s *Server) resetURL(token string) string {
	path := "/reset?token=" + url.QueryEscape(token)
	if base := strings.TrimRight(s.cfg.BaseURL, "/"); base != "" {
		return base + path
	}
	return path
}

type passwordResetRequest struct {
	Email string `json:"email"`
}

// handleRequestPasswordReset always returns 202 so callers cannot probe which
// addresses exist. A token is only issued for active accounts, and the mailer
// result never changes the response.
func (s *Server) handleRequestPasswordReset(w http.ResponseWriter, r *http.Request) {
	var req passwordResetRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if u, err := s.store.UserByEmail(email); err == nil && u.Status == "active" {
		token, expires, err := s.store.IssuePasswordReset(u.ID, "", store.PasswordResetTTL)
		if err != nil {
			slog.Warn("issue password reset", "error", err)
		} else {
			if err := s.mailer.SendPasswordReset(r.Context(), u.Email, token, expires); err != nil {
				slog.Warn("send password reset mail", "error", err)
			}
			s.audit(r, "", "password_reset_request", "user", u.ID, "")
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "accepted"})
}

type passwordResetComplete struct {
	Token       string `json:"token"`
	NewPassword string `json:"new_password"`
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var req passwordResetComplete
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := validateNewPassword(req.NewPassword); err != nil {
		s.fail(w, r, err)
		return
	}
	userID, err := s.store.ResetPasswordWithToken(req.Token, req.NewPassword)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, userID, "password_reset_complete", "user", userID, "")
	noContent(w)
}

func (s *Server) handleAdminPasswordReset(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	target := r.PathValue("user_id")
	u, err := s.store.UserByID(target)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	token, expires, err := s.store.IssuePasswordReset(target, actor.ID, store.PasswordResetTTL)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.mailer.SendPasswordReset(r.Context(), u.Email, token, expires); err != nil {
		slog.Warn("send admin password reset mail", "error", err)
	}
	s.audit(r, actor.ID, "admin_password_reset", "user", target, "")
	writeJSON(w, http.StatusCreated, map[string]any{
		"user_id":    target,
		"token":      token,
		"expires_at": expires.UTC(),
		"reset_url":  s.resetURL(token),
	})
}

// ---------------------------------------------------------------------------
// Admin console: settings and audit
// ---------------------------------------------------------------------------

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	settings, err := s.store.Settings()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

type settingsUpdateRequest struct {
	SiteName          *string `json:"site_name"`
	AllowRegistration *bool   `json:"allow_registration"`
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req settingsUpdateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	settings, err := s.store.UpdateSettings(req.SiteName, req.AllowRegistration)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, actor.ID, "settings_update", "settings", "", fmt.Sprintf("registration=%v", settings.AllowRegistration))
	writeJSON(w, http.StatusOK, settings)
}

func (s *Server) handleAuditLog(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	items, next, err := s.store.ListAudit(r.URL.Query().Get("cursor"), intQuery(r, "limit", 50, 1, 200))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
}
