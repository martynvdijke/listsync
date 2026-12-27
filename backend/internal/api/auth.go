package api

import (
	"context"
	"crypto/subtle"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"

	"github.com/martynvdijke/listsync/backend/internal/auth"
)

// Authentication is resolved from the request's direct peer address. In
// "forward" mode only a peer inside LISTS_SYNC_TRUSTED_PROXIES may assert an
// identity through the remote-email/remote-name/remote-groups headers the
// reverse proxy injects. When native OIDC is enabled a valid sealed session
// cookie is also accepted (and preferred). Browser-supplied x-listsync-*
// identity headers are always stripped and re-derived.
const (
	authModeOff     = "off"
	authModeForward = "forward"

	sourceDisabled  = "disabled"
	sourceForward   = "forward-auth"
	sourceOIDC      = "oidc"
	sourceAnonymous = "anonymous"

	reasonUnauthenticated = "unauthenticated"
	reasonNotAllowed      = "not_allowed"
)

// authIdentity is the resolved caller. Allowed is independent of
// Authenticated so a known email outside OIDC_ALLOWED_EMAILS can be told apart
// from an anonymous request.
type authIdentity struct {
	Authenticated bool
	Allowed       bool
	Source        string
	Email         string
	Name          string
	Groups        []string
	Reason        string
}

type authContextKey struct{}

func identityFromContext(ctx context.Context) authIdentity {
	identity, _ := ctx.Value(authContextKey{}).(authIdentity)
	return identity
}

// parseAuthOptions normalises Options values and applies the same fail-closed
// checks as config.Load. It is called by New so direct API construction cannot
// silently weaken the gate.
func parseAuthOptions(mode string, trusted []string) (string, []netip.Prefix, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = authModeOff
	}
	switch mode {
	case authModeOff, authModeForward:
	default:
		return "", nil, &authConfigError{`LISTS_SYNC_AUTH_MODE must be "off" or "forward"`}
	}

	prefixes := make([]netip.Prefix, 0, len(trusted))
	for _, entry := range trusted {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(entry)
		if err != nil {
			return "", nil, &authConfigError{"LISTS_SYNC_TRUSTED_PROXIES entry is not a valid CIDR: " + entry}
		}
		if prefix.Bits() == 0 {
			return "", nil, &authConfigError{"LISTS_SYNC_TRUSTED_PROXIES must not contain " + entry}
		}
		prefixes = append(prefixes, prefix)
	}
	if mode == authModeForward && len(prefixes) == 0 {
		return "", nil, &authConfigError{"LISTS_SYNC_AUTH_MODE=forward requires LISTS_SYNC_TRUSTED_PROXIES"}
	}
	return mode, prefixes, nil
}

type authConfigError struct{ message string }

func (e *authConfigError) Error() string { return e.message }

// parseAllowedEmails mirrors the Nuxt splitList/lowercase handling of
// OIDC_ALLOWED_EMAILS or OIDC_ALLOWED_EMAIL.
func parseAllowedEmails() []string {
	raw := strings.TrimSpace(os.Getenv("OIDC_ALLOWED_EMAILS"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("OIDC_ALLOWED_EMAIL"))
	}
	if raw == "" {
		return nil
	}
	emails := make([]string, 0)
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	}) {
		if trimmed := strings.ToLower(strings.TrimSpace(part)); trimmed != "" {
			emails = append(emails, trimmed)
		}
	}
	return emails
}

// resolveIdentity implements the trusted-peer rule and the OIDC session cookie.
// It never reads identity from the URL or from the browser's x-listsync-*
// headers: those headers are stripped in wrap before this runs.
//
// Precedence: a valid OIDC session cookie wins; otherwise forward auth is
// consulted (forward mode only); otherwise OIDC-enabled mode returns anonymous
// so the gate cannot fall open, while OIDC-disabled "off" stays open.
func (s *server) resolveIdentity(r *http.Request) authIdentity {
	if s.oidc.Enabled() {
		session, err := s.oidc.ResolveSession(r)
		if err == nil {
			identity := authIdentity{
				Authenticated: true,
				Allowed:       true,
				Source:        sourceOIDC,
				Email:         strings.ToLower(strings.TrimSpace(session.Email)),
				Name:          strings.TrimSpace(session.Name),
			}
			if !s.emailAllowed(identity.Email) {
				identity.Allowed = false
				identity.Reason = reasonNotAllowed
			}
			return identity
		}
		if err != auth.ErrNoSession {
			s.logger.Debug("ignoring invalid OIDC session cookie", "error", err)
		}
	}

	if s.authMode == authModeForward {
		return s.resolveForwardIdentity(r)
	}

	if s.oidc.Enabled() {
		// AUTH_MODE=off must not mean open once OIDC is configured.
		return authIdentity{Source: sourceAnonymous, Reason: reasonUnauthenticated}
	}

	// Open mode has no trust boundary and therefore no identity. Handlers
	// that need one must treat the empty Email as "unknown".
	return authIdentity{
		Authenticated: true,
		Allowed:       true,
		Source:        sourceDisabled,
	}
}

func (s *server) resolveForwardIdentity(r *http.Request) authIdentity {
	if !s.peerTrusted(r.RemoteAddr) {
		return authIdentity{Source: sourceAnonymous, Reason: reasonUnauthenticated}
	}

	email := strings.ToLower(strings.TrimSpace(r.Header.Get("remote-email")))
	if email == "" {
		return authIdentity{Source: sourceAnonymous, Reason: reasonUnauthenticated}
	}

	identity := authIdentity{
		Authenticated: true,
		Allowed:       true,
		Source:        sourceForward,
		Email:         email,
		Name:          strings.TrimSpace(r.Header.Get("remote-name")),
		Groups:        splitGroups(r.Header.Get("remote-groups")),
	}
	if !s.emailAllowed(email) {
		identity.Allowed = false
		identity.Reason = reasonNotAllowed
	}
	return identity
}

// emailAllowed applies OIDC_ALLOWED_EMAILS (already lowercased). An empty list
// allows any email.
func (s *server) emailAllowed(email string) bool {
	if len(s.allowedEmails) == 0 {
		return true
	}
	email = strings.ToLower(strings.TrimSpace(email))
	for _, candidate := range s.allowedEmails {
		if candidate == email {
			return true
		}
	}
	return false
}

func (s *server) oidcEnabled() bool {
	return s.oidc.Enabled()
}

func splitGroups(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	groups := make([]string, 0)
	for _, part := range strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ';'
	}) {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			groups = append(groups, trimmed)
		}
	}
	return groups
}

// peerTrusted reports whether the direct peer address falls inside a trusted
// proxy CIDR. RemoteAddr is the only input: forwarding headers are ignored
// until the peer itself is trusted.
func (s *server) peerTrusted(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	host = strings.Trim(host, "[]")
	address, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	address = address.Unmap()
	for _, prefix := range s.trustedProxies {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

// identityHeaders are stripped from every inbound request in wrap before
// routing, so neither a browser nor an untrusted peer can impersonate a user
// through them. They are deleted unconditionally and never re-emitted: the
// resolved identity travels in the request context instead of in headers, so
// no downstream handler (including the legacy proxy) can be spoofed.
var identityHeaders = []string{
	"x-listsync-user",
	"x-listsync-user-name",
	"x-listsync-user-agent",
}

func stripIdentityHeaders(r *http.Request) {
	for _, header := range identityHeaders {
		r.Header.Del(header)
	}
}

// isPublicPath reports the paths that never require an identity in forward
// mode. It mirrors the Nuxt middleware's isPublicPath.
func isPublicPath(path string) bool {
	switch path {
	case "/healthz", "/login", "/auth", "/firebase-messaging-sw.js", "/favicon.ico", "/robots.txt":
		return true
	}
	if strings.HasPrefix(path, "/login/") || strings.HasPrefix(path, "/auth/") || strings.HasPrefix(path, "/_nuxt/") {
		return true
	}
	return false
}

// isPublicAPIPath exempts the three API routes that must answer before login.
func isPublicAPIPath(path string) bool {
	switch path {
	case "/api/system/health", "/api/auth/session", "/api/config/public":
		return true
	}
	return false
}

func isNavigation(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html")
}

// tokenValid reports whether a constant-time Bearer token matches the configured
// API token. An unconfigured token never matches.
func (s *server) tokenValid(r *http.Request) bool {
	if s.token == "" {
		return false
	}
	scheme, value, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(strings.TrimSpace(value)), []byte(s.token)) == 1
}

// mcpTokenValid reports whether the request carries a constant-time Bearer
// match for either the dedicated MCP token or the general API token. An
// unconfigured token never matches. Only the Authorization header is consulted:
// cookies, OIDC sessions and forward-auth identity headers are ignored.
func (s *server) mcpTokenValid(r *http.Request) bool {
	scheme, value, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	token := strings.TrimSpace(value)
	if token == "" {
		return false
	}
	matched := false
	for _, candidate := range []string{s.mcpToken, s.token} {
		if candidate != "" && subtle.ConstantTimeCompare([]byte(token), []byte(candidate)) == 1 {
			matched = true
		}
	}
	return matched
}

// authGate applies the OIDC and forward-auth rules. It returns false when it
// has already written a response.
func (s *server) authGate(w http.ResponseWriter, r *http.Request, identity authIdentity) bool {
	// POST /api/mcp is machine-to-machine only: a static bearer token is the
	// sole credential, even when OIDC or forward auth gates the rest of the
	// app. It never redirects and never accepts a browser session.
	if r.URL.Path == "/api/mcp" {
		if s.mcpTokenValid(r) {
			return true
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(w, http.StatusUnauthorized, rpcResponse{
			JSONRPC: "2.0",
			ID:      rpcNullID,
			Error:   &rpcError{Code: -32001, Message: "unauthorized"},
		})
		return false
	}

	tokenOK := s.tokenValid(r)
	gating := s.authMode == authModeForward || s.oidc.Enabled()

	if !gating {
		// OIDC disabled, forward auth disabled: only /api/* is token-protected,
		// and only when a token is configured.
		if s.token != "" && strings.HasPrefix(r.URL.Path, "/api/") && !isPublicAPIPath(r.URL.Path) && !tokenOK {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "Missing or invalid API token")
			return false
		}
		return true
	}

	if s.crossOriginRequest(r) {
		writeError(w, http.StatusForbidden, "Cross-origin request rejected")
		return false
	}

	if isPublicPath(r.URL.Path) || isPublicAPIPath(r.URL.Path) {
		return true
	}

	if strings.HasPrefix(r.URL.Path, "/api/") {
		if tokenOK {
			return true
		}
		if !identity.Authenticated {
			writeError(w, http.StatusUnauthorized, "Authentication required")
			return false
		}
		if !identity.Allowed {
			writeError(w, http.StatusForbidden, "Email not allowed")
			return false
		}
		return true
	}

	if isNavigation(r) {
		if tokenOK {
			return true
		}
		if !identity.Authenticated {
			redirectToLogin(w, r, false)
			return false
		}
		if !identity.Allowed {
			redirectToLogin(w, r, true)
			return false
		}
	}
	return true
}

// crossOriginRequest rejects state-changing API calls carrying a foreign
// Origin. Requests without an Origin (CLI, server-to-server) are allowed.
func (s *server) crossOriginRequest(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return false
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" {
		return true
	}
	return !strings.EqualFold(parsed.Host, r.Host)
}

// redirectToLogin sends a browser navigation to the login page, preserving the
// requested path and query exactly as the Nuxt middleware does.
func redirectToLogin(w http.ResponseWriter, r *http.Request, notAllowed bool) {
	target := "/login?redirect=" + url.QueryEscape(r.URL.RequestURI())
	if notAllowed {
		target += "&error=not_allowed"
	}
	http.Redirect(w, r, target, http.StatusFound)
}

// handleAuthLogout serves POST /auth/logout. Forward auth is owned by the
// reverse proxy and "off" mode has no server-side state; OIDC sessions are
// destroyed by expiring the sealed cookie. The JSON body stays the same for the
// static client.
func (s *server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	identity := identityFromContext(r.Context())
	if s.oidc.Enabled() {
		s.oidc.ClearSession(w, s.secureRequest(r))
	}
	summary := "User signed out"
	if identity.Email != "" {
		summary = identity.Email + " signed out"
	}
	s.recordAudit(r, auditEvent{
		Action:     "auth.logout",
		EntityType: "user",
		EntityID:   identity.Email,
		Summary:    summary,
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"success":      true,
		"forward_auth": s.authMode == authModeForward,
	})
}

// handleOIDCLogin serves GET /auth/oidc/login.
func (s *server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	s.oidc.Login(w, r, s.secureRequest(r))
}

// handleOIDCCallback serves GET /auth/oidc/callback.
func (s *server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	s.oidc.Callback(w, r, s.secureRequest(r))
}

// secureRequest reports whether cookies set for this request should carry the
// Secure flag: TLS directly, or a trusted reverse proxy asserting
// X-Forwarded-Proto=https.
func (s *server) secureRequest(r *http.Request) bool {
	return auth.Secure(r, s.peerTrusted)
}

// handleAuthSession serves GET /api/auth/session, mirroring the Nuxt route's
// shape (and its null identity for anonymous/not-allowed callers).
func (s *server) handleAuthSession(w http.ResponseWriter, r *http.Request) {
	identity := identityFromContext(r.Context())
	oidcEnabled := s.oidc.Enabled()

	authenticated := identity.Authenticated && identity.Allowed
	var email, name, source, reason any
	if authenticated {
		// The disabled mode reports no identity, matching the Nuxt route.
		if identity.Source != sourceDisabled {
			if identity.Email != "" {
				email = identity.Email
			}
			if identity.Name != "" {
				name = identity.Name
			}
		}
		if identity.Source != "" {
			source = identity.Source
		}
	}
	if identity.Reason != "" {
		reason = identity.Reason
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": authenticated,
		"oidc_enabled":  oidcEnabled,
		"email":         email,
		"name":          name,
		"source":        source,
		"reason":        reason,
	})
}
