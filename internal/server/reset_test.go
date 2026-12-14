package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type mailMessage struct {
	to      string
	token   string
	expires time.Time
}

type captureMailer struct {
	mu       sync.Mutex
	messages []mailMessage
	err      error
}

func (m *captureMailer) SendPasswordReset(_ context.Context, to, token string, expires time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.messages = append(m.messages, mailMessage{to: to, token: token, expires: expires})
	return m.err
}

func (m *captureMailer) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.messages)
}

func (m *captureMailer) last() (mailMessage, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.messages) == 0 {
		return mailMessage{}, false
	}
	return m.messages[len(m.messages)-1], true
}

func resetTestApp(t *testing.T) (*Server, *captureMailer, *httptest.Server) {
	t.Helper()
	mailer := &captureMailer{}
	app, ts := newTestApp(t, func(cfg *Config) { cfg.Mailer = mailer })
	return app, mailer, ts
}

func TestAdminResetTokenFlow(t *testing.T) {
	app, mailer, ts := resetTestApp(t)
	adminTok := token(t, ts)

	res, data := call(t, ts, "POST", "/admin/users", adminTok, map[string]string{
		"email": "member@example.com", "password": "member12345", "role": "user",
	})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create member: %d %s", res.StatusCode, data)
	}
	member, err := app.store.UserByEmail("member@example.com")
	if err != nil {
		t.Fatal(err)
	}
	memberTok := loginToken(t, ts, "member@example.com", "member12345")

	res, data = call(t, ts, "POST", "/admin/users/"+member.ID+"/password-reset", memberTok, nil)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("member must not issue reset tokens: %d %s", res.StatusCode, data)
	}

	res, data = call(t, ts, "POST", "/admin/users/"+member.ID+"/password-reset", adminTok, nil)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("admin reset: %d %s", res.StatusCode, data)
	}
	var issued struct {
		UserID    string    `json:"user_id"`
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
		ResetURL  string    `json:"reset_url"`
	}
	if err := json.Unmarshal(data, &issued); err != nil {
		t.Fatal(err)
	}
	if issued.Token == "" || issued.UserID != member.ID || issued.ResetURL == "" {
		t.Fatalf("incomplete reset response: %s", data)
	}
	if !issued.ExpiresAt.After(time.Now()) {
		t.Fatalf("token must expire in the future: %v", issued.ExpiresAt)
	}
	msg, ok := mailer.last()
	if !ok || msg.to != "member@example.com" || msg.token != issued.Token {
		t.Fatalf("mailer did not receive the token: %+v", msg)
	}

	res, data = call(t, ts, "POST", "/auth/password-reset", "", map[string]string{
		"token": issued.Token, "new_password": "short",
	})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("weak new password: %d %s", res.StatusCode, data)
	}

	res, data = call(t, ts, "POST", "/auth/password-reset", "", map[string]string{
		"token": issued.Token, "new_password": "newmember12345",
	})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("reset password: %d %s", res.StatusCode, data)
	}

	// Old credentials and device tokens are dead, the new password works.
	res, _ = call(t, ts, "POST", "/auth/login", "", map[string]string{
		"email": "member@example.com", "password": "member12345",
	})
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old password must fail: %d", res.StatusCode)
	}
	res, _ = call(t, ts, "GET", "/me", memberTok, nil)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("pre-reset device token must be revoked: %d", res.StatusCode)
	}
	loginToken(t, ts, "member@example.com", "newmember12345")

	// Replay protection.
	res, data = call(t, ts, "POST", "/auth/password-reset", "", map[string]string{
		"token": issued.Token, "new_password": "another12345",
	})
	if res.StatusCode != http.StatusConflict || !bytes.Contains(data, []byte("reset_token_used")) {
		t.Fatalf("replay: %d %s", res.StatusCode, data)
	}
}

func TestPasswordResetTokenExpiryAndInvalid(t *testing.T) {
	app, _, ts := resetTestApp(t)
	adminTok := token(t, ts)

	res, data := call(t, ts, "POST", "/admin/users", adminTok, map[string]string{
		"email": "expiring@example.com", "password": "expiring12345", "role": "user",
	})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create user: %d %s", res.StatusCode, data)
	}
	user, err := app.store.UserByEmail("expiring@example.com")
	if err != nil {
		t.Fatal(err)
	}
	res, data = call(t, ts, "POST", "/admin/users/"+user.ID+"/password-reset", adminTok, nil)
	var issued struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(data, &issued)
	if res.StatusCode != http.StatusCreated || issued.Token == "" {
		t.Fatalf("issue token: %d %s", res.StatusCode, data)
	}

	if _, err := app.store.DB().Exec(`UPDATE password_resets SET expires_at=? WHERE user_id=?`,
		time.Now().Add(-time.Minute).Unix(), user.ID); err != nil {
		t.Fatal(err)
	}
	res, data = call(t, ts, "POST", "/auth/password-reset", "", map[string]string{
		"token": issued.Token, "new_password": "expired12345",
	})
	if res.StatusCode != http.StatusGone || !bytes.Contains(data, []byte("reset_token_invalid")) {
		t.Fatalf("expired token: %d %s", res.StatusCode, data)
	}

	res, data = call(t, ts, "POST", "/auth/password-reset", "", map[string]string{
		"token": "not-a-real-token", "new_password": "whatever12345",
	})
	if res.StatusCode != http.StatusGone || !bytes.Contains(data, []byte("reset_token_invalid")) {
		t.Fatalf("unknown token: %d %s", res.StatusCode, data)
	}

	// A newly issued token invalidates the previous unused one.
	_, data = call(t, ts, "POST", "/admin/users/"+user.ID+"/password-reset", adminTok, nil)
	var second struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(data, &second)
	_, data = call(t, ts, "POST", "/admin/users/"+user.ID+"/password-reset", adminTok, nil)
	var third struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(data, &third)
	res, data = call(t, ts, "POST", "/auth/password-reset", "", map[string]string{
		"token": second.Token, "new_password": "second12345",
	})
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("superseded token must not work: %d %s", res.StatusCode, data)
	}
	res, data = call(t, ts, "POST", "/auth/password-reset", "", map[string]string{
		"token": third.Token, "new_password": "third12345",
	})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("newest token should work: %d %s", res.StatusCode, data)
	}
}

func TestPasswordResetRequestDoesNotEnumerate(t *testing.T) {
	app, mailer, ts := resetTestApp(t)
	adminTok := token(t, ts)

	res, data := call(t, ts, "POST", "/admin/users", adminTok, map[string]string{
		"email": "known@example.com", "password": "known12345", "role": "user",
	})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create user: %d %s", res.StatusCode, data)
	}

	resExist, bodyExist := call(t, ts, "POST", "/auth/password-reset/request", "", map[string]string{
		"email": "known@example.com",
	})
	resMissing, bodyMissing := call(t, ts, "POST", "/auth/password-reset/request", "", map[string]string{
		"email": "missing@example.com",
	})
	if resExist.StatusCode != http.StatusAccepted || resMissing.StatusCode != http.StatusAccepted {
		t.Fatalf("request status: known=%d missing=%d", resExist.StatusCode, resMissing.StatusCode)
	}
	if !bytes.Equal(bodyExist, bodyMissing) {
		t.Fatalf("responses must be identical: %s vs %s", bodyExist, bodyMissing)
	}
	if mailer.count() != 1 {
		t.Fatalf("only the existing account should receive mail, got %d", mailer.count())
	}
	msg, _ := mailer.last()
	if msg.to != "known@example.com" {
		t.Fatalf("mail target: %+v", msg)
	}

	// The mailed token works end-to-end.
	res, data = call(t, ts, "POST", "/auth/password-reset", "", map[string]string{
		"token": msg.token, "new_password": "known-new-12345",
	})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("reset with mailed token: %d %s", res.StatusCode, data)
	}
	loginToken(t, ts, "known@example.com", "known-new-12345")

	// Mailer failures must not leak through the response.
	mailer.err = context.Canceled
	res, data = call(t, ts, "POST", "/auth/password-reset/request", "", map[string]string{
		"email": "known@example.com",
	})
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("mailer failure must stay 202: %d %s", res.StatusCode, data)
	}

	// Disabled accounts neither receive mail nor reveal their state.
	user, err := app.store.UserByEmail("known@example.com")
	if err != nil {
		t.Fatal(err)
	}
	res, data = call(t, ts, "PATCH", "/admin/users/"+user.ID, adminTok, map[string]string{"status": "disabled"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("disable user: %d %s", res.StatusCode, data)
	}
	before := mailer.count()
	res, data = call(t, ts, "POST", "/auth/password-reset/request", "", map[string]string{
		"email": "known@example.com",
	})
	if res.StatusCode != http.StatusAccepted || mailer.count() != before {
		t.Fatalf("disabled request: %d mails=%d %s", res.StatusCode, mailer.count(), data)
	}

	// Admin can still issue a recovery token for a disabled account.
	res, data = call(t, ts, "POST", "/admin/users/"+user.ID+"/password-reset", adminTok, nil)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("admin reset for disabled user: %d %s", res.StatusCode, data)
	}

	// Admin audit trail records the reset lifecycle.
	res, data = call(t, ts, "GET", "/admin/audit-log?limit=50", adminTok, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("audit: %d %s", res.StatusCode, data)
	}
	for _, action := range []string{"password_reset_request", "password_reset_complete", "admin_password_reset"} {
		if !bytes.Contains(data, []byte(action)) {
			t.Fatalf("audit missing %s: %s", action, data)
		}
	}
}
