package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/martynvdijke/listsync/backend/internal/store"
)

// maxPushTokenLength is the Python service's _MAX_TOKEN_LENGTH.
const maxPushTokenLength = 4096

// pushIdentity reads the identity the Nuxt server proxy injects. The browser
// never supplies these headers directly.
func pushIdentity(r *http.Request) (email, name string) {
	email = strings.ToLower(strings.TrimSpace(r.Header.Get("x-listsync-user")))
	name = strings.TrimSpace(r.Header.Get("x-listsync-user-name"))
	return email, name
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

// pushUserAgent is the x-listsync-user-agent header, falling back to the payload
// user_agent, truncated to 400 characters like the Python router.
func pushUserAgent(r *http.Request, payload map[string]any) string {
	value := r.Header.Get("x-listsync-user-agent")
	if value == "" {
		value = payloadString(payload["user_agent"])
	}
	runes := []rune(value)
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
func pushServiceAccountFile() string {
	if value := strings.TrimSpace(os.Getenv("FCM_SERVICE_ACCOUNT_FILE")); value != "" {
		return value
	}
	return strings.TrimSpace(os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"))
}

func pushEnabled() bool {
	return truthyEnvironment("FCM_ENABLED")
}

func pushConfigured() bool {
	if !pushEnabled() {
		return false
	}
	path := pushServiceAccountFile()
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// pushConfigurationError mirrors fcm.configuration_error, returning nil when push
// is ready. The Firebase lazy-init error is not reproduced: the Go service never
// initialises the Admin SDK.
func pushConfigurationError() *string {
	message := ""
	switch {
	case !pushEnabled():
		message = "Push notifications are disabled (set FCM_ENABLED=true)."
	case pushServiceAccountFile() == "":
		message = "FCM_SERVICE_ACCOUNT_FILE is not set."
	default:
		if info, err := os.Stat(pushServiceAccountFile()); err != nil || info.IsDir() {
			message = "The configured service-account file does not exist."
		}
	}
	if message == "" {
		return nil
	}
	return &message
}

// handlePushStatus serves GET /api/notifications/push/status.
func (s *server) handlePushStatus(w http.ResponseWriter, r *http.Request) {
	email, _ := pushIdentity(r)

	counts, err := s.store.FCMTokenCounts(r.Context(), email)
	if err != nil {
		s.internalError(w, r, "load push token counts", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":          pushEnabled(),
		"configured":       pushConfigured(),
		"project_id":       environment("FCM_PROJECT_ID", "apps-c1341"),
		"vapid_public_key": strings.TrimSpace(os.Getenv("FCM_VAPID_PUBLIC_KEY")),
		"error":            pushConfigurationError(),
		"token_count":      counts.Total,
		"user_token_count": counts.UserTokens,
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

	email, name := pushIdentity(r)
	if err := s.store.RegisterFCMToken(r.Context(), store.FCMTokenRegistration{
		Token:     token,
		UserEmail: email,
		UserName:  name,
		UserAgent: pushUserAgent(r, payload),
	}); err != nil {
		s.logger.Error("store push registration", "error", err)
		writeError(w, http.StatusInternalServerError, "Could not store the push registration")
		return
	}

	counts, err := s.store.FCMTokenCounts(r.Context(), email)
	if err != nil {
		s.internalError(w, r, "load push token counts", err)
		return
	}
	tokenCount := counts.Total
	if email != "" {
		tokenCount = counts.UserTokens
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success":     true,
		"token_count": tokenCount,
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

	email, _ := pushIdentity(r)
	removed, err := s.store.UnregisterFCMToken(r.Context(), token, email)
	if err != nil {
		s.internalError(w, r, "unregister push token", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"removed": removed,
	})
}
