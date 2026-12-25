package api_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"os"
	"path/filepath"

	"github.com/martynvdijke/listsync/backend/internal/api"
	"github.com/martynvdijke/listsync/backend/internal/auth"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

func mcpPost(t *testing.T, handler http.Handler, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func mcpCall(t *testing.T, handler http.Handler, token, method string, params any) *httptest.ResponseRecorder {
	t.Helper()
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
	}
	if params != nil {
		payload["params"] = params
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	return mcpPost(t, handler, token, string(body))
}

func decodeRPC(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response %q: %v", recorder.Body.String(), err)
	}
	return body
}

func rpcErrorCode(t *testing.T, recorder *httptest.ResponseRecorder) float64 {
	t.Helper()
	body := decodeRPC(t, recorder)
	errObj, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("response has no error: %#v", body)
	}
	code, _ := errObj["code"].(float64)
	return code
}

// toolStructured calls a tool and returns the structuredContent object.
func toolStructured(t *testing.T, handler http.Handler, token, name string, args map[string]any) map[string]any {
	t.Helper()
	recorder := mcpCall(t, handler, token, "tools/call", map[string]any{
		"name":      name,
		"arguments": args,
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("tools/call %s status = %d, body = %s", name, recorder.Code, recorder.Body.String())
	}
	body := decodeRPC(t, recorder)
	if body["error"] != nil {
		t.Fatalf("tools/call %s error = %#v", name, body["error"])
	}
	result, ok := body["result"].(map[string]any)
	if !ok {
		t.Fatalf("tools/call %s result = %#v", name, body["result"])
	}
	if result["isError"] == true {
		t.Fatalf("tools/call %s returned isError: %#v", name, result)
	}
	// Every successful result carries both text JSON content and structuredContent.
	content, ok := result["content"].([]any)
	if !ok || len(content) != 1 {
		t.Fatalf("tools/call %s content = %#v", name, result["content"])
	}
	text := content[0].(map[string]any)["text"].(string)
	var fromText map[string]any
	if err := json.Unmarshal([]byte(text), &fromText); err != nil {
		t.Fatalf("tools/call %s text content is not JSON: %v", name, err)
	}
	structured, ok := result["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("tools/call %s structuredContent missing: %#v", name, result)
	}
	return structured
}

func TestMCPAuth(t *testing.T) {
	st := &fakeStore{}
	handler := newHandler(t, st, api.Options{APIToken: "api-secret", MCPToken: "mcp-secret"})

	t.Run("missing token is 401 json", func(t *testing.T) {
		recorder := mcpPost(t, handler, "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
		if got := recorder.Header().Get("WWW-Authenticate"); got != "Bearer" {
			t.Fatalf("WWW-Authenticate = %q", got)
		}
		if got := recorder.Header().Get("Content-Type"); got != "application/json" {
			t.Fatalf("Content-Type = %q", got)
		}
		body := decodeRPC(t, recorder)
		if body["error"] == nil {
			t.Fatalf("body = %#v", body)
		}
	})

	t.Run("invalid token is 401", func(t *testing.T) {
		recorder := mcpPost(t, handler, "wrong", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
		if recorder.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Fatalf("WWW-Authenticate = %q", recorder.Header().Get("WWW-Authenticate"))
		}
	})

	t.Run("cookie is never accepted", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		request.Header.Set("Cookie", "listsync-session=whatever")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
	})

	t.Run("dedicated and api tokens both work", func(t *testing.T) {
		for _, token := range []string{"mcp-secret", "api-secret"} {
			recorder := mcpPost(t, handler, token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
			if recorder.Code != http.StatusOK {
				t.Fatalf("token %q status = %d, body = %s", token, recorder.Code, recorder.Body.String())
			}
		}
	})

	t.Run("no configured token rejects everything", func(t *testing.T) {
		unconfigured := newHandler(t, &fakeStore{}, api.Options{})
		recorder := mcpPost(t, unconfigured, "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", recorder.Code)
		}
		recorder = mcpPost(t, unconfigured, "anything", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status with token = %d", recorder.Code)
		}
	})
}

func TestMCPMethodNotAllowed(t *testing.T) {
	st := &fakeStore{}
	handler := newHandler(t, st, api.Options{MCPToken: "mcp-secret"})
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodOptions} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(method, "/api/mcp", nil))
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s status = %d, body = %s", method, recorder.Code, recorder.Body.String())
		}
		if got := recorder.Header().Get("Allow"); got != "POST" {
			t.Fatalf("%s Allow = %q", method, got)
		}
	}
}

func TestMCPProtocol(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{MCPToken: "mcp-secret"})

	t.Run("initialize negotiates version and sets headers", func(t *testing.T) {
		for _, version := range []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25"} {
			recorder := mcpCall(t, handler, "mcp-secret", "initialize", map[string]any{
				"protocolVersion": version,
				"clientInfo":      map[string]any{"name": "test", "version": "1"},
				"capabilities":    map[string]any{},
			})
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
			}
			if got := recorder.Header().Get("MCP-Protocol-Version"); got != version {
				t.Fatalf("MCP-Protocol-Version = %q, want %q", got, version)
			}
			if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q", got)
			}
			if got := recorder.Header().Get("Content-Type"); got != "application/json" {
				t.Fatalf("Content-Type = %q", got)
			}
			body := decodeRPC(t, recorder)
			result := body["result"].(map[string]any)
			if result["protocolVersion"] != version {
				t.Fatalf("protocolVersion = %v, want %q", result["protocolVersion"], version)
			}
			serverInfo := result["serverInfo"].(map[string]any)
			if serverInfo["name"] != "listsync" || serverInfo["version"] != "1.0.0" {
				t.Fatalf("serverInfo = %#v", serverInfo)
			}
			capabilities := result["capabilities"].(map[string]any)
			tools := capabilities["tools"].(map[string]any)
			if tools["listChanged"] != false {
				t.Fatalf("capabilities.tools = %#v", tools)
			}
			if result["instructions"] == "" || result["instructions"] == nil {
				t.Fatalf("instructions missing: %#v", result)
			}
		}
	})

	t.Run("initialize unknown version falls back to legacy", func(t *testing.T) {
		recorder := mcpCall(t, handler, "mcp-secret", "initialize", map[string]any{"protocolVersion": "1999-01-01"})
		body := decodeRPC(t, recorder)
		if got := body["result"].(map[string]any)["protocolVersion"]; got != "2025-11-25" {
			t.Fatalf("protocolVersion = %v", got)
		}
		if got := recorder.Header().Get("MCP-Protocol-Version"); got != "2025-11-25" {
			t.Fatalf("MCP-Protocol-Version = %q", got)
		}
	})

	t.Run("notifications initialized is 202 with no body", func(t *testing.T) {
		recorder := mcpPost(t, handler, "mcp-secret", `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
		if recorder.Code != http.StatusAccepted {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
		if recorder.Body.Len() != 0 {
			t.Fatalf("body = %q, want empty", recorder.Body.String())
		}
	})

	t.Run("ping returns empty object", func(t *testing.T) {
		recorder := mcpCall(t, handler, "mcp-secret", "ping", nil)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d", recorder.Code)
		}
		body := decodeRPC(t, recorder)
		result := body["result"].(map[string]any)
		if len(result) != 0 {
			t.Fatalf("ping result = %#v", result)
		}
	})

	t.Run("tools/list exposes read and write tools", func(t *testing.T) {
		recorder := mcpCall(t, handler, "mcp-secret", "tools/list", nil)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
		body := decodeRPC(t, recorder)
		tools := body["result"].(map[string]any)["tools"].([]any)
		names := make(map[string]bool)
		for _, raw := range tools {
			tool := raw.(map[string]any)
			name, _ := tool["name"].(string)
			names[name] = true
			if tool["description"] == "" || tool["description"] == nil {
				t.Errorf("tool %q has no description", name)
			}
			schema, ok := tool["inputSchema"].(map[string]any)
			if !ok || schema["type"] != "object" {
				t.Errorf("tool %q schema = %#v", name, tool["inputSchema"])
			}
			if _, ok := schema["properties"].(map[string]any); !ok {
				t.Errorf("tool %q properties missing", name)
			}
		}
		for _, want := range []string{
			"list_lists", "list_items", "sync_status", "list_sync_sessions", "list_attention_items", "get_stats",
			"add_list", "update_list_user", "delete_list", "request_media", "sync_seerr_users",
			"trigger_sync", "cancel_sync", "set_sync_interval", "populate_sync_interval_from_env",
			"register_push", "unregister_push", "cleanup_image_cache",
		} {
			if !names[want] {
				t.Errorf("missing tool %q in %#v", want, names)
			}
		}
		for _, forbidden := range []string{"update_settings", "setup_migrate", "push_test", "delete_account", "api_token"} {
			if names[forbidden] {
				t.Errorf("forbidden tool %q exposed", forbidden)
			}
		}
		if len(names) != 18 {
			t.Errorf("expected 18 tools, got %d: %#v", len(names), names)
		}
	})

	t.Run("unknown tool is -32602", func(t *testing.T) {
		recorder := mcpCall(t, handler, "mcp-secret", "tools/call", map[string]any{"name": "drop_database"})
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d", recorder.Code)
		}
		if code := rpcErrorCode(t, recorder); code != -32602 {
			t.Fatalf("error code = %v, want -32602", code)
		}
	})

	t.Run("missing tool name is -32602", func(t *testing.T) {
		recorder := mcpCall(t, handler, "mcp-secret", "tools/call", map[string]any{})
		if code := rpcErrorCode(t, recorder); code != -32602 {
			t.Fatalf("error code = %v, want -32602", code)
		}
	})

	t.Run("malformed arguments are -32602", func(t *testing.T) {
		for _, args := range []any{"not-an-object", map[string]any{"limit": "x"}} {
			recorder := mcpCall(t, handler, "mcp-secret", "tools/call", map[string]any{"name": "list_items", "arguments": args})
			if code := rpcErrorCode(t, recorder); code != -32602 {
				t.Fatalf("args %#v error code = %v, want -32602", args, code)
			}
		}
		recorder := mcpCall(t, handler, "mcp-secret", "tools/call", map[string]any{
			"name":      "list_attention_items",
			"arguments": map[string]any{"filter": "bogus"},
		})
		if code := rpcErrorCode(t, recorder); code != -32602 {
			t.Fatalf("bogus filter error code = %v, want -32602", code)
		}
	})

	t.Run("tool failure is an isError result", func(t *testing.T) {
		failing := newHandler(t, &fakeStore{listsErr: errors.New("database exploded")}, api.Options{MCPToken: "mcp-secret"})
		recorder := mcpCall(t, failing, "mcp-secret", "tools/call", map[string]any{"name": "list_lists"})
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
		body := decodeRPC(t, recorder)
		if body["error"] != nil {
			t.Fatalf("unexpected rpc error: %#v", body["error"])
		}
		result := body["result"].(map[string]any)
		if result["isError"] != true {
			t.Fatalf("result = %#v", result)
		}
		content := result["content"].([]any)
		if !strings.Contains(content[0].(map[string]any)["text"].(string), "database exploded") {
			t.Fatalf("content = %#v", content)
		}
	})

	t.Run("batch array rejected", func(t *testing.T) {
		recorder := mcpPost(t, handler, "mcp-secret", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", recorder.Code)
		}
		if code := rpcErrorCode(t, recorder); code != -32600 {
			t.Fatalf("error code = %v", code)
		}
	})

	t.Run("invalid json rejected", func(t *testing.T) {
		recorder := mcpPost(t, handler, "mcp-secret", `{not json`)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", recorder.Code)
		}
		if code := rpcErrorCode(t, recorder); code != -32700 {
			t.Fatalf("error code = %v", code)
		}
	})

	t.Run("invalid jsonrpc or method rejected", func(t *testing.T) {
		for _, body := range []string{
			`{"jsonrpc":"1.0","id":1,"method":"ping"}`,
			`{"jsonrpc":"2.0","id":1}`,
		} {
			recorder := mcpPost(t, handler, "mcp-secret", body)
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("body %s status = %d", body, recorder.Code)
			}
			if code := rpcErrorCode(t, recorder); code != -32600 {
				t.Fatalf("body %s error code = %v", body, code)
			}
		}
	})

	t.Run("unknown method is -32601", func(t *testing.T) {
		recorder := mcpCall(t, handler, "mcp-secret", "resources/list", nil)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d", recorder.Code)
		}
		if code := rpcErrorCode(t, recorder); code != -32601 {
			t.Fatalf("error code = %v", code)
		}
	})

	t.Run("body over 4MiB is 413", func(t *testing.T) {
		big := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("a", 4<<20) + `"}}`
		recorder := mcpPost(t, handler, "mcp-secret", big)
		if recorder.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
	})
}

func TestMCPTools(t *testing.T) {
	token := "mcp-secret"

	t.Run("list_lists filters by type and clamps limit", func(t *testing.T) {
		st := &fakeStore{
			lists: []store.List{
				{ID: 1, ListType: "imdb", ListID: "ur1", ListURL: "https://www.imdb.com/user/ur1/watchlist", ItemCount: 2, LastSynced: ptr("2026-01-01 10:00:00"), UserID: "1"},
				{ID: 2, ListType: "trakt", ListID: "42", ItemCount: 0, UserID: "2"},
			},
		}
		handler := newHandler(t, st, api.Options{MCPToken: token})
		all := toolStructured(t, handler, token, "list_lists", nil)
		if all["total"].(float64) != 2 {
			t.Fatalf("total = %v", all["total"])
		}
		lists := all["lists"].([]any)
		if len(lists) != 2 {
			t.Fatalf("lists = %#v", lists)
		}
		first := lists[0].(map[string]any)
		if first["list_type"] != "imdb" || first["display_name"] != "watchlist" || first["list_url"] != "https://www.imdb.com/user/ur1/watchlist" {
			t.Fatalf("first = %#v", first)
		}
		second := lists[1].(map[string]any)
		if second["list_url"] != "https://trakt.tv/lists/42" {
			t.Fatalf("constructed url = %#v", second["list_url"])
		}

		filtered := toolStructured(t, handler, token, "list_lists", map[string]any{"type": "trakt", "limit": 999})
		if filtered["total"].(float64) != 1 || len(filtered["lists"].([]any)) != 1 {
			t.Fatalf("filtered = %#v", filtered)
		}
		if filtered["limit"].(float64) != 200 {
			t.Fatalf("limit = %v, want 200", filtered["limit"])
		}
	})

	t.Run("list_items passes filters and clamps limit and offset", func(t *testing.T) {
		st := &fakeStore{}
		fakeViewsStates[st] = &fakeViewsState{
			syncResponses: []fakeSyncItemsResult{
				{page: store.SyncItemsPage{
					Items: []store.SyncItemRow{
						{
							ID: 7, Title: ptr("Dune"), MediaType: ptr("movie"), Year: ptr(int64(2021)),
							Status: ptr("requested"),
						},
					},
					Total: 1, MovieCount: 1,
				}},
			},
		}
		handler := newHandler(t, st, api.Options{MCPToken: token})
		result := toolStructured(t, handler, token, "list_items", map[string]any{
			"list_type":  "imdb",
			"list_id":    "ur1",
			"media_type": "movie",
			"status":     "requested",
			"search":     "Dune",
			"limit":      999,
			"offset":     -5,
		})
		if result["total"].(float64) != 1 || result["limit"].(float64) != 200 || result["offset"].(float64) != 0 {
			t.Fatalf("result = %#v", result)
		}
		items := result["items"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["title"] != "Dune" {
			t.Fatalf("items = %#v", items)
		}
		state := fakeViewsStates[st]
		if len(state.syncQueries) != 1 {
			t.Fatalf("syncQueries = %d", len(state.syncQueries))
		}
		query := state.syncQueries[0]
		if query.ListType != "imdb" || query.ListID != "ur1" || query.MediaType != "movie" || query.Search != "Dune" {
			t.Fatalf("query filters = %#v", query)
		}
		if len(query.Statuses) != 1 || query.Statuses[0] != "requested" {
			t.Fatalf("statuses = %#v", query.Statuses)
		}
		if query.Limit == nil || *query.Limit != 200 || query.Offset == nil || *query.Offset != 0 {
			t.Fatalf("pagination = limit %v offset %v", query.Limit, query.Offset)
		}
	})

	t.Run("sync_status returns latest and current", func(t *testing.T) {
		st := &fakeStore{
			latest: &store.SyncSummary{
				SessionID: "s-latest", SyncType: "full", Status: ptr("completed"),
				StartTime: ptr("2026-01-01 10:00:00"), EndTime: ptr("2026-01-01 10:01:00"),
			},
			currentSync: &store.CurrentSync{
				SessionID: "s-latest", SyncType: "full", InProgress: false,
				TotalItems: 3, ItemsRequested: 1, ItemsSkipped: 1, ItemsErrors: 1,
			},
		}
		handler := newHandler(t, st, api.Options{MCPToken: token})
		result := toolStructured(t, handler, token, "sync_status", nil)
		latest := result["latest_sync"].(map[string]any)
		if latest["session_id"] != "s-latest" || latest["status"] != "completed" {
			t.Fatalf("latest = %#v", latest)
		}
		current := result["current_sync"].(map[string]any)
		if current["session_id"] != "s-latest" || current["total_items"].(float64) != 3 {
			t.Fatalf("current = %#v", current)
		}
	})

	t.Run("sync_status with no rows", func(t *testing.T) {
		handler := newHandler(t, &fakeStore{}, api.Options{MCPToken: token})
		result := toolStructured(t, handler, token, "sync_status", nil)
		if result["latest_sync"] != nil || result["current_sync"] != nil {
			t.Fatalf("result = %#v", result)
		}
	})

	t.Run("list_sync_sessions returns compact sessions", func(t *testing.T) {
		st := &fakeStore{
			sessions: store.SyncSessionsPage{
				Sessions: []store.SyncSession{
					{
						ID: "s1", Type: "full", Status: "completed",
						StartTimestamp: ptr("2026-01-01 10:00:00"), EndTimestamp: ptr("2026-01-01 10:01:00"),
						TotalItems: 5, ProcessedItems: 5,
						Results: store.SyncSessionResults{Requested: 2, AlreadyAvailable: 2, Error: 1},
						Items:   []store.SyncSessionItem{{Title: "Should not be in list output"}},
					},
				},
				Total: 1,
			},
		}
		handler := newHandler(t, st, api.Options{MCPToken: token})
		result := toolStructured(t, handler, token, "list_sync_sessions", map[string]any{
			"type": "full", "start_date": "2026-01-01", "end_date": "2026-01-02", "limit": 10, "offset": 5,
		})
		query := st.lastSessionsQuery
		if query.SyncType != "full" || query.StartDate != "2026-01-01" || query.EndDate != "2026-01-02" || query.Limit != 10 || query.Offset != 5 {
			t.Fatalf("query = %#v", query)
		}
		if result["total"].(float64) != 1 {
			t.Fatalf("result = %#v", result)
		}
		sessions := result["sessions"].([]any)
		if len(sessions) != 1 {
			t.Fatalf("sessions = %#v", sessions)
		}
		session := sessions[0].(map[string]any)
		if session["id"] != "s1" || session["status"] != "completed" {
			t.Fatalf("session = %#v", session)
		}
		if _, ok := session["items"]; ok {
			t.Fatalf("list output should not include full items: %#v", session)
		}
		results := session["results"].(map[string]any)
		if results["requested"].(float64) != 2 || results["error"].(float64) != 1 {
			t.Fatalf("results = %#v", results)
		}
	})

	t.Run("list_attention_items requested", func(t *testing.T) {
		st := &fakeStore{}
		fakeViewsStates[st] = &fakeViewsState{
			requested: store.RequestedItemsPage{
				Items: []store.RequestedItemRow{
					{ID: 3, Title: "Arrival", MediaType: "movie", IMDbID: ptr("tt1"), OverseerrID: ptr(int64(55)), Status: ptr("requested"), LastSynced: ptr("2026-01-05 10:00:00")},
				},
				TotalItems: 1, TotalCount: 4,
			},
		}
		handler := newHandler(t, st, api.Options{MCPToken: token})
		result := toolStructured(t, handler, token, "list_attention_items", map[string]any{
			"search": "Arr", "media_type": "movie",
		})
		query := fakeViewsStates[st].requestedQuery
		if query == nil || query.Search != "Arr" || query.MediaType != "movie" || query.Limit != 50 || query.Offset != 0 {
			t.Fatalf("query = %#v", query)
		}
		if result["filter"] != "requested" || result["total"].(float64) != 1 || result["total_count"].(float64) != 4 {
			t.Fatalf("result = %#v", result)
		}
		items := result["items"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["title"] != "Arrival" {
			t.Fatalf("items = %#v", items)
		}
	})

	t.Run("list_attention_items failed uses failure statuses", func(t *testing.T) {
		st := &fakeStore{}
		fakeViewsStates[st] = &fakeViewsState{
			syncResponses: []fakeSyncItemsResult{
				{page: store.SyncItemsPage{
					Items: []store.SyncItemRow{{ID: 9, Title: ptr("Missing"), MediaType: ptr("movie"), Status: ptr("error")}},
					Total: 1,
				}},
			},
		}
		handler := newHandler(t, st, api.Options{MCPToken: token})
		result := toolStructured(t, handler, token, "list_attention_items", map[string]any{"filter": "failed", "limit": 25, "offset": 2})
		state := fakeViewsStates[st]
		if len(state.syncQueries) != 1 {
			t.Fatalf("syncQueries = %d", len(state.syncQueries))
		}
		query := state.syncQueries[0]
		want := []string{"not_found", "error", "request_failed"}
		if len(query.Statuses) != len(want) {
			t.Fatalf("statuses = %#v, want %#v", query.Statuses, want)
		}
		for i := range want {
			if query.Statuses[i] != want[i] {
				t.Fatalf("statuses = %#v, want %#v", query.Statuses, want)
			}
		}
		if query.Limit == nil || *query.Limit != 25 || query.Offset == nil || *query.Offset != 2 {
			t.Fatalf("pagination = %#v", query)
		}
		if result["filter"] != "failed" || result["total"].(float64) != 1 {
			t.Fatalf("result = %#v", result)
		}
	})

	t.Run("get_stats aggregates summaries", func(t *testing.T) {
		st := &fakeStore{
			syncStats:    store.SyncStats{TotalProcessed: 10, SuccessfulItems: 8, TotalErrors: 2, SuccessRate: 80},
			quality:      store.DataQuality{TotalRawItems: 12, TotalUniqueItems: 10, DuplicatesFound: 2},
			breakdown:    store.StatusBreakdown{Successful: store.StatusGroup{Count: 8}, Failed: store.StatusGroup{Count: 2}},
			historyStats: store.SyncHistoryStats{TotalSessions: 3, FullSyncs: 2, SingleSyncs: 1},
		}
		handler := newHandler(t, st, api.Options{MCPToken: token})
		result := toolStructured(t, handler, token, "get_stats", nil)
		for _, key := range []string{"sync_stats", "data_quality", "status_breakdown", "sync_history_stats"} {
			if _, ok := result[key].(map[string]any); !ok {
				t.Fatalf("missing %s in %#v", key, result)
			}
		}
		if result["sync_stats"].(map[string]any)["total_processed"].(float64) != 10 {
			t.Fatalf("sync_stats = %#v", result["sync_stats"])
		}
		if result["data_quality"].(map[string]any)["duplicates_found"].(float64) != 2 {
			t.Fatalf("data_quality = %#v", result["data_quality"])
		}
	})
}

func TestMCPWithOIDCMode(t *testing.T) {
	// A minimal OIDC discovery document lets api.New build an enabled
	// authenticator without network access to a real IdP.
	var issuer string
	discovery := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q}`,
			issuer, issuer+"/authorize", issuer+"/token", issuer+"/jwks")
	}))
	t.Cleanup(discovery.Close)
	issuer = discovery.URL

	oidcConfig := auth.Config{
		Enabled:      true,
		Issuer:       issuer,
		ClientID:     "client",
		ClientSecret: "secret",
		RedirectURI:  "https://listsync.example/auth/oidc/callback",
		SessionKey:   strings.Repeat("k", 32),
		SessionHours: 8,
	}
	handler, err := api.New(&fakeStore{}, api.Options{
		MCPToken: "mcp-secret",
		OIDC:     oidcConfig,
	})
	if err != nil {
		t.Fatalf("api.New() error = %v", err)
	}

	t.Run("valid mcp token works with OIDC enabled", func(t *testing.T) {
		recorder := mcpCall(t, handler, "mcp-secret", "ping", nil)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
	})

	t.Run("missing token is 401 not a redirect", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		request.Header.Set("Accept", "text/html")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
		if recorder.Header().Get("Location") != "" {
			t.Fatalf("unexpected redirect to %q", recorder.Header().Get("Location"))
		}
		if recorder.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Fatalf("WWW-Authenticate = %q", recorder.Header().Get("WWW-Authenticate"))
		}
	})

	t.Run("cookie alone does not authenticate MCP", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		request.Header.Set("Cookie", "listsync-session=forged")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
	})
}

func TestMCPWithSQLite(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "list_sync.db")
	createIntegrationDatabase(t, dbPath)
	envFile := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(envFile, []byte("A=1\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}
	st, err := store.Open(dbPath, envFile)
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	seedDB, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("open seed db: %v", err)
	}
	// The integration fixture predates the heartbeat/accounting columns the
	// production schema always has; add them so CurrentSync and stats work.
	for _, statement := range []string{
		`ALTER TABLE sync_history ADD COLUMN list_type TEXT`,
		`ALTER TABLE sync_history ADD COLUMN list_id TEXT`,
		`ALTER TABLE sync_history ADD COLUMN pid INTEGER`,
		`ALTER TABLE sync_history ADD COLUMN total_items INTEGER DEFAULT 0`,
		`ALTER TABLE sync_history ADD COLUMN items_requested INTEGER DEFAULT 0`,
		`ALTER TABLE sync_history ADD COLUMN items_skipped INTEGER DEFAULT 0`,
		`ALTER TABLE sync_history ADD COLUMN items_errors INTEGER DEFAULT 0`,
		`ALTER TABLE sync_history ADD COLUMN error_message TEXT`,
		`INSERT INTO sync_items (sync_id, item_id, title, media_type, year, imdb_id, overseerr_id, status, list_type, list_id, processed_at)
		 VALUES (1, 1, 'Arrival', 'movie', 2016, 'tt2543164', 55, 'requested', 'imdb', 'https://www.imdb.com/user/ur35378749/watchlist', '2026-11-03 12:00:30')`,
	} {
		if _, err := seedDB.Exec(statement); err != nil {
			seedDB.Close()
			t.Fatalf("seed statement %q: %v", statement, err)
		}
	}
	seedDB.Close()

	handler := newHandler(t, st, api.Options{MCPToken: "mcp-secret"})

	lists := toolStructured(t, handler, "mcp-secret", "list_lists", map[string]any{"type": "imdb"})
	if lists["total"].(float64) != 1 {
		t.Fatalf("lists = %#v", lists)
	}
	first := lists["lists"].([]any)[0].(map[string]any)
	if first["display_name"] != "watchlist" || first["item_count"].(float64) != 2 {
		t.Fatalf("first list = %#v", first)
	}

	items := toolStructured(t, handler, "mcp-secret", "list_items", map[string]any{"search": "Arrival"})
	if items["total"].(float64) != 1 {
		t.Fatalf("items = %#v", items)
	}
	item := items["items"].([]any)[0].(map[string]any)
	if item["title"] != "Arrival" || item["status"] != "requested" {
		t.Fatalf("item = %#v", item)
	}

	requested := toolStructured(t, handler, "mcp-secret", "list_attention_items", map[string]any{"filter": "requested"})
	if requested["total"].(float64) != 1 {
		t.Fatalf("requested = %#v", requested)
	}

	status := toolStructured(t, handler, "mcp-secret", "sync_status", nil)
	latest, ok := status["latest_sync"].(map[string]any)
	if !ok || latest["session_id"] != "20261103_120000_abcd" || latest["status"] != "completed" {
		t.Fatalf("sync_status = %#v", status)
	}

	stats := toolStructured(t, handler, "mcp-secret", "get_stats", nil)
	if _, ok := stats["sync_stats"].(map[string]any); !ok {
		t.Fatalf("get_stats = %#v", stats)
	}
}

func TestMCPIgnoresForwardedIdentity(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{
		AuthMode:       "forward",
		TrustedProxies: []string{"192.0.2.0/24"},
		MCPToken:       "mcp-secret",
	})
	request := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	request.Header.Set("remote-email", "admin@example.com")
	request.Header.Set("remote-name", "Admin")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}
