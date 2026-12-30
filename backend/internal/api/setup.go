package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/martynvdijke/listsync/backend/internal/store"
	"github.com/martynvdijke/listsync/backend/internal/validate"
)

// legacySeerrEnv maps the current SEERR_* names to the OVERSEERR_* names an
// existing install may still use.
var legacySeerrEnv = map[string]string{
	"SEERR_URL":     "OVERSEERR_URL",
	"SEERR_API_KEY": "OVERSEERR_API_KEY",
	"SEERR_USER_ID": "OVERSEERR_USER_ID",
	"SEERR_4K":      "OVERSEERR_4K",
}

// getSeerrEnv mirrors get_seerr_env: the current name wins, an empty value
// counts as unset, then the legacy name, then the default.
func getSeerrEnv(name, def string) string {
	if value := os.Getenv(name); strings.TrimSpace(value) != "" {
		return value
	}
	if legacy, ok := legacySeerrEnv[name]; ok {
		if value := os.Getenv(legacy); strings.TrimSpace(value) != "" {
			return value
		}
	}
	return def
}

// readSetupBody decodes a JSON object body. A non-object body is a 400, like
// the wizard routes' dict parameter validation.
func readSetupBody(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	var data map[string]any
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&data); err != nil {
		writeError(w, http.StatusBadRequest, "Request body must be a JSON object")
		return nil, false
	}
	return data, true
}

// dataString reads a string field with a default. Non-string scalars are
// stringified; null falls back to the default.
func dataString(data map[string]any, key, def string) string {
	value, ok := data[key]
	if !ok || value == nil {
		return def
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// dataRaw returns a field's raw JSON value, or def when it is absent.
func dataRaw(data map[string]any, key string, def any) any {
	value, ok := data[key]
	if !ok {
		return def
	}
	return value
}

// handleSetupMigrateFromEnv ports POST /api/setup/migrate-from-env.
func (s *server) handleSetupMigrateFromEnv(w http.ResponseWriter, r *http.Request) {
	migrated, err := s.migrateEnvToDatabase(r.Context())
	if err != nil {
		s.internalError(w, r, "migrate environment settings", err)
		return
	}
	if migrated > 0 {
		if err := s.store.MarkSetupComplete(r.Context()); err != nil {
			s.internalError(w, r, "mark setup complete", err)
			return
		}
	}
	s.recordAudit(r, auditEvent{
		Action:     "setup.migrate_from_env",
		EntityType: "setup",
		EntityID:   "1",
		Summary:    fmt.Sprintf("%s migrated %d setting(s) from environment", s.actorLabel(r), migrated),
		Metadata:   map[string]any{"settings_migrated": migrated},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"success":           true,
		"settings_migrated": migrated,
		"message":           fmt.Sprintf("Successfully migrated %d settings from .env to database", migrated),
	})
}

// migrateSetting is one entry of the ordered Python migration map.
type migrateSetting struct {
	key   string
	value any
}

// migrateEnvToDatabase ports migrate_env_to_database: build the ordered map
// first (int() failures abort before any save), then save every truthy value.
func (s *server) migrateEnvToDatabase(ctx context.Context) (int, error) {
	syncInterval, err := envInt("SYNC_INTERVAL", "24")
	if err != nil {
		return 0, fmt.Errorf("parse SYNC_INTERVAL: %w", err)
	}
	traktLimit, err := envInt("TRAKT_SPECIAL_ITEMS_LIMIT", "20")
	if err != nil {
		return 0, fmt.Errorf("parse TRAKT_SPECIAL_ITEMS_LIMIT: %w", err)
	}

	env := func(key, def string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return def
	}
	gotifyURL := os.Getenv("GOTIFY_URL")
	gotifyToken := os.Getenv("GOTIFY_TOKEN")

	settings := []migrateSetting{
		{"overseerr_url", getSeerrEnv("SEERR_URL", "")},
		{"overseerr_api_key", getSeerrEnv("SEERR_API_KEY", "")},
		{"overseerr_user_id", getSeerrEnv("SEERR_USER_ID", "1")},
		{"overseerr_4k", strings.EqualFold(getSeerrEnv("SEERR_4K", "false"), "true")},
		{"trakt_client_id", env("TRAKT_CLIENT_ID", "")},
		{"sync_interval", syncInterval},
		{"auto_sync", strings.EqualFold(env("AUTOMATED_MODE", "true"), "true")},
		{"timezone", env("TZ", "UTC")},
		{"gotify_url", gotifyURL},
		{"gotify_token", gotifyToken},
		{"gotify_enabled", gotifyURL != "" && gotifyToken != ""},
		{"frontend_domain", env("FRONTEND_DOMAIN", "http://localhost:3222")},
		{"backend_domain", env("BACKEND_DOMAIN", "http://localhost:4222")},
		{"nuxt_public_api_url", env("NUXT_PUBLIC_API_URL", "http://localhost:4222")},
		{"imdb_lists", env("IMDB_LISTS", "")},
		{"imdb_browser_ws", env("IMDB_BROWSER_WS", "")},
		{"trakt_lists", env("TRAKT_LISTS", "")},
		{"trakt_special_lists", env("TRAKT_SPECIAL_LISTS", "")},
		{"trakt_special_items_limit", traktLimit},
		{"letterboxd_lists", env("LETTERBOXD_LISTS", "")},
		{"anilist_lists", env("ANILIST_LISTS", "")},
		{"mdblist_lists", env("MDBLIST_LISTS", "")},
		{"stevenlu_lists", env("STEVENLU_LISTS", "")},
		{"tmdb_key", env("TMDB_KEY", "")},
		{"tmdb_lists", env("TMDB_LISTS", "")},
		{"tvdb_lists", env("TVDB_LISTS", "")},
		{"simkl_lists", env("SIMKL_LISTS", "")},
	}

	migrated := 0
	for _, setting := range settings {
		if !pythonTruthy(setting.value) {
			continue
		}
		if err := s.saveSetting(ctx, setting.key, setting.value); err != nil {
			s.logger.Error("failed to migrate setting", "key", setting.key, "error", err)
			continue
		}
		migrated++
	}
	return migrated, nil
}

// envInt mirrors int(os.getenv(key, def) or def).
func envInt(key, def string) (int, error) {
	raw := os.Getenv(key)
	if raw == "" {
		raw = def
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, err
	}
	return parsed, nil
}

// pythonTruthy is the truthiness test migration uses to skip empty values.
func pythonTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	default:
		return true
	}
}

// handleSetupTestOverseerr ports POST /api/setup/test/overseerr.
func (s *server) handleSetupTestOverseerr(w http.ResponseWriter, r *http.Request) {
	data, ok := readSetupBody(w, r)
	if !ok {
		return
	}

	seerrURL := strings.TrimRight(strings.TrimSpace(dataString(data, "overseerr_url", "")), "/")
	apiKey := strings.TrimSpace(dataString(data, "overseerr_api_key", ""))
	userID := strings.TrimSpace(dataString(data, "overseerr_user_id", "1"))

	if seerrURL == "" {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "error": "Seerr URL is required"})
		return
	}
	if apiKey == "" {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "error": "Seerr API Key is required"})
		return
	}
	if !strings.HasPrefix(seerrURL, "http://") && !strings.HasPrefix(seerrURL, "https://") {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "error": "URL must start with http:// or https://"})
		return
	}
	if err := validate.CheckOutboundURL(seerrURL, true); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "error": err.Error()})
		return
	}

	status, users, err := s.fetchSeerrUsers(r.Context(), seerrURL, apiKey)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "error": seerrConnectionError(err)})
		return
	}
	switch status {
	case http.StatusUnauthorized:
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "error": "Invalid API key. Please check your Seerr API key."})
		return
	case http.StatusForbidden:
		writeJSON(w, http.StatusOK, map[string]any{
			"valid": false,
			"error": "API key does not have required permissions. Please check your API key.",
		})
		return
	}
	if status < 200 || status >= 300 {
		writeJSON(w, http.StatusOK, map[string]any{
			"valid": false,
			"error": fmt.Sprintf("HTTP %d: %s", status, truncate(users, 100)),
		})
		return
	}

	var parsed struct {
		Results []map[string]any `json:"results"`
	}
	if err := json.Unmarshal(users, &parsed); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"valid": false,
			"error": "Unexpected error: " + err.Error(),
		})
		return
	}
	rows := parsed.Results

	if len(rows) > 0 {
		// Saving users is best-effort; a failure must not fail the probe.
		if err := s.store.SaveSeerrUsers(r.Context(), seerrRows(rows)); err != nil {
			s.logger.Warn("failed to save seerr users during setup", "error", err)
		}
	}

	var defaultUser map[string]any
	for _, user := range rows {
		if seerrIDString(user["id"]) == userID {
			defaultUser = user
			break
		}
	}
	if defaultUser == nil && len(rows) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"valid": false,
			"error": fmt.Sprintf("User ID %s not found. Please check the User ID.", userID),
		})
		return
	}
	if len(rows) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"valid": false,
			"error": "No users found in Seerr. Please check your instance.",
		})
		return
	}

	statusData := map[string]any{}
	if code, body, statusErr := s.seerrGET(r.Context(), seerrURL+"/api/v1/status", apiKey); statusErr == nil && code == http.StatusOK {
		if decoded, decodeErr := decodeSeerrJSON(body); decodeErr == nil {
			statusData = decoded
		}
	}

	userInfo := map[string]any{
		"id":           dataRaw(defaultUser, "id", nil),
		"email":        dataRaw(defaultUser, "email", ""),
		"username":     dataRaw(defaultUser, "username", ""),
		"displayName":  dataRaw(defaultUser, "displayName", ""),
		"plexUsername": dataRaw(defaultUser, "plexUsername", ""),
		"avatar":       dataRaw(defaultUser, "avatar", ""),
		"requestCount": dataRaw(defaultUser, "requestCount", 0),
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"valid":           true,
		"message":         "Seerr connection successful",
		"version":         dataRaw(statusData, "version", "Unknown"),
		"updateAvailable": dataRaw(statusData, "updateAvailable", false),
		"user":            userInfo,
	})
}

// handleSetupTestTrakt ports POST /api/setup/test/trakt.
func (s *server) handleSetupTestTrakt(w http.ResponseWriter, r *http.Request) {
	data, ok := readSetupBody(w, r)
	if !ok {
		return
	}
	clientID := strings.TrimSpace(dataString(data, "trakt_client_id", ""))
	if clientID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "error": "Trakt Client ID is required"})
		return
	}
	if message := s.checkTraktClientID(r.Context(), clientID); message != "" {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "error": message})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"valid": true, "message": "Trakt Client ID is valid"})
}

// handleSetupStep1 ports POST /api/setup/step1/essential.
func (s *server) handleSetupStep1(w http.ResponseWriter, r *http.Request) {
	data, ok := readSetupBody(w, r)
	if !ok {
		return
	}

	errors := map[string]string{}
	seerrURL := strings.TrimRight(strings.TrimSpace(dataString(data, "overseerr_url", "")), "/")
	apiKey := strings.TrimSpace(dataString(data, "overseerr_api_key", ""))
	userID := strings.TrimSpace(dataString(data, "overseerr_user_id", "1"))

	if seerrURL == "" {
		errors["overseerr_url"] = "Seerr URL is required"
	} else if !strings.HasPrefix(seerrURL, "http://") && !strings.HasPrefix(seerrURL, "https://") {
		errors["overseerr_url"] = "URL must start with http:// or https://"
	} else if err := validate.CheckOutboundURL(seerrURL, true); err != nil {
		errors["overseerr_url"] = err.Error()
	}
	if apiKey == "" {
		errors["overseerr_api_key"] = "Seerr API Key is required"
	}

	if len(errors) == 0 && seerrURL != "" && apiKey != "" {
		status, body, err := s.fetchSeerrUsers(r.Context(), seerrURL, apiKey)
		switch {
		case err != nil:
			errors["overseerr_url"] = seerrConnectionError(err)
		case status == http.StatusUnauthorized:
			errors["overseerr_api_key"] = "Invalid API key. Please check your Seerr API key."
		case status == http.StatusForbidden:
			errors["overseerr_api_key"] = "API key does not have required permissions. Please check your API key."
		case status < 200 || status >= 300:
			errors["overseerr_url"] = fmt.Sprintf("HTTP %d: Connection test failed", status)
		default:
			var parsed struct {
				Results []map[string]any `json:"results"`
			}
			if decodeErr := json.Unmarshal(body, &parsed); decodeErr != nil {
				writeJSON(w, http.StatusOK, map[string]any{
					"valid":  false,
					"errors": map[string]string{"_general": "An unexpected error occurred: " + decodeErr.Error()},
				})
				return
			}
			if len(parsed.Results) > 0 {
				found := false
				for _, user := range parsed.Results {
					if seerrIDString(user["id"]) == userID {
						found = true
						break
					}
				}
				if !found {
					errors["overseerr_user_id"] = fmt.Sprintf("User ID %s not found in Seerr.", userID)
				}
			}
		}
	}

	if len(errors) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "errors": errors})
		return
	}

	for _, setting := range []struct {
		key   string
		value any
	}{
		{"overseerr_url", seerrURL},
		{"overseerr_api_key", apiKey},
		{"overseerr_user_id", dataRaw(data, "overseerr_user_id", "1")},
		{"overseerr_4k", dataRaw(data, "overseerr_4k", false)},
	} {
		if err := s.saveSetting(r.Context(), setting.key, setting.value); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"valid":  false,
				"errors": map[string]string{"_general": "An unexpected error occurred: " + err.Error()},
			})
			return
		}
	}

	s.recordAudit(r, auditEvent{
		Action:     "setup.step1",
		EntityType: "setup",
		EntityID:   "1",
		Summary:    fmt.Sprintf("%s saved essential setup configuration", s.actorLabel(r)),
		Metadata: map[string]any{
			"keys":           []string{"overseerr_url", "overseerr_api_key", "overseerr_user_id", "overseerr_4k"},
			"sensitive_keys": []string{"overseerr_api_key"},
		},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"valid":   true,
		"message": "Essential configuration saved successfully",
	})
}

// handleSetupStep2 ports POST /api/setup/step2/configuration.
func (s *server) handleSetupStep2(w http.ResponseWriter, r *http.Request) {
	data, ok := readSetupBody(w, r)
	if !ok {
		return
	}

	errors := map[string]string{}
	clientID := strings.TrimSpace(dataString(data, "trakt_client_id", ""))
	if clientID == "" {
		errors["trakt_client_id"] = "Trakt Client ID is required"
	} else if message := s.checkTraktClientID(r.Context(), clientID); message != "" {
		errors["trakt_client_id"] = message
	}

	rawInterval := dataRaw(data, "sync_interval", 24)
	syncInterval, ok := seerrIntValue(rawInterval)
	if !ok {
		errors["sync_interval"] = "Sync interval must be a number"
	} else if syncInterval < 1 || syncInterval > 168 {
		errors["sync_interval"] = "Sync interval must be between 1 and 168 hours"
	}

	timezone := strings.TrimSpace(dataString(data, "timezone", "UTC"))
	if normalized, err := validate.NormalizeTimezone(timezone); err != nil {
		errors["timezone"] = "Invalid timezone: " + err.Error()
	} else if normalized == "" {
		errors["timezone"] = "Invalid timezone"
	}

	gotifyURL := strings.TrimSpace(dataString(data, "gotify_url", ""))
	gotifyToken := strings.TrimSpace(dataString(data, "gotify_token", ""))
	if gotifyURL != "" {
		if err := validate.CheckOutboundURL(gotifyURL, true); err != nil {
			errors["gotify_url"] = "Invalid Gotify URL: " + err.Error()
		}
	}

	if len(errors) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "errors": errors})
		return
	}

	saves := []struct {
		key   string
		value any
	}{
		{"trakt_client_id", clientID},
		{"sync_interval", syncInterval},
		{"auto_sync", dataRaw(data, "auto_sync", true)},
		{"timezone", timezone},
	}
	if gotifyURL != "" {
		saves = append(saves,
			struct {
				key   string
				value any
			}{"gotify_url", gotifyURL},
			struct {
				key   string
				value any
			}{"gotify_token", gotifyToken},
			struct {
				key   string
				value any
			}{"gotify_enabled", dataRaw(data, "gotify_enabled", false)},
		)
	}
	for _, setting := range saves {
		if err := s.saveSetting(r.Context(), setting.key, setting.value); err != nil {
			s.internalError(w, r, "save setup step 2", err)
			return
		}
	}
	if err := s.store.SetSyncInterval(r.Context(), float64(syncInterval)); err != nil {
		s.internalError(w, r, "save setup step 2 interval", err)
		return
	}

	auditSavedKeys := []string{"trakt_client_id", "sync_interval", "auto_sync", "timezone"}
	auditSensitiveKeys := []string{"trakt_client_id"}
	if gotifyURL != "" {
		auditSavedKeys = append(auditSavedKeys, "gotify_url", "gotify_token", "gotify_enabled")
		auditSensitiveKeys = append(auditSensitiveKeys, "gotify_token")
	}
	s.recordAudit(r, auditEvent{
		Action:     "setup.step2",
		EntityType: "setup",
		EntityID:   "1",
		Summary:    fmt.Sprintf("%s saved setup configuration (sync interval %d hours)", s.actorLabel(r), syncInterval),
		Metadata: map[string]any{
			"keys":           auditSavedKeys,
			"sensitive_keys": auditSensitiveKeys,
			"sync_interval":  syncInterval,
			"timezone":       timezone,
		},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"valid":   true,
		"message": "Configuration saved successfully",
	})
}

// handleSetupStep3 ports POST /api/setup/step3/content-sources.
func (s *server) handleSetupStep3(w http.ResponseWriter, r *http.Request) {
	data, ok := readSetupBody(w, r)
	if !ok {
		return
	}

	listFields := []string{
		"imdb_lists",
		"trakt_lists",
		"trakt_special_lists",
		"letterboxd_lists",
		"anilist_lists",
		"mdblist_lists",
		"stevenlu_lists",
		"tmdb_lists",
		"tvdb_lists",
		"simkl_lists",
	}

	hasAny := false
	for _, field := range listFields {
		if strings.TrimSpace(dataString(data, field, "")) != "" {
			hasAny = true
			break
		}
	}
	if !hasAny {
		writeJSON(w, http.StatusOK, map[string]any{
			"valid":  false,
			"errors": map[string]string{"general": "At least one content source is required"},
		})
		return
	}

	validatedSources := make([]string, 0, len(listFields))
	for _, field := range listFields {
		if strings.TrimSpace(dataString(data, field, "")) == "" {
			continue
		}
		provider := strings.Replace(field, "_lists", "", 1)
		provider = strings.ReplaceAll(provider, "_", " ")
		validatedSources = append(validatedSources, titleCase(provider))
	}

	for _, field := range listFields {
		if err := s.saveSetting(r.Context(), field, dataRaw(data, field, "")); err != nil {
			s.internalError(w, r, "save setup step 3", err)
			return
		}
	}
	if tmdbKey := strings.TrimSpace(dataString(data, "tmdb_key", "")); tmdbKey != "" {
		if err := s.saveSetting(r.Context(), "tmdb_key", tmdbKey); err != nil {
			s.internalError(w, r, "save setup step 3 tmdb key", err)
			return
		}
	}
	traktLimit, ok := seerrIntValue(dataRaw(data, "trakt_special_items_limit", 20))
	if !ok {
		traktLimit = 20
	}
	if err := s.saveSetting(r.Context(), "trakt_special_items_limit", traktLimit); err != nil {
		s.internalError(w, r, "save setup step 3 limit", err)
		return
	}

	auditKeys := append([]string(nil), listFields...)
	auditSensitiveKeys := []string{}
	if strings.TrimSpace(dataString(data, "tmdb_key", "")) != "" {
		auditKeys = append(auditKeys, "tmdb_key")
		auditSensitiveKeys = append(auditSensitiveKeys, "tmdb_key")
	}
	auditKeys = append(auditKeys, "trakt_special_items_limit")
	s.recordAudit(r, auditEvent{
		Action:     "setup.step3",
		EntityType: "setup",
		EntityID:   "1",
		Summary:    fmt.Sprintf("%s saved content sources: %s", s.actorLabel(r), strings.Join(validatedSources, ", ")),
		Metadata: map[string]any{
			"keys":              auditKeys,
			"sensitive_keys":    auditSensitiveKeys,
			"validated_sources": validatedSources,
		},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"valid":             true,
		"message":           "Content sources saved successfully",
		"validated_sources": validatedSources,
	})
}

// handleSetupComplete ports POST /api/setup/complete.
//
// Like Python's load_env_lists(), completing setup also reconciles the
// configured *_LISTS settings into the lists table. The import is best-effort:
// an error is logged and the request still succeeds.
func (s *server) handleSetupComplete(w http.ResponseWriter, r *http.Request) {
	if err := s.store.MarkSetupComplete(r.Context()); err != nil {
		s.internalError(w, r, "complete setup", err)
		return
	}
	s.importConfiguredLists(r.Context())
	s.recordAudit(r, auditEvent{
		Action:     "setup.complete",
		EntityType: "setup",
		EntityID:   "1",
		Summary:    fmt.Sprintf("%s completed the setup wizard", s.actorLabel(r)),
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "Setup completed successfully. ListSync is ready to sync!",
	})
}

// checkTraktClientID runs the format checks and the public Trakt probe shared
// by test/trakt and step2. It returns "" when the id is acceptable.
func (s *server) checkTraktClientID(ctx context.Context, clientID string) string {
	if len(clientID) < 16 {
		return "Invalid Trakt Client ID format. Client ID is too short (minimum 16 characters)."
	}
	if !hexClientIDPattern.MatchString(strings.ToLower(clientID)) {
		return "Invalid Trakt Client ID format. Client ID should contain only hexadecimal characters (0-9, a-f)."
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, traktValidationURL, nil)
	if err != nil {
		return "Validation failed: " + err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("trakt-api-version", "2")
	req.Header.Set("trakt-api-key", clientID)

	resp, err := seerrHTTPClient.Do(req)
	if err != nil {
		return networkValidationError(err, "Connection timeout. Check your network connection.", "Could not connect to Trakt API. Check your network.")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	switch resp.StatusCode {
	case http.StatusUnauthorized:
		var payload map[string]any
		if jsonErr := json.Unmarshal(body, &payload); jsonErr == nil {
			if message, ok := payload["error"].(string); ok {
				lowered := strings.ToLower(message)
				if strings.Contains(lowered, "invalid") || strings.Contains(lowered, "unauthorized") || strings.Contains(lowered, "forbidden") {
					return "Invalid Trakt Client ID. Please verify your Client ID is correct."
				}
			}
		}
		return "Invalid Trakt Client ID. The API returned unauthorized. Please check your Client ID."
	case http.StatusBadRequest:
		return "Invalid Trakt Client ID format. Please check your Client ID."
	}

	keyStatus := strings.ToLower(resp.Header.Get("X-API-Key-Status"))
	if strings.Contains(keyStatus, "invalid") || strings.Contains(keyStatus, "rejected") {
		return "Invalid Trakt Client ID. The API rejected the Client ID."
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound {
		return ""
	}
	return fmt.Sprintf("Unexpected response from Trakt API (status %d). Please check your Client ID.", resp.StatusCode)
}

var hexClientIDPattern = regexp.MustCompile(`^[a-f0-9]+$`)

// traktValidationURL is the public endpoint the wizard probes. A variable so
// tests can point it at a local server; production never changes it.
var traktValidationURL = "https://api.trakt.tv/calendars/all/movies/2024-01-01/1"

// fetchSeerrUsers performs the setup wizard's user-list request and returns the
// status code and raw body.
func (s *server) fetchSeerrUsers(ctx context.Context, baseURL, apiKey string) (int, []byte, error) {
	return s.seerrGET(ctx, baseURL+"/api/v1/user?take=100", apiKey)
}

// seerrGET is a bounded GET with the Seerr API key header.
func (s *server) seerrGET(ctx context.Context, target, apiKey string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("X-Api-Key", apiKey)
	resp, err := seerrHTTPClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, body, nil
}

// seerrConnectionError classifies a transport failure into the Python
// wizard's messages.
func seerrConnectionError(err error) string {
	return networkValidationError(err, "Connection timeout. Check your Seerr URL.", "Could not connect to Seerr. Check your URL and network.")
}

// networkValidationError picks the timeout or connection message for err.
func networkValidationError(err error, timeoutMessage, connectionMessage string) string {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return timeoutMessage
	}
	return connectionMessage
}

// seerrRows converts setup user objects into store rows.
func seerrRows(users []map[string]any) []store.SeerrUser {
	rows := make([]store.SeerrUser, 0, len(users))
	for _, user := range users {
		email := dataRaw(user, "email", "")
		avatar := dataRaw(user, "avatar", "")
		rows = append(rows, store.SeerrUser{
			ID:          seerrIDString(user["id"]),
			DisplayName: seerrDisplayName(user),
			Email:       seerrStringPointer(email),
			Avatar:      seerrStringPointer(avatar),
		})
	}
	return rows
}

// truncate caps a body snippet like Python's text[:100].
func truncate(body []byte, limit int) string {
	text := strings.TrimSpace(string(body))
	if len(text) > limit {
		return text[:limit]
	}
	return text
}

// titleCase is Python's str.title() for the provider label.
func titleCase(value string) string {
	upperNext := true
	var builder strings.Builder
	for _, char := range value {
		switch {
		case char == ' ' || char == '_' || char == '-':
			upperNext = true
			builder.WriteRune(char)
		case upperNext:
			builder.WriteRune(toUpperRune(char))
			upperNext = false
		default:
			builder.WriteRune(char)
		}
	}
	return builder.String()
}

func toUpperRune(char rune) rune {
	if char >= 'a' && char <= 'z' {
		return char - ('a' - 'A')
	}
	return char
}
