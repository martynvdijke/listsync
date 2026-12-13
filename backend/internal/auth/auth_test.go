package auth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLoadConfigDefaultsWhenDisabled(t *testing.T) {
	cfg, err := LoadConfig(func(string) string { return "" })
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if cfg.Enabled {
		t.Fatal("Enabled = true, want false")
	}
	if len(cfg.Scopes) != 3 || cfg.Scopes[0] != "openid" || cfg.Scopes[1] != "profile" || cfg.Scopes[2] != "email" {
		t.Fatalf("Scopes = %#v, want openid profile email", cfg.Scopes)
	}
	if cfg.SessionHours != DefaultSessionHours {
		t.Fatalf("SessionHours = %v, want %v", cfg.SessionHours, DefaultSessionHours)
	}

	valid := map[string]string{
		"OIDC_ENABLED":          "true",
		"OIDC_ISSUER_URL":       "https://issuer.example/",
		"OIDC_CLIENT_ID":        "client",
		"OIDC_CLIENT_SECRET":    "secret",
		"OIDC_REDIRECT_URI":     "https://listsync.example/auth/oidc/callback",
		"OIDC_ALLOWED_EMAIL":    "A@Example.Test; b@example.test",
		"NUXT_SESSION_PASSWORD": strings.Repeat("x", 32),
		"OIDC_SESSION_HOURS":    "12",
	}
	cfg, err = LoadConfig(func(name string) string { return valid[name] })
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if !cfg.Enabled || cfg.Issuer != "https://issuer.example" {
		t.Fatalf("cfg = %#v", cfg)
	}
	if cfg.ClientSecret != "secret" || cfg.SessionKey != strings.Repeat("x", 32) {
		t.Fatalf("cfg = %#v", cfg)
	}
	if len(cfg.AllowedEmails) != 2 || cfg.AllowedEmails[0] != "a@example.test" || cfg.AllowedEmails[1] != "b@example.test" {
		t.Fatalf("AllowedEmails = %#v", cfg.AllowedEmails)
	}
	if cfg.SessionHours != 12 {
		t.Fatalf("SessionHours = %v", cfg.SessionHours)
	}
	if len(cfg.Scopes) != 3 {
		t.Fatalf("default scopes = %#v", cfg.Scopes)
	}
}

func TestLoadConfigValidation(t *testing.T) {
	complete := map[string]string{
		"OIDC_ENABLED":           "yes",
		"OIDC_ISSUER":            "https://issuer.example",
		"OIDC_CLIENT_ID":         "client",
		"OIDC_CLIENT_SECRET":     "secret",
		"OIDC_REDIRECT_URI":      "https://listsync.example/auth/oidc/callback",
		"LISTS_SYNC_SESSION_KEY": strings.Repeat("k", 32),
	}
	build := func(overrides map[string]string) func(string) string {
		return func(name string) string {
			if value, ok := overrides[name]; ok {
				return value
			}
			return complete[name]
		}
	}

	if _, err := LoadConfig(build(nil)); err != nil {
		t.Fatalf("complete config rejected: %v", err)
	}

	cases := []struct {
		name    string
		over    map[string]string
		wantSub string
	}{
		{"missing issuer", map[string]string{"OIDC_ISSUER": ""}, "OIDC_ISSUER"},
		{"bad issuer", map[string]string{"OIDC_ISSUER": "not-a-url"}, "absolute http(s) URL"},
		{"missing client id", map[string]string{"OIDC_CLIENT_ID": ""}, "OIDC_CLIENT_ID"},
		{"missing secret", map[string]string{"OIDC_CLIENT_SECRET": ""}, "OIDC_CLIENT_SECRET"},
		{"missing redirect", map[string]string{"OIDC_REDIRECT_URI": ""}, "OIDC_REDIRECT_URI"},
		{"bad redirect", map[string]string{"OIDC_REDIRECT_URI": "ftp://x/y"}, "absolute http(s) URL"},
		{"missing session key", map[string]string{"LISTS_SYNC_SESSION_KEY": ""}, "SESSION_KEY"},
		{"short session key", map[string]string{"LISTS_SYNC_SESSION_KEY": "short"}, "at least 32 characters"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadConfig(build(tc.over))
			if err == nil {
				t.Fatal("LoadConfig() succeeded, want error")
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %q, want substring %q", err, tc.wantSub)
			}
		})
	}
}

func TestLoadConfigSecretFile(t *testing.T) {
	path := t.TempDir() + "/secret"
	if err := os.WriteFile(path, []byte("  file-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{
		"OIDC_ENABLED":            "on",
		"OIDC_ISSUER":             "https://issuer.example",
		"OIDC_CLIENT_ID":          "client",
		"OIDC_CLIENT_SECRET_FILE": path,
		"OIDC_REDIRECT_URI":       "https://listsync.example/cb",
		"LISTS_SYNC_SESSION_KEY":  strings.Repeat("k", 32),
	}
	cfg, err := LoadConfig(func(name string) string { return values[name] })
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if cfg.ClientSecret != "file-secret" {
		t.Fatalf("ClientSecret = %q, want trimmed file contents", cfg.ClientSecret)
	}

	values["OIDC_CLIENT_SECRET_FILE"] = path + "-missing"
	if _, err := LoadConfig(func(name string) string { return values[name] }); err == nil {
		t.Fatal("LoadConfig() accepted an unreadable secret file")
	}
}

func TestEmailAllowed(t *testing.T) {
	open := Config{}
	if !open.EmailAllowed("anyone@example.test") {
		t.Fatal("empty allowlist should allow any email")
	}
	restricted := Config{AllowedEmails: []string{"allowed@example.test"}}
	if !restricted.EmailAllowed("Allowed@Example.Test") {
		t.Fatal("allowlist should match case-insensitively")
	}
	if restricted.EmailAllowed("other@example.test") {
		t.Fatal("allowlist should reject an unlisted email")
	}
}

func TestSafeRedirect(t *testing.T) {
	cases := map[string]string{
		"":                     "/",
		"/":                    "/",
		"/dashboard":           "/dashboard",
		"/dashboard?tab=1":     "/dashboard?tab=1",
		"//evil.example":       "/",
		`/\evil.example`:       "/",
		"https://evil.example": "/",
		"evil":                 "/",
		"/login":               "/",
		"/login?error=oidc":    "/",
		"/login/again":         "/",
		"/auth/oidc/login":     "/",
	}
	for input, want := range cases {
		if got := SafeRedirect(input); got != want {
			t.Errorf("SafeRedirect(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSessionCookieRoundTripAndTamper(t *testing.T) {
	authenticator := testAuthenticator(t, Config{SessionKey: strings.Repeat("k", 32), SessionHours: 8})
	session := Session{
		Email:     "user@example.test",
		Name:      "Example",
		Source:    "oidc",
		IssuedAt:  time.Now().Unix(),
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}
	recorder := httptest.NewRecorder()
	if err := authenticator.setSession(recorder, true, session); err != nil {
		t.Fatalf("setSession() error = %v", err)
	}
	cookie := recorder.Result().Cookies()[0]
	if cookie.Name != SessionCookieName || cookie.Path != "/" || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie = %#v", cookie)
	}
	if cookie.MaxAge != 8*3600 {
		t.Fatalf("MaxAge = %d, want %d", cookie.MaxAge, 8*3600)
	}

	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.AddCookie(cookie)
	decoded, err := authenticator.ResolveSession(request)
	if err != nil {
		t.Fatalf("ResolveSession() error = %v", err)
	}
	if decoded.Email != session.Email || decoded.Name != session.Name || decoded.Source != "oidc" {
		t.Fatalf("decoded = %#v", decoded)
	}

	tampered := *cookie
	tampered.Value = tamperSealedValue(t, tampered.Value)
	badRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	badRequest.AddCookie(&tampered)
	if _, err := authenticator.ResolveSession(badRequest); err != ErrInvalidSession {
		t.Fatalf("tampered cookie error = %v, want ErrInvalidSession", err)
	}

	other := testAuthenticator(t, Config{SessionKey: strings.Repeat("z", 32), SessionHours: 8})
	if _, err := other.ResolveSession(request); err != ErrInvalidSession {
		t.Fatalf("wrong-key cookie error = %v, want ErrInvalidSession", err)
	}
}

func TestSessionExpiryRejected(t *testing.T) {
	authenticator := testAuthenticator(t, Config{SessionKey: strings.Repeat("k", 32), SessionHours: 8})
	sealed, err := authenticator.sealJSON(Session{
		Email:     "user@example.test",
		Source:    "oidc",
		IssuedAt:  time.Now().Add(-2 * time.Hour).Unix(),
		ExpiresAt: time.Now().Add(-time.Hour).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.AddCookie(&http.Cookie{Name: SessionCookieName, Value: sealed})
	if _, err := authenticator.ResolveSession(request); err != ErrExpiredSession {
		t.Fatalf("error = %v, want ErrExpiredSession", err)
	}
}

func TestTransactionExpiryRejected(t *testing.T) {
	authenticator := testAuthenticator(t, Config{SessionKey: strings.Repeat("k", 32), SessionHours: 8})
	sealed, err := authenticator.sealJSON(Transaction{
		State:        "state",
		Nonce:        "nonce",
		CodeVerifier: "verifier",
		CreatedAt:    time.Now().Add(-11 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/auth/oidc/callback", nil)
	request.AddCookie(&http.Cookie{Name: TransactionCookieName, Value: sealed})
	if _, err := authenticator.readTransaction(request); err == nil {
		t.Fatal("expired transaction cookie was accepted")
	}
}

// --- Fake provider -------------------------------------------------------

const (
	testClientID     = "test-client"
	testClientSecret = "test-secret"
	testKeyID        = "test-key"
)

type fakeProvider struct {
	t            *testing.T
	server       *httptest.Server
	key          *rsa.PrivateKey
	badKey       *rsa.PrivateKey
	mu           sync.Mutex
	nonce        string
	challenge    string
	email        string
	name         string
	failExchange bool
	badSignature bool
}

func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	badKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate bad key: %v", err)
	}
	provider := &fakeProvider{t: t, key: key, badKey: badKey, email: "allowed@example.test", name: "Allowed User"}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(t, w, map[string]any{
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
		writeTestJSON(t, w, map[string]any{"keys": []map[string]any{{
			"kty": "RSA",
			"use": "sig",
			"kid": testKeyID,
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
		if !ok || clientID != testClientID || secret != testClientSecret {
			http.Error(w, "bad client", http.StatusUnauthorized)
			return
		}
		if provider.challenge != "" {
			if got := PKCEChallenge(r.Form.Get("code_verifier")); got != provider.challenge {
				http.Error(w, "pkce mismatch", http.StatusBadRequest)
				return
			}
		}
		claims := map[string]any{
			"iss":   provider.server.URL,
			"sub":   "subject-1",
			"aud":   testClientID,
			"exp":   time.Now().Add(5 * time.Minute).Unix(),
			"iat":   time.Now().Unix(),
			"nonce": provider.nonce,
			"email": provider.email,
			"name":  provider.name,
		}
		signer := provider.key
		if provider.badSignature {
			signer = provider.badKey
		}
		token := signTestJWT(t, signer, claims)
		writeTestJSON(t, w, map[string]any{
			"access_token": "access-token",
			"token_type":   "Bearer",
			"expires_in":   300,
			"id_token":     token,
		})
	})
	provider.server = httptest.NewServer(mux)
	t.Cleanup(provider.server.Close)
	return provider
}

func (p *fakeProvider) config() Config {
	return Config{
		Enabled:       true,
		Issuer:        p.server.URL,
		ClientID:      testClientID,
		ClientSecret:  testClientSecret,
		RedirectURI:   "http://listsync.test/auth/oidc/callback",
		Scopes:        SplitList(DefaultScopes),
		AllowedEmails: []string{"allowed@example.test"},
		SessionKey:    strings.Repeat("k", 32),
		SessionHours:  8,
	}
}

// login runs Login against the fake provider and returns state, nonce and the
// transaction cookie plus the recorded PKCE challenge.
func (p *fakeProvider) login(t *testing.T, authenticator *Authenticator, target string) (string, string, *http.Cookie, url.Values) {
	t.Helper()
	path := "/auth/oidc/login"
	if target != "" {
		path += "?redirect=" + url.QueryEscape(target)
	}
	recorder := httptest.NewRecorder()
	authenticator.Login(recorder, httptest.NewRequest(http.MethodGet, path, nil), false)
	if recorder.Code != http.StatusFound {
		t.Fatalf("login status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	location, err := url.Parse(recorder.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse login location: %v", err)
	}
	query := location.Query()
	state := query.Get("state")
	nonce := query.Get("nonce")
	if state == "" || nonce == "" {
		t.Fatalf("login location missing state/nonce: %s", location)
	}
	var transactionCookie *http.Cookie
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == TransactionCookieName {
			transactionCookie = cookie
		}
	}
	if transactionCookie == nil {
		t.Fatal("login did not set the transaction cookie")
	}
	p.mu.Lock()
	p.nonce = nonce
	p.challenge = query.Get("code_challenge")
	p.mu.Unlock()
	return state, nonce, transactionCookie, query
}

func callback(authenticator *Authenticator, state, code string, cookie *http.Cookie) *httptest.ResponseRecorder {
	target := "/auth/oidc/callback?code=" + url.QueryEscape(code) + "&state=" + url.QueryEscape(state)
	request := httptest.NewRequest(http.MethodGet, target, nil)
	if cookie != nil {
		request.AddCookie(cookie)
	}
	recorder := httptest.NewRecorder()
	authenticator.Callback(recorder, request, false)
	return recorder
}

func TestLoginSetsTransactionAndAuthorizationParameters(t *testing.T) {
	provider := newFakeProvider(t)
	authenticator, err := NewAuthenticator(provider.config())
	if err != nil {
		t.Fatalf("NewAuthenticator() error = %v", err)
	}

	state, nonce, cookie, query := provider.login(t, authenticator, "/dashboard?tab=1")
	if query.Get("code_challenge_method") != "S256" || query.Get("code_challenge") == "" {
		t.Fatalf("PKCE parameters = %s", query.Encode())
	}
	if PKCEChallenge(state) == "" {
		t.Fatal("unreachable")
	}
	if query.Get("client_id") != testClientID || query.Get("response_type") != "code" {
		t.Fatalf("authorization parameters = %s", query.Encode())
	}
	if query.Get("redirect_uri") != provider.config().RedirectURI {
		t.Fatalf("redirect_uri = %q", query.Get("redirect_uri"))
	}
	if !strings.Contains(query.Get("scope"), "openid") || !strings.Contains(query.Get("scope"), "email") {
		t.Fatalf("scope = %q", query.Get("scope"))
	}
	if cookie.Path != transactionCookiePath || cookie.MaxAge != 600 || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Secure {
		t.Fatalf("transaction cookie = %#v", cookie)
	}

	request := httptest.NewRequest(http.MethodGet, "/auth/oidc/callback", nil)
	request.AddCookie(cookie)
	transaction, err := authenticator.readTransaction(request)
	if err != nil {
		t.Fatalf("readTransaction() error = %v", err)
	}
	if transaction.State != state || transaction.Nonce != nonce || transaction.Redirect != "/dashboard?tab=1" {
		t.Fatalf("transaction = %#v", transaction)
	}
	if transaction.CodeVerifier == "" || PKCEChallenge(transaction.CodeVerifier) != query.Get("code_challenge") {
		t.Fatal("stored verifier does not match the authorization challenge")
	}
}

func TestLoginIgnoresAbsoluteRedirect(t *testing.T) {
	provider := newFakeProvider(t)
	authenticator, err := NewAuthenticator(provider.config())
	if err != nil {
		t.Fatal(err)
	}
	_, _, cookie, _ := provider.login(t, authenticator, "https://evil.example/steal")
	request := httptest.NewRequest(http.MethodGet, "/auth/oidc/callback", nil)
	request.AddCookie(cookie)
	transaction, err := authenticator.readTransaction(request)
	if err != nil {
		t.Fatal(err)
	}
	if transaction.Redirect != "/" {
		t.Fatalf("Redirect = %q, want /", transaction.Redirect)
	}
}

func TestCallbackSuccessWritesSession(t *testing.T) {
	provider := newFakeProvider(t)
	authenticator, err := NewAuthenticator(provider.config())
	if err != nil {
		t.Fatal(err)
	}
	state, _, cookie, _ := provider.login(t, authenticator, "/dashboard")

	recorder := callback(authenticator, state, "good-code", cookie)
	if recorder.Code != http.StatusFound {
		t.Fatalf("callback status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if location := recorder.Header().Get("Location"); location != "/dashboard" {
		t.Fatalf("callback location = %q", location)
	}
	var sessionCookie *http.Cookie
	for _, c := range recorder.Result().Cookies() {
		if c.Name == SessionCookieName {
			sessionCookie = c
		}
		if c.Name == TransactionCookieName && c.MaxAge >= 0 {
			t.Fatalf("transaction cookie was not cleared: %#v", c)
		}
	}
	if sessionCookie == nil || sessionCookie.Path != "/" || !sessionCookie.HttpOnly || sessionCookie.MaxAge != 8*3600 {
		t.Fatalf("session cookie = %#v", sessionCookie)
	}

	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.AddCookie(sessionCookie)
	session, err := authenticator.ResolveSession(request)
	if err != nil {
		t.Fatalf("ResolveSession() error = %v", err)
	}
	if session.Email != "allowed@example.test" || session.Name != "Allowed User" || session.Source != "oidc" {
		t.Fatalf("session = %#v", session)
	}
}

func TestCallbackRejections(t *testing.T) {
	newAuthenticator := func(t *testing.T, provider *fakeProvider, mutate func(*Config)) *Authenticator {
		t.Helper()
		cfg := provider.config()
		if mutate != nil {
			mutate(&cfg)
		}
		authenticator, err := NewAuthenticator(cfg)
		if err != nil {
			t.Fatalf("NewAuthenticator() error = %v", err)
		}
		return authenticator
	}

	t.Run("wrong state", func(t *testing.T) {
		provider := newFakeProvider(t)
		authenticator := newAuthenticator(t, provider, nil)
		_, _, cookie, _ := provider.login(t, authenticator, "")
		recorder := callback(authenticator, "not-the-state", "code", cookie)
		assertLoginError(t, recorder, "invalid_state")
	})

	t.Run("missing cookie", func(t *testing.T) {
		provider := newFakeProvider(t)
		authenticator := newAuthenticator(t, provider, nil)
		recorder := callback(authenticator, "state", "code", nil)
		assertLoginError(t, recorder, "invalid_state")
	})

	t.Run("tampered cookie", func(t *testing.T) {
		provider := newFakeProvider(t)
		authenticator := newAuthenticator(t, provider, nil)
		state, _, cookie, _ := provider.login(t, authenticator, "")
		cookie.Value = tamperSealedValue(t, cookie.Value)
		recorder := callback(authenticator, state, "code", cookie)
		assertLoginError(t, recorder, "invalid_state")
	})

	t.Run("wrong nonce", func(t *testing.T) {
		provider := newFakeProvider(t)
		authenticator := newAuthenticator(t, provider, nil)
		state, _, cookie, _ := provider.login(t, authenticator, "")
		provider.mu.Lock()
		provider.nonce = "different-nonce"
		provider.mu.Unlock()
		recorder := callback(authenticator, state, "code", cookie)
		assertLoginError(t, recorder, "invalid_nonce")
	})

	t.Run("exchange failure", func(t *testing.T) {
		provider := newFakeProvider(t)
		provider.failExchange = true
		authenticator := newAuthenticator(t, provider, nil)
		state, _, cookie, _ := provider.login(t, authenticator, "")
		recorder := callback(authenticator, state, "code", cookie)
		assertLoginError(t, recorder, "oidc")
	})

	t.Run("bad signature", func(t *testing.T) {
		provider := newFakeProvider(t)
		provider.badSignature = true
		authenticator := newAuthenticator(t, provider, nil)
		state, _, cookie, _ := provider.login(t, authenticator, "")
		recorder := callback(authenticator, state, "code", cookie)
		assertLoginError(t, recorder, "oidc")
	})

	t.Run("denied email", func(t *testing.T) {
		provider := newFakeProvider(t)
		provider.email = "intruder@example.test"
		authenticator := newAuthenticator(t, provider, nil)
		state, _, cookie, _ := provider.login(t, authenticator, "")
		recorder := callback(authenticator, state, "code", cookie)
		assertLoginError(t, recorder, "not_allowed")
	})

	t.Run("provider error", func(t *testing.T) {
		provider := newFakeProvider(t)
		authenticator := newAuthenticator(t, provider, nil)
		request := httptest.NewRequest(http.MethodGet, "/auth/oidc/callback?error=access_denied", nil)
		recorder := httptest.NewRecorder()
		authenticator.Callback(recorder, request, false)
		assertLoginError(t, recorder, "oidc")
	})
}

func assertLoginError(t *testing.T, recorder *httptest.ResponseRecorder, code string) {
	t.Helper()
	if recorder.Code != http.StatusFound {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	want := "/login?error=" + code
	if location := recorder.Header().Get("Location"); location != want {
		t.Fatalf("location = %q, want %q", location, want)
	}
}

// tamperSealedValue flips one ciphertext byte so decoding still succeeds but
// AES-GCM authentication must fail. Mutating the base64 text itself can be a
// no-op because trailing bits of the last character are ignored.
func tamperSealedValue(t *testing.T, value string) string {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(raw) == 0 {
		return "AAAA"
	}
	raw[len(raw)/2] ^= 0xFF
	return base64.RawURLEncoding.EncodeToString(raw)
}

func testAuthenticator(t *testing.T, cfg Config) *Authenticator {
	t.Helper()
	authenticator, err := NewAuthenticator(cfg)
	if err != nil {
		t.Fatalf("NewAuthenticator() error = %v", err)
	}
	return authenticator
}

func signTestJWT(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	header := map[string]any{"alg": "RS256", "typ": "JWT", "kid": testKeyID}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func writeTestJSON(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Errorf("encode JSON: %v", err)
	}
}

func TestSecureCookieDecision(t *testing.T) {
	trusted := func(string) bool { return true }
	untrusted := func(string) bool { return false }

	plain := httptest.NewRequest(http.MethodGet, "/", nil)
	plain.RemoteAddr = "10.0.0.1:1234"
	if Secure(plain, trusted) {
		t.Fatal("plain request from a trusted peer without X-Forwarded-Proto=https was marked secure")
	}
	plain.Header.Set("X-Forwarded-Proto", "https")
	if !Secure(plain, trusted) {
		t.Fatal("trusted peer with X-Forwarded-Proto=https was not marked secure")
	}
	if Secure(plain, untrusted) {
		t.Fatal("untrusted peer assertion was believed")
	}

	tlsRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	tlsRequest.TLS = &tls.ConnectionState{}
	if !Secure(tlsRequest, untrusted) {
		t.Fatal("direct TLS request was not marked secure")
	}
}

func TestLoginMarksCookiesSecureWhenRequestIsSecure(t *testing.T) {
	provider := newFakeProvider(t)
	authenticator, err := NewAuthenticator(provider.config())
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	authenticator.Login(recorder, httptest.NewRequest(http.MethodGet, "/auth/oidc/login", nil), true)
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == TransactionCookieName && !cookie.Secure {
			t.Fatal("secure login emitted a transaction cookie without the Secure flag")
		}
	}
}
