package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// handleMediaRequest ports POST /api/media/request: look a TMDB id up in Seerr,
// report whether it is already requested/available, otherwise submit a request.
func (s *server) handleMediaRequest(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		s.logger.Error("parse media request body", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "Failed to parse request body")
		return
	}

	rawTMDBID := body["tmdb_id"]
	if seerrIsFalsy(rawTMDBID) {
		writeError(w, http.StatusBadRequest, "tmdb_id is required")
		return
	}

	mediaType := "movie"
	if value, ok := body["media_type"]; ok {
		text, isString := value.(string)
		if !isString || (text != "movie" && text != "tv") {
			writeError(w, http.StatusBadRequest, "media_type must be 'movie' or 'tv'")
			return
		}
		mediaType = text
	}

	tmdbID, ok := seerrIntValue(rawTMDBID)
	if !ok {
		writeError(w, http.StatusBadRequest, "tmdb_id must be a valid integer")
		return
	}

	values, err := s.settings.Raw(r.Context())
	if err != nil {
		s.logger.Error("load seerr settings", "path", r.URL.Path, "error", err)
	}
	if values.OverseerrURL == "" || values.OverseerrAPIKey == "" {
		writeError(w, http.StatusBadRequest, "Seerr not configured")
		return
	}
	requesterUserID := values.OverseerrUserID
	if requesterUserID == "" {
		requesterUserID = "1"
	}

	// Python's body.get("is_4k", False) defaults to false, but an explicit null
	// means "use the configured 4K setting".
	var is4k any = false
	if raw, ok := body["is_4k"]; ok {
		if raw == nil {
			is4k = values.Overseerr4K
		} else {
			is4k = raw
		}
	}

	auditResult := func(result, outcome string, overseerrID int) {
		s.recordAudit(r, auditEvent{
			Action:     "media.request",
			EntityType: "media",
			EntityID:   fmt.Sprintf("%s:%d", mediaType, tmdbID),
			Summary:    fmt.Sprintf("%s requested %s %d (%s)", s.actorLabel(r), mediaType, tmdbID, result),
			Metadata: map[string]any{
				"tmdb_id":           tmdbID,
				"media_type":        mediaType,
				"overseerr_id":      overseerrID,
				"is_4k":             is4k,
				"requester_user_id": requesterUserID,
				"result":            result,
			},
			HTTPStatus: http.StatusOK,
			Outcome:    outcome,
		})
	}

	client := seerrMediaClient{
		baseURL:         strings.TrimRight(values.OverseerrURL, "/"),
		apiKey:          values.OverseerrAPIKey,
		requesterUserID: requesterUserID,
	}

	mediaData, lookupErr, notFound := client.getMediaByTMDBID(r.Context(), tmdbID, mediaType)
	if lookupErr != nil {
		s.logger.Error("look up seerr media", "path", r.URL.Path, "error", lookupErr)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if notFound || mediaData == nil {
		auditResult("not_found", "failure", 0)
		writeJSON(w, http.StatusOK, map[string]any{
			"success": false,
			"status":  "not_found",
			"message": fmt.Sprintf("Media with TMDB ID %d not found in Seerr", tmdbID),
		})
		return
	}

	overseerrID, _ := seerrIntValue(mediaData["id"])
	if overseerrID == 0 {
		auditResult("error", "failure", 0)
		writeJSON(w, http.StatusOK, map[string]any{
			"success": false,
			"status":  "error",
			"message": "Could not determine Seerr ID",
		})
		return
	}

	isAvailable, isRequested, statusErr := client.getMediaStatus(r.Context(), overseerrID, mediaType)
	if statusErr != nil {
		s.logger.Error("load seerr media status", "path", r.URL.Path, "error", statusErr)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	if isRequested {
		auditResult("already_requested", "success", overseerrID)
		writeJSON(w, http.StatusOK, map[string]any{
			"success":      true,
			"status":       "already_requested",
			"message":      "Media is already requested in Seerr",
			"overseerr_id": overseerrID,
		})
		return
	}
	if isAvailable {
		auditResult("already_available", "success", overseerrID)
		writeJSON(w, http.StatusOK, map[string]any{
			"success":      true,
			"status":       "already_available",
			"message":      "Media is already available in Seerr",
			"overseerr_id": overseerrID,
		})
		return
	}

	requestStatus := client.requestMedia(r.Context(), overseerrID, mediaType, is4k)
	switch requestStatus {
	case "success":
		auditResult("requested", "success", overseerrID)
		writeJSON(w, http.StatusOK, map[string]any{
			"success":      true,
			"status":       "requested",
			"message":      "Media successfully requested in Seerr",
			"overseerr_id": overseerrID,
		})
	case "already_requested":
		auditResult("already_requested", "success", overseerrID)
		writeJSON(w, http.StatusOK, map[string]any{
			"success":      true,
			"status":       "already_requested",
			"message":      "Media is already requested in Seerr",
			"overseerr_id": overseerrID,
		})
	default:
		auditResult("error", "failure", overseerrID)
		writeJSON(w, http.StatusOK, map[string]any{
			"success":      false,
			"status":       "error",
			"message":      fmt.Sprintf("Failed to request media: %s", requestStatus),
			"overseerr_id": overseerrID,
		})
	}
}

// seerrMediaClient is a small per-call view of the Seerr API, mirroring the
// Python SeerrClient calls this endpoint uses.
type seerrMediaClient struct {
	baseURL         string
	apiKey          string
	requesterUserID string
}

// getMediaByTMDBID ports SeerrClient.get_media_by_tmdb_id. Any non-2xx or
// transport failure is reported as not-found (Python swallows RequestException
// and returns None); a JSON decode failure is a real error.
func (c seerrMediaClient) getMediaByTMDBID(ctx context.Context, tmdbID int, mediaType string) (map[string]any, error, bool) {
	target := fmt.Sprintf("%s/api/v1/%s/%d", c.baseURL, mediaType, tmdbID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, nil, true
	}
	req.Header.Set("X-Api-Key", c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := seerrHTTPClient.Do(req)
	if err != nil {
		return nil, nil, true
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, nil, true
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, true
	}
	data, err := decodeSeerrJSON(body)
	if err != nil {
		return nil, err, false
	}
	// Python substitutes the TMDB id for the Seerr id, so preserve that.
	data["id"] = json.Number(strconv.Itoa(tmdbID))
	return data, nil, false
}

// getMediaStatus ports SeerrClient.get_media_state: status 4/5 means available,
// 1/2/3 means requested, anything else (or absent) means neither.
func (c seerrMediaClient) getMediaStatus(ctx context.Context, mediaID int, mediaType string) (bool, bool, error) {
	target := fmt.Sprintf("%s/api/v1/%s/%d", c.baseURL, mediaType, mediaID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return false, false, err
	}
	req.Header.Set("X-Api-Key", c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := seerrHTTPClient.Do(req)
	if err != nil {
		return false, false, err
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return false, false, readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, false, fmt.Errorf("seerr status lookup returned HTTP %d", resp.StatusCode)
	}
	data, err := decodeSeerrJSON(body)
	if err != nil {
		return false, false, err
	}

	var status any
	if mediaInfo, ok := data["mediaInfo"].(map[string]any); ok {
		status = mediaInfo["status"]
	}
	code, hasStatus := seerrIntValue(status)
	if !hasStatus || code == 0 {
		return false, false, nil
	}
	return code == 4 || code == 5, code == 1 || code == 2 || code == 3, nil
}

// requestMedia ports SeerrClient.request_media / _submit_request. It returns
// "success", "already_requested" or "error".
func (c seerrMediaClient) requestMedia(ctx context.Context, mediaID int, mediaType string, is4k any) string {
	payload := map[string]any{
		"mediaId":   mediaID,
		"mediaType": mediaType,
		"is4k":      is4k,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "error"
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/request", bytes.NewReader(encoded))
	if err != nil {
		return "error"
	}
	req.Header.Set("X-Api-Key", c.apiKey)
	req.Header.Set("X-Api-User", c.requesterUserID)
	req.Header.Set("Content-Type", "application/json")

	resp, err := seerrHTTPClient.Do(req)
	if err != nil {
		return "error"
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return "success"
	}
	switch resp.StatusCode {
	case http.StatusConflict:
		return "already_requested"
	case http.StatusBadRequest:
		message := seerrErrorMessage(body)
		lowered := strings.ToLower(message)
		for _, phrase := range []string{"already", "duplicate", "exists"} {
			if strings.Contains(lowered, phrase) {
				return "already_requested"
			}
		}
	}
	return "error"
}

// seerrErrorMessage mirrors _extract_error_message: the JSON "message" when
// present, otherwise the trimmed body text (capped like Python's 200 chars).
func seerrErrorMessage(body []byte) string {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var data map[string]any
	if err := decoder.Decode(&data); err == nil {
		if message, ok := data["message"]; ok && message != nil {
			return fmt.Sprint(message)
		}
	}
	text := strings.TrimSpace(string(body))
	if len(text) > 200 {
		text = text[:200]
	}
	if text == "" {
		return "no detail returned"
	}
	return text
}

// seerrIntValue reproduces Python's int() for the JSON shapes a request body
// can carry: numbers truncate toward zero, numeric strings parse, bools map to
// 1/0. Anything else fails.
func seerrIntValue(value any) (int, bool) {
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed), true
		}
		if parsed, err := typed.Float64(); err == nil {
			return int(parsed), true
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil {
			return parsed, true
		}
	case bool:
		if typed {
			return 1, true
		}
		return 0, true
	case float64:
		return int(typed), true
	case int:
		return typed, true
	}
	return 0, false
}

// seerrIsFalsy is Python truthiness for the JSON values a body field can hold.
func seerrIsFalsy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case bool:
		return !typed
	case string:
		return typed == ""
	case json.Number:
		parsed, err := typed.Float64()
		return err == nil && parsed == 0
	case float64:
		return typed == 0
	case int:
		return typed == 0
	default:
		return false
	}
}
