package store

import (
	"testing"
	"time"
)

func TestCleanupRemovesExpiredCredentialsAndOldAudit(t *testing.T) {
	s, admin := testStore(t)

	// Expired session and device token.
	if _, _, _, err := s.CreateSession(admin.ID, "test-agent", "ip-hash", -time.Hour); err != nil {
		t.Fatal(err)
	}
	_, expiredID, _, err := s.CreateAPIToken(admin.ID, "expired", "read write", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`UPDATE api_tokens SET expires_at=? WHERE id=?`, time.Now().Add(-time.Hour).Unix(), expiredID); err != nil {
		t.Fatal(err)
	}
	_, revokedID, _, err := s.CreateAPIToken(admin.ID, "revoked", "read", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeToken(admin.ID, revokedID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`UPDATE api_tokens SET revoked_at=? WHERE id=?`, time.Now().Add(-8*24*time.Hour).Unix(), revokedID); err != nil {
		t.Fatal(err)
	}
	// Live ones must survive.
	liveToken, liveID, _, err := s.CreateAPIToken(admin.ID, "live", "read", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_ = liveToken

	if err := s.RecordAudit(admin.ID, "user_create", "user", "target", "", "ip"); err != nil {
		t.Fatal(err)
	}
	// Age the audit row beyond the 180-day window.
	if _, err := s.DB().Exec(`UPDATE audit_log SET created_at=?`, time.Now().Add(-200*24*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	// Age an auth_audit row beyond 90 days.
	if err := s.RecordAuthAttempt("old@example.com", "", "ip", false, "invalid_credentials"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`UPDATE auth_audit SET created_at=?`, time.Now().Add(-100*24*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}

	if _, err := s.CleanupChanges(30 * 24 * time.Hour); err != nil {
		t.Fatal(err)
	}

	sessions, err := s.ListSessions(admin.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 0 {
		t.Fatalf("expired session not cleaned: %+v", sessions)
	}
	tokens, err := s.ListAPITokens(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 || tokens[0].ID != liveID {
		t.Fatalf("expected only the live token, got %+v", tokens)
	}
	audit, _, err := s.ListAudit("", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(audit) != 0 {
		t.Fatalf("old audit rows not cleaned: %+v", audit)
	}
	authAudit, err := s.ListAuthAudit(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(authAudit) != 0 {
		t.Fatalf("old login audit rows not cleaned: %+v", authAudit)
	}
}

func TestLastAdminProtection(t *testing.T) {
	s, admin := testStore(t)

	if err := s.DeleteUser(admin.ID); err != ErrLastAdmin {
		t.Fatalf("delete last admin: %v", err)
	}
	role := "user"
	if _, err := s.UpdateUser(admin.ID, UserUpdate{Role: &role}); err != ErrLastAdmin {
		t.Fatalf("demote last admin: %v", err)
	}
	if err := s.DisableSelf(admin.ID); err != ErrLastAdmin {
		t.Fatalf("disable last admin: %v", err)
	}

	// A second admin makes demotion of the first legal.
	second, err := s.CreateUser("second@example.com", "second12345", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateUser(admin.ID, UserUpdate{Role: &role}); err != nil {
		t.Fatalf("demote with a second admin: %v", err)
	}
	if _, err := s.UpdateUser(second.ID, UserUpdate{Role: &role}); err != ErrLastAdmin {
		t.Fatalf("second demotion should now be protected: %v", err)
	}
}

func TestUserStatusChangeRevokesCredentials(t *testing.T) {
	s, _ := testStore(t)
	member, err := s.CreateUser("member@example.com", "member12345", "user")
	if err != nil {
		t.Fatal(err)
	}
	sessionToken, _, _, err := s.CreateSession(member.ID, "agent", "ip", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.CreateAPIToken(member.ID, "device", "read", time.Hour); err != nil {
		t.Fatal(err)
	}
	disabled := "disabled"
	if _, err := s.UpdateUser(member.ID, UserUpdate{Status: &disabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UserBySessionToken(sessionToken); err != ErrNotFound {
		t.Fatalf("revoked session token must be rejected, got %v", err)
	}
	sessions, err := s.ListSessions(member.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 0 {
		t.Fatalf("disable must revoke sessions: %+v", sessions)
	}
	tokens, err := s.ListAPITokens(member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 0 {
		t.Fatalf("disable must revoke tokens: %+v", tokens)
	}
}
