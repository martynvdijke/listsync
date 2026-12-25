package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/martynvdijke/listsync/backend/internal/store"
)

const (
	mcpServerName       = "listsync"
	mcpServerVersion    = "1.0.0"
	mcpLegacyProtocol   = "2025-11-25"
	mcpMaxRequestBody   = 4 << 20
	mcpDefaultListLimit = 50
	mcpMaxListLimit     = 200
)

// mcpSupportedLegacyProtocols lists the pre-2026 MCP revisions the initialize
// handshake supports. Clients negotiate one of these; anything else falls back
// to mcpLegacyProtocol.
var mcpSupportedLegacyProtocols = []string{
	"2024-11-05",
	"2025-03-26",
	"2025-06-18",
	"2025-11-25",
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

var rpcNullID = json.RawMessage("null")

// mcpInvalidArgsError marks malformed tool arguments as a JSON-RPC invalid
// params error (-32602) rather than a tool-level isError result.
type mcpInvalidArgsError struct{ message string }

func (e *mcpInvalidArgsError) Error() string { return e.message }

// handleMCP serves POST /api/mcp, a Model Context Protocol server (read and
// safe write tools) over Streamable HTTP (JSON-RPC 2.0). Authentication is
// enforced by mcpTokenValid in authGate: only a static bearer token is accepted,
// never a browser cookie, OIDC session or redirect. Write tools reuse the REST
// handlers with a cleared identity context, so bearer MCP traffic never inherits
// a browser or forward-auth user.
func (s *server) handleMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed, rpcResponse{
			JSONRPC: "2.0",
			ID:      rpcNullID,
			Error:   &rpcError{Code: -32600, Message: "method not allowed; use POST"},
		})
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, mcpMaxRequestBody+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			ID:      rpcNullID,
			Error:   &rpcError{Code: -32700, Message: "failed to read request body"},
		})
		return
	}
	if len(body) > mcpMaxRequestBody {
		writeJSON(w, http.StatusRequestEntityTooLarge, rpcResponse{
			JSONRPC: "2.0",
			ID:      rpcNullID,
			Error:   &rpcError{Code: -32600, Message: "request body too large"},
		})
		return
	}

	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "[") {
		writeJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			ID:      rpcNullID,
			Error:   &rpcError{Code: -32600, Message: "JSON-RPC batch requests are not supported"},
		})
		return
	}

	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			ID:      rpcNullID,
			Error:   &rpcError{Code: -32700, Message: "parse error"},
		})
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		id := req.ID
		if len(id) == 0 {
			id = rpcNullID
		}
		writeJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			ID:      id,
			Error:   &rpcError{Code: -32600, Message: "invalid JSON-RPC request"},
		})
		return
	}

	// JSON-RPC notifications have no id and expect no response body.
	if len(req.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	w.Header().Set("MCP-Protocol-Version", mcpNegotiateProtocol(req))
	w.Header().Set("Cache-Control", "no-store")

	result, rpcErr := s.dispatchMCP(r.Context(), req)
	if rpcErr != nil {
		writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr})
		return
	}
	writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result})
}

func mcpSupportedProtocol(version string) bool {
	for _, v := range mcpSupportedLegacyProtocols {
		if version == v {
			return true
		}
	}
	return false
}

func mcpNegotiateProtocol(req rpcRequest) string {
	if req.Method == "initialize" && len(req.Params) > 0 {
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &params) == nil && mcpSupportedProtocol(params.ProtocolVersion) {
			return params.ProtocolVersion
		}
	}
	return mcpLegacyProtocol
}

func (s *server) dispatchMCP(ctx context.Context, req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		version := mcpLegacyProtocol
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &params) == nil && mcpSupportedProtocol(params.ProtocolVersion) {
			version = params.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    mcpServerName,
				"version": mcpServerVersion,
			},
			"instructions": "Access to this ListSync instance: read configured lists, synced items, requested or failed items, sync status and history, and aggregate stats, and perform safe write actions such as adding/updating/deleting lists, requesting media in Seerr, syncing Seerr users, triggering/cancelling syncs, setting the sync interval, managing push registrations and cleaning the image cache. Use list_lists to see configured lists, list_items to search synced items, sync_status for the current/latest sync, list_sync_sessions for recent runs, list_attention_items for requested or failed items, and get_stats for aggregate metrics. Raw settings, setup/migrate routes, push test sends and secrets are not exposed.",
		}, nil

	case "ping":
		return map[string]any{}, nil

	case "tools/list":
		return map[string]any{"tools": mcpToolDefinitions()}, nil

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
			return nil, &rpcError{Code: -32602, Message: "tools/call requires a tool name"}
		}
		if !mcpToolExists(params.Name) {
			return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool: %s", params.Name)}
		}
		result, err := s.callMCPTool(ctx, params.Name, params.Arguments)
		if err != nil {
			var invalid *mcpInvalidArgsError
			if errors.As(err, &invalid) {
				return nil, &rpcError{Code: -32602, Message: invalid.Error()}
			}
			return mcpToolErrorResult(err.Error()), nil
		}
		return mcpToolResult(result), nil

	case "notifications/initialized", "notifications/cancelled":
		return map[string]any{}, nil

	default:
		if strings.HasPrefix(req.Method, "notifications/") {
			return map[string]any{}, nil
		}
		return nil, &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)}
	}
}

func mcpToolErrorResult(message string) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": message}},
		"isError": true,
	}
}

func mcpToolResult(v any) map[string]any {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return mcpToolErrorResult("failed to encode tool result")
	}
	return map[string]any{
		"content":           []map[string]any{{"type": "text", "text": string(b)}},
		"structuredContent": v,
	}
}

func mcpInputSchema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	schema := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func mcpLimitSchema() map[string]any {
	return map[string]any{
		"type":        "integer",
		"minimum":     1,
		"maximum":     mcpMaxListLimit,
		"description": "Maximum number of results to return (default 50, max 200).",
	}
}

func mcpOffsetSchema() map[string]any {
	return map[string]any{
		"type":        "integer",
		"minimum":     0,
		"description": "Number of results to skip for pagination (default 0).",
	}
}

func mcpToolDefinitions() []map[string]any {
	readTools := []map[string]any{
		{
			"name":        "list_lists",
			"description": "List configured watchlists with their type, URL, display name, item count, last sync time and assigned Seerr user.",
			"inputSchema": mcpInputSchema(map[string]any{
				"type":  map[string]any{"type": "string", "description": "Optional list type filter, e.g. imdb, trakt, anilist."},
				"limit": mcpLimitSchema(),
			}),
		},
		{
			"name":        "list_items",
			"description": "List synced items with optional list, media type, status and text filters. Each row includes status, IDs, sync session, source list and error details when present.",
			"inputSchema": mcpInputSchema(map[string]any{
				"list_type":  map[string]any{"type": "string", "description": "Filter by list type, e.g. imdb or trakt."},
				"list_id":    map[string]any{"type": "string", "description": "Filter by list ID or list URL."},
				"media_type": map[string]any{"type": "string", "description": "Filter by media type, e.g. movie or tv."},
				"status":     map[string]any{"type": "string", "description": "Exact item status filter, e.g. requested, already_available, not_found, error."},
				"search":     map[string]any{"type": "string", "description": "Case-insensitive text search on item title."},
				"limit":      mcpLimitSchema(),
				"offset":     mcpOffsetSchema(),
			}),
		},
		{
			"name":        "sync_status",
			"description": "Get the latest sync summary and the current in-progress sync session, if any.",
			"inputSchema": mcpInputSchema(map[string]any{}),
		},
		{
			"name":        "list_sync_sessions",
			"description": "List recent sync sessions (newest first) with status, duration, item counts, result buckets and lists. Filter by sync type or date range.",
			"inputSchema": mcpInputSchema(map[string]any{
				"type":       map[string]any{"type": "string", "enum": []string{"full", "single"}, "description": "Optional sync type filter: full or single."},
				"start_date": map[string]any{"type": "string", "description": "Optional inclusive start date (YYYY-MM-DD)."},
				"end_date":   map[string]any{"type": "string", "description": "Optional inclusive end date (YYYY-MM-DD)."},
				"limit":      mcpLimitSchema(),
				"offset":     mcpOffsetSchema(),
			}),
		},
		{
			"name":        "list_attention_items",
			"description": "List items that need attention: items queued as requests (requested), items that failed (not_found, error, request_failed), or all of them.",
			"inputSchema": mcpInputSchema(map[string]any{
				"filter": map[string]any{
					"type":        "string",
					"enum":        []string{"requested", "failed", "all"},
					"description": "Which items to list: requested (default), failed, or all.",
				},
				"search":     map[string]any{"type": "string", "description": "Case-insensitive text search on item title."},
				"media_type": map[string]any{"type": "string", "description": "Filter by media type, e.g. movie or tv."},
				"limit":      mcpLimitSchema(),
				"offset":     mcpOffsetSchema(),
			}),
		},
		{
			"name":        "get_stats",
			"description": "Get aggregate statistics: sync stats, data quality, status breakdown and sync history summary.",
			"inputSchema": mcpInputSchema(map[string]any{}),
		},
	}
	return append(readTools, mcpWriteToolDefinitions()...)
}

func mcpToolExists(name string) bool {
	for _, t := range mcpToolDefinitions() {
		if t["name"] == name {
			return true
		}
	}
	return false
}

func decodeMCPArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(trimmed, "{") {
		return &mcpInvalidArgsError{"tool arguments must be a JSON object"}
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return &mcpInvalidArgsError{fmt.Sprintf("invalid tool arguments: %v", err)}
	}
	return nil
}

func clampMCPLimit(limit int) int {
	if limit <= 0 {
		return mcpDefaultListLimit
	}
	if limit > mcpMaxListLimit {
		return mcpMaxListLimit
	}
	return limit
}

func clampMCPOffset(offset int) int {
	if offset < 0 {
		return 0
	}
	return offset
}

func (s *server) callMCPTool(ctx context.Context, name string, rawArgs json.RawMessage) (any, error) {
	switch name {
	case "list_lists":
		return s.mcpListLists(ctx, rawArgs)
	case "list_items":
		return s.mcpListItems(ctx, rawArgs)
	case "sync_status":
		return s.mcpSyncStatus(ctx)
	case "list_sync_sessions":
		return s.mcpListSyncSessions(ctx, rawArgs)
	case "list_attention_items":
		return s.mcpListAttentionItems(ctx, rawArgs)
	case "get_stats":
		return s.mcpGetStats(ctx)
	case "add_list":
		return s.mcpAddList(ctx, rawArgs)
	case "update_list_user":
		return s.mcpUpdateListUser(ctx, rawArgs)
	case "delete_list":
		return s.mcpDeleteList(ctx, rawArgs)
	case "request_media":
		return s.mcpRequestMedia(ctx, rawArgs)
	case "sync_seerr_users":
		return s.mcpSyncSeerrUsers(ctx, rawArgs)
	case "trigger_sync":
		return s.mcpTriggerSync(ctx, rawArgs)
	case "cancel_sync":
		return s.mcpCancelSync(ctx, rawArgs)
	case "set_sync_interval":
		return s.mcpSetSyncInterval(ctx, rawArgs)
	case "populate_sync_interval_from_env":
		return s.mcpPopulateSyncIntervalFromEnv(ctx, rawArgs)
	case "register_push":
		return s.mcpRegisterPush(ctx, rawArgs)
	case "unregister_push":
		return s.mcpUnregisterPush(ctx, rawArgs)
	case "cleanup_image_cache":
		return s.mcpCleanupImageCache(ctx, rawArgs)
	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

func (s *server) mcpListLists(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Type  string `json:"type"`
		Limit int    `json:"limit"`
	}
	if err := decodeMCPArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	limit := clampMCPLimit(args.Limit)
	typeFilter := strings.ToLower(strings.TrimSpace(args.Type))

	rows, err := s.store.Lists(ctx)
	if err != nil {
		return nil, err
	}
	filtered := make([]map[string]any, 0, len(rows))
	for _, list := range rows {
		if typeFilter != "" && strings.ToLower(list.ListType) != typeFilter {
			continue
		}
		listURL := list.ListURL
		if listURL == "" {
			listURL = store.ConstructListURL(list.ListType, list.ListID)
		}
		filtered = append(filtered, map[string]any{
			"list_type":         list.ListType,
			"list_id":           list.ListID,
			"list_url":          listURL,
			"display_name":      store.DisplayName(list),
			"item_count":        list.ItemCount,
			"last_synced":       list.LastSynced,
			"user_id":           list.UserID,
			"user_display_name": list.UserDisplayName,
		})
	}
	total := len(filtered)
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return map[string]any{
		"lists": filtered,
		"total": total,
		"limit": limit,
	}, nil
}

func mcpSyncItem(row store.SyncItemRow) map[string]any {
	return map[string]any{
		"id":               row.ID,
		"title":            row.Title,
		"media_type":       row.MediaType,
		"year":             row.Year,
		"imdb_id":          row.IMDbID,
		"tmdb_id":          row.TMDbID,
		"overseerr_id":     row.OverseerrID,
		"status":           row.Status,
		"list_type":        row.ListType,
		"list_id":          row.ListID,
		"processed_at":     row.ProcessedAt,
		"sync_session":     row.SyncSession,
		"item_number":      row.ItemNumber,
		"total_items":      row.TotalItems,
		"item_id":          row.ItemID,
		"db_status":        row.DBStatus,
		"source_list_type": row.SourceListType,
		"source_list_id":   row.SourceListID,
		"error_details":    row.ErrorDetails,
	}
}

func mcpSyncItemRows(rows []store.SyncItemRow) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, mcpSyncItem(row))
	}
	return out
}

func (s *server) mcpListItems(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		ListType  string `json:"list_type"`
		ListID    string `json:"list_id"`
		MediaType string `json:"media_type"`
		Status    string `json:"status"`
		Search    string `json:"search"`
		Limit     int    `json:"limit"`
		Offset    int    `json:"offset"`
	}
	if err := decodeMCPArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	limit := clampMCPLimit(args.Limit)
	offset := clampMCPOffset(args.Offset)

	query := store.SyncItemsQuery{
		Search:    strings.TrimSpace(args.Search),
		MediaType: strings.TrimSpace(args.MediaType),
		ListType:  strings.TrimSpace(args.ListType),
		ListID:    strings.TrimSpace(args.ListID),
		Limit:     &limit,
		Offset:    &offset,
	}
	if status := strings.TrimSpace(args.Status); status != "" {
		query.Statuses = []string{status}
	}

	page, err := s.store.SyncItems(ctx, query)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"items":       mcpSyncItemRows(page.Items),
		"total":       page.Total,
		"limit":       limit,
		"offset":      offset,
		"movie_count": page.MovieCount,
		"tv_count":    page.TVCount,
	}, nil
}

func (s *server) mcpSyncStatus(ctx context.Context) (any, error) {
	latest, err := s.store.LatestSync(ctx)
	if err != nil {
		return nil, err
	}
	var latestValue any
	if latest != nil {
		latestValue = map[string]any{
			"session_id":  latest.SessionID,
			"sync_type":   latest.SyncType,
			"status":      latest.Status,
			"start_time":  latest.StartTime,
			"end_time":    latest.EndTime,
			"in_progress": latest.InProgress,
		}
	}

	current, err := s.store.CurrentSync(ctx, false)
	if err != nil {
		return nil, err
	}
	var currentValue any
	if current != nil {
		currentValue = map[string]any{
			"session_id":      current.SessionID,
			"sync_type":       current.SyncType,
			"in_progress":     current.InProgress,
			"status":          current.Status,
			"start_time":      current.StartTime,
			"end_time":        current.EndTime,
			"list_type":       current.ListType,
			"list_id":         current.ListID,
			"last_heartbeat":  current.LastHeartbeat,
			"total_items":     current.TotalItems,
			"items_requested": current.ItemsRequested,
			"items_skipped":   current.ItemsSkipped,
			"items_errors":    current.ItemsErrors,
			"error_message":   current.ErrorMessage,
		}
	}
	return map[string]any{
		"latest_sync":  latestValue,
		"current_sync": currentValue,
	}, nil
}

func (s *server) mcpListSyncSessions(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Type      string `json:"type"`
		StartDate string `json:"start_date"`
		EndDate   string `json:"end_date"`
		Limit     int    `json:"limit"`
		Offset    int    `json:"offset"`
	}
	if err := decodeMCPArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	limit := clampMCPLimit(args.Limit)
	offset := clampMCPOffset(args.Offset)
	syncType := strings.TrimSpace(args.Type)
	if syncType != "full" && syncType != "single" {
		syncType = ""
	}

	page, err := s.store.SyncSessions(ctx, store.SyncSessionsQuery{
		Limit:     limit,
		Offset:    offset,
		SyncType:  syncType,
		StartDate: strings.TrimSpace(args.StartDate),
		EndDate:   strings.TrimSpace(args.EndDate),
	})
	if err != nil {
		return nil, err
	}
	sessions := make([]map[string]any, 0, len(page.Sessions))
	for _, session := range page.Sessions {
		sessions = append(sessions, map[string]any{
			"id":              session.ID,
			"type":            session.Type,
			"status":          session.Status,
			"start_timestamp": session.StartTimestamp,
			"end_timestamp":   session.EndTimestamp,
			"duration":        session.Duration,
			"total_items":     session.TotalItems,
			"processed_items": session.ProcessedItems,
			"results":         session.Results,
			"lists":           session.Lists,
		})
	}
	return map[string]any{
		"sessions": sessions,
		"total":    page.Total,
		"limit":    limit,
		"offset":   offset,
	}, nil
}

func (s *server) mcpListAttentionItems(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Filter    string `json:"filter"`
		Search    string `json:"search"`
		MediaType string `json:"media_type"`
		Limit     int    `json:"limit"`
		Offset    int    `json:"offset"`
	}
	if err := decodeMCPArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	filter := strings.ToLower(strings.TrimSpace(args.Filter))
	if filter == "" {
		filter = "requested"
	}
	if filter != "requested" && filter != "failed" && filter != "all" {
		return nil, &mcpInvalidArgsError{`filter must be "requested", "failed" or "all"`}
	}
	limit := clampMCPLimit(args.Limit)
	offset := clampMCPOffset(args.Offset)
	search := strings.TrimSpace(args.Search)
	mediaType := strings.TrimSpace(args.MediaType)

	if filter == "requested" {
		page, err := s.store.RequestedItems(ctx, store.RequestedItemsQuery{
			Search:    search,
			MediaType: mediaType,
			Limit:     limit,
			Offset:    offset,
		})
		if err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(page.Items))
		for _, item := range page.Items {
			items = append(items, map[string]any{
				"id":           item.ID,
				"title":        item.Title,
				"media_type":   item.MediaType,
				"imdb_id":      item.IMDbID,
				"overseerr_id": item.OverseerrID,
				"status":       item.Status,
				"last_synced":  item.LastSynced,
			})
		}
		return map[string]any{
			"filter":      filter,
			"items":       items,
			"total":       page.TotalItems,
			"total_count": page.TotalCount,
			"limit":       limit,
			"offset":      offset,
		}, nil
	}

	statuses := []string{"not_found", "error", "request_failed"}
	if filter == "all" {
		statuses = append([]string{"requested"}, statuses...)
	}
	page, err := s.store.SyncItems(ctx, store.SyncItemsQuery{
		Statuses:  statuses,
		Search:    search,
		MediaType: mediaType,
		Limit:     &limit,
		Offset:    &offset,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"filter":      filter,
		"items":       mcpSyncItemRows(page.Items),
		"total":       page.Total,
		"limit":       limit,
		"offset":      offset,
		"movie_count": page.MovieCount,
		"tv_count":    page.TVCount,
	}, nil
}

func (s *server) mcpGetStats(ctx context.Context) (any, error) {
	syncStats, err := s.store.SyncStats(ctx)
	if err != nil {
		return nil, err
	}
	quality, err := s.store.DataQuality(ctx)
	if err != nil {
		return nil, err
	}
	breakdown, err := s.store.StatusBreakdown(ctx)
	if err != nil {
		return nil, err
	}
	history, err := s.store.SyncHistoryStats(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"sync_stats":         syncStats,
		"data_quality":       quality,
		"status_breakdown":   breakdown,
		"sync_history_stats": history,
	}, nil
}
