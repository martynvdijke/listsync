package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

// mcpWriteToolDefinitions returns the write-capable MCP tools. They reuse the
// REST handlers' validation, validation errors and side effects; none of them
// expose raw settings, setup/migrate routes, push test sends or secrets.
func mcpWriteToolDefinitions() []map[string]any {
	stringProp := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	return []map[string]any{
		{
			"name":        "add_list",
			"description": "Add a watchlist to ListSync. The list URL is derived from list_type and list_id; optional user_id selects the Seerr requester (default 1).",
			"inputSchema": mcpInputSchema(map[string]any{
				"list_type": stringProp("List source type, e.g. imdb, trakt, letterboxd."),
				"list_id":   stringProp("Source list ID or URL."),
				"user_id":   stringProp("Optional Seerr user ID to request as (default 1)."),
			}, "list_type", "list_id"),
		},
		{
			"name":        "update_list_user",
			"description": "Change which Seerr user a configured list requests media as.",
			"inputSchema": mcpInputSchema(map[string]any{
				"list_type": stringProp("List source type."),
				"list_id":   stringProp("Source list ID or URL."),
				"user_id":   stringProp("Seerr user ID to request as."),
			}, "list_type", "list_id", "user_id"),
		},
		{
			"name":        "delete_list",
			"description": "Delete a configured watchlist by list_type and list_id.",
			"inputSchema": mcpInputSchema(map[string]any{
				"list_type": stringProp("List source type."),
				"list_id":   stringProp("Source list ID or URL."),
			}, "list_type", "list_id"),
		},
		{
			"name":        "request_media",
			"description": "Request a movie or TV show from Seerr by TMDB ID, reporting whether it was requested, already requested or already available.",
			"inputSchema": mcpInputSchema(map[string]any{
				"tmdb_id":    map[string]any{"type": "integer", "minimum": 1, "description": "TMDB ID of the movie or TV show."},
				"media_type": map[string]any{"type": "string", "enum": []string{"movie", "tv"}, "description": "Media type (default movie)."},
				"is_4k":      map[string]any{"type": []string{"boolean", "null"}, "description": "Request the 4K version; null uses the configured 4K setting and omitting defaults to false."},
			}, "tmdb_id"),
		},
		{
			"name":        "sync_seerr_users",
			"description": "Re-sync the Seerr user list from the configured Seerr instance into ListSync.",
			"inputSchema": mcpInputSchema(map[string]any{}),
		},
		{
			"name":        "trigger_sync",
			"description": "Trigger a manual sync. With list_type and list_id a single-list sync runs; otherwise a full sync runs.",
			"inputSchema": mcpInputSchema(map[string]any{
				"list_type": stringProp("Optional list source type for a single-list sync (requires list_id)."),
				"list_id":   stringProp("Optional source list ID or URL for a single-list sync (requires list_type)."),
				"type":      map[string]any{"type": "string", "enum": []string{"all", "full"}, "description": "Optional full-sync type label."},
			}),
		},
		{
			"name":        "cancel_sync",
			"description": "Cancel the currently running sync in the ListSync process.",
			"inputSchema": mcpInputSchema(map[string]any{
				"job_id": stringProp("Optional job identifier echoed in the response (default \"current\")."),
			}),
		},
		{
			"name":        "set_sync_interval",
			"description": "Set the automatic sync interval in hours (greater than 0 and at most 8760).",
			"inputSchema": mcpInputSchema(map[string]any{
				"interval_hours": map[string]any{"type": "number", "exclusiveMinimum": 0, "maximum": 8760, "description": "Sync interval in hours."},
			}, "interval_hours"),
		},
		{
			"name":        "populate_sync_interval_from_env",
			"description": "Populate the stored sync interval from the SYNC_INTERVAL environment variable.",
			"inputSchema": mcpInputSchema(map[string]any{}),
		},
		{
			"name":        "register_push",
			"description": "Register a browser push notification (FCM) token.",
			"inputSchema": mcpInputSchema(map[string]any{
				"token":      stringProp("Push registration token."),
				"user_agent": stringProp("Optional browser User-Agent to associate (max 400 characters)."),
			}, "token"),
		},
		{
			"name":        "unregister_push",
			"description": "Unregister a browser push notification (FCM) token.",
			"inputSchema": mcpInputSchema(map[string]any{
				"token": stringProp("Push registration token to remove."),
			}, "token"),
		},
		{
			"name":        "cleanup_image_cache",
			"description": "Remove cached images not accessed within the given number of hours (default 720, minimum 24).",
			"inputSchema": mcpInputSchema(map[string]any{
				"hours": map[string]any{"type": "integer", "minimum": 24, "maximum": 87600, "description": "Age threshold in hours (default 720)."},
			}),
		},
	}
}

// mcpLocalResponse captures a handler response in-process so MCP write tools can
// reuse the REST handlers without opening a network connection.
type mcpLocalResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *mcpLocalResponse) Header() http.Header { return r.header }

func (r *mcpLocalResponse) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func (r *mcpLocalResponse) Write(data []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(data)
}

// decodeMCPWriteArgs decodes write-tool arguments strictly: the value must be a
// JSON object with no unknown fields. Validation problems are returned as
// ordinary tool errors (isError: true), not protocol errors.
func decodeMCPWriteArgs(raw json.RawMessage, dst any) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		raw = []byte("{}")
	} else if !strings.HasPrefix(trimmed, "{") {
		return errors.New("tool arguments must be a JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return fmt.Errorf("invalid tool arguments: %v", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return errors.New("invalid tool arguments: unexpected trailing data")
	}
	return nil
}

// mcpInvokeHandler calls an existing REST handler in-process and maps its JSON
// response to an MCP result. The request has no identity in context: a bearer
// token authenticates the operator, never a browser cookie or forward-auth
// user, so handlers such as push registration store an unknown identity.
func (s *server) mcpInvokeHandler(ctx context.Context, handler http.HandlerFunc, method, target string, payload []byte, userAgent string, pathValues map[string]string) (map[string]any, error) {
	requestCtx := context.WithValue(ctx, authContextKey{}, authIdentity{})
	request, err := http.NewRequestWithContext(requestCtx, method, "http://listsync.internal"+target, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("build internal request: %v", err)
	}
	if len(payload) > 0 {
		request.Header.Set("Content-Type", "application/json")
	}
	if userAgent != "" {
		request.Header.Set("User-Agent", userAgent)
	}
	for key, value := range pathValues {
		request.SetPathValue(key, value)
	}

	recorder := &mcpLocalResponse{header: http.Header{}}
	handler(recorder, request)
	status := recorder.status
	if status == 0 {
		status = http.StatusOK
	}

	var decoded any
	if body := bytes.TrimSpace(recorder.body.Bytes()); len(body) > 0 {
		if err := json.Unmarshal(body, &decoded); err != nil {
			decoded = string(body)
		}
	}

	if status >= http.StatusBadRequest {
		message := mcpResponseError(decoded)
		if message == "" {
			message = fmt.Sprintf("request failed with status %d", status)
		}
		return nil, errors.New(message)
	}
	result, ok := decoded.(map[string]any)
	if !ok {
		return map[string]any{"result": decoded}, nil
	}
	if success, present := result["success"].(bool); present && !success {
		message, _ := result["message"].(string)
		if message == "" {
			message = mcpResponseError(result)
		}
		if message == "" {
			message = "operation failed"
		}
		return nil, errors.New(message)
	}
	return result, nil
}

func mcpResponseError(value any) string {
	object, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	detail, ok := object["detail"]
	if !ok {
		detail, ok = object["message"]
		if !ok {
			return ""
		}
	}
	switch typed := detail.(type) {
	case string:
		return typed
	case nil:
		return ""
	default:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return fmt.Sprint(typed)
		}
		return string(encoded)
	}
}

func mcpRequiredString(value, field string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("%s is required", field)
	}
	return trimmed, nil
}

func mcpEncodePayload(value any) ([]byte, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode arguments: %v", err)
	}
	return payload, nil
}

func mcpListPath(listType, listID, suffix string) string {
	return "/api/lists/" + url.PathEscape(listType) + "/" + url.PathEscape(listID) + suffix
}

func validateMCPListTarget(listType, listID string) (string, string, error) {
	listType, err := mcpRequiredString(listType, "list_type")
	if err != nil {
		return "", "", err
	}
	listID, err = mcpRequiredString(listID, "list_id")
	if err != nil {
		return "", "", err
	}
	if len(listType) > 100 {
		return "", "", errors.New("list_type must be at most 100 characters")
	}
	if len(listID) > 4096 {
		return "", "", errors.New("list_id must be at most 4096 characters")
	}
	return listType, listID, nil
}

func (s *server) mcpAddList(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		ListType string  `json:"list_type"`
		ListID   string  `json:"list_id"`
		UserID   *string `json:"user_id"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	listType, listID, err := validateMCPListTarget(args.ListType, args.ListID)
	if err != nil {
		return nil, err
	}
	body := map[string]any{"list_type": listType, "list_id": listID}
	if args.UserID != nil {
		body["user_id"] = *args.UserID
	}
	payload, err := mcpEncodePayload(body)
	if err != nil {
		return nil, err
	}
	return s.mcpInvokeHandler(ctx, s.handleAddList, http.MethodPost, "/api/lists", payload, "", nil)
}

func (s *server) mcpUpdateListUser(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		ListType string `json:"list_type"`
		ListID   string `json:"list_id"`
		UserID   string `json:"user_id"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	listType, listID, err := validateMCPListTarget(args.ListType, args.ListID)
	if err != nil {
		return nil, err
	}
	userID, err := mcpRequiredString(args.UserID, "user_id")
	if err != nil {
		return nil, err
	}
	payload, err := mcpEncodePayload(map[string]any{"user_id": userID})
	if err != nil {
		return nil, err
	}
	return s.mcpInvokeHandler(ctx, s.handleUpdateListUser, http.MethodPatch, mcpListPath(listType, listID, "/user"), payload, "", nil)
}

func (s *server) mcpDeleteList(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		ListType string `json:"list_type"`
		ListID   string `json:"list_id"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	listType, listID, err := validateMCPListTarget(args.ListType, args.ListID)
	if err != nil {
		return nil, err
	}
	return s.mcpInvokeHandler(ctx, s.handleDeleteList, http.MethodDelete, mcpListPath(listType, listID, ""), nil, "", nil)
}

func (s *server) mcpRequestMedia(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		TMDBID    *int            `json:"tmdb_id"`
		MediaType string          `json:"media_type"`
		Is4K      json.RawMessage `json:"is_4k"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if args.TMDBID == nil || *args.TMDBID <= 0 {
		return nil, errors.New("tmdb_id must be a positive integer")
	}
	mediaType := strings.TrimSpace(args.MediaType)
	if mediaType == "" {
		mediaType = "movie"
	}
	if mediaType != "movie" && mediaType != "tv" {
		return nil, errors.New(`media_type must be "movie" or "tv"`)
	}
	body := map[string]any{
		"tmdb_id":    *args.TMDBID,
		"media_type": mediaType,
	}
	if rawIs4K := strings.TrimSpace(string(args.Is4K)); rawIs4K != "" {
		if rawIs4K == "null" {
			body["is_4k"] = nil
		} else {
			var is4K bool
			if err := json.Unmarshal(args.Is4K, &is4K); err != nil {
				return nil, errors.New("is_4k must be a boolean or null")
			}
			body["is_4k"] = is4K
		}
	}
	payload, err := mcpEncodePayload(body)
	if err != nil {
		return nil, err
	}
	return s.mcpInvokeHandler(ctx, s.handleMediaRequest, http.MethodPost, "/api/media/request", payload, "", nil)
}

func (s *server) mcpSyncSeerrUsers(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct{}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	return s.mcpInvokeHandler(ctx, s.handleSeerrUsersSync, http.MethodPost, "/api/overseerr/users/sync", nil, "", nil)
}

func (s *server) mcpTriggerSync(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		ListType string `json:"list_type"`
		ListID   string `json:"list_id"`
		Type     string `json:"type"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	listType := strings.TrimSpace(args.ListType)
	listID := strings.TrimSpace(args.ListID)
	if (listType == "") != (listID == "") {
		return nil, errors.New("list_type and list_id must be provided together")
	}
	body := map[string]any{}
	if listType != "" {
		if len(listType) > 100 {
			return nil, errors.New("list_type must be at most 100 characters")
		}
		if len(listID) > 4096 {
			return nil, errors.New("list_id must be at most 4096 characters")
		}
		body["list_type"] = listType
		body["list_id"] = listID
	}
	if syncType := strings.TrimSpace(args.Type); syncType != "" {
		if syncType != "all" && syncType != "full" {
			return nil, errors.New(`type must be "all" or "full"`)
		}
		body["type"] = syncType
	}
	payload, err := mcpEncodePayload(body)
	if err != nil {
		return nil, err
	}
	return s.mcpInvokeHandler(ctx, s.handleSyncTrigger, http.MethodPost, "/api/sync/trigger", payload, "", nil)
}

func (s *server) mcpCancelSync(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		JobID string `json:"job_id"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	jobID := strings.TrimSpace(args.JobID)
	if jobID == "" {
		jobID = "current"
	}
	if len(jobID) > 200 {
		return nil, errors.New("job_id must be at most 200 characters")
	}
	target := "/api/sync/" + url.PathEscape(jobID) + "/cancel"
	return s.mcpInvokeHandler(ctx, s.handleSyncCancel, http.MethodPost, target, nil, "", map[string]string{"job_id": jobID})
}

func (s *server) mcpSetSyncInterval(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		IntervalHours *float64 `json:"interval_hours"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if args.IntervalHours == nil {
		return nil, errors.New("interval_hours is required")
	}
	hours := *args.IntervalHours
	if math.IsNaN(hours) || math.IsInf(hours, 0) || hours <= 0 || hours > 8760 {
		return nil, errors.New("interval_hours must be greater than 0 and at most 8760")
	}
	payload, err := mcpEncodePayload(map[string]any{"interval_hours": hours})
	if err != nil {
		return nil, err
	}
	return s.mcpInvokeHandler(ctx, s.handleUpdateSyncInterval, http.MethodPut, "/api/sync-interval", payload, "", nil)
}

func (s *server) mcpPopulateSyncIntervalFromEnv(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct{}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	return s.mcpInvokeHandler(ctx, s.handleSyncIntervalFromEnv, http.MethodPost, "/api/sync-interval/sync-from-env", nil, "", nil)
}

func validateMCPPushToken(raw string) (string, error) {
	token := strings.TrimSpace(raw)
	if token == "" {
		return "", errors.New("token is required")
	}
	if utf8.RuneCountInString(token) > maxPushTokenLength {
		return "", errors.New("token is too long")
	}
	return token, nil
}

func (s *server) mcpRegisterPush(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Token     string `json:"token"`
		UserAgent string `json:"user_agent"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	token, err := validateMCPPushToken(args.Token)
	if err != nil {
		return nil, err
	}
	userAgent := args.UserAgent
	if utf8.RuneCountInString(userAgent) > 400 {
		return nil, errors.New("user_agent must be at most 400 characters")
	}
	payload, err := mcpEncodePayload(map[string]any{"token": token})
	if err != nil {
		return nil, err
	}
	return s.mcpInvokeHandler(ctx, s.handlePushRegister, http.MethodPost, "/api/notifications/push/register", payload, userAgent, nil)
}

func (s *server) mcpUnregisterPush(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Token string `json:"token"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	token, err := validateMCPPushToken(args.Token)
	if err != nil {
		return nil, err
	}
	payload, err := mcpEncodePayload(map[string]any{"token": token})
	if err != nil {
		return nil, err
	}
	return s.mcpInvokeHandler(ctx, s.handlePushUnregister, http.MethodPost, "/api/notifications/push/unregister", payload, "", nil)
}

func (s *server) mcpCleanupImageCache(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Hours *int `json:"hours"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	hours := 720
	if args.Hours != nil {
		hours = *args.Hours
	}
	if hours < 24 || hours > 87600 {
		return nil, errors.New("hours must be between 24 and 87600")
	}
	target := "/api/images/cache/cleanup?hours=" + strconv.Itoa(hours)
	return s.mcpInvokeHandler(ctx, s.handleImageCacheCleanupPost, http.MethodPost, target, nil, "", nil)
}
