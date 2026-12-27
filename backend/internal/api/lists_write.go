package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/martynvdijke/listsync/backend/internal/store"
)

// fieldIssue mirrors the shape FastAPI/Pydantic uses for a request validation
// failure, so the Nuxt client can keep rendering its existing error messages.
type fieldIssue struct {
	Type  string   `json:"type"`
	Loc   []string `json:"loc"`
	Msg   string   `json:"msg"`
	Input any      `json:"input"`
}

// handleAddList ports POST /api/lists.
func (s *server) handleAddList(w http.ResponseWriter, r *http.Request) {
	body := decodeBodyMap(r)

	values, issues := stringFields(body, "list_type", "list_id")
	userID := "1"
	if raw, ok := body["user_id"]; ok {
		text, isString := raw.(string)
		if !isString {
			issues = append(issues, fieldIssue{
				Type:  "string_type",
				Loc:   []string{"body", "user_id"},
				Msg:   "Input should be a valid string",
				Input: raw,
			})
		} else if trimmed := strings.TrimSpace(text); trimmed != "" {
			userID = trimmed
		}
	}
	if len(issues) > 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"detail": issues})
		return
	}

	listType, listID := values[0], values[1]

	users, _ := s.store.SeerrUsers(r.Context())
	if message := validateSeerrUser(users, userID); message != "" {
		writeError(w, http.StatusBadRequest, message)
		return
	}

	// Auto-detect the shorthand special Trakt lists (trending:movies,
	// popular:shows, ...) before generating the URL, matching the Python API.
	if listType == "trakt" && strings.Contains(listID, ":") {
		if parts := strings.Split(listID, ":"); len(parts) == 2 {
			switch strings.ToLower(parts[1]) {
			case "movies", "movie", "shows", "show", "tv":
				listType = "trakt_special"
			}
		}
	}

	listURL := store.ConstructListURL(listType, listID)
	if err := s.store.SaveList(r.Context(), store.SaveListParams{
		ListType: listType,
		ListID:   listID,
		ListURL:  listURL,
		UserID:   userID,
	}); err != nil {
		s.internalError(w, r, "save list", err)
		return
	}

	s.recordAudit(r, auditEvent{
		Action:     "list.create",
		EntityType: "list",
		EntityID:   listType + ":" + listID,
		Summary:    fmt.Sprintf("%s added %s list %s", s.actorLabel(r), listType, listID),
		Metadata: map[string]any{
			"list_type": listType,
			"list_id":   listID,
			"list_url":  listURL,
			"user_id":   userID,
		},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"success":           true,
		"message":           fmt.Sprintf("Added %s list: %s", listType, listID),
		"list_url":          listURL,
		"item_count":        0,
		"user_id":           userID,
		"user_display_name": describeSeerrUser(users, userID),
	})
}

// handleUpdateListUser ports PATCH /api/lists/{list_type}/{list_id}/user.
func (s *server) handleUpdateListUser(w http.ResponseWriter, r *http.Request) {
	listType, listID, ok := parseListPath(r, "/user")
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	body := decodeBodyMap(r)
	values, issues := stringFields(body, "user_id")
	if len(issues) > 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"detail": issues})
		return
	}

	userID := strings.TrimSpace(values[0])
	if userID == "" {
		writeError(w, http.StatusBadRequest, "user_id is required")
		return
	}

	users, _ := s.store.SeerrUsers(r.Context())
	if message := validateSeerrUser(users, userID); message != "" {
		writeError(w, http.StatusBadRequest, message)
		return
	}

	found, err := s.store.UpdateListUser(r.Context(), listType, listID, userID)
	if err != nil {
		s.internalError(w, r, "update list user", err)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, fmt.Sprintf("No %s list found matching '%s'", listType, listID))
		return
	}

	display := describeSeerrUser(users, userID)
	requester := fmt.Sprintf("user %s", userID)
	if display != nil && *display != "" {
		requester = *display
	}
	s.recordAudit(r, auditEvent{
		Action:     "list.update_user",
		EntityType: "list",
		EntityID:   listType + ":" + listID,
		Summary:    fmt.Sprintf("%s changed requester for %s list %s to %s", s.actorLabel(r), listType, listID, requester),
		Metadata: map[string]any{
			"list_type": listType,
			"list_id":   listID,
			"user_id":   userID,
		},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"success":           true,
		"list_type":         listType,
		"list_id":           listID,
		"user_id":           userID,
		"user_display_name": display,
		"message":           fmt.Sprintf("%s list now requests as %s", listType, requester),
	})
}

// handleDeleteList ports DELETE /api/lists/{list_type}/{list_id}.
func (s *server) handleDeleteList(w http.ResponseWriter, r *http.Request) {
	listType, listID, ok := parseListPath(r, "")
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	found, err := s.store.DeleteList(r.Context(), listType, listID)
	if err != nil {
		s.internalError(w, r, "delete list", err)
		return
	}
	if !found {
		message := fmt.Sprintf("List not found: %s/%s", listType, listID)
		// Add a short hint of what does exist for this type, like the Python API.
		if rows, listErr := s.store.Lists(r.Context()); listErr == nil {
			available := make([]string, 0, 3)
			for _, row := range rows {
				if row.ListType != listType {
					continue
				}
				if len(available) >= 3 {
					break
				}
				available = append(available, fmt.Sprintf("%s: %s", row.ListType, row.ListID))
			}
			if len(available) > 0 {
				message += fmt.Sprintf(". Available %s lists: %s", listType, strings.Join(available, ", "))
			}
		}
		writeError(w, http.StatusNotFound, message)
		return
	}

	s.recordAudit(r, auditEvent{
		Action:     "list.delete",
		EntityType: "list",
		EntityID:   listType + ":" + listID,
		Summary:    fmt.Sprintf("%s deleted %s list %s", s.actorLabel(r), listType, listID),
		Metadata: map[string]any{
			"list_type": listType,
			"list_id":   listID,
		},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": fmt.Sprintf("Deleted %s list: %s", listType, listID),
	})
}

// parseListPath reads the raw escaped path because full list URLs are encoded
// as one segment by the Nuxt client (`%2F`). Go's URL.Path decodes those
// slashes, so using it here would split a single list ID into many segments.
// suffix is an optional trailing segment such as "/user" that is stripped
// before the type/ID split.
func parseListPath(r *http.Request, suffix string) (string, string, bool) {
	escaped := r.URL.EscapedPath()
	const prefix = "/api/lists/"
	if !strings.HasPrefix(escaped, prefix) {
		return "", "", false
	}

	rest := strings.TrimPrefix(escaped, prefix)
	if suffix != "" {
		if !strings.HasSuffix(rest, suffix) {
			return "", "", false
		}
		rest = strings.TrimSuffix(rest, suffix)
	}

	slash := strings.IndexByte(rest, '/')
	if slash <= 0 || slash == len(rest)-1 {
		return "", "", false
	}

	listType, err := url.PathUnescape(rest[:slash])
	if err != nil || listType == "" {
		return "", "", false
	}
	listID, err := url.PathUnescape(rest[slash+1:])
	if err != nil || listID == "" {
		return "", "", false
	}
	return listType, listID, true
}

// decodeBodyMap reads a JSON object body leniently. A malformed or non-object
// body becomes an empty map so field validation reports the missing fields.
func decodeBodyMap(r *http.Request) map[string]any {
	if r.Body == nil {
		return map[string]any{}
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return map[string]any{}
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil || decoded == nil {
		return map[string]any{}
	}
	return decoded
}

// stringFields validates that the named body fields are present JSON strings,
// collecting one issue per failure in declaration order.
func stringFields(body map[string]any, names ...string) ([]string, []fieldIssue) {
	values := make([]string, len(names))
	issues := make([]fieldIssue, 0)
	for index, name := range names {
		raw, ok := body[name]
		if !ok {
			issues = append(issues, fieldIssue{
				Type:  "missing",
				Loc:   []string{"body", name},
				Msg:   "Field required",
				Input: nil,
			})
			continue
		}
		value, ok := raw.(string)
		if !ok {
			issues = append(issues, fieldIssue{
				Type:  "string_type",
				Loc:   []string{"body", name},
				Msg:   "Input should be a valid string",
				Input: raw,
			})
			continue
		}
		values[index] = value
	}
	return values, issues
}

// validateSeerrUser mirrors the Python helper: an empty or unavailable user
// cache never blocks a request, but a populated cache rejects unknown IDs.
func validateSeerrUser(users []store.SeerrUser, userID string) string {
	if len(users) == 0 {
		return ""
	}
	for _, user := range users {
		if user.ID == userID {
			return ""
		}
	}

	known := make([]string, 0, 20)
	for index, user := range users {
		if index >= 20 {
			break
		}
		label := user.ID
		if user.DisplayName != "" {
			label = fmt.Sprintf("%s (%s)", user.ID, user.DisplayName)
		}
		known = append(known, label)
	}
	return fmt.Sprintf(
		"Seerr user ID %s does not exist. Known users: %s. Re-sync users from Settings if this looks out of date.",
		userID,
		strings.Join(known, ", "),
	)
}

// describeSeerrUser resolves the display label for a user, preferring the
// display name and falling back to the email, like _describe_overseerr_user.
func describeSeerrUser(users []store.SeerrUser, userID string) *string {
	for _, user := range users {
		if user.ID != userID {
			continue
		}
		if user.DisplayName != "" {
			name := user.DisplayName
			return &name
		}
		if user.Email != nil && *user.Email != "" {
			email := *user.Email
			return &email
		}
		return nil
	}
	return nil
}
