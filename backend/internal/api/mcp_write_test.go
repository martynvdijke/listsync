package api_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/api"
	"github.com/martynvdijke/listsync/backend/internal/settings"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

type mcpSyncController struct {
	running    bool
	sessionID  string
	syncType   string
	triggerErr error
	singleErr  error
	cancelErr  error
	triggers   int
	singles    [][2]string
	cancels    []string
}

func (c *mcpSyncController) Trigger(context.Context) error {
	c.triggers++
	return c.triggerErr
}

func (c *mcpSyncController) TriggerSingle(_ context.Context, listType, listID string) error {
	c.singles = append(c.singles, [2]string{listType, listID})
	return c.singleErr
}

func (c *mcpSyncController) Cancel(_ context.Context, jobID string) error {
	c.cancels = append(c.cancels, jobID)
	return c.cancelErr
}

func (c *mcpSyncController) Running() (bool, string, string) {
	return c.running, c.sessionID, c.syncType
}

// mcpSettingsStore is the narrow settings.Store used by *settings.Reader.
type mcpSettingsStore struct {
	rows []store.SettingRow
}

func (s *mcpSettingsStore) CountSettings(context.Context) (int, error) {
	return len(s.rows), nil
}

func (s *mcpSettingsStore) AllSettings(context.Context) ([]store.SettingRow, error) {
	return s.rows, nil
}

func mcpSeerrSettings(baseURL, apiKey string) *settings.Reader {
	return settings.NewReader(&mcpSettingsStore{rows: []store.SettingRow{
		{Key: "overseerr_url", Value: baseURL, SettingType: "string"},
		{Key: "overseerr_api_key", Value: apiKey, SettingType: "string"},
		{Key: "overseerr_user_id", Value: "7", SettingType: "string"},
	}}, nil, nil)
}

func toolErrorText(t *testing.T, handler http.Handler, token, name string, args map[string]any) string {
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
		t.Fatalf("tools/call %s unexpected rpc error: %#v", name, body["error"])
	}
	result, ok := body["result"].(map[string]any)
	if !ok {
		t.Fatalf("tools/call %s result = %#v", name, body)
	}
	if result["isError"] != true {
		t.Fatalf("tools/call %s expected isError, got %#v", name, result)
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) != 1 {
		t.Fatalf("tools/call %s content = %#v", name, result["content"])
	}
	return content[0].(map[string]any)["text"].(string)
}

func mcpWriteCall(t *testing.T, handler http.Handler, token, name string, args map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return mcpCall(t, handler, token, "tools/call", map[string]any{
		"name":      name,
		"arguments": args,
	})
}

func TestMCPWriteAuthRejected(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{MCPToken: "mcp-secret"})
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"add_list","arguments":{"list_type":"imdb","list_id":"ls1"}}}`

	t.Run("missing bearer token", func(t *testing.T) {
		recorder := mcpPost(t, handler, "", body)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
	})
	t.Run("wrong bearer token", func(t *testing.T) {
		recorder := mcpPost(t, handler, "wrong", body)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", recorder.Code)
		}
	})
	t.Run("cookie is rejected for writes", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(body))
		request.Header.Set("Cookie", "listsync-session=forged")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", recorder.Code)
		}
	})
	if len(fake.saveListParams) != 0 {
		t.Fatalf("auth failure still saved list: %#v", fake.saveListParams)
	}
}

func TestMCPWriteListCRUD(t *testing.T) {
	token := "mcp-secret"
	fake := &fakeStore{
		seerrUsers:       []store.SeerrUser{{ID: "1", DisplayName: "Martijn"}, {ID: "3", DisplayName: "Sam"}},
		updateListUserOK: true,
		deleteListOK:     true,
	}
	handler := newHandler(t, fake, api.Options{MCPToken: token})

	t.Run("add_list delegates to REST handler", func(t *testing.T) {
		result := toolStructured(t, handler, token, "add_list", map[string]any{
			"list_type": "imdb", "list_id": "ls123",
		})
		if result["success"] != true || result["list_url"] != "https://www.imdb.com/list/ls123" {
			t.Fatalf("result = %#v", result)
		}
		if len(fake.saveListParams) != 1 {
			t.Fatalf("saveListParams = %#v", fake.saveListParams)
		}
		want := store.SaveListParams{ListType: "imdb", ListID: "ls123", ListURL: "https://www.imdb.com/list/ls123", UserID: "1"}
		if fake.saveListParams[0] != want {
			t.Fatalf("save params = %#v, want %#v", fake.saveListParams[0], want)
		}
	})

	t.Run("add_list supports user_id and special trakt", func(t *testing.T) {
		result := toolStructured(t, handler, token, "add_list", map[string]any{
			"list_type": "trakt", "list_id": "trending:movies", "user_id": "3",
		})
		if result["success"] != true || result["user_display_name"] != "Sam" {
			t.Fatalf("result = %#v", result)
		}
		last := fake.saveListParams[len(fake.saveListParams)-1]
		if last.ListType != "trakt_special" || last.UserID != "3" {
			t.Fatalf("last save = %#v", last)
		}
	})

	t.Run("add_list validation failures", func(t *testing.T) {
		before := len(fake.saveListParams)
		cases := []map[string]any{
			{"list_type": "imdb"},
			{"list_id": "ls1"},
			{"list_type": "  ", "list_id": "ls1"},
			{"list_type": "imdb", "list_id": 123},
			{"list_type": "imdb", "list_id": "ls1", "unexpected": true},
			{"list_type": "imdb", "list_id": "ls1", "user_id": "99"},
		}
		for _, args := range cases {
			if text := toolErrorText(t, handler, token, "add_list", args); text == "" {
				t.Fatalf("expected error text for %#v", args)
			}
		}
		if len(fake.saveListParams) != before {
			t.Fatalf("validation failure saved list: %#v", fake.saveListParams)
		}
	})

	t.Run("update_list_user encodes URL list ids", func(t *testing.T) {
		result := toolStructured(t, handler, token, "update_list_user", map[string]any{
			"list_type": "imdb", "list_id": "https://www.imdb.com/list/ls123", "user_id": "3",
		})
		if result["success"] != true || result["user_display_name"] != "Sam" {
			t.Fatalf("result = %#v", result)
		}
		if fake.lastUpdateListType != "imdb" || fake.lastUpdateListID != "https://www.imdb.com/list/ls123" || fake.lastUpdateUserID != "3" {
			t.Fatalf("args = %q/%q/%q", fake.lastUpdateListType, fake.lastUpdateListID, fake.lastUpdateUserID)
		}
	})

	t.Run("update_list_user validation and not found", func(t *testing.T) {
		if text := toolErrorText(t, handler, token, "update_list_user", map[string]any{
			"list_type": "imdb", "list_id": "ls1",
		}); !strings.Contains(text, "user_id") {
			t.Fatalf("error = %q", text)
		}
		fake.updateListUserOK = false
		t.Cleanup(func() { fake.updateListUserOK = true })
		if text := toolErrorText(t, handler, token, "update_list_user", map[string]any{
			"list_type": "imdb", "list_id": "missing", "user_id": "1",
		}); !strings.Contains(text, "No imdb list found") {
			t.Fatalf("error = %q", text)
		}
	})

	t.Run("delete_list success and not found", func(t *testing.T) {
		result := toolStructured(t, handler, token, "delete_list", map[string]any{
			"list_type": "trakt", "list_id": "https://trakt.tv/users/me/lists/watch",
		})
		if result["success"] != true {
			t.Fatalf("result = %#v", result)
		}
		if fake.lastDeleteType != "trakt" || fake.lastDeleteListID != "https://trakt.tv/users/me/lists/watch" {
			t.Fatalf("args = %q/%q", fake.lastDeleteType, fake.lastDeleteListID)
		}

		fake.deleteListOK = false
		t.Cleanup(func() { fake.deleteListOK = true })
		if text := toolErrorText(t, handler, token, "delete_list", map[string]any{
			"list_type": "trakt", "list_id": "missing",
		}); !strings.Contains(text, "List not found") {
			t.Fatalf("error = %q", text)
		}
	})
}

func TestMCPWriteSyncControl(t *testing.T) {
	token := "mcp-secret"
	ctrl := &mcpSyncController{}
	fake := &fakeStore{syncInterval: 2}
	handler := newHandler(t, fake, api.Options{MCPToken: token, Sync: ctrl})

	t.Run("trigger_sync full", func(t *testing.T) {
		result := toolStructured(t, handler, token, "trigger_sync", nil)
		if result["success"] != true || result["sync_type"] != "all" {
			t.Fatalf("result = %#v", result)
		}
		if ctrl.triggers != 1 {
			t.Fatalf("triggers = %d", ctrl.triggers)
		}
	})

	t.Run("trigger_sync single list", func(t *testing.T) {
		result := toolStructured(t, handler, token, "trigger_sync", map[string]any{
			"list_type": "imdb", "list_id": "ls1",
		})
		if result["success"] != true || result["sync_type"] != "single" {
			t.Fatalf("result = %#v", result)
		}
		if len(ctrl.singles) != 1 || ctrl.singles[0] != [2]string{"imdb", "ls1"} {
			t.Fatalf("singles = %#v", ctrl.singles)
		}
	})

	t.Run("trigger_sync validation and failure", func(t *testing.T) {
		if text := toolErrorText(t, handler, token, "trigger_sync", map[string]any{
			"list_type": "imdb",
		}); !strings.Contains(text, "together") {
			t.Fatalf("error = %q", text)
		}
		if text := toolErrorText(t, handler, token, "trigger_sync", map[string]any{
			"type": "bogus",
		}); !strings.Contains(text, "type") {
			t.Fatalf("error = %q", text)
		}

		ctrl.triggerErr = fmt.Errorf("a sync is already running")
		t.Cleanup(func() { ctrl.triggerErr = nil })
		if text := toolErrorText(t, handler, token, "trigger_sync", nil); !strings.Contains(text, "already running") {
			t.Fatalf("error = %q", text)
		}
	})

	t.Run("trigger_sync without engine is error", func(t *testing.T) {
		noEngine := newHandler(t, &fakeStore{}, api.Options{MCPToken: token})
		if text := toolErrorText(t, noEngine, token, "trigger_sync", nil); !strings.Contains(text, "No ListSync process") {
			t.Fatalf("error = %q", text)
		}
	})

	t.Run("cancel_sync running", func(t *testing.T) {
		ctrl.running = true
		ctrl.sessionID = "session-1"
		t.Cleanup(func() { ctrl.running = false })
		result := toolStructured(t, handler, token, "cancel_sync", map[string]any{"job_id": "session-1"})
		if result["success"] != true {
			t.Fatalf("result = %#v", result)
		}
		if len(ctrl.cancels) != 1 || ctrl.cancels[0] != "session-1" {
			t.Fatalf("cancels = %#v", ctrl.cancels)
		}
	})

	t.Run("cancel_sync default job id", func(t *testing.T) {
		ctrl.running = true
		t.Cleanup(func() { ctrl.running = false })
		before := len(ctrl.cancels)
		result := toolStructured(t, handler, token, "cancel_sync", nil)
		if result["success"] != true {
			t.Fatalf("result = %#v", result)
		}
		if len(ctrl.cancels) != before+1 || ctrl.cancels[len(ctrl.cancels)-1] != "current" {
			t.Fatalf("cancels = %#v", ctrl.cancels)
		}
	})

	t.Run("cancel_sync not running is error", func(t *testing.T) {
		ctrl.running = false
		if text := toolErrorText(t, handler, token, "cancel_sync", nil); !strings.Contains(text, "No sync is currently running") {
			t.Fatalf("error = %q", text)
		}
	})

	t.Run("cancel_sync controller error", func(t *testing.T) {
		ctrl.running = true
		ctrl.cancelErr = fmt.Errorf("cannot cancel")
		t.Cleanup(func() {
			ctrl.running = false
			ctrl.cancelErr = nil
		})
		if text := toolErrorText(t, handler, token, "cancel_sync", nil); !strings.Contains(text, "cannot cancel") {
			t.Fatalf("error = %q", text)
		}
	})
}

func TestMCPWriteSyncInterval(t *testing.T) {
	token := "mcp-secret"
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{MCPToken: token})

	t.Run("set_sync_interval success", func(t *testing.T) {
		result := toolStructured(t, handler, token, "set_sync_interval", map[string]any{"interval_hours": 24})
		if result["success"] != true || result["interval_hours"].(float64) != 24 {
			t.Fatalf("result = %#v", result)
		}
		if !fake.setIntervalOK || fake.setInterval != 24 {
			t.Fatalf("stored interval = %v ok=%v", fake.setInterval, fake.setIntervalOK)
		}
	})

	t.Run("set_sync_interval validation", func(t *testing.T) {
		for _, args := range []map[string]any{
			{}, {"interval_hours": 0}, {"interval_hours": -1}, {"interval_hours": 9000}, {"interval_hours": "24"},
		} {
			if text := toolErrorText(t, handler, token, "set_sync_interval", args); text == "" {
				t.Fatalf("expected error for %#v", args)
			}
		}
	})

	t.Run("populate_sync_interval_from_env", func(t *testing.T) {
		t.Setenv("SYNC_INTERVAL", "6")
		result := toolStructured(t, handler, token, "populate_sync_interval_from_env", nil)
		if result["success"] != true || result["interval_hours"].(float64) != 6 {
			t.Fatalf("result = %#v", result)
		}
		if fake.setInterval != 6 {
			t.Fatalf("stored interval = %v", fake.setInterval)
		}
	})

	t.Run("populate_sync_interval_from_env missing is error", func(t *testing.T) {
		t.Setenv("SYNC_INTERVAL", "")
		if text := toolErrorText(t, handler, token, "populate_sync_interval_from_env", nil); !strings.Contains(text, "No sync interval") {
			t.Fatalf("error = %q", text)
		}
	})
}

func TestMCPWritePush(t *testing.T) {
	token := "mcp-secret"
	fake := &fakeStore{fcmCounts: store.FCMTokenCounts{Total: 2}, unregisterRemoved: 1}

	t.Run("register and unregister", func(t *testing.T) {
		handler := newHandler(t, fake, api.Options{MCPToken: token})
		result := toolStructured(t, handler, token, "register_push", map[string]any{
			"token": "tok-1", "user_agent": "Browser/1.0",
		})
		if result["success"] != true {
			t.Fatalf("result = %#v", result)
		}
		if fake.lastFCMRegister.Token != "tok-1" || fake.lastFCMRegister.UserAgent != "Browser/1.0" {
			t.Fatalf("registration = %#v", fake.lastFCMRegister)
		}
		if fake.lastFCMRegister.UserEmail != "" || fake.lastFCMRegister.UserName != "" {
			t.Fatalf("bearer token must not resolve a user identity: %#v", fake.lastFCMRegister)
		}

		result = toolStructured(t, handler, token, "unregister_push", map[string]any{"token": "tok-1"})
		if result["success"] != true || result["removed"].(float64) != 1 {
			t.Fatalf("result = %#v", result)
		}
		if fake.lastUnregToken != "tok-1" || fake.lastUnregEmail != "" {
			t.Fatalf("unregister args = %q/%q", fake.lastUnregToken, fake.lastUnregEmail)
		}
	})

	t.Run("validation", func(t *testing.T) {
		handler := newHandler(t, fake, api.Options{MCPToken: token})
		for _, tc := range []struct {
			tool string
			args map[string]any
		}{
			{"register_push", map[string]any{}},
			{"register_push", map[string]any{"token": "   "}},
			{"register_push", map[string]any{"token": "tok", "user_agent": strings.Repeat("a", 401)}},
			{"register_push", map[string]any{"token": 123}},
			{"unregister_push", map[string]any{}},
			{"unregister_push", map[string]any{"token": strings.Repeat("a", 4097)}},
		} {
			if text := toolErrorText(t, handler, token, tc.tool, tc.args); text == "" {
				t.Fatalf("expected error for %s %#v", tc.tool, tc.args)
			}
		}
	})

	t.Run("forward auth identity never attaches to push registration", func(t *testing.T) {
		handler := newHandler(t, fake, api.Options{
			AuthMode:       "forward",
			TrustedProxies: []string{"192.0.2.0/24"},
			MCPToken:       token,
		})
		payload := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"register_push","arguments":{"token":"tok-forward"}}}`
		request := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(payload))
		request.RemoteAddr = "192.0.2.5:4567"
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("remote-email", "forward-user@example.test")
		request.Header.Set("remote-name", "Forward User")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
		if fake.lastFCMRegister.Token != "tok-forward" {
			t.Fatalf("registration = %#v", fake.lastFCMRegister)
		}
		if fake.lastFCMRegister.UserEmail != "" || fake.lastFCMRegister.UserName != "" {
			t.Fatalf("forward identity leaked into push registration: %#v", fake.lastFCMRegister)
		}
	})
}

func TestMCPWriteImageCacheCleanup(t *testing.T) {
	token := "mcp-secret"
	fake := &fakeStore{cleanupDeleted: 4}
	handler := newHandler(t, fake, api.Options{MCPToken: token})

	result := toolStructured(t, handler, token, "cleanup_image_cache", map[string]any{"hours": 48})
	if result["success"] != true || result["deleted_count"].(float64) != 4 || result["hours"].(float64) != 48 {
		t.Fatalf("result = %#v", result)
	}
	if fake.lastCleanupHours != 48 {
		t.Fatalf("lastCleanupHours = %d", fake.lastCleanupHours)
	}

	result = toolStructured(t, handler, token, "cleanup_image_cache", nil)
	if result["hours"].(float64) != 720 || fake.lastCleanupHours != 720 {
		t.Fatalf("default cleanup = %#v, hours=%d", result, fake.lastCleanupHours)
	}

	for _, args := range []map[string]any{{"hours": 23}, {"hours": 90000}, {"hours": "24"}, {"extra": true}} {
		if text := toolErrorText(t, handler, token, "cleanup_image_cache", args); text == "" {
			t.Fatalf("expected error for %#v", args)
		}
	}
}

func TestMCPWriteSeerrMediaNoSecretLeak(t *testing.T) {
	token := "mcp-secret-token-xyz"
	apiKey := "seerr-secret-key-xyz"
	seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/movie/550":
			fmt.Fprint(w, `{"id": 123456, "mediaInfo": {"status": 0}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/movie/123456":
			fmt.Fprint(w, `{"mediaInfo": {"status": 0}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/request":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id": 99}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/user":
			if r.URL.Query().Get("skip") != "0" {
				fmt.Fprint(w, `{"results": [], "pageInfo": {"pages": 1}}`)
				return
			}
			fmt.Fprint(w, `{"results":[{"id":5,"displayName":"Alice","email":"alice@example.test","avatar":"/avatar.png"}],"pageInfo":{"pages":1}}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer seerr.Close()

	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{
		MCPToken: token,
		Settings: mcpSeerrSettings(seerr.URL, apiKey),
	})

	recorder := mcpWriteCall(t, handler, token, "request_media", map[string]any{"tmdb_id": 550})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decodeRPC(t, recorder)
	result := body["result"].(map[string]any)
	if result["isError"] == true {
		t.Fatalf("request_media error: %#v", result)
	}
	structured := result["structuredContent"].(map[string]any)
	if structured["success"] != true || structured["status"] != "requested" || structured["overseerr_id"].(float64) != 550 {
		t.Fatalf("structured = %#v", structured)
	}
	if strings.Contains(recorder.Body.String(), apiKey) || strings.Contains(recorder.Body.String(), token) {
		t.Fatalf("response leaked a secret: %s", recorder.Body.String())
	}

	if text := toolErrorText(t, handler, token, "request_media", map[string]any{
		"tmdb_id": 550, "media_type": "book",
	}); !strings.Contains(text, "media_type") {
		t.Fatalf("error = %q", text)
	}
	if text := toolErrorText(t, handler, token, "request_media", map[string]any{
		"tmdb_id": 0,
	}); !strings.Contains(text, "tmdb_id") {
		t.Fatalf("error = %q", text)
	}

	t.Run("sync_seerr_users", func(t *testing.T) {
		recorder := mcpWriteCall(t, handler, token, "sync_seerr_users", nil)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
		body := decodeRPC(t, recorder)
		result := body["result"].(map[string]any)
		if result["isError"] == true {
			t.Fatalf("sync_seerr_users error: %#v", result)
		}
		structured := result["structuredContent"].(map[string]any)
		if structured["success"] != true || structured["count"].(float64) != 1 {
			t.Fatalf("structured = %#v", structured)
		}
		if len(fake.savedSeerrUsers) != 1 || fake.savedSeerrUsers[0].ID != "5" || fake.savedSeerrUsers[0].DisplayName != "Alice" {
			t.Fatalf("saved users = %#v", fake.savedSeerrUsers)
		}
		if strings.Contains(recorder.Body.String(), apiKey) || strings.Contains(recorder.Body.String(), token) {
			t.Fatalf("response leaked a secret: %s", recorder.Body.String())
		}
	})

	t.Run("not configured is tool error without secrets", func(t *testing.T) {
		unconfigured := newHandler(t, &fakeStore{}, api.Options{MCPToken: token})
		text := toolErrorText(t, unconfigured, token, "sync_seerr_users", nil)
		if !strings.Contains(text, "Seerr URL and API key must be configured") {
			t.Fatalf("error = %q", text)
		}
	})
}

func TestMCPWriteSQLiteRoundTrip(t *testing.T) {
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
	for _, statement := range []string{
		`ALTER TABLE overseerr_users ADD COLUMN email TEXT`,
		`ALTER TABLE overseerr_users ADD COLUMN avatar TEXT`,
		`ALTER TABLE overseerr_users ADD COLUMN last_synced TIMESTAMP`,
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
	token := "mcp-secret"

	before := toolStructured(t, handler, token, "list_lists", nil)
	initialTotal := before["total"].(float64)

	added := toolStructured(t, handler, token, "add_list", map[string]any{
		"list_type": "imdb", "list_id": "ls999",
	})
	if added["success"] != true || added["list_url"] != "https://www.imdb.com/list/ls999" {
		t.Fatalf("add = %#v", added)
	}
	afterAdd := toolStructured(t, handler, token, "list_lists", nil)
	if afterAdd["total"].(float64) != initialTotal+1 {
		t.Fatalf("after add = %#v, initial %v", afterAdd, initialTotal)
	}

	updated := toolStructured(t, handler, token, "update_list_user", map[string]any{
		"list_type": "imdb", "list_id": "ls999", "user_id": "1",
	})
	if updated["success"] != true {
		t.Fatalf("update = %#v", updated)
	}

	deleted := toolStructured(t, handler, token, "delete_list", map[string]any{
		"list_type": "imdb", "list_id": "ls999",
	})
	if deleted["success"] != true {
		t.Fatalf("delete = %#v", deleted)
	}
	afterDelete := toolStructured(t, handler, token, "list_lists", nil)
	if afterDelete["total"].(float64) != initialTotal {
		t.Fatalf("after delete = %#v, initial %v", afterDelete, initialTotal)
	}

	// Existing read tools still work alongside writes.
	items := toolStructured(t, handler, token, "list_items", map[string]any{"search": "Arrival"})
	if items["total"].(float64) != 1 {
		t.Fatalf("items = %#v", items)
	}
}
