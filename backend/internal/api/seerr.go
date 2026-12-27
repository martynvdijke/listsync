package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/store"
)

// seerrHTTPClient is the client for every Seerr call. Python passes timeout=10
// to requests; the client timeout reproduces that.
var seerrHTTPClient = &http.Client{Timeout: 10 * time.Second}

// seerrHTTPError is a non-401/403 Seerr HTTP failure. Authentication failures
// are mapped before it is built, so only these reach the generic 500 branch.
type seerrHTTPError struct {
	Status int
	Body   string
}

func (e *seerrHTTPError) Error() string {
	return fmt.Sprintf("seerr returned HTTP %d: %s", e.Status, e.Body)
}

// handleSeerrUsers serves GET /api/overseerr/users from the local table.
func (s *server) handleSeerrUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.SeerrUsers(r.Context())
	if err != nil {
		s.internalError(w, r, "load seerr users", err)
		return
	}
	if users == nil {
		users = []store.SeerrUser{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"users":   users,
		"count":   len(users),
	})
}

// handleSeerrUsersSync serves POST /api/overseerr/users/sync: it paginates the
// Seerr user API and replaces the local table.
func (s *server) handleSeerrUsersSync(w http.ResponseWriter, r *http.Request) {
	values, err := s.settings.Raw(r.Context())
	if err != nil {
		s.logger.Error("load seerr settings", "path", r.URL.Path, "error", err)
	}
	// Python checks truthiness without trimming.
	seerrURL := values.OverseerrURL
	apiKey := values.OverseerrAPIKey
	if seerrURL == "" || apiKey == "" {
		writeError(w, http.StatusBadRequest, "Seerr URL and API key must be configured")
		return
	}

	rawUsers, httpErr, err := fetchAllSeerrUsers(r.Context(), seerrURL, apiKey)
	if err != nil {
		s.logger.Error("sync seerr users", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "Failed to sync Seerr users")
		return
	}
	if httpErr != nil {
		switch httpErr.Status {
		case http.StatusUnauthorized:
			writeError(w, http.StatusUnauthorized, "Invalid Seerr API key")
			return
		case http.StatusForbidden:
			writeError(w, http.StatusForbidden, "Seerr API key lacks permissions")
			return
		default:
			s.logger.Error("sync seerr users", "path", r.URL.Path, "error", httpErr)
			writeError(w, http.StatusInternalServerError, "Failed to sync Seerr users")
			return
		}
	}

	formatted, rows := formatSeerrUsers(seerrURL, rawUsers)
	if err := s.store.SaveSeerrUsers(r.Context(), rows); err != nil {
		s.logger.Error("save seerr users", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "Failed to sync Seerr users")
		return
	}

	s.recordAudit(r, auditEvent{
		Action:     "seerr.users.sync",
		EntityType: "seerr_users",
		EntityID:   "all",
		Summary:    fmt.Sprintf("%s synced %d Seerr user(s)", s.actorLabel(r), len(formatted)),
		Metadata:   map[string]any{"count": len(formatted)},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": fmt.Sprintf("Successfully synced %d users", len(formatted)),
		"users":   formatted,
		"count":   len(formatted),
	})
}

// handleSeerrStatus serves GET /api/overseerr/status. It always answers 200.
func (s *server) handleSeerrStatus(w http.ResponseWriter, r *http.Request) {
	values, err := s.settings.Raw(r.Context())
	if err != nil {
		s.logger.Error("load seerr settings", "path", r.URL.Path, "error", err)
	}
	seerrURL := values.OverseerrURL
	apiKey := values.OverseerrAPIKey

	if seerrURL == "" || apiKey == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"isConnected": false,
			"error":       "Seerr URL or API key not configured",
			"lastChecked": seerrTimestamp(time.Now()),
		})
		return
	}

	statusURL := strings.TrimRight(seerrURL, "/") + "/api/v1/status"
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, statusURL, nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"isConnected": false,
			"error":       fmt.Sprintf("Unexpected error: %s", err),
			"lastChecked": seerrTimestamp(time.Now()),
		})
		return
	}
	req.Header.Set("X-Api-Key", apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := seerrHTTPClient.Do(req)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"isConnected": false,
			"error":       fmt.Sprintf("Connection error: %s", err),
			"lastChecked": seerrTimestamp(time.Now()),
		})
		return
	}
	defer resp.Body.Close()

	body, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"isConnected": false,
			"error":       fmt.Sprintf("Unexpected error: %s", readErr),
			"lastChecked": seerrTimestamp(time.Now()),
		})
		return
	}

	if resp.StatusCode != http.StatusOK {
		writeJSON(w, http.StatusOK, map[string]any{
			"isConnected": false,
			"error":       fmt.Sprintf("HTTP %d: %s", resp.StatusCode, string(body)),
			"lastChecked": seerrTimestamp(time.Now()),
		})
		return
	}

	data, err := decodeSeerrJSON(body)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"isConnected": false,
			"error":       fmt.Sprintf("Unexpected error: %s", err),
			"lastChecked": seerrTimestamp(time.Now()),
		})
		return
	}

	version := any("Unknown")
	if value, ok := data["version"]; ok {
		version = value
	}
	updateAvailable := any(false)
	if value, ok := data["updateAvailable"]; ok {
		updateAvailable = value
	}
	commitsBehind := any(0)
	if value, ok := data["commitsBehind"]; ok {
		commitsBehind = value
	}
	restartRequired := any(false)
	if value, ok := data["restartRequired"]; ok {
		restartRequired = value
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"isConnected":     true,
		"version":         version,
		"updateAvailable": updateAvailable,
		"commitsBehind":   commitsBehind,
		"restartRequired": restartRequired,
		"lastChecked":     seerrTimestamp(time.Now()),
	})
}

// handleSeerrConfig serves GET /api/overseerr/config for the frontend.
func (s *server) handleSeerrConfig(w http.ResponseWriter, r *http.Request) {
	values, err := s.settings.Raw(r.Context())
	if err != nil {
		s.logger.Error("load seerr settings", "path", r.URL.Path, "error", err)
	}
	seerrURL := values.OverseerrURL
	if seerrURL == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"configured": false,
			"base_url":   nil,
			"error":      "Seerr URL not configured",
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"configured": true,
		"base_url":   strings.TrimRight(seerrURL, "/"),
		"user_id":    values.OverseerrUserID,
	})
}

// fetchAllSeerrUsers paginates GET {base}/api/v1/user with take=100, following
// pageInfo.pages exactly like the Python loop.
func fetchAllSeerrUsers(ctx context.Context, baseURL, apiKey string) ([]map[string]any, *seerrHTTPError, error) {
	base := strings.TrimRight(baseURL, "/")
	const take = 100

	all := make([]map[string]any, 0)
	page := 1
	for {
		target := fmt.Sprintf("%s/api/v1/user?take=%d&skip=%d", base, take, (page-1)*take)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("X-Api-Key", apiKey)

		resp, err := seerrHTTPClient.Do(req)
		if err != nil {
			return nil, nil, err
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			return nil, nil, readErr
		}

		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, &seerrHTTPError{Status: resp.StatusCode, Body: string(body)}, nil
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, &seerrHTTPError{Status: resp.StatusCode, Body: string(body)}, nil
		}

		data, err := decodeSeerrJSON(body)
		if err != nil {
			return nil, nil, err
		}

		results := seerrResultRows(data["results"])
		if len(results) == 0 {
			break
		}
		all = append(all, results...)

		pages := 1
		if pageInfo, ok := data["pageInfo"].(map[string]any); ok {
			if value, ok := pageInfo["pages"]; ok {
				pages = seerrInt(value, 1)
			}
		}
		if pages <= page {
			break
		}
		page++
	}
	return all, nil, nil
}

// seerrResultRows normalises the JSON "results" array into maps.
func seerrResultRows(value any) []map[string]any {
	raw, ok := value.([]any)
	if !ok {
		return nil
	}
	rows := make([]map[string]any, 0, len(raw))
	for _, entry := range raw {
		if row, ok := entry.(map[string]any); ok {
			rows = append(rows, row)
		}
	}
	return rows
}

// formatSeerrUsers turns Seerr user objects into the response/DB shape. The
// response fields are {id, display_name, email, avatar}; the DB rows carry the
// same values for SaveSeerrUsers.
func formatSeerrUsers(baseURL string, users []map[string]any) ([]map[string]any, []store.SeerrUser) {
	formatted := make([]map[string]any, 0, len(users))
	rows := make([]store.SeerrUser, 0, len(users))

	for _, user := range users {
		id := seerrIDString(user["id"])
		displayName := seerrDisplayName(user)
		email := any("")
		if value, ok := user["email"]; ok {
			email = seerrAnyString(value)
		}
		avatar := seerrAvatarURL(baseURL, seerrFieldString(user, "avatar"))

		formatted = append(formatted, map[string]any{
			"id":           id,
			"display_name": displayName,
			"email":        email,
			"avatar":       avatar,
		})
		rows = append(rows, store.SeerrUser{
			ID:          id,
			DisplayName: displayName,
			Email:       seerrStringPointer(email),
			Avatar:      seerrStringPointer(avatar),
		})
	}
	return formatted, rows
}

// seerrAvatarURL reproduces the Python avatar handling: a leading-slash avatar
// is made absolute against the Seerr base URL, then any http(s) URL is wrapped
// in the local image proxy with urllib.parse.quote(url, safe=”).
func seerrAvatarURL(baseURL, avatar string) string {
	full := avatar
	if avatar != "" && baseURL != "" && strings.HasPrefix(avatar, "/") {
		full = strings.TrimRight(baseURL, "/") + avatar
	}
	if full != "" && (strings.HasPrefix(full, "http://") || strings.HasPrefix(full, "https://")) {
		return "/api/images/proxy?url=" + seerrQuote(full)
	}
	return full
}

// seerrQuote is urllib.parse.quote(value, safe=”): every byte outside
// A-Za-z0-9-._~ is percent-encoded with uppercase hex. Python treats "~" as
// always safe, so it is left alone here too.
func seerrQuote(value string) string {
	const upperHex = "0123456789ABCDEF"
	var builder strings.Builder
	for i := 0; i < len(value); i++ {
		char := value[i]
		switch {
		case char >= 'A' && char <= 'Z',
			char >= 'a' && char <= 'z',
			char >= '0' && char <= '9',
			char == '-', char == '_', char == '.', char == '~':
			builder.WriteByte(char)
		default:
			builder.WriteByte('%')
			builder.WriteByte(upperHex[char>>4])
			builder.WriteByte(upperHex[char&0x0F])
		}
	}
	return builder.String()
}

// seerrDisplayName mirrors user.get("displayName", user.get("username", "Unknown")).
func seerrDisplayName(user map[string]any) string {
	if value, ok := user["displayName"]; ok && value != nil {
		return fmt.Sprint(value)
	}
	if value, ok := user["username"]; ok && value != nil {
		return fmt.Sprint(value)
	}
	return "Unknown"
}

// seerrAnyString mirrors dict.get(key, ""): a missing key yields "", while an
// explicit JSON null stays nil so the response can serialise it as null.
func seerrAnyString(value any) any {
	if value == nil {
		return nil
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// seerrFieldString reads a string-valued field, mapping a missing or null value
// to "". The avatar path needs a plain string to test its prefixes.
func seerrFieldString(user map[string]any, key string) string {
	value, ok := user[key]
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// seerrStringPointer narrows a seerrAnyString result to the DB row's *string.
func seerrStringPointer(value any) *string {
	if text, ok := value.(string); ok {
		return &text
	}
	return nil
}

// seerrIDString renders a Seerr id the way Python's str() does for the common
// integer case.
func seerrIDString(value any) string {
	switch typed := value.(type) {
	case nil:
		// Python str(None) is "None"; that only happens for malformed input.
		return "None"
	case json.Number:
		return typed.String()
	case string:
		return typed
	default:
		return fmt.Sprint(typed)
	}
}

// seerrInt reads a JSON number as an int with a fallback.
func seerrInt(value any, fallback int) int {
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed)
		}
		if parsed, err := typed.Float64(); err == nil {
			return int(parsed)
		}
	case float64:
		return int(typed)
	case int:
		return typed
	}
	return fallback
}

// decodeSeerrJSON decodes a Seerr body with json.Number so ids and counters do
// not pass through float64.
func decodeSeerrJSON(body []byte) (map[string]any, error) {
	var data map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.UseNumber()
	if err := decoder.Decode(&data); err != nil {
		return nil, err
	}
	return data, nil
}

// seerrTimestamp renders Python's datetime.now().isoformat() shape: naive local
// time with microseconds only when they are non-zero.
func seerrTimestamp(now time.Time) string {
	base := now.Format("2006-01-02T15:04:05")
	if micros := now.Nanosecond() / 1000; micros != 0 {
		return fmt.Sprintf("%s.%06d", base, micros)
	}
	return base
}
