package api

import (
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/auth"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

// auditState travels on the request context so an explicit rich audit event can
// mark the request as already audited; wrap then skips its generic fallback row.
type auditState struct {
	audited bool
}

type auditContextKey struct{}

func auditStateFromContext(r *http.Request) *auditState {
	state, _ := r.Context().Value(auditContextKey{}).(*auditState)
	return state
}

// auditEvent is one explicit audit record a handler wants persisted. Metadata
// must be built from an allow-list of safe fields: never request bodies, tokens,
// cookies, API keys or configuration secrets.
type auditEvent struct {
	Action     string
	EntityType string
	EntityID   string
	Summary    string
	Metadata   map[string]any
	Outcome    string
	HTTPStatus int

	// Optional actor override (used for login attempts before a session exists).
	HasActor      bool
	ActorType     string
	ActorID       string
	ActorUsername string
	ActorName     string
	ActorRole     string
	AuthMethod    string
}

// recordAudit persists one audit row and marks the request as audited. Audit
// failures are logged but never fail the business request.
func (s *server) recordAudit(r *http.Request, event auditEvent) {
	if s.store == nil || event.Action == "" {
		return
	}
	state := auditStateFromContext(r)
	if state != nil {
		state.audited = true
	}

	actorType, actorID, username, name, authMethod := s.auditActor(r)
	if event.HasActor {
		actorType = event.ActorType
		actorID = event.ActorID
		username = event.ActorUsername
		name = event.ActorName
		authMethod = event.AuthMethod
	}

	metadata := "{}"
	if len(event.Metadata) > 0 {
		if encoded, err := json.Marshal(event.Metadata); err == nil {
			metadata = string(encoded)
		}
	}

	outcome := strings.TrimSpace(event.Outcome)
	if outcome == "" {
		switch {
		case event.HTTPStatus >= 200 && event.HTTPStatus < 300:
			outcome = "success"
		case event.HTTPStatus == http.StatusUnauthorized || event.HTTPStatus == http.StatusForbidden:
			outcome = "denied"
		case event.HTTPStatus == 0:
			outcome = "success"
		default:
			outcome = "failure"
		}
	}

	entry := store.AuditEntry{
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
		ActorType:     actorType,
		ActorID:       actorID,
		ActorUsername: username,
		ActorName:     name,
		ActorRole:     event.ActorRole,
		AuthMethod:    authMethod,
		IP:            s.clientIP(r),
		UserAgent:     truncateUserAgent(r.UserAgent()),
		Action:        event.Action,
		EntityType:    event.EntityType,
		EntityID:      event.EntityID,
		Summary:       event.Summary,
		Metadata:      metadata,
		Outcome:       outcome,
		Status:        outcome,
		HTTPStatus:    event.HTTPStatus,
	}
	if _, err := s.store.RecordAudit(r.Context(), entry); err != nil {
		s.logger.Warn("record audit event", "action", event.Action, "error", err)
	}
}

// auditActor resolves the actor snapshot and auth method for a request. A
// bearer token wins over browser identity; identity comes from the context
// resolved in wrap, never from browser-settable headers.
func (s *server) auditActor(r *http.Request) (actorType, actorID, username, name, authMethod string) {
	if r.URL.Path == "/api/mcp" && s.mcpTokenValid(r) {
		return "api_token", "mcp-token", "mcp-token", "MCP token", "api_token"
	}
	if s.tokenValid(r) {
		return "api_token", "api-token", "api-token", "API token", "api_token"
	}

	identity := identityFromContext(r.Context())
	authMethod = "none"
	switch identity.Source {
	case sourceOIDC:
		authMethod = "oidc"
	case sourceForward:
		authMethod = "forward"
	}

	if identity.Email != "" {
		actorType = "user"
		username = identity.Email
		actorID = identity.Email
		name = strings.TrimSpace(identity.Name)
		if name == "" {
			name = identity.Email
		}
		return actorType, actorID, username, name, authMethod
	}

	if identity.Authenticated && identity.Allowed && identity.Source == sourceDisabled {
		// Open mode has no trust boundary and no identity.
		return "anonymous", "", "", "", "none"
	}
	if identity.Name != "" {
		actorType = "user"
		name = identity.Name
		return actorType, "", "", name, authMethod
	}
	return "anonymous", "", "", "", "none"
}

// clientIP returns the client address. Forwarding headers are only consulted
// when the direct peer is inside the configured trusted-proxy CIDRs; an
// untrusted peer can never spoof its address with X-Forwarded-For.
func (s *server) clientIP(r *http.Request) string {
	host := r.RemoteAddr
	if parsedHost, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		host = parsedHost
	}
	host = strings.Trim(host, "[]")

	if s.peerTrusted(r.RemoteAddr) {
		if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
			first := strings.TrimSpace(strings.Split(forwarded, ",")[0])
			if address, err := netip.ParseAddr(first); err == nil {
				return address.Unmap().String()
			}
		}
		if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
			if address, err := netip.ParseAddr(realIP); err == nil {
				return address.Unmap().String()
			}
		}
	}
	return host
}

func truncateUserAgent(value string) string {
	runes := []rune(value)
	if len(runes) > 400 {
		runes = runes[:400]
	}
	return string(runes)
}

// isMutatingRequest reports methods that change state and the few GET routes
// that do the same (OIDC login/callback).
func isMutatingRequest(r *http.Request) bool {
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	case http.MethodGet:
		switch r.URL.Path {
		case "/auth/oidc/login", "/auth/oidc/callback":
			return true
		}
	}
	return false
}

// fallbackAuditAction derives a stable action from method and route template,
// e.g. "http.post.api.lists".
func fallbackAuditAction(method, pattern string) string {
	route := strings.TrimSpace(pattern)
	if space := strings.IndexByte(route, ' '); space >= 0 {
		route = strings.TrimSpace(route[space+1:])
	}
	route = strings.Trim(route, "/")
	route = strings.NewReplacer("/", ".", "{", "", "}", "", "-", "_").Replace(route)
	if route == "" {
		route = "unknown"
	}
	return "http." + strings.ToLower(method) + "." + route
}

// handleAuthAuditEvent is the sink for OIDC authenticator events.
func (s *server) handleAuthAuditEvent(r *http.Request, event auth.AuditEvent) {
	action := event.Action
	if action == "" {
		action = "auth.login.failure"
	}
	eventOutcome := event.Outcome
	if eventOutcome == "" {
		eventOutcome = "success"
	}
	audit := auditEvent{
		Action:     action,
		EntityType: "user",
		Outcome:    eventOutcome,
		HTTPStatus: http.StatusFound,
		HasActor:   true,
	}
	metadata := map[string]any{}
	if event.Reason != "" {
		metadata["reason"] = event.Reason
	}
	if len(metadata) > 0 {
		audit.Metadata = metadata
	}

	if event.Email != "" {
		name := strings.TrimSpace(event.Name)
		if name == "" {
			name = event.Email
		}
		audit.ActorType = "user"
		audit.ActorID = event.Email
		audit.ActorUsername = event.Email
		audit.ActorName = name
		audit.AuthMethod = "oidc"
		audit.EntityID = event.Email
		if eventOutcome == "success" {
			audit.Summary = event.Email + " signed in via OIDC"
		} else {
			audit.Summary = "OIDC sign-in for " + event.Email + " failed"
			if event.Reason != "" {
				audit.Summary += " (" + event.Reason + ")"
			}
		}
	} else {
		audit.ActorType = "anonymous"
		audit.ActorUsername = ""
		audit.AuthMethod = "oidc"
		if action == "auth.oidc.login.start" {
			audit.Summary = "OIDC sign-in started"
		} else {
			audit.Summary = "OIDC sign-in failed"
			if event.Reason != "" {
				audit.Summary += " (" + event.Reason + ")"
			}
		}
	}
	s.recordAudit(r, audit)
}

// handleAuditList serves GET /api/audit: authenticated read access to the audit
// trail, newest first, with filters actor/action/entity_type/entity_id/ip/
// status/from/to/limit/offset.
func (s *server) handleAuditList(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	q := store.AuditQuery{
		Actor:      query.Get("actor"),
		Action:     query.Get("action"),
		EntityType: query.Get("entity_type"),
		EntityID:   query.Get("entity_id"),
		IP:         query.Get("ip"),
		Status:     firstQuery(query.Get("status"), query.Get("outcome")),
		From:       query.Get("from"),
		To:         query.Get("to"),
	}
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 200 {
			writeError(w, http.StatusBadRequest, "limit must be between 1 and 200")
			return
		}
		q.Limit = parsed
	}
	if raw := strings.TrimSpace(query.Get("offset")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, "offset must be zero or greater")
			return
		}
		q.Offset = parsed
	}

	page, err := s.store.ListAudit(r.Context(), q)
	if err != nil {
		s.internalError(w, r, "list audit log", err)
		return
	}

	entries := make([]map[string]any, 0, len(page.Entries))
	for _, entry := range page.Entries {
		var metadata any = map[string]any{}
		if strings.TrimSpace(entry.Metadata) != "" {
			var decoded any
			if err := json.Unmarshal([]byte(entry.Metadata), &decoded); err == nil {
				metadata = decoded
			}
		}
		entries = append(entries, map[string]any{
			"id":             entry.ID,
			"created_at":     entry.CreatedAt,
			"actor_type":     entry.ActorType,
			"actor_id":       entry.ActorID,
			"actor_username": entry.ActorUsername,
			"actor_name":     entry.ActorName,
			"actor_role":     entry.ActorRole,
			"auth_method":    entry.AuthMethod,
			"ip":             entry.IP,
			"user_agent":     entry.UserAgent,
			"action":         entry.Action,
			"entity_type":    entry.EntityType,
			"entity_id":      entry.EntityID,
			"summary":        entry.Summary,
			"metadata":       metadata,
			"outcome":        entry.Outcome,
			"status":         entry.Status,
			"http_status":    entry.HTTPStatus,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"entries": entries,
		"total":   page.Total,
		"limit":   page.Limit,
		"offset":  page.Offset,
	})
}

func firstQuery(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// actorLabel is a short human-readable actor label for summaries.
func (s *server) actorLabel(r *http.Request) string {
	_, _, username, name, _ := s.auditActor(r)
	if name != "" {
		return name
	}
	if username != "" {
		return username
	}
	return "anonymous"
}
