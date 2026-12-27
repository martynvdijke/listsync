package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// redirectLoginError sends the browser to the static login page with a short
// error code. The page owns the wording; no internals are exposed.
func redirectLoginError(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/login?error="+url.QueryEscape(code), http.StatusFound)
}

// SafeRedirect mirrors the Nuxt safeRedirect: only same-origin absolute paths
// are honoured. Absolute URLs, protocol-relative URLs, login/auth endpoints and
// anything that does not start with a single "/" fall back to "/".
func SafeRedirect(value string) string {
	if value == "" {
		return "/"
	}
	if !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || strings.HasPrefix(value, `/\`) {
		return "/"
	}
	if value == "/login" || strings.HasPrefix(value, "/login?") || strings.HasPrefix(value, "/login/") {
		return "/"
	}
	if strings.HasPrefix(value, "/auth/") {
		return "/"
	}
	return value
}

func randomToken(bytes int) (string, error) {
	buffer := make([]byte, bytes)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

// PKCEChallenge is the S256 challenge for a verifier: base64url(sha256(verifier)).
func PKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Login serves GET /auth/oidc/login. It stores state, nonce, PKCE verifier and
// the post-login target in a sealed 10-minute cookie and redirects to the
// provider's authorization endpoint.
func (a *Authenticator) Login(w http.ResponseWriter, r *http.Request, secure bool) {
	if !a.Enabled() {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	a.emit(r, AuditEvent{Action: "auth.oidc.login.start", Outcome: "success"})

	state, err := randomToken(32)
	if err != nil {
		slog.Error("OIDC login: could not generate state", "error", err)
		a.emit(r, AuditEvent{Action: "auth.login.failure", Reason: "oidc_state", Outcome: "failure"})
		redirectLoginError(w, r, "oidc")
		return
	}
	nonce, err := randomToken(32)
	if err != nil {
		slog.Error("OIDC login: could not generate nonce", "error", err)
		redirectLoginError(w, r, "oidc")
		return
	}
	verifier, err := randomToken(64)
	if err != nil {
		slog.Error("OIDC login: could not generate PKCE verifier", "error", err)
		redirectLoginError(w, r, "oidc")
		return
	}

	transaction := Transaction{
		State:        state,
		Nonce:        nonce,
		CodeVerifier: verifier,
		Redirect:     SafeRedirect(r.URL.Query().Get("redirect")),
		CreatedAt:    time.Now().Unix(),
	}
	if err := a.setTransaction(w, secure, transaction); err != nil {
		slog.Error("OIDC login: could not seal transaction cookie", "error", err)
		a.emit(r, AuditEvent{Action: "auth.login.failure", Reason: "oidc_cookie", Outcome: "failure"})
		redirectLoginError(w, r, "oidc")
		return
	}

	authorizationURL := a.oauth.AuthCodeURL(
		state,
		oauth2.SetAuthURLParam("nonce", nonce),
		oauth2.SetAuthURLParam("code_challenge", PKCEChallenge(verifier)),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
	)
	http.Redirect(w, r, authorizationURL, http.StatusFound)
}

// Callback serves GET /auth/oidc/callback. Every failure lands on the login page
// with a short code; the underlying error is logged server-side only.
func (a *Authenticator) Callback(w http.ResponseWriter, r *http.Request, secure bool) {
	if !a.Enabled() {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}

	if providerError := r.URL.Query().Get("error"); providerError != "" {
		slog.Warn("OIDC provider returned an error", "error", providerError)
		a.emit(r, AuditEvent{Action: "auth.login.failure", Reason: "provider_error", Outcome: "failure"})
		redirectLoginError(w, r, "oidc")
		return
	}

	transaction, err := a.readTransaction(r)
	a.clearTransaction(w, secure)
	if err != nil || r.URL.Query().Get("state") != transaction.State {
		slog.Warn("OIDC callback rejected: missing, expired or mismatched transaction", "error", err)
		a.emit(r, AuditEvent{Action: "auth.login.failure", Reason: "invalid_state", Outcome: "failure"})
		redirectLoginError(w, r, "invalid_state")
		return
	}

	token, err := a.oauth.Exchange(
		r.Context(),
		r.URL.Query().Get("code"),
		oauth2.SetAuthURLParam("code_verifier", transaction.CodeVerifier),
	)
	if err != nil {
		slog.Error("OIDC callback: code exchange failed", "error", err)
		a.emit(r, AuditEvent{Action: "auth.login.failure", Reason: "token_exchange", Outcome: "failure"})
		redirectLoginError(w, r, "oidc")
		return
	}

	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		slog.Error("OIDC callback: token response had no id_token")
		a.emit(r, AuditEvent{Action: "auth.login.failure", Reason: "missing_id_token", Outcome: "failure"})
		redirectLoginError(w, r, "oidc")
		return
	}
	idToken, err := a.verifier.Verify(r.Context(), rawIDToken)
	if err != nil {
		slog.Error("OIDC callback: id_token verification failed", "error", err)
		a.emit(r, AuditEvent{Action: "auth.login.failure", Reason: "id_token_invalid", Outcome: "failure"})
		redirectLoginError(w, r, "oidc")
		return
	}
	if idToken.Nonce != transaction.Nonce {
		slog.Warn("OIDC callback rejected: nonce mismatch")
		a.emit(r, AuditEvent{Action: "auth.login.failure", Reason: "invalid_nonce", Outcome: "failure"})
		redirectLoginError(w, r, "invalid_nonce")
		return
	}

	var claims struct {
		Email             string `json:"email"`
		Name              string `json:"name"`
		PreferredUsername string `json:"preferred_username"`
	}
	if err := idToken.Claims(&claims); err != nil {
		slog.Error("OIDC callback: could not decode id_token claims", "error", err)
		a.emit(r, AuditEvent{Action: "auth.login.failure", Reason: "invalid_claims", Outcome: "failure"})
		redirectLoginError(w, r, "oidc")
		return
	}

	email := strings.ToLower(strings.TrimSpace(claims.Email))
	if email == "" {
		slog.Warn("OIDC login rejected: provider did not return an email address")
		a.emit(r, AuditEvent{Action: "auth.login.failure", Reason: "no_email", Outcome: "failure"})
		redirectLoginError(w, r, "no_email")
		return
	}
	if !a.cfg.EmailAllowed(email) {
		slog.Warn("OIDC login rejected for unlisted email", "email", email)
		a.emit(r, AuditEvent{Action: "auth.login.failure", Email: email, Name: strings.TrimSpace(claims.Name), Reason: "not_allowed", Outcome: "denied"})
		redirectLoginError(w, r, "not_allowed")
		return
	}

	name := strings.TrimSpace(claims.Name)
	if name == "" {
		name = strings.TrimSpace(claims.PreferredUsername)
	}

	issuedAt := time.Now()
	session := Session{
		Email:     email,
		Name:      name,
		Source:    "oidc",
		IssuedAt:  issuedAt.Unix(),
		ExpiresAt: issuedAt.Add(time.Duration(a.cfg.SessionHours * float64(time.Hour))).Unix(),
	}
	if err := a.setSession(w, secure, session); err != nil {
		slog.Error("OIDC callback: could not seal session cookie", "error", err)
		a.emit(r, AuditEvent{Action: "auth.login.failure", Email: email, Name: name, Reason: "session_cookie", Outcome: "failure"})
		redirectLoginError(w, r, "oidc")
		return
	}

	a.emit(r, AuditEvent{Action: "auth.oidc.callback.success", Email: email, Name: name, Outcome: "success"})
	http.Redirect(w, r, SafeRedirect(transaction.Redirect), http.StatusFound)
}
