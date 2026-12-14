package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
)

// freshApp starts an instance with no bootstrap admin so the setup wizard path
// is exercised exactly like a first production start.
func freshApp(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	return newTestApp(t, func(cfg *Config) { cfg.AdminPassword = "" })
}

func doJSON(t *testing.T, client *http.Client, ts *httptest.Server, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, ts.URL+"/api/v1"+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(res.Body)
	closeBody(t, res.Body)
	return res, data
}

// cookieLogin returns a cookie-jar client signed in with a session (not a
// device token), which is what the Web console uses.
func cookieLogin(t *testing.T, ts *httptest.Server, email, password string) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	res, data := doJSON(t, client, ts, "POST", "/auth/login", map[string]string{
		"email": email, "password": password,
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("login %s: %d %s", email, res.StatusCode, data)
	}
	return client
}

func setupAdmin(t *testing.T, ts *httptest.Server) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	res, data := doJSON(t, client, ts, "POST", "/setup", map[string]string{
		"email": "owner@example.com", "password": "owner12345", "site_name": "My Reader",
	})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("setup: %d %s", res.StatusCode, data)
	}
	return client
}

func TestSetupWizardFlow(t *testing.T) {
	_, ts := freshApp(t)

	res, data := call(t, ts, "GET", "/meta", "", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("meta: %d %s", res.StatusCode, data)
	}
	var meta struct {
		NeedsSetup bool   `json:"needs_setup"`
		SiteName   string `json:"site_name"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	if !meta.NeedsSetup {
		t.Fatal("fresh instance must report needs_setup")
	}

	res, data = doJSON(t, http.DefaultClient, ts, "POST", "/setup", map[string]string{
		"email": "owner@example.com", "password": "short",
	})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("weak password: %d %s", res.StatusCode, data)
	}

	client := setupAdmin(t, ts)

	_, data = call(t, ts, "GET", "/meta", "", nil)
	_ = json.Unmarshal(data, &meta)
	if meta.NeedsSetup || meta.SiteName != "My Reader" {
		t.Fatalf("meta after setup: needs_setup=%v site=%q", meta.NeedsSetup, meta.SiteName)
	}

	res, data = doJSON(t, http.DefaultClient, ts, "POST", "/setup", map[string]string{
		"email": "second@example.com", "password": "second12345",
	})
	if res.StatusCode != http.StatusConflict || !bytes.Contains(data, []byte("setup_already_completed")) {
		t.Fatalf("second setup: %d %s", res.StatusCode, data)
	}

	// The setup cookie is an authenticated session.
	res, data = doJSON(t, client, ts, "GET", "/me", nil)
	if res.StatusCode != http.StatusOK || !bytes.Contains(data, []byte("owner@example.com")) {
		t.Fatalf("session after setup: %d %s", res.StatusCode, data)
	}

	// The implicitly configured default admin must not exist any more.
	res, data = call(t, ts, "POST", "/auth/tokens", "", map[string]string{
		"email": "admin@example.com", "password": "admin12345", "name": "legacy",
	})
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("legacy default admin must be gone: %d %s", res.StatusCode, data)
	}
}

func TestRegistrationGatedBySettings(t *testing.T) {
	_, ts := freshApp(t)
	admin := setupAdmin(t, ts)

	res, data := doJSON(t, http.DefaultClient, ts, "POST", "/auth/register", map[string]string{
		"email": "user@example.com", "password": "user12345",
	})
	if res.StatusCode != http.StatusForbidden || !bytes.Contains(data, []byte("registration_disabled")) {
		t.Fatalf("registration should be closed by default: %d %s", res.StatusCode, data)
	}

	res, data = doJSON(t, admin, ts, "PATCH", "/admin/settings", map[string]any{"allow_registration": true})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("enable registration: %d %s", res.StatusCode, data)
	}

	res, data = doJSON(t, http.DefaultClient, ts, "POST", "/auth/register", map[string]string{
		"email": "short@example.com", "password": "short",
	})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("weak registration password: %d %s", res.StatusCode, data)
	}

	res, data = doJSON(t, http.DefaultClient, ts, "POST", "/auth/register", map[string]string{
		"email": "user@example.com", "password": "user12345",
	})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("register: %d %s", res.StatusCode, data)
	}
	res, data = doJSON(t, http.DefaultClient, ts, "POST", "/auth/register", map[string]string{
		"email": "user@example.com", "password": "user12345",
	})
	if res.StatusCode != http.StatusConflict || !bytes.Contains(data, []byte("already_exists")) {
		t.Fatalf("duplicate register: %d %s", res.StatusCode, data)
	}

	userClient := cookieLogin(t, ts, "user@example.com", "user12345")
	res, data = doJSON(t, userClient, ts, "GET", "/me", nil)
	var me struct {
		Role string `json:"role"`
	}
	_ = json.Unmarshal(data, &me)
	if res.StatusCode != http.StatusOK || me.Role != "user" {
		t.Fatalf("registered user: %d %s", res.StatusCode, data)
	}
	res, data = doJSON(t, userClient, ts, "GET", "/admin/users", nil)
	if res.StatusCode != http.StatusForbidden || !bytes.Contains(data, []byte("forbidden")) {
		t.Fatalf("member must not read admin users: %d %s", res.StatusCode, data)
	}
	res, data = doJSON(t, userClient, ts, "PATCH", "/admin/settings", map[string]any{"allow_registration": false})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("member must not change settings: %d %s", res.StatusCode, data)
	}

	res, data = doJSON(t, admin, ts, "PATCH", "/admin/settings", map[string]any{"allow_registration": false})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("disable registration: %d %s", res.StatusCode, data)
	}
	res, data = doJSON(t, http.DefaultClient, ts, "POST", "/auth/register", map[string]string{
		"email": "another@example.com", "password": "another12345",
	})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("registration should be closed again: %d %s", res.StatusCode, data)
	}
}

func TestPasswordChangeRevokesOtherSessionsAndTokens(t *testing.T) {
	_, ts := testApp(t)

	primary := cookieLogin(t, ts, "admin@example.com", "admin12345")
	secondary := cookieLogin(t, ts, "admin@example.com", "admin12345")

	res, data := doJSON(t, primary, ts, "GET", "/me/sessions", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("sessions: %d %s", res.StatusCode, data)
	}
	var sessionList struct {
		Items []struct {
			ID      string `json:"id"`
			Current bool   `json:"current"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &sessionList); err != nil {
		t.Fatal(err)
	}
	if len(sessionList.Items) != 2 {
		t.Fatalf("expected 2 sessions, got %d (%s)", len(sessionList.Items), data)
	}
	current := 0
	for _, item := range sessionList.Items {
		if item.Current {
			current++
		}
	}
	if current != 1 {
		t.Fatalf("exactly one session must be marked current: %s", data)
	}

	// A device token created before the password change must be revoked too.
	tok := token(t, ts)

	res, data = doJSON(t, primary, ts, "POST", "/me/password", map[string]string{
		"current_password": "wrong-password", "new_password": "newadmin12345",
	})
	if res.StatusCode != http.StatusForbidden || !bytes.Contains(data, []byte("invalid_password")) {
		t.Fatalf("wrong current password: %d %s", res.StatusCode, data)
	}

	res, data = doJSON(t, primary, ts, "POST", "/me/password", map[string]string{
		"current_password": "admin12345", "new_password": "newadmin12345",
	})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("change password: %d %s", res.StatusCode, data)
	}

	// The current session survives, the other one and the device token do not.
	res, _ = doJSON(t, primary, ts, "GET", "/me", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("current session should survive: %d", res.StatusCode)
	}
	res, _ = doJSON(t, secondary, ts, "GET", "/me", nil)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("other session should be revoked: %d", res.StatusCode)
	}
	res, _ = call(t, ts, "GET", "/me", tok, nil)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("device token should be revoked: %d", res.StatusCode)
	}

	res, data = call(t, ts, "POST", "/auth/login", "", map[string]string{
		"email": "admin@example.com", "password": "admin12345",
	})
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old password must fail: %d %s", res.StatusCode, data)
	}
	cookieLogin(t, ts, "admin@example.com", "newadmin12345")
}

func TestSessionRevokeEndpoints(t *testing.T) {
	_, ts := testApp(t)
	primary := cookieLogin(t, ts, "admin@example.com", "admin12345")
	secondary := cookieLogin(t, ts, "admin@example.com", "admin12345")

	res, data := doJSON(t, primary, ts, "GET", "/me/sessions", nil)
	var list struct {
		Items []struct {
			ID      string `json:"id"`
			Current bool   `json:"current"`
		} `json:"items"`
	}
	_ = json.Unmarshal(data, &list)
	var otherID string
	for _, item := range list.Items {
		if !item.Current {
			otherID = item.ID
		}
	}
	if res.StatusCode != http.StatusOK || otherID == "" {
		t.Fatalf("sessions: %d %s", res.StatusCode, data)
	}

	res, data = doJSON(t, primary, ts, "DELETE", "/me/sessions/"+otherID, nil)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke session: %d %s", res.StatusCode, data)
	}
	res, _ = doJSON(t, secondary, ts, "GET", "/me", nil)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked session still works: %d", res.StatusCode)
	}

	res, data = doJSON(t, primary, ts, "DELETE", "/me/sessions", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("revoke others: %d %s", res.StatusCode, data)
	}
	var revoked struct {
		Revoked int `json:"revoked"`
	}
	_ = json.Unmarshal(data, &revoked)
	if revoked.Revoked != 0 {
		t.Fatalf("no other sessions should remain, got %d", revoked.Revoked)
	}
}

func TestSelfDisableAndDelete(t *testing.T) {
	app, ts := testApp(t)
	adminTok := token(t, ts)

	// Create a normal member through the admin API.
	res, data := call(t, ts, "POST", "/admin/users", adminTok, map[string]string{
		"email": "member@example.com", "password": "member12345", "role": "user",
	})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create member: %d %s", res.StatusCode, data)
	}
	memberTok := loginToken(t, ts, "member@example.com", "member12345")

	res, data = call(t, ts, "PATCH", "/me", memberTok, map[string]string{
		"status": "disabled", "password": "wrong-password",
	})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("disable with wrong password: %d %s", res.StatusCode, data)
	}
	res, data = call(t, ts, "PATCH", "/me", memberTok, map[string]string{
		"status": "disabled", "password": "member12345",
	})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("disable self: %d %s", res.StatusCode, data)
	}
	res, _ = call(t, ts, "GET", "/me", memberTok, nil)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("disabled token still works: %d", res.StatusCode)
	}
	body, _ := json.Marshal(map[string]string{"email": "member@example.com", "password": "member12345", "name": "x"})
	res, err := http.Post(ts.URL+"/api/v1/auth/tokens", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	closeBody(t, res.Body)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("disabled user login: %d", res.StatusCode)
	}

	// Admin re-enables the member, who then deletes the account.
	member, err := app.store.UserByEmail("member@example.com")
	if err != nil {
		t.Fatal(err)
	}
	res, data = call(t, ts, "PATCH", "/admin/users/"+member.ID, adminTok, map[string]string{"status": "active"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("re-enable member: %d %s", res.StatusCode, data)
	}
	memberTok = loginToken(t, ts, "member@example.com", "member12345")
	res, data = call(t, ts, "DELETE", "/me", memberTok, map[string]string{"password": "member12345"})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("delete self: %d %s", res.StatusCode, data)
	}
	res, _ = call(t, ts, "GET", "/me", memberTok, nil)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("deleted token still works: %d", res.StatusCode)
	}

	// The final active admin cannot disable or delete itself.
	res, data = call(t, ts, "PATCH", "/me", adminTok, map[string]string{
		"status": "disabled", "password": "admin12345",
	})
	if res.StatusCode != http.StatusConflict || !bytes.Contains(data, []byte("last_admin_protected")) {
		t.Fatalf("last admin disable: %d %s", res.StatusCode, data)
	}
	res, data = call(t, ts, "DELETE", "/me", adminTok, map[string]string{"password": "admin12345"})
	if res.StatusCode != http.StatusConflict || !bytes.Contains(data, []byte("last_admin_protected")) {
		t.Fatalf("last admin delete: %d %s", res.StatusCode, data)
	}
}

func TestAdminUserManagementAndPagination(t *testing.T) {
	_, ts := testApp(t)
	adminTok := token(t, ts)

	seed := []string{"u1@example.com", "u2@example.com", "u3@example.com", "u4@example.com", "u5@example.com"}
	for _, email := range seed {
		res, data := call(t, ts, "POST", "/admin/users", adminTok, map[string]string{
			"email": email, "password": "password12345", "role": "user",
		})
		if res.StatusCode != http.StatusCreated {
			t.Fatalf("create %s: %d %s", email, res.StatusCode, data)
		}
	}

	seen := map[string]bool{}
	cursor := ""
	pages := 0
	for {
		path := "/admin/users?limit=2"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		res, data := call(t, ts, "GET", path, adminTok, nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("list users: %d %s", res.StatusCode, data)
		}
		var page struct {
			Items []struct {
				ID    string `json:"id"`
				Email string `json:"email"`
			} `json:"items"`
			NextCursor string `json:"next_cursor"`
		}
		if err := json.Unmarshal(data, &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Items) > 2 {
			t.Fatalf("page size exceeded: %d", len(page.Items))
		}
		for _, item := range page.Items {
			if seen[item.ID] {
				t.Fatalf("duplicate user %s across pages", item.ID)
			}
			seen[item.ID] = true
		}
		pages++
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if len(seen) != len(seed)+1 {
		t.Fatalf("expected %d users, saw %d after %d pages", len(seed)+1, len(seen), pages)
	}
	if pages < 3 {
		t.Fatalf("expected pagination, got %d pages", pages)
	}

	// Search and status filters.
	res, data := call(t, ts, "GET", "/admin/users?q=u3", adminTok, nil)
	if res.StatusCode != http.StatusOK || !bytes.Contains(data, []byte("u3@example.com")) || bytes.Contains(data, []byte("u4@example.com")) {
		t.Fatalf("search filter: %d %s", res.StatusCode, data)
	}

	// Invalid cursor is a validation error.
	res, data = call(t, ts, "GET", "/admin/users?cursor=not-base64", adminTok, nil)
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("bad cursor: %d %s", res.StatusCode, data)
	}

	target := ""
	_, data = call(t, ts, "GET", "/admin/users?q=u1", adminTok, nil)
	var found struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	_ = json.Unmarshal(data, &found)
	if len(found.Items) == 1 {
		target = found.Items[0].ID
	}
	if target == "" {
		t.Fatal("seeded user not found")
	}

	res, data = call(t, ts, "PATCH", "/admin/users/"+target, adminTok, map[string]string{"role": "admin"})
	if res.StatusCode != http.StatusOK || !bytes.Contains(data, []byte(`"role":"admin"`)) {
		t.Fatalf("promote user: %d %s", res.StatusCode, data)
	}
	res, data = call(t, ts, "PATCH", "/admin/users/"+target, adminTok, map[string]string{"role": "user"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("demote user: %d %s", res.StatusCode, data)
	}

	// The acting admin cannot change its own role/status through the admin API.
	_, data = call(t, ts, "GET", "/me", adminTok, nil)
	var me struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &me)
	res, data = call(t, ts, "PATCH", "/admin/users/"+me.ID, adminTok, map[string]string{"status": "disabled"})
	if res.StatusCode != http.StatusConflict || !bytes.Contains(data, []byte("self_action_forbidden")) {
		t.Fatalf("self status change: %d %s", res.StatusCode, data)
	}
	res, data = call(t, ts, "DELETE", "/admin/users/"+me.ID, adminTok, nil)
	if res.StatusCode != http.StatusConflict || !bytes.Contains(data, []byte("self_action_forbidden")) {
		t.Fatalf("self delete: %d %s", res.StatusCode, data)
	}

	// Self role changes are blocked before the last-admin check.
	res, data = call(t, ts, "PATCH", "/admin/users/"+me.ID, adminTok, map[string]string{"role": "user"})
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("self role change: %d %s", res.StatusCode, data)
	}

	res, data = call(t, ts, "DELETE", "/admin/users/"+target, adminTok, nil)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("delete user: %d %s", res.StatusCode, data)
	}
	res, data = call(t, ts, "GET", "/admin/users?q=u1@example.com", adminTok, nil)
	if res.StatusCode != http.StatusOK || bytes.Contains(data, []byte("u1@example.com")) {
		t.Fatalf("deleted user still listed: %d %s", res.StatusCode, data)
	}
}

func TestAdminSettingsAndAuditPagination(t *testing.T) {
	_, ts := freshApp(t)
	admin := setupAdmin(t, ts)

	res, data := doJSON(t, admin, ts, "GET", "/admin/settings", nil)
	if res.StatusCode != http.StatusOK || !bytes.Contains(data, []byte(`"allow_registration":false`)) {
		t.Fatalf("settings defaults: %d %s", res.StatusCode, data)
	}

	res, data = doJSON(t, admin, ts, "PATCH", "/admin/settings", map[string]any{
		"site_name": "Team Feed", "allow_registration": true,
	})
	if res.StatusCode != http.StatusOK || !bytes.Contains(data, []byte("Team Feed")) {
		t.Fatalf("update settings: %d %s", res.StatusCode, data)
	}
	_, data = call(t, ts, "GET", "/meta", "", nil)
	if !bytes.Contains(data, []byte("Team Feed")) || !bytes.Contains(data, []byte(`"registration":true`)) {
		t.Fatalf("meta should expose settings: %s", data)
	}

	// Produce audit entries: settings update above, user create below.
	res, data = doJSON(t, admin, ts, "POST", "/admin/users", map[string]string{
		"email": "audited@example.com", "password": "audited12345", "role": "user",
	})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create audited user: %d %s", res.StatusCode, data)
	}

	res, data = doJSON(t, admin, ts, "GET", "/admin/audit-log?limit=1", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("audit log: %d %s", res.StatusCode, data)
	}
	var audit struct {
		Items []struct {
			Action string `json:"action"`
		} `json:"items"`
		NextCursor string `json:"next_cursor"`
	}
	if err := json.Unmarshal(data, &audit); err != nil {
		t.Fatal(err)
	}
	if len(audit.Items) != 1 || audit.Items[0].Action != "user_create" {
		t.Fatalf("latest audit entry: %s", data)
	}
	if audit.NextCursor == "" {
		t.Fatal("expected a next cursor after the first audit page")
	}

	res, data = doJSON(t, admin, ts, "GET", "/admin/audit-log?cursor="+audit.NextCursor, nil)
	if res.StatusCode != http.StatusOK || !bytes.Contains(data, []byte("settings_update")) {
		t.Fatalf("audit page 2: %d %s", res.StatusCode, data)
	}

	// Login audit is paginated independently.
	res, data = doJSON(t, admin, ts, "GET", "/admin/auth-audit?limit=1", nil)
	if res.StatusCode != http.StatusOK || !bytes.Contains(data, []byte("next_cursor")) {
		t.Fatalf("auth audit: %d %s", res.StatusCode, data)
	}
}

func TestAccountEndpointsRequireAuth(t *testing.T) {
	_, ts := freshApp(t)
	setupAdmin(t, ts)

	for _, tc := range []struct{ method, path string }{
		{"GET", "/me/sessions"},
		{"POST", "/me/password"},
		{"PATCH", "/me"},
		{"DELETE", "/me"},
		{"GET", "/me/tokens"},
		{"GET", "/admin/users"},
		{"GET", "/admin/settings"},
		{"GET", "/admin/audit-log"},
	} {
		res, data := doJSON(t, http.DefaultClient, ts, tc.method, tc.path, nil)
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s without auth: %d %s", tc.method, tc.path, res.StatusCode, data)
		}
	}
}

// Guard against accidental test-only shortcuts leaking into production setup.
func TestSetupRejectsAfterBootstrapAdminConfig(t *testing.T) {
	_, ts := testApp(t)
	res, data := doJSON(t, http.DefaultClient, ts, "POST", "/setup", map[string]string{
		"email": "other@example.com", "password": "other12345",
	})
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("setup on configured instance: %d %s", res.StatusCode, data)
	}
}
