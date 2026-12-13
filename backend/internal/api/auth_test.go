package api_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/api"
	"github.com/martynvdijke/listsync/backend/internal/auth"
)

func forwardOptions(trusted ...string) api.Options {
	if len(trusted) == 0 {
		trusted = []string{"10.0.0.0/8"}
	}
	return api.Options{AuthMode: "forward", TrustedProxies: trusted}
}

func authRequest(t *testing.T, handler http.Handler, method, path, body string, remoteAddr string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, path, reader)
	request.RemoteAddr = remoteAddr
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestAuthForwardTrustedPeerAllowed(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, forwardOptions())
	recorder := authRequest(t, handler, http.MethodGet, "/api/lists", "", "10.1.2.3:5555", map[string]string{
		"remote-email": "User@Example.Test",
		"remote-name":  "  Example User ",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestAuthForwardUntrustedPeerHeaderIgnored(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, forwardOptions())
	recorder := authRequest(t, handler, http.MethodGet, "/api/lists", "", "192.0.2.10:5555", map[string]string{
		"remote-email":    "user@example.test",
		"x-listsync-user": "forged@example.test",
	})
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["detail"] != "Authentication required" {
		t.Errorf("detail = %#v", body["detail"])
	}
}

func TestAuthForwardDisallowedEmail(t *testing.T) {
	t.Setenv("OIDC_ALLOWED_EMAILS", "other@example.test, third@example.test")
	handler := newHandler(t, &fakeStore{}, forwardOptions())
	recorder := authRequest(t, handler, http.MethodGet, "/api/lists", "", "10.1.2.3:5555", map[string]string{
		"remote-email": "user@example.test",
	})
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if body := decode(t, recorder); body["detail"] != "Email not allowed" {
		t.Errorf("detail = %#v", body["detail"])
	}
}

func TestAuthForwardNavigationRedirects(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, forwardOptions())
	recorder := authRequest(t, handler, http.MethodGet, "/dashboard?tab=1", "", "192.0.2.10:5555", map[string]string{
		"Accept": "text/html,application/xhtml+xml",
	})
	if recorder.Code != http.StatusFound {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Location"); got != "/login?redirect=%2Fdashboard%3Ftab%3D1" {
		t.Errorf("location = %q", got)
	}
}

func TestAuthForwardPublicPathsAllowed(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, forwardOptions())
	for _, path := range []string{
		"/healthz",
		"/api/config/public",
		"/api/system/health",
		"/api/auth/session",
		"/firebase-messaging-sw.js",
		"/favicon.ico",
		"/robots.txt",
	} {
		recorder := authRequest(t, handler, http.MethodGet, path, "", "192.0.2.10:5555", nil)
		if recorder.Code == http.StatusUnauthorized || recorder.Code == http.StatusForbidden || recorder.Code == http.StatusFound {
			t.Errorf("%s was gated: %d %s", path, recorder.Code, recorder.Header().Get("Location"))
		}
	}
}

func TestAuthHeaderHygieneUsesTrustedIdentity(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, forwardOptions())
	recorder := authRequest(t, handler, http.MethodGet, "/api/notifications/push/status", "", "10.1.2.3:5555", map[string]string{
		"remote-email":          "real@example.test",
		"remote-name":           "Real Name",
		"x-listsync-user":       "forged@example.test",
		"x-listsync-user-name":  "Forged Name",
		"x-listsync-user-agent": "ForgedAgent",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.lastFCMCountEmail != "real@example.test" {
		t.Errorf("handler saw identity %q, want the resolved peer identity", fake.lastFCMCountEmail)
	}
}

func TestAuthLegacyProxyNeverReceivesIdentityHeaders(t *testing.T) {
	var got http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	options := forwardOptions()
	options.LegacyAPIURL = upstream.URL
	handler := newHandler(t, &fakeStore{}, options)
	recorder := authRequest(t, handler, http.MethodGet, "/api/legacy", "", "10.1.2.3:5555", map[string]string{
		"remote-email":         "real@example.test",
		"remote-name":          "Real Name",
		"x-listsync-user":      "forged@example.test",
		"x-listsync-user-name": "Forged Name",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	for _, header := range []string{"x-listsync-user", "x-listsync-user-name", "x-listsync-user-agent"} {
		if value := got.Get(header); value != "" {
			t.Errorf("%s reached legacy with %q", header, value)
		}
	}
}

func TestAuthIdentityHeadersStrippedInOffMode(t *testing.T) {
	var got http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	handler := newHandler(t, &fakeStore{}, api.Options{LegacyAPIURL: upstream.URL})
	recorder := authRequest(t, handler, http.MethodGet, "/api/legacy", "", "192.0.2.10:5555", map[string]string{
		"x-listsync-user":       "forged@example.test",
		"x-listsync-user-name":  "Forged Name",
		"x-listsync-user-agent": "ForgedAgent",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	for _, header := range []string{"x-listsync-user", "x-listsync-user-name", "x-listsync-user-agent"} {
		if value := got.Get(header); value != "" {
			t.Errorf("%s reached legacy with %q in off mode", header, value)
		}
	}
}

func TestAuthSessionOffMode(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})
	recorder := authRequest(t, handler, http.MethodGet, "/api/auth/session", "", "192.0.2.10:5555", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := decode(t, recorder)
	assertKeys(t, body, "authenticated", "oidc_enabled", "email", "name", "source", "reason")
	if body["authenticated"] != true || body["oidc_enabled"] != false || body["source"] != "disabled" {
		t.Errorf("off session = %#v", body)
	}
	if body["email"] != nil || body["name"] != nil || body["reason"] != nil {
		t.Errorf("off identity = %#v", body)
	}
}

func TestAuthSessionForwardModes(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, forwardOptions())
	recorder := authRequest(t, handler, http.MethodGet, "/api/auth/session", "", "10.1.2.3:5555", map[string]string{
		"remote-email": "User@Example.Test",
		"remote-name":  "Example User",
	})
	body := decode(t, recorder)
	if body["authenticated"] != true || body["source"] != "forward-auth" || body["email"] != "user@example.test" || body["name"] != "Example User" || body["reason"] != nil {
		t.Errorf("forward session = %#v", body)
	}

	anonymous := authRequest(t, handler, http.MethodGet, "/api/auth/session", "", "192.0.2.10:5555", nil)
	body = decode(t, anonymous)
	if body["authenticated"] != false || body["reason"] != "unauthenticated" || body["email"] != nil || body["source"] != nil {
		t.Errorf("anonymous session = %#v", body)
	}

	t.Setenv("OIDC_ALLOWED_EMAILS", "other@example.test")
	disallowedHandler := newHandler(t, &fakeStore{}, forwardOptions())
	disallowed := authRequest(t, disallowedHandler, http.MethodGet, "/api/auth/session", "", "10.1.2.3:5555", map[string]string{
		"remote-email": "user@example.test",
	})
	body = decode(t, disallowed)
	if body["authenticated"] != false || body["reason"] != "not_allowed" || body["email"] != nil {
		t.Errorf("disallowed session = %#v", body)
	}
}

func TestAuthLogoutIsPublicAndReportsForwardAuth(t *testing.T) {
	off := newHandler(t, &fakeStore{}, api.Options{})
	recorder := authRequest(t, off, http.MethodPost, "/auth/logout", "", "192.0.2.10:5555", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("off status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	assertKeys(t, body, "success", "forward_auth")
	if body["success"] != true || body["forward_auth"] != false {
		t.Errorf("off logout = %#v", body)
	}

	// An untrusted peer must still reach the public route in forward mode.
	forward := newHandler(t, &fakeStore{}, forwardOptions())
	recorder = authRequest(t, forward, http.MethodPost, "/auth/logout", "", "192.0.2.10:5555", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("forward status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body = decode(t, recorder)
	if body["success"] != true || body["forward_auth"] != true {
		t.Errorf("forward logout = %#v", body)
	}
}

func TestAuthTokenStillAcceptedForNonBrowserCallers(t *testing.T) {
	options := forwardOptions()
	options.APIToken = "secret"
	handler := newHandler(t, &fakeStore{}, options)

	unauthorised := authRequest(t, handler, http.MethodGet, "/api/lists", "", "192.0.2.10:5555", nil)
	if unauthorised.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", unauthorised.Code)
	}
	authorised := authRequest(t, handler, http.MethodGet, "/api/lists", "", "192.0.2.10:5555", map[string]string{
		"Authorization": "Bearer secret",
	})
	if authorised.Code != http.StatusOK {
		t.Fatalf("token status = %d, body = %s", authorised.Code, authorised.Body.String())
	}
}

func TestAuthCSRFProtection(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, forwardOptions())
	body := `{"list_type":"imdb","list_id":"ur1","user_id":"1"}`

	cross := authRequest(t, handler, http.MethodPost, "http://listsync.test/api/lists", body, "10.1.2.3:5555", map[string]string{
		"remote-email": "user@example.test",
		"Origin":       "https://evil.test",
	})
	if cross.Code != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, body = %s", cross.Code, cross.Body.String())
	}
	if detail := decode(t, cross)["detail"]; detail != "Cross-origin request rejected" {
		t.Errorf("cross-origin detail = %#v", detail)
	}

	same := authRequest(t, handler, http.MethodPost, "http://listsync.test/api/lists", body, "10.1.2.3:5555", map[string]string{
		"remote-email": "user@example.test",
		"Origin":       "http://listsync.test",
	})
	if same.Code != http.StatusOK {
		t.Fatalf("same-origin status = %d, body = %s", same.Code, same.Body.String())
	}
}

func TestNewRejectsForwardWithoutProxies(t *testing.T) {
	if _, err := api.New(&fakeStore{}, api.Options{AuthMode: "forward"}); err == nil {
		t.Fatal("api.New accepted forward mode without trusted proxies")
	}
	if _, err := api.New(&fakeStore{}, api.Options{AuthMode: "forward", TrustedProxies: []string{"0.0.0.0/0"}}); err == nil {
		t.Fatal("api.New accepted a catch-all trusted proxy")
	}
}

// --- Native OIDC (fake provider; no live issuer) ---

type fakeOIDCProvider struct {
	t            *testing.T
	server       *httptest.Server
	key          *rsa.PrivateKey
	mu           sync.Mutex
	nonce        string
	challenge    string
	email        string
	name         string
	failExchange bool
	badSignature bool
}

const (
	fakeOIDCClientID     = "client"
	fakeOIDCClientSecret = "secret"
	fakeOIDCKeyID        = "key"
)

func newFakeOIDCProvider(t *testing.T) *fakeOIDCProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	badKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate bad RSA key: %v", err)
	}
	provider := &fakeOIDCProvider{t: t, key: key, email: "allowed@example.test", name: "Allowed User"}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeOIDCJSON(t, w, map[string]any{
			"issuer":                                provider.server.URL,
			"authorization_endpoint":                provider.server.URL + "/authorize",
			"token_endpoint":                        provider.server.URL + "/token",
			"jwks_uri":                              provider.server.URL + "/jwks",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		writeOIDCJSON(t, w, map[string]any{"keys": []map[string]any{{
			"kty": "RSA",
			"use": "sig",
			"kid": fakeOIDCKeyID,
			"alg": "RS256",
			"n":   base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		provider.mu.Lock()
		defer provider.mu.Unlock()
		if provider.failExchange {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		clientID, secret, ok := r.BasicAuth()
		if !ok || clientID != fakeOIDCClientID || secret != fakeOIDCClientSecret {
			http.Error(w, "bad client", http.StatusUnauthorized)
			return
		}
		if provider.challenge != "" {
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != provider.challenge {
				http.Error(w, "pkce mismatch", http.StatusBadRequest)
				return
			}
		}
		claims := map[string]any{
			"iss":   provider.server.URL,
			"sub":   "subject-1",
			"aud":   fakeOIDCClientID,
			"exp":   time.Now().Add(5 * time.Minute).Unix(),
			"iat":   time.Now().Unix(),
			"nonce": provider.nonce,
			"email": provider.email,
			"name":  provider.name,
		}
		signer := provider.key
		if provider.badSignature {
			signer = badKey
		}
		writeOIDCJSON(t, w, map[string]any{
			"access_token": "access-token",
			"token_type":   "Bearer",
			"expires_in":   300,
			"id_token":     signOIDCJWT(t, signer, claims),
		})
	})
	provider.server = httptest.NewServer(mux)
	t.Cleanup(provider.server.Close)
	return provider
}

func (p *fakeOIDCProvider) config(sessionKey string, allowed []string) auth.Config {
	return auth.Config{
		Enabled:       true,
		Issuer:        p.server.URL,
		ClientID:      fakeOIDCClientID,
		ClientSecret:  fakeOIDCClientSecret,
		RedirectURI:   "http://listsync.test/auth/oidc/callback",
		Scopes:        auth.SplitList(auth.DefaultScopes),
		AllowedEmails: allowed,
		SessionKey:    sessionKey,
		SessionHours:  8,
	}
}

func signOIDCJWT(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	headerJSON, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": fakeOIDCKeyID})
	claimsJSON, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign JWT: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func writeOIDCJSON(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Errorf("encode JSON: %v", err)
	}
}

// oidcLogin drives GET /auth/oidc/login through the full API handler and
// returns the parsed transaction values plus the sealed transaction cookie.
func oidcLogin(t *testing.T, handler http.Handler, provider *fakeOIDCProvider, redirect string) (state string, cookie *http.Cookie, query url.Values) {
	t.Helper()
	path := "/auth/oidc/login"
	if redirect != "" {
		path += "?redirect=" + url.QueryEscape(redirect)
	}
	recorder := authRequest(t, handler, http.MethodGet, path, "", "192.0.2.10:5555", nil)
	if recorder.Code != http.StatusFound {
		t.Fatalf("login status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	location, err := url.Parse(recorder.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse authorization URL: %v", err)
	}
	query = location.Query()
	state = query.Get("state")
	if state == "" || query.Get("nonce") == "" || query.Get("code_challenge") == "" || query.Get("code_challenge_method") != "S256" {
		t.Fatalf("authorization parameters = %s", query.Encode())
	}
	for _, candidate := range recorder.Result().Cookies() {
		if candidate.Name == auth.TransactionCookieName {
			cookie = candidate
		}
	}
	if cookie == nil {
		t.Fatal("login did not set the transaction cookie")
	}
	provider.mu.Lock()
	provider.nonce = query.Get("nonce")
	provider.challenge = query.Get("code_challenge")
	provider.mu.Unlock()
	return state, cookie, query
}

// oidcCallback drives GET /auth/oidc/callback and returns the recorder.
func oidcCallback(t *testing.T, handler http.Handler, state string, transaction *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/auth/oidc/callback?code=code&state="+url.QueryEscape(state), nil)
	request.RemoteAddr = "192.0.2.10:5555"
	if transaction != nil {
		request.AddCookie(transaction)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func sessionCookieFrom(t *testing.T, recorder *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == auth.SessionCookieName {
			return cookie
		}
	}
	return nil
}

func TestOIDCLoginGatesAndSession(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	handler := newHandler(t, &fakeStore{}, api.Options{OIDC: provider.config(strings.Repeat("k", 32), []string{"allowed@example.test"})})

	// OIDC alone (AUTH_MODE=off) must not fall open.
	if recorder := authRequest(t, handler, http.MethodGet, "/api/lists", "", "192.0.2.10:5555", nil); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous API status = %d", recorder.Code)
	}
	navigation := authRequest(t, handler, http.MethodGet, "/dashboard", "", "192.0.2.10:5555", map[string]string{"Accept": "text/html"})
	if navigation.Code != http.StatusFound || navigation.Header().Get("Location") != "/login?redirect=%2Fdashboard" {
		t.Fatalf("anonymous navigation = %d %q", navigation.Code, navigation.Header().Get("Location"))
	}
	if recorder := authRequest(t, handler, http.MethodGet, "/api/auth/session", "", "192.0.2.10:5555", nil); recorder.Code != http.StatusOK {
		t.Fatalf("anonymous session status = %d", recorder.Code)
	}

	state, transaction, query := oidcLogin(t, handler, provider, "/dashboard?tab=1")
	if query.Get("client_id") != fakeOIDCClientID || query.Get("redirect_uri") != "http://listsync.test/auth/oidc/callback" {
		t.Fatalf("authorization query = %s", query.Encode())
	}

	cb := oidcCallback(t, handler, state, transaction)
	if cb.Code != http.StatusFound || cb.Header().Get("Location") != "/dashboard?tab=1" {
		t.Fatalf("callback = %d %q body=%s", cb.Code, cb.Header().Get("Location"), cb.Body.String())
	}
	sessionCookie := sessionCookieFrom(t, cb)
	if sessionCookie == nil || sessionCookie.Path != "/" || !sessionCookie.HttpOnly {
		t.Fatalf("session cookie = %#v", sessionCookie)
	}

	authenticated := authRequest(t, handler, http.MethodGet, "/api/lists", "", "192.0.2.10:5555", map[string]string{
		"Cookie": auth.SessionCookieName + "=" + sessionCookie.Value,
	})
	if authenticated.Code != http.StatusOK {
		t.Fatalf("authenticated API status = %d, body = %s", authenticated.Code, authenticated.Body.String())
	}

	session := authRequest(t, handler, http.MethodGet, "/api/auth/session", "", "192.0.2.10:5555", map[string]string{
		"Cookie": auth.SessionCookieName + "=" + sessionCookie.Value,
	})
	body := decode(t, session)
	if body["authenticated"] != true || body["oidc_enabled"] != true || body["source"] != "oidc" ||
		body["email"] != "allowed@example.test" || body["name"] != "Allowed User" || body["reason"] != nil {
		t.Fatalf("session = %#v", body)
	}

	logout := authRequest(t, handler, http.MethodPost, "/auth/logout", "", "192.0.2.10:5555", map[string]string{
		"Cookie": auth.SessionCookieName + "=" + sessionCookie.Value,
	})
	if logout.Code != http.StatusOK {
		t.Fatalf("logout status = %d", logout.Code)
	}
	if body := decode(t, logout); body["success"] != true || body["forward_auth"] != false {
		t.Fatalf("logout body = %#v", body)
	}
	var cleared *http.Cookie
	for _, cookie := range logout.Result().Cookies() {
		if cookie.Name == auth.SessionCookieName {
			cleared = cookie
		}
	}
	if cleared == nil || cleared.MaxAge >= 0 || cleared.Path != "/" {
		t.Fatalf("cleared cookie = %#v", cleared)
	}
}

func TestOIDCForwardCombination(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	options := forwardOptions()
	options.OIDC = provider.config(strings.Repeat("k", 32), nil)
	handler := newHandler(t, &fakeStore{}, options)

	// Forward credentials still authenticate a trusted proxy without a cookie.
	forwarded := authRequest(t, handler, http.MethodGet, "/api/lists", "", "10.1.2.3:5555", map[string]string{
		"remote-email": "user@example.test",
	})
	if forwarded.Code != http.StatusOK {
		t.Fatalf("forward credentials status = %d, body = %s", forwarded.Code, forwarded.Body.String())
	}
	untrusted := authRequest(t, handler, http.MethodGet, "/api/lists", "", "192.0.2.10:5555", nil)
	if untrusted.Code != http.StatusUnauthorized {
		t.Fatalf("untrusted anonymous status = %d", untrusted.Code)
	}

	// A valid session cookie wins even from an untrusted peer in forward mode.
	state, transaction, _ := oidcLogin(t, handler, provider, "")
	cb := oidcCallback(t, handler, state, transaction)
	sessionCookie := sessionCookieFrom(t, cb)
	if sessionCookie == nil {
		t.Fatalf("no session cookie after callback: %s", cb.Body.String())
	}
	withSession := authRequest(t, handler, http.MethodGet, "/api/lists", "", "192.0.2.10:5555", map[string]string{
		"Cookie": auth.SessionCookieName + "=" + sessionCookie.Value,
	})
	if withSession.Code != http.StatusOK {
		t.Fatalf("session cookie status = %d, body = %s", withSession.Code, withSession.Body.String())
	}
}

func TestOIDCCallbackFailuresUseLoginPage(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	handler := newHandler(t, &fakeStore{}, api.Options{OIDC: provider.config(strings.Repeat("k", 32), []string{"allowed@example.test"})})

	t.Run("wrong state", func(t *testing.T) {
		provider := newFakeOIDCProvider(t)
		handler := newHandler(t, &fakeStore{}, api.Options{OIDC: provider.config(strings.Repeat("k", 32), nil)})
		_, transaction, _ := oidcLogin(t, handler, provider, "")
		recorder := oidcCallback(t, handler, "wrong", transaction)
		if recorder.Code != http.StatusFound || recorder.Header().Get("Location") != "/login?error=invalid_state" {
			t.Fatalf("callback = %d %q", recorder.Code, recorder.Header().Get("Location"))
		}
	})

	t.Run("exchange failure", func(t *testing.T) {
		provider := newFakeOIDCProvider(t)
		provider.failExchange = true
		handler := newHandler(t, &fakeStore{}, api.Options{OIDC: provider.config(strings.Repeat("k", 32), nil)})
		state, transaction, _ := oidcLogin(t, handler, provider, "")
		recorder := oidcCallback(t, handler, state, transaction)
		if recorder.Header().Get("Location") != "/login?error=oidc" {
			t.Fatalf("callback location = %q", recorder.Header().Get("Location"))
		}
	})

	t.Run("bad signature", func(t *testing.T) {
		provider := newFakeOIDCProvider(t)
		provider.badSignature = true
		handler := newHandler(t, &fakeStore{}, api.Options{OIDC: provider.config(strings.Repeat("k", 32), nil)})
		state, transaction, _ := oidcLogin(t, handler, provider, "")
		recorder := oidcCallback(t, handler, state, transaction)
		if recorder.Header().Get("Location") != "/login?error=oidc" {
			t.Fatalf("callback location = %q", recorder.Header().Get("Location"))
		}
	})

	t.Run("denied email", func(t *testing.T) {
		provider := newFakeOIDCProvider(t)
		provider.email = "intruder@example.test"
		handler := newHandler(t, &fakeStore{}, api.Options{OIDC: provider.config(strings.Repeat("k", 32), []string{"allowed@example.test"})})
		state, transaction, _ := oidcLogin(t, handler, provider, "")
		recorder := oidcCallback(t, handler, state, transaction)
		if recorder.Header().Get("Location") != "/login?error=not_allowed" {
			t.Fatalf("callback location = %q", recorder.Header().Get("Location"))
		}
		if sessionCookieFrom(t, recorder) != nil {
			t.Fatal("denied email received a session cookie")
		}
	})

	t.Run("tampered session cookie is anonymous", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodGet, "/api/lists", nil)
		request.RemoteAddr = "192.0.2.10:5555"
		request.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "not-a-sealed-cookie"})
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("tampered cookie status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
	})
}

func TestOIDCLoginSanitisesRedirect(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	handler := newHandler(t, &fakeStore{}, api.Options{OIDC: provider.config(strings.Repeat("k", 32), nil)})
	state, transaction, _ := oidcLogin(t, handler, provider, "https://evil.example/steal")
	recorder := oidcCallback(t, handler, state, transaction)
	if location := recorder.Header().Get("Location"); location != "/" {
		t.Fatalf("callback location = %q, want /", location)
	}
}

func TestOIDCDisabledRoutesRedirectHome(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})
	for _, path := range []string{"/auth/oidc/login", "/auth/oidc/callback"} {
		recorder := authRequest(t, handler, http.MethodGet, path, "", "192.0.2.10:5555", nil)
		if recorder.Code != http.StatusFound || recorder.Header().Get("Location") != "/" {
			t.Fatalf("%s = %d %q", path, recorder.Code, recorder.Header().Get("Location"))
		}
	}
}
