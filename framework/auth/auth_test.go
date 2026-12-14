package auth

import (
	"context"
	"fmt"
	netHTTP "net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charledeon77/gostack-framework/framework/contract"
	"github.com/charledeon77/gostack-framework/framework/http"
)

// ─── MOCKS ───────────────────────────────────────────────────────────────────

type mockUser struct {
	id       any
	email    string
	password string
}

func (u *mockUser) GetID() any       { return u.id }
func (u *mockUser) GetEmail() string { return u.email }
func (u *mockUser) GetPassword() string { return u.password }

type mockUserProvider struct {
	users         map[any]*mockUser
	retrieveCalls int
}

func newMockUserProvider() *mockUserProvider {
	return &mockUserProvider{
		users: make(map[any]*mockUser),
	}
}

func (p *mockUserProvider) RetrieveByID(id any) (contract.Authenticatable, error) {
	p.retrieveCalls++
	user, exists := p.users[id]
	if !exists {
		return nil, ErrUserNotFound
	}
	return user, nil
}

func (p *mockUserProvider) RetrieveByCredentials(credentials map[string]any) (contract.Authenticatable, error) {
	p.retrieveCalls++
	if token, ok := credentials["token"].(string); ok {
		if token == "valid-token" {
			return &mockUser{id: int64(42), email: "api@example.com"}, nil
		}
		return nil, ErrInvalidToken
	}

	email, ok := credentials["email"].(string)
	if !ok {
		return nil, ErrUserNotFound
	}

	for _, user := range p.users {
		if user.email == email {
			return user, nil
		}
	}
	return nil, ErrUserNotFound
}

func (p *mockUserProvider) ValidateCredentials(user contract.Authenticatable, credentials map[string]any) bool {
	plain, ok := credentials["password"].(string)
	if !ok {
		return false
	}
	return plain == user.GetPassword() // Simple plain-text comparison for testing mocks
}

type mockSession struct {
	id   string
	data map[string]any
}

func newMockSession(id string) *mockSession {
	return &mockSession{
		id:   id,
		data: make(map[string]any),
	}
}

func (s *mockSession) ID() string           { return s.id }
func (s *mockSession) Get(key string) any   { return s.data[key] }
func (s *mockSession) Set(key string, v any) { s.data[key] = v }
func (s *mockSession) Delete(key string)    { delete(s.data, key) }
func (s *mockSession) Clear()               { s.data = make(map[string]any) }
func (s *mockSession) All() map[string]any {
	res := make(map[string]any, len(s.data))
	for k, v := range s.data {
		res[k] = v
	}
	return res
}

// ─── TESTS ───────────────────────────────────────────────────────────────────

func TestBcryptHasher(t *testing.T) {
	hasher := NewBcryptHasher(4) // Use fast cost factor for testing

	hashed, err := hasher.Hash("secret")
	if err != nil {
		t.Fatalf("Hash failed: %v", err)
	}

	if !hasher.Verify("secret", hashed) {
		t.Error("Verify failed: password should match hash")
	}

	if hasher.Verify("wrong", hashed) {
		t.Error("Verify failed: wrong password should not match hash")
	}
}

func TestSessionGuard(t *testing.T) {
	provider := newMockUserProvider()
	user := &mockUser{id: int64(1), email: "test@example.com", password: "hash"}
	provider.users[int64(1)] = user

	memStore := http.NewInMemoryStore()
	guard := NewSessionGuard("web", provider, memStore, "gostack_session")

	// 1. Uninitialized session context should fail safely
	req := httptest.NewRequest("GET", "/", nil)
	if guard.Check(req) {
		t.Error("Check should return false when session context is missing")
	}

	// 2. Initialized empty session should fail check
	sess, _ := memStore.Load("sess-1")
	ctx := context.WithValue(req.Context(), contract.SessionContextKey, sess)
	ctx = context.WithValue(ctx, contract.SessionStoreContextKey, memStore)
	req = req.WithContext(ctx)

	if guard.Check(req) {
		t.Error("Check should return false for unauthenticated session")
	}

	// 3. Setup caching container and login
	cache := &contract.AuthCache{}
	ctx = context.WithValue(req.Context(), contract.UserContextKey, cache)
	req = req.WithContext(ctx)

	w := httptest.NewRecorder()
	if err := guard.Login(w, req, user); err != nil {
		t.Fatalf("Login failed: %v", err)
	}

	rotatedSess, err := guard.getSession(req)
	if err != nil {
		t.Fatalf("getSession failed after login: %v", err)
	}
	if rotatedSess.Get(guard.sessionKey) != int64(1) {
		t.Errorf("Expected session key %s to be 1, got %v", guard.sessionKey, rotatedSess.Get(guard.sessionKey))
	}

	// 4. Retrieve user and verify cache works
	provider.retrieveCalls = 0
	retrieved, ok := guard.User(req)
	if !ok || retrieved.GetID() != int64(1) {
		t.Errorf("User() retrieval failed: ok=%v", ok)
	}

	// Retrieve again, retrieveCalls count should remain 0 (serving from context cache)
	_, _ = guard.User(req)
	if provider.retrieveCalls > 0 {
		t.Errorf("Expected user retrieval to be cached, but provider was called %d times", provider.retrieveCalls)
	}

	// 5. Logout should clear session and cache
	if err := guard.Logout(w, req); err != nil {
		t.Fatalf("Logout failed: %v", err)
	}

	if sess.Get(guard.sessionKey) != nil {
		t.Error("Session key should be deleted after logout")
	}

	if guard.Check(req) {
		t.Error("Check should return false after logout")
	}
}

// TestSessionGuard_SEC03_LoginRotateAndLogoutDestroy verifies SEC-03 acceptance criteria.
func TestSessionGuard_SEC03_LoginRotateAndLogoutDestroy(t *testing.T) {
	provider := newMockUserProvider()
	user := &mockUser{id: int64(99), email: "test@example.com"}
	provider.users[int64(99)] = user

	memStore := http.NewInMemoryStore()
	initialSess, _ := memStore.Load("initial-session-id-12345678901234567890123456789012")
	initialSess.Set("cart_count", 3)
	_ = memStore.Save(initialSess)

	guard := NewSessionGuard("web", provider, memStore, "gostack_session")

	req := httptest.NewRequest("POST", "/login", nil)
	ctx := context.WithValue(req.Context(), contract.SessionContextKey, initialSess)
	req = req.WithContext(ctx)

	w := httptest.NewRecorder()
	err := guard.Login(w, req, user)
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}

	// 1. Captured cookie differs from old ID, and old ID no longer resolves in store
	cookies := w.Result().Cookies()
	var sessionCookie *netHTTP.Cookie
	for _, c := range cookies {
		if c.Name == "gostack_session" {
			sessionCookie = c
			break
		}
	}
	if sessionCookie == nil {
		t.Fatal("expected session cookie to be set on Login")
	}
	if sessionCookie.Value == "initial-session-id-12345678901234567890123456789012" {
		t.Fatal("expected session cookie value to be rotated to a new ID on Login")
	}
	if oldExists, _ := memStore.Exists("initial-session-id-12345678901234567890123456789012"); oldExists {
		t.Fatal("expected old session ID to no longer exist in store after Login rotation")
	}

	// 2. Arbitrary data is still readable under the new ID (migration preserved it)
	newSess, err := memStore.Load(sessionCookie.Value)
	if err != nil {
		t.Fatalf("failed to load new session: %v", err)
	}
	if newSess.Get("cart_count") != 3 {
		t.Fatalf("expected migrated session data 'cart_count'=3, got %v", newSess.Get("cart_count"))
	}
	if newSess.Get("auth_web_user_id") != int64(99) {
		t.Fatalf("expected authenticated user ID in new session, got %v", newSess.Get("auth_web_user_id"))
	}

	// 3. Logout destroys session server-side and clears cookie
	wLogout := httptest.NewRecorder()
	reqLogout := httptest.NewRequest("POST", "/logout", nil)
	reqLogout = reqLogout.WithContext(context.WithValue(reqLogout.Context(), contract.SessionContextKey, newSess))
	err = guard.Logout(wLogout, reqLogout)
	if err != nil {
		t.Fatalf("Logout failed: %v", err)
	}

	if newExists, _ := memStore.Exists(newSess.ID()); newExists {
		t.Fatal("expected session to be destroyed from store on Logout")
	}

	var logoutCookie *netHTTP.Cookie
	for _, c := range wLogout.Result().Cookies() {
		if c.Name == "gostack_session" {
			logoutCookie = c
			break
		}
	}
	if logoutCookie == nil || logoutCookie.MaxAge != -1 || logoutCookie.Value != "" {
		t.Fatalf("expected cookie to be cleared on Logout, got: %+v", logoutCookie)
	}
}

func TestTokenGuard(t *testing.T) {
	provider := newMockUserProvider() // retrieves ID 42 for token "valid-token"
	guard := NewTokenGuard(provider)

	// 1. Missing authorization header should fail check
	req := httptest.NewRequest("GET", "/", nil)
	cache1 := &contract.AuthCache{}
	req = req.WithContext(context.WithValue(req.Context(), contract.UserContextKey, cache1))

	if guard.Check(req) {
		t.Error("Check should fail when token is missing")
	}

	// 2. Invalid bearer token should fail check
	req = httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer invalid-token")
	cache2 := &contract.AuthCache{}
	req = req.WithContext(context.WithValue(req.Context(), contract.UserContextKey, cache2))

	if guard.Check(req) {
		t.Error("Check should fail for invalid bearer token")
	}

	// 3. Valid bearer token should pass check and populate user
	req = httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer valid-token")
	cache3 := &contract.AuthCache{}
	req = req.WithContext(context.WithValue(req.Context(), contract.UserContextKey, cache3))

	retrieved, ok := guard.User(req)
	if !ok || retrieved.GetID() != int64(42) {
		t.Errorf("Expected token login user ID 42, got %v (ok=%v)", retrieved.GetID(), ok)
	}

	// 4. Query param api_token is ignored by default (SEC-30)
	req = httptest.NewRequest("GET", "/?api_token=valid-token", nil)
	cache4 := &contract.AuthCache{}
	req = req.WithContext(context.WithValue(req.Context(), contract.UserContextKey, cache4))

	retrieved, ok = guard.User(req)
	if ok || retrieved != nil {
		t.Errorf("Expected query param login to be rejected by default (SEC-30), got ok=%v", ok)
	}

	// 5. Query param api_token succeeds when explicitly opted-in (SEC-30)
	guard.AllowQueryToken(true)
	cache5 := &contract.AuthCache{}
	req = req.WithContext(context.WithValue(req.Context(), contract.UserContextKey, cache5))
	retrieved, ok = guard.User(req)
	if !ok || retrieved == nil || retrieved.GetID() != int64(42) {
		t.Errorf("Expected opt-in query param login user ID 42, got %v (ok=%v)", retrieved, ok)
	}
}

func TestCSRFMiddleware(t *testing.T) {
	mw := CSRF("XSRF-TOKEN")

	// Helper to bootstrap a test request context with session
	bootstrapCtx := func(method string, form url.Values) (*http.Context, *mockSession, *httptest.ResponseRecorder) {
		w := httptest.NewRecorder()
		var req *netHTTP.Request
		if form != nil {
			req = httptest.NewRequest(method, "/", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			req = httptest.NewRequest(method, "/", nil)
		}
		
		sess := newMockSession("sess-1")
		ctx := &http.Context{
			Writer:  w,
			Request: req,
		}
		ctx.Set("session", sess)
		
		// Map session to raw context so CSRF helper can find it
		reqCtx := context.WithValue(req.Context(), contract.SessionContextKey, sess)
		ctx.Request = req.WithContext(reqCtx)
		
		return ctx, sess, w
	}

	// 1. GET requests should bypass verification, but set the token in session and cookie
	ctx, sess, w := bootstrapCtx("GET", nil)
	nextCalled := false
	next := func(c *http.Context) error { nextCalled = true; return nil }

	err := mw(ctx, next)
	if err != nil || !nextCalled {
		t.Fatalf("GET request failed to pass middleware: %v", err)
	}

	tokenVal := sess.Get("csrf_token")
	if tokenVal == nil || tokenVal.(string) == "" {
		t.Fatal("Expected csrf_token to be set in session")
	}
	token := tokenVal.(string)

	cookies := w.Result().Cookies()
	var xsrfCookie *netHTTP.Cookie
	for _, c := range cookies {
		if c.Name == "XSRF-TOKEN" {
			xsrfCookie = c
			break
		}
	}
	if xsrfCookie == nil || xsrfCookie.Value != token {
		t.Errorf("Expected XSRF-TOKEN cookie to match session token: %v", xsrfCookie)
	}

	// 2. POST request without token should be blocked with 403
	ctx, _, w = bootstrapCtx("POST", nil)
	nextCalled = false
	_ = mw(ctx, next)
	if nextCalled || w.Code != netHTTP.StatusForbidden {
		t.Errorf("Expected POST to be blocked (403), got status %d", w.Code)
	}

	// 3. POST request with correct token in header should pass
	ctx, sess, w = bootstrapCtx("POST", nil)
	sess.Set("csrf_token", token) // Preset token
	ctx.Request.Header.Set("X-CSRF-Token", token)
	nextCalled = false

	_ = mw(ctx, next)
	if !nextCalled {
		t.Error("Expected POST with header token to pass")
	}

	// 4. POST request with correct token in form post parameter should pass
	form := url.Values{}
	form.Set("_token", token)
	ctx, sess, w = bootstrapCtx("POST", form)
	sess.Set("csrf_token", token) // Preset token
	nextCalled = false

	_ = mw(ctx, next)
	if !nextCalled {
		t.Error("Expected POST with form parameter token to pass")
	}
}

func TestRouteMiddleware(t *testing.T) {
	provider := newMockUserProvider()
	manager := NewAuthManager("web")
	sessionGuard := NewSessionGuard("web", provider)
	manager.Register("web", sessionGuard)

	requireAuthMw := RequireAuth(manager, "web")
	guestMw := Guest(manager, "web")

	// Helper to bootstrap request
	bootstrapReq := func(isAuthenticated bool) *http.Context {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/", nil)
		sess := newMockSession("sess-1")
		if isAuthenticated {
			sess.Set(sessionGuard.sessionKey, int64(1))
			provider.users[int64(1)] = &mockUser{id: int64(1), email: "test@example.com"}
		}
		
		ctx := &http.Context{
			Writer:  w,
			Request: req,
		}
		ctx.Set("session", sess)
		
		reqCtx := context.WithValue(req.Context(), contract.SessionContextKey, sess)
		ctx.Request = req.WithContext(reqCtx)
		
		return ctx
	}

	// Test RequireAuth - Authenticated (should pass)
	ctx := bootstrapReq(true)
	nextCalled := false
	err := requireAuthMw(ctx, func(c *http.Context) error { nextCalled = true; return nil })
	if err != nil || !nextCalled {
		t.Error("Expected authenticated request to pass RequireAuth")
	}

	// Test RequireAuth - Unauthenticated (should redirect to /login)
	ctx = bootstrapReq(false)
	nextCalled = false
	_ = requireAuthMw(ctx, func(c *http.Context) error { nextCalled = true; return nil })
	if nextCalled {
		t.Error("Expected unauthenticated request to be blocked by RequireAuth")
	}
	if ctx.Writer.(*httptest.ResponseRecorder).Code != netHTTP.StatusFound || 
		ctx.Writer.Header().Get("Location") != "/login" {
		t.Error("Expected redirection to /login")
	}

	// Test RequireAuth - API Unauthenticated (should return 401 JSON)
	ctx = bootstrapReq(false)
	ctx.Request.Header.Set("Accept", "application/json")
	nextCalled = false
	_ = requireAuthMw(ctx, func(c *http.Context) error { nextCalled = true; return nil })
	if nextCalled {
		t.Error("Expected unauthenticated request to be blocked by RequireAuth")
	}
	if ctx.Writer.(*httptest.ResponseRecorder).Code != netHTTP.StatusUnauthorized {
		t.Errorf("Expected 401 Unauthorized for API, got %d", ctx.Writer.(*httptest.ResponseRecorder).Code)
	}

	// Test Guest - Authenticated (should redirect to /home)
	ctx = bootstrapReq(true)
	nextCalled = false
	_ = guestMw(ctx, func(c *http.Context) error { nextCalled = true; return nil })
	if nextCalled {
		t.Error("Expected authenticated user to be blocked by Guest middleware")
	}
	if ctx.Writer.(*httptest.ResponseRecorder).Code != netHTTP.StatusFound || 
		ctx.Writer.Header().Get("Location") != "/home" {
		t.Error("Expected redirection to /home")
	}

	// Test Guest - Unauthenticated (should pass)
	ctx = bootstrapReq(false)
	nextCalled = false
	err = guestMw(ctx, func(c *http.Context) error { nextCalled = true; return nil })
	if err != nil || !nextCalled {
		t.Error("Expected unauthenticated guest request to pass Guest middleware")
	}
}

func TestLogin_NoStore_ReturnsError(t *testing.T) {
	guard := NewSessionGuard("web", nil, nil)
	w := httptest.NewRecorder()
	mockSess := &mockSession{id: "raw-session-123", data: make(map[string]any)}
	req := httptest.NewRequest("POST", "/login", nil)
	req = req.WithContext(context.WithValue(req.Context(), contract.SessionContextKey, mockSess))

	user := &mockUser{id: int64(42), email: "test@example.com"}
	err := guard.Login(w, req, user)
	if err == nil {
		t.Fatal("Expected Login with nil store to return error to prevent session fixation, got nil")
	}
}

// TestAuthManager_Guard_UnregisteredReturnsError certifies F-065:
// AuthManager.Guard must return an error for unknown guard names instead of panicking.
func TestAuthManager_Guard_UnregisteredReturnsError(t *testing.T) {
	manager := NewAuthManager("web")
	// Intentionally do NOT register any guard.
	_, err := manager.Guard("nonexistent")
	if err == nil {
		t.Fatal("expected Guard to return an error for an unregistered guard name, got nil")
	}
	// Verify the default guard path also returns an error (not panic) when nothing is registered.
	_, err = manager.Guard("")
	if err == nil {
		t.Fatal("expected Guard with empty name to return an error when no guards registered, got nil")
	}
}

func TestAuthThrottle_SpoofedXFFDoesNotResetBucket(t *testing.T) {
	os.Unsetenv("TRUSTED_PROXIES")
	defer os.Unsetenv("TRUSTED_PROXIES")

	throttleMw := AuthThrottle(5, 1*time.Minute)
	calls := 0

	for i := 0; i < 10; i++ {
		req := httptest.NewRequest("POST", "/login", strings.NewReader("email=user@example.com"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		// Attacker sends rotating X-Forwarded-For header on every request
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i+1))
		req.RemoteAddr = "203.0.113.195:12345"

		w := httptest.NewRecorder()
		ctx := &http.Context{
			Request: req,
			Writer:  w,
		}

		err := throttleMw(ctx, func(c *http.Context) error {
			calls++
			return nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}

	if calls != 5 {
		t.Fatalf("expected exactly 5 allowed requests before throttling, got %d (spoofed X-Forwarded-For bypassed throttle)", calls)
	}
}

type rehashMockProvider struct {
	*mockUserProvider
	rehashed string
	hasher   *BcryptHasher
}

func (p *rehashMockProvider) ValidateCredentials(user contract.Authenticatable, credentials map[string]any) bool {
	plain, _ := credentials["password"].(string)
	return p.hasher.Verify(plain, user.GetPassword())
}

func (p *rehashMockProvider) RehashPasswordIfNeeded(user contract.Authenticatable, plain string) error {
	if p.hasher.NeedsRehash(user.GetPassword()) {
		newHash, err := p.hasher.Hash(plain)
		if err != nil {
			return err
		}
		p.rehashed = newHash
	}
	return nil
}

func TestPAR14_CSRFTokenRotatesOnLoginAndNonStringSafe(t *testing.T) {
	store := http.NewInMemoryStore()
	prov := newMockUserProvider()
	user := &mockUser{id: int64(1), email: "alice@example.com", password: "pw"}
	prov.users[int64(1)] = user
	guard := NewSessionGuard("web", prov, store, "gostack_session")

	// 1. Non-string csrf_token in session must not panic; regenerates a valid string token
	sessBad, _ := store.Load("sess-bad")
	sessBad.Set("csrf_token", 99999)
	_ = store.Save(sessBad)

	mw := CSRF("XSRF-TOKEN")
	reqGet := httptest.NewRequest("GET", "/form", nil)
	wGet := httptest.NewRecorder()
	ctxGet := &http.Context{Request: reqGet, Writer: wGet}
	ctxGet.Set("session", sessBad)
	if err := mw(ctxGet, func(c *http.Context) error { return nil }); err != nil {
		t.Fatalf("CSRF GET with non-string session value failed: %v", err)
	}
	preToken, ok := sessBad.Get("csrf_token").(string)
	if !ok || preToken == "" {
		t.Fatalf("expected non-string csrf_token to be regenerated as string, got %T (%v)", sessBad.Get("csrf_token"), sessBad.Get("csrf_token"))
	}

	// 2. Login rotates CSRF token; old token is rejected with 403
	reqLogin := httptest.NewRequest("POST", "/login", nil)
	reqLogin = reqLogin.WithContext(context.WithValue(reqLogin.Context(), contract.SessionContextKey, sessBad))
	reqLogin = reqLogin.WithContext(context.WithValue(reqLogin.Context(), contract.SessionStoreContextKey, store))
	wLogin := httptest.NewRecorder()
	if err := guard.Login(wLogin, reqLogin, user); err != nil {
		t.Fatalf("Login failed: %v", err)
	}

	newSessVal := reqLogin.Context().Value(contract.SessionContextKey)
	newSess := newSessVal.(contract.Session)
	postToken, _ := newSess.Get("csrf_token").(string)
	if postToken == "" || postToken == preToken {
		t.Fatalf("expected CSRF token to rotate on Login (pre=%q, post=%q)", preToken, postToken)
	}

	// Replay pre-login token -> 403
	reqReplay := httptest.NewRequest("POST", "/transfer", nil)
	reqReplay.Header.Set("X-CSRF-Token", preToken)
	wReplay := httptest.NewRecorder()
	ctxReplay := &http.Context{Request: reqReplay, Writer: wReplay}
	ctxReplay.Set("session", newSess)
	_ = mw(ctxReplay, func(c *http.Context) error {
		t.Fatal("handler must not execute on replayed pre-login CSRF token")
		return nil
	})
	if wReplay.Code != 403 {
		t.Fatalf("expected 403 on replayed pre-login CSRF token, got %d", wReplay.Code)
	}
}

func TestPAR15_BcryptDefaultCost12AndRehashAnd72ByteLimit(t *testing.T) {
	// 1. Default cost is 12
	h12 := NewBcryptHasher(0)
	if h12.cost != 12 {
		t.Fatalf("expected default bcrypt cost 12, got %d", h12.cost)
	}

	// 2. >72 byte password returns ErrPasswordTooLong and Verify rejects
	longPass := strings.Repeat("a", 73)
	if _, err := h12.Hash(longPass); err != ErrPasswordTooLong {
		t.Fatalf("expected ErrPasswordTooLong for 73-byte password, got %v", err)
	}
	if h12.Verify(longPass, "$2a$12$invalid") {
		t.Fatal("expected Verify to reject >72-byte password")
	}

	// 3. Cost-10 hash triggers NeedsRehash and Attempt upgrades it to cost 12
	h10 := NewBcryptHasher(10)
	legacyHash, err := h10.Hash("secret123")
	if err != nil {
		t.Fatalf("legacy hash failed: %v", err)
	}
	if !h12.NeedsRehash(legacyHash) {
		t.Fatal("expected cost-10 hash to require rehash under cost-12 hasher")
	}

	store := http.NewInMemoryStore()
	sess, _ := store.Load("sess-rehash")
	_ = store.Save(sess)
	baseProv := newMockUserProvider()
	baseProv.users[int64(1)] = &mockUser{id: int64(1), email: "u@example.com", password: legacyHash}
	prov := &rehashMockProvider{
		mockUserProvider: baseProv,
		hasher:           h12,
	}
	guard := NewSessionGuard("web", prov, store, "gostack_session")

	req := httptest.NewRequest("POST", "/login", nil)
	req = req.WithContext(context.WithValue(req.Context(), contract.SessionContextKey, sess))
	req = req.WithContext(context.WithValue(req.Context(), contract.SessionStoreContextKey, store))
	w := httptest.NewRecorder()
	if err := guard.Attempt(w, req, map[string]any{"email": "u@example.com", "password": "secret123"}); err != nil {
		t.Fatalf("Attempt failed: %v", err)
	}
	if prov.rehashed == "" || h12.NeedsRehash(prov.rehashed) {
		t.Fatalf("expected Attempt to rehash cost-10 password to cost-12, got %q", prov.rehashed)
	}
}

