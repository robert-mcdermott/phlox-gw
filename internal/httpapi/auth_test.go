package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/robert-mcdermott/phlox-gw/internal/auth"
	"github.com/robert-mcdermott/phlox-gw/internal/config"
	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

func TestTemporaryPasswordMustBeChangedBeforeAccess(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	temporaryPassword := "Temporary-Password-123"
	hash, err := auth.HashPassword(temporaryPassword)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	admin := store.User{
		ID:                 "user_forced_admin",
		Username:           "admin",
		Role:               "admin",
		PasswordHash:       hash,
		AuthProvider:       "local",
		IsActive:           true,
		MustChangePassword: true,
	}
	if err := st.CreateUser(context.Background(), admin); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	handler, err := New(Options{
		Config: config.Config{SessionSecret: "test-secret"},
		Store:  st,
		Frontend: fstest.MapFS{
			"frontend/dist/index.html": &fstest.MapFile{Data: []byte("<html></html>")},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	login := jsonRequest(t, handler, http.MethodPost, "/api/auth/login", "", map[string]any{
		"username": "admin",
		"password": temporaryPassword,
	})
	if login.Code != http.StatusOK {
		t.Fatalf("login status = %d body = %s", login.Code, login.Body.String())
	}
	var loginBody struct {
		Token string `json:"token"`
		User  struct {
			MustChangePassword bool `json:"must_change_password"`
		} `json:"user"`
	}
	decodeRecorder(t, login, &loginBody)
	if loginBody.Token == "" || !loginBody.User.MustChangePassword {
		t.Fatalf("unexpected login response: %#v", loginBody)
	}
	oldToken := loginBody.Token

	me := jsonRequest(t, handler, http.MethodGet, "/api/auth/me", oldToken, nil)
	if me.Code != http.StatusOK {
		t.Fatalf("me status = %d body = %s", me.Code, me.Body.String())
	}
	blocked := jsonRequest(t, handler, http.MethodGet, "/api/models", oldToken, nil)
	if blocked.Code != http.StatusPreconditionRequired || !strings.Contains(blocked.Body.String(), "password change required") {
		t.Fatalf("protected route status = %d body = %s", blocked.Code, blocked.Body.String())
	}
	same := jsonRequest(t, handler, http.MethodPost, "/api/auth/change-password", oldToken, map[string]any{"password": temporaryPassword})
	if same.Code != http.StatusBadRequest {
		t.Fatalf("same-password status = %d body = %s", same.Code, same.Body.String())
	}

	permanentPassword := "A-New-Permanent-Password-456"
	changed := jsonRequest(t, handler, http.MethodPost, "/api/auth/change-password", oldToken, map[string]any{"password": permanentPassword})
	if changed.Code != http.StatusOK {
		t.Fatalf("change status = %d body = %s", changed.Code, changed.Body.String())
	}
	var changedBody struct {
		Token string `json:"token"`
		User  struct {
			MustChangePassword bool `json:"must_change_password"`
		} `json:"user"`
	}
	decodeRecorder(t, changed, &changedBody)
	if changedBody.Token == "" || changedBody.User.MustChangePassword {
		t.Fatalf("unexpected change response: %#v", changedBody)
	}
	if changedBody.Token == oldToken {
		t.Fatal("password change did not issue a replacement session")
	}

	stale := jsonRequest(t, handler, http.MethodGet, "/api/auth/me", oldToken, nil)
	if stale.Code != http.StatusUnauthorized {
		t.Fatalf("old session status = %d body = %s", stale.Code, stale.Body.String())
	}
	allowed := jsonRequest(t, handler, http.MethodGet, "/api/models", changedBody.Token, nil)
	if allowed.Code != http.StatusOK {
		t.Fatalf("new session status = %d body = %s", allowed.Code, allowed.Body.String())
	}
	oldLogin := jsonRequest(t, handler, http.MethodPost, "/api/auth/login", "", map[string]any{"username": "admin", "password": temporaryPassword})
	if oldLogin.Code != http.StatusUnauthorized {
		t.Fatalf("old password login status = %d body = %s", oldLogin.Code, oldLogin.Body.String())
	}
	newLogin := jsonRequest(t, handler, http.MethodPost, "/api/auth/login", "", map[string]any{"username": "admin", "password": permanentPassword})
	if newLogin.Code != http.StatusOK {
		t.Fatalf("new password login status = %d body = %s", newLogin.Code, newLogin.Body.String())
	}
}

func TestOIDCLoginCallbackProvisionsUserAndIssuesSession(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	fake := &fakeOIDCAuthenticator{claims: OIDCClaims{
		Subject: "oidc-subject-1",
		Values: map[string]any{
			"preferred_username": "sso.user@example.com",
			"email":              "sso.user@example.com",
			"name":               "SSO User",
			"department":         "Finance",
			"groups":             []any{"phlox-admins"},
		},
	}}
	handler, err := New(Options{
		Config: config.Config{
			SessionSecret: "test-secret",
			OIDC: config.OIDCConfig{
				Enabled:         true,
				DisplayName:     "Entra ID",
				IssuerURL:       "https://login.example/tenant/v2.0",
				ClientID:        "client-id",
				ClientSecret:    "client-secret",
				Scopes:          []string{"openid", "profile", "email"},
				UsernameClaim:   "preferred_username",
				DepartmentClaim: "department",
				GroupsClaim:     "groups",
				AdminGroups:     []string{"phlox-admins"},
				AutoProvision:   true,
			},
		},
		Store: st,
		Frontend: fstest.MapFS{
			"frontend/dist/index.html": &fstest.MapFile{Data: []byte("<html></html>")},
		},
		OIDCAuthenticator: fake,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	configResp := httptest.NewRecorder()
	handler.ServeHTTP(configResp, httptest.NewRequest(http.MethodGet, "http://phlox.example/api/auth/oidc/config", nil))
	if configResp.Code != http.StatusOK {
		t.Fatalf("config status = %d body = %s", configResp.Code, configResp.Body.String())
	}

	loginResp := httptest.NewRecorder()
	handler.ServeHTTP(loginResp, httptest.NewRequest(http.MethodGet, "http://phlox.example/api/auth/oidc/login?return_to=/admin", nil))
	if loginResp.Code != http.StatusFound {
		t.Fatalf("login status = %d body = %s", loginResp.Code, loginResp.Body.String())
	}
	if fake.state == "" || fake.nonce == "" || fake.redirectURL != "http://phlox.example/api/auth/oidc/callback" {
		t.Fatalf("fake authenticator was not called correctly: %#v", fake)
	}
	cookies := loginResp.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != oidcStateCookieName {
		t.Fatalf("expected state cookie, got %#v", cookies)
	}

	callbackReq := httptest.NewRequest(http.MethodGet, "http://phlox.example/api/auth/oidc/callback?code=auth-code&state="+fake.state, nil)
	callbackReq.AddCookie(cookies[0])
	callbackResp := httptest.NewRecorder()
	handler.ServeHTTP(callbackResp, callbackReq)
	if callbackResp.Code != http.StatusFound {
		t.Fatalf("callback status = %d body = %s", callbackResp.Code, callbackResp.Body.String())
	}
	if location := callbackResp.Header().Get("Location"); location != "/admin" {
		t.Fatalf("callback redirect = %q, want the preserved return target /admin", location)
	}
	if strings.Contains(callbackResp.Body.String(), "<script") {
		t.Fatalf("callback must not rely on inline script: %s", callbackResp.Body.String())
	}
	session := sessionCookieFrom(t, callbackResp)
	if !session.HttpOnly || session.SameSite != http.SameSiteLaxMode || session.Path != "/" {
		t.Fatalf("session cookie is not hardened: %#v", session)
	}
	meReq := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	meReq.AddCookie(session)
	meResp := httptest.NewRecorder()
	handler.ServeHTTP(meResp, meReq)
	if meResp.Code != http.StatusOK {
		t.Fatalf("me status = %d body = %s", meResp.Code, meResp.Body.String())
	}
	var me struct {
		Username     string `json:"username"`
		DisplayName  string `json:"display_name"`
		Email        string `json:"email"`
		Department   string `json:"department"`
		Role         string `json:"role"`
		AuthProvider string `json:"auth_provider"`
	}
	decodeRecorder(t, meResp, &me)
	if me.Username != "sso.user@example.com" || me.DisplayName != "SSO User" || me.Email != "sso.user@example.com" || me.Department != "Finance" || me.Role != "admin" || me.AuthProvider != "oidc" {
		t.Fatalf("unexpected user profile: %#v", me)
	}
}

func sessionCookieFrom(t *testing.T, resp *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, cookie := range resp.Result().Cookies() {
		if cookie.Name == sessionCookieName && cookie.Value != "" {
			return cookie
		}
	}
	t.Fatalf("response did not set a session cookie: %v", resp.Header())
	return nil
}

func newSessionTestHandler(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	hash, err := auth.HashPassword("admin")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if err := st.EnsureSeedData(hash); err != nil {
		t.Fatalf("EnsureSeedData: %v", err)
	}
	handler, err := New(Options{
		Config: config.Config{SessionSecret: "test-secret"},
		Store:  st,
		Frontend: fstest.MapFS{
			"frontend/dist/index.html": &fstest.MapFile{Data: []byte("<html></html>")},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler, st
}

func loginSessionCookie(t *testing.T, handler http.Handler) *http.Cookie {
	t.Helper()
	resp := jsonRequest(t, handler, http.MethodPost, "/api/auth/login", "", map[string]any{"username": "admin", "password": "admin"})
	if resp.Code != http.StatusOK {
		t.Fatalf("login status = %d body = %s", resp.Code, resp.Body.String())
	}
	return sessionCookieFrom(t, resp)
}

func cookieRequest(handler http.Handler, method, path string, cookie *http.Cookie, headers map[string]string, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestLoginSetsHttpOnlySessionCookie(t *testing.T) {
	handler, _ := newSessionTestHandler(t)

	session := loginSessionCookie(t, handler)

	if !session.HttpOnly {
		t.Fatal("session cookie must be HttpOnly")
	}
	if session.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie SameSite = %v, want Lax", session.SameSite)
	}
	if session.Path != "/" || session.MaxAge != int(sessionLifetime/time.Second) {
		t.Fatalf("unexpected session cookie scope: %#v", session)
	}
	if session.Secure {
		t.Fatal("session cookie must not be Secure on a plain HTTP request")
	}
	resp := cookieRequest(handler, http.MethodGet, "/api/auth/me", session, nil, "")
	if resp.Code != http.StatusOK {
		t.Fatalf("cookie-authenticated me status = %d body = %s", resp.Code, resp.Body.String())
	}
}

func TestLoginSessionCookieIsSecureBehindHTTPS(t *testing.T) {
	handler, _ := newSessionTestHandler(t)

	resp := jsonRequestWithHeaders(t, handler, http.MethodPost, "/api/auth/login", map[string]string{"X-Forwarded-Proto": "https"},
		map[string]any{"username": "admin", "password": "admin"})

	if !sessionCookieFrom(t, resp).Secure {
		t.Fatal("session cookie must be Secure when the request arrived over HTTPS")
	}
}

func TestSessionCookieRejectsCrossOriginWrites(t *testing.T) {
	handler, _ := newSessionTestHandler(t)
	session := loginSessionCookie(t, handler)
	body := `{"scope_type":"department","scope_value":"Finance","limit_usd":10}`

	tests := []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{name: "same-origin fetch", headers: map[string]string{"Sec-Fetch-Site": "same-origin"}, want: http.StatusCreated},
		{name: "cross-site fetch", headers: map[string]string{"Sec-Fetch-Site": "cross-site"}, want: http.StatusForbidden},
		{name: "same-site sibling origin", headers: map[string]string{"Sec-Fetch-Site": "same-site"}, want: http.StatusForbidden},
		{name: "mismatched Origin without fetch metadata", headers: map[string]string{"Origin": "https://attacker.example"}, want: http.StatusForbidden},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := strings.Replace(body, "Finance", fmt.Sprintf("Finance-%d", i), 1)
			resp := cookieRequest(handler, http.MethodPost, "/api/admin/budgets", session, tt.headers, payload)
			if resp.Code != tt.want {
				t.Fatalf("status = %d, want %d, body = %s", resp.Code, tt.want, resp.Body.String())
			}
		})
	}

	// Reads are not state-changing and stay available to top-level navigation.
	resp := cookieRequest(handler, http.MethodGet, "/api/auth/me", session, map[string]string{"Sec-Fetch-Site": "cross-site"}, "")
	if resp.Code != http.StatusOK {
		t.Fatalf("cross-site read status = %d, want %d", resp.Code, http.StatusOK)
	}
}

func TestBearerSessionIsExemptFromCrossOriginCheck(t *testing.T) {
	handler, _ := newSessionTestHandler(t)
	loginResp := jsonRequest(t, handler, http.MethodPost, "/api/auth/login", "", map[string]any{"username": "admin", "password": "admin"})
	var login struct {
		Token string `json:"token"`
	}
	decodeRecorder(t, loginResp, &login)

	resp := jsonRequestWithHeaders(t, handler, http.MethodPost, "/api/admin/budgets",
		map[string]string{"Authorization": "Bearer " + login.Token, "Sec-Fetch-Site": "cross-site"},
		map[string]any{"scope_type": "department", "scope_value": "Finance", "limit_usd": 10})

	if resp.Code != http.StatusCreated {
		t.Fatalf("bearer request status = %d body = %s", resp.Code, resp.Body.String())
	}
}

func TestLogoutClearsSessionCookie(t *testing.T) {
	handler, _ := newSessionTestHandler(t)

	resp := cookieRequest(handler, http.MethodPost, "/api/auth/logout", nil, nil, "")

	if resp.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d body = %s", resp.Code, resp.Body.String())
	}
	cleared := false
	for _, cookie := range resp.Result().Cookies() {
		if cookie.Name == sessionCookieName && cookie.Value == "" && cookie.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("logout did not expire the session cookie: %v", resp.Header())
	}
}

func TestMissingSessionIsUnauthorized(t *testing.T) {
	handler, _ := newSessionTestHandler(t)

	resp := cookieRequest(handler, http.MethodGet, "/api/auth/me", nil, nil, "")

	if resp.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", resp.Code, http.StatusUnauthorized)
	}
}

func TestOIDCErrorPageEscapesMessage(t *testing.T) {
	resp := httptest.NewRecorder()

	respondOIDCError(resp, http.StatusUnauthorized, `<img src=x onerror=alert(1)>`)

	body := resp.Body.String()
	if strings.Contains(body, "<img") || strings.Contains(body, "<script") {
		t.Fatalf("error page rendered caller-controlled markup: %s", body)
	}
	if !strings.Contains(body, "&lt;img src=x onerror=alert(1)&gt;") {
		t.Fatalf("error page did not include the escaped message: %s", body)
	}
}

func TestSecurityHeaders(t *testing.T) {
	handler, _ := newSessionTestHandler(t)

	dashboard := cookieRequest(handler, http.MethodGet, "/", nil, nil, "")
	for header, want := range map[string]string{
		"X-Content-Type-Options":     "nosniff",
		"X-Frame-Options":            "DENY",
		"Referrer-Policy":            "no-referrer",
		"Cross-Origin-Opener-Policy": "same-origin",
		"Content-Security-Policy":    dashboardCSP,
	} {
		if got := dashboard.Header().Get(header); got != want {
			t.Fatalf("dashboard %s = %q, want %q", header, got, want)
		}
	}
	csp := dashboard.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self';") || strings.Contains(strings.SplitN(strings.SplitN(csp, "script-src", 2)[1], ";", 2)[0], "unsafe") {
		t.Fatalf("script-src must allow only same-origin scripts: %q", csp)
	}

	gateway := cookieRequest(handler, http.MethodGet, "/v1/models", nil, nil, "")
	if got := gateway.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("gateway X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := gateway.Header().Get("Content-Security-Policy"); got != "" {
		t.Fatalf("gateway responses should not carry the dashboard CSP, got %q", got)
	}
}
