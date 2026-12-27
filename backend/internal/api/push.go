package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/martynvdijke/listsync/backend/internal/fcm"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

// maxPushTokenLength is the Python service's _MAX_TOKEN_LENGTH.
const maxPushTokenLength = 4096

// pushCaller returns the identity the auth gate resolved for this request.
// Identity never comes from a browser-settable header: wrap strips
// x-listsync-* and stores the trusted result in the request context. An empty
// Email means the identity is unknown (auth mode off, or forward mode without
// a trusted peer).
func pushCaller(r *http.Request) authIdentity {
	return identityFromContext(r.Context())
}

// readPushPayload decodes a JSON object body the way the Python routers do: an
// unparseable body becomes an empty object, while a non-object value is
// rejected. A nil payload means the caller should return a 400.
func readPushPayload(r *http.Request) (map[string]any, bool) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return map[string]any{}, true
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return map[string]any{}, true
	}

	var payload any
	if err := json.Unmarshal(body, &payload); err != nil {
		return map[string]any{}, true
	}
	object, ok := payload.(map[string]any)
	if !ok {
		return nil, false
	}
	return object, true
}

// pushToken validates and normalises the registration token from a payload.
// It returns the token and, when invalid, the exact Python error detail.
func pushToken(payload map[string]any) (string, string) {
	token := payloadString(payload["token"])
	token = strings.TrimSpace(token)
	if token == "" {
		return "", "A push registration token is required"
	}
	if utf8.RuneCountInString(token) > maxPushTokenLength {
		return "", "Push registration token is too long"
	}
	return token, ""
}

// payloadString reproduces Python's str(payload.get("token") or "") closely
// enough for the string tokens real clients send.
func payloadString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	default:
		return fmt.Sprint(typed)
	}
}

// pushUserAgent is the real User-Agent of the registering browser, truncated
// to 400 characters like the Python router. It is read from the request only:
// a client-supplied header or payload field must never be trusted.
func pushUserAgent(r *http.Request) string {
	runes := []rune(r.UserAgent())
	if len(runes) > 400 {
		runes = runes[:400]
	}
	return string(runes)
}

func environment(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func truthyEnvironment(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// pushServiceAccountFile is fcm._service_account_file().
func pushServiceAccountFile() string { return fcm.ServiceAccountFile() }

func pushEnabled() bool { return fcm.Enabled() }

func pushConfigured() bool { return fcm.Configured() }

// pushConfigurationError mirrors fcm.configuration_error, returning nil when push
// is ready. The Firebase lazy-init error is not reproduced: the Go service never
// initialises the Admin SDK.
func pushConfigurationError() *string { return fcm.ConfigurationError() }

// handlePushStatus serves GET /api/notifications/push/status.
func (s *server) handlePushStatus(w http.ResponseWriter, r *http.Request) {
	identity := pushCaller(r)
	email := identity.Email

	counts, err := s.store.FCMTokenCounts(r.Context(), email)
	if err != nil {
		s.internalError(w, r, "load push token counts", err)
		return
	}

	userTokenCount := counts.UserTokens
	if email == "" {
		// Unknown identity: FCMTokenCounts("") only returns the total, which is
		// exactly the pool this caller can affect.
		userTokenCount = counts.Total
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":          pushEnabled(),
		"configured":       pushConfigured(),
		"project_id":       environment("FCM_PROJECT_ID", "apps-c1341"),
		"vapid_public_key": strings.TrimSpace(os.Getenv("FCM_VAPID_PUBLIC_KEY")),
		"error":            pushConfigurationError(),
		"token_count":      counts.Total,
		"user_token_count": userTokenCount,
		"identity_known":   email != "",
	})
}

// handlePushRegister serves POST /api/notifications/push/register.
func (s *server) handlePushRegister(w http.ResponseWriter, r *http.Request) {
	payload, ok := readPushPayload(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	token, detail := pushToken(payload)
	if detail != "" {
		writeError(w, http.StatusBadRequest, detail)
		return
	}

	identity := pushCaller(r)
	if err := s.store.RegisterFCMToken(r.Context(), store.FCMTokenRegistration{
		Token:     token,
		UserEmail: identity.Email,
		UserName:  identity.Name,
		UserAgent: pushUserAgent(r),
	}); err != nil {
		s.logger.Error("store push registration", "error", err)
		writeError(w, http.StatusInternalServerError, "Could not store the push registration")
		return
	}

	counts, err := s.store.FCMTokenCounts(r.Context(), identity.Email)
	if err != nil {
		s.internalError(w, r, "load push token counts", err)
		return
	}
	tokenCount := counts.Total
	if identity.Email != "" {
		tokenCount = counts.UserTokens
	}

	s.recordAudit(r, auditEvent{
		Action:     "push.register",
		EntityType: "push_device",
		EntityID:   identity.Email,
		Summary:    fmt.Sprintf("%s registered a push device", s.actorLabel(r)),
		Metadata: map[string]any{
			"identity_known": identity.Email != "",
			"token_count":    tokenCount,
		},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"success":        true,
		"token_count":    tokenCount,
		"identity_known": identity.Email != "",
	})
}

// handlePushUnregister serves POST /api/notifications/push/unregister.
func (s *server) handlePushUnregister(w http.ResponseWriter, r *http.Request) {
	payload, ok := readPushPayload(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	token, detail := pushToken(payload)
	if detail != "" {
		writeError(w, http.StatusBadRequest, detail)
		return
	}

	email := pushCaller(r).Email
	removed, err := s.store.UnregisterFCMToken(r.Context(), token, email)
	if err != nil {
		s.internalError(w, r, "unregister push token", err)
		return
	}

	s.recordAudit(r, auditEvent{
		Action:     "push.unregister",
		EntityType: "push_device",
		EntityID:   email,
		Summary:    fmt.Sprintf("%s unregistered %d push device(s)", s.actorLabel(r), removed),
		Metadata: map[string]any{
			"removed":        removed,
			"identity_known": email != "",
		},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"removed": removed,
	})
}
