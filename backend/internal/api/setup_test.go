package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/secret"
	"github.com/martynvdijke/listsync/backend/internal/settings"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

// setupTestStore records the writes the wizard handlers make.
type setupTestStore struct {
	Store

	saved       []store.SaveSettingParams
	saveErr     error
	interval    float64
	intervalOK  bool
	intervalErr error
	markCalls   int
	markErr     error
	seerrRows   []store.SeerrUser
	seerrErr    error

	lists       []store.List
	listsErr    error
	savedList   []store.SaveListParams
	saveListErr error
	updates     [][3]string
	updateErr   error
}

func (s *setupTestStore) Lists(context.Context) ([]store.List, error) {
	return s.lists, s.listsErr
}

func (s *setupTestStore) SaveList(_ context.Context, p store.SaveListParams) error {
	if s.saveListErr != nil {
		return s.saveListErr
	}
	s.savedList = append(s.savedList, p)
	return nil
}

func (s *setupTestStore) UpdateListUser(_ context.Context, listType, listID, userID string) (bool, error) {
	if s.updateErr != nil {
		return false, s.updateErr
	}
	s.updates = append(s.updates, [3]string{listType, listID, userID})
	return true, nil
}

func (s *setupTestStore) SaveSetting(_ context.Context, p store.SaveSettingParams) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.saved = append(s.saved, p)
	return nil
}

func (s *setupTestStore) SetSyncInterval(_ context.Context, hours float64) error {
	s.interval = hours
	s.intervalOK = true
	return s.intervalErr
}

func (s *setupTestStore) MarkSetupComplete(context.Context) error {
	s.markCalls++
	return s.markErr
}

func (s *setupTestStore) SaveSeerrUsers(_ context.Context, users []store.SeerrUser) error {
	s.seerrRows = users
	return s.seerrErr
}

func setupHandler(t *testing.T, st Store, cipher *secret.Cipher) http.Handler {
	t.Helper()
	return seerrHandler(t, st, settings.NewReader(&seerrTestSettings{}, cipher, nil))
}

func setupPost(t *testing.T, handler http.Handler, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func savedSettingMap(rows []store.SaveSettingParams) map[string]store.SaveSettingParams {
	out := make(map[string]store.SaveSettingParams, len(rows))
	for _, row := range rows {
		out[row.Key] = row
	}
	return out
}

// fakeSeerrWizard serves the two endpoints the Seerr wizard probes use.
func fakeSeerrWizard(t *testing.T, usersJSON, statusJSON string, userStatus int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/user":
			w.WriteHeader(userStatus)
			fmt.Fprint(w, usersJSON)
		case r.URL.Path == "/api/v1/status":
			fmt.Fprint(w, statusJSON)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestSetupTestOverseerrSuccess(t *testing.T) {
	seerr := fakeSeerrWizard(t,
		`{"results":[
			{"id":1,"displayName":"Alice","email":"a@example.com","avatar":"/avatar/a"},
			{"id":2,"username":"bob"}
		]}`,
		`{"version":"1.2.3","updateAvailable":true}`, http.StatusOK)

	fake := &setupTestStore{}
	handler := setupHandler(t, fake, testCipher(t))
	recorder := setupPost(t, handler, "/api/setup/test/overseerr",
		fmt.Sprintf(`{"overseerr_url":%q,"overseerr_api_key":"key","overseerr_user_id":"1"}`, seerr.URL))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["valid"] != true || body["message"] != "Seerr connection successful" ||
		body["version"] != "1.2.3" || body["updateAvailable"] != true {
		t.Fatalf("body = %#v", body)
	}
	user, ok := body["user"].(map[string]any)
	if !ok || user["id"] != float64(1) || user["displayName"] != "Alice" || user["email"] != "a@example.com" {
		t.Fatalf("user = %#v", body["user"])
	}
	if len(fake.seerrRows) != 2 || fake.seerrRows[0].ID != "1" || fake.seerrRows[0].DisplayName != "Alice" {
		t.Fatalf("saved seerr rows = %#v", fake.seerrRows)
	}
	if fake.seerrRows[0].Avatar == nil || *fake.seerrRows[0].Avatar != "/avatar/a" {
		t.Fatalf("avatar should be stored raw: %#v", fake.seerrRows[0].Avatar)
	}
}

func TestSetupTestOverseerrValidation(t *testing.T) {
	handler := setupHandler(t, &setupTestStore{}, testCipher(t))

	cases := []struct {
		name string
		body string
		want string
	}{
		{"missing url", `{"overseerr_api_key":"key"}`, "Seerr URL is required"},
		{"missing key", `{"overseerr_url":"http://seerr.example"}`, "Seerr API Key is required"},
		{"bad scheme", `{"overseerr_url":"ftp://seerr.example","overseerr_api_key":"key"}`, "URL must start with http:// or https://"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := setupPost(t, handler, "/api/setup/test/overseerr", tc.body)
			body := seerrDecode(t, recorder)
			if body["valid"] != false || body["error"] != tc.want {
				t.Fatalf("body = %#v", body)
			}
		})
	}
}

func TestSetupTestOverseerrAuthErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   string
	}{
		{http.StatusUnauthorized, "Invalid API key. Please check your Seerr API key."},
		{http.StatusForbidden, "API key does not have required permissions. Please check your API key."},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			seerr := fakeSeerrWizard(t, `{}`, `{}`, tc.status)
			handler := setupHandler(t, &setupTestStore{}, testCipher(t))
			recorder := setupPost(t, handler, "/api/setup/test/overseerr",
				fmt.Sprintf(`{"overseerr_url":%q,"overseerr_api_key":"key"}`, seerr.URL))
			body := seerrDecode(t, recorder)
			if body["valid"] != false || body["error"] != tc.want {
				t.Fatalf("body = %#v", body)
			}
		})
	}
}

func TestSetupTestOverseerrUnknownUserAndEmpty(t *testing.T) {
	seerr := fakeSeerrWizard(t, `{"results":[{"id":1,"displayName":"A"}]}`, `{}`, http.StatusOK)
	handler := setupHandler(t, &setupTestStore{}, testCipher(t))
	recorder := setupPost(t, handler, "/api/setup/test/overseerr",
		fmt.Sprintf(`{"overseerr_url":%q,"overseerr_api_key":"key","overseerr_user_id":"9"}`, seerr.URL))
	body := seerrDecode(t, recorder)
	if body["valid"] != false || body["error"] != "User ID 9 not found. Please check the User ID." {
		t.Fatalf("body = %#v", body)
	}

	empty := fakeSeerrWizard(t, `{"results":[]}`, `{}`, http.StatusOK)
	recorder = setupPost(t, handler, "/api/setup/test/overseerr",
		fmt.Sprintf(`{"overseerr_url":%q,"overseerr_api_key":"key"}`, empty.URL))
	body = seerrDecode(t, recorder)
	if body["valid"] != false || body["error"] != "No users found in Seerr. Please check your instance." {
		t.Fatalf("body = %#v", body)
	}
}

func TestSetupTestOverseerrConnectionError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	handler := setupHandler(t, &setupTestStore{}, testCipher(t))
	recorder := setupPost(t, handler, "/api/setup/test/overseerr",
		fmt.Sprintf(`{"overseerr_url":%q,"overseerr_api_key":"key"}`, url))
	body := seerrDecode(t, recorder)
	if body["valid"] != false || body["error"] != "Could not connect to Seerr. Check your URL and network." {
		t.Fatalf("body = %#v", body)
	}
}

func TestSetupTestTrakt(t *testing.T) {
	trakt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("trakt-api-key") != "0123456789abcdef" {
			t.Errorf("trakt-api-key = %q", r.Header.Get("trakt-api-key"))
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer trakt.Close()
	oldURL := traktValidationURL
	traktValidationURL = trakt.URL
	t.Cleanup(func() { traktValidationURL = oldURL })

	handler := setupHandler(t, &setupTestStore{}, testCipher(t))
	recorder := setupPost(t, handler, "/api/setup/test/trakt", `{"trakt_client_id":"0123456789abcdef"}`)
	body := seerrDecode(t, recorder)
	if body["valid"] != true || body["message"] != "Trakt Client ID is valid" {
		t.Fatalf("body = %#v", body)
	}

	short := seerrDecode(t, setupPost(t, handler, "/api/setup/test/trakt", `{"trakt_client_id":"abc"}`))
	if short["error"] != "Invalid Trakt Client ID format. Client ID is too short (minimum 16 characters)." {
		t.Fatalf("short = %#v", short)
	}
	nonHex := seerrDecode(t, setupPost(t, handler, "/api/setup/test/trakt", `{"trakt_client_id":"zzzzzzzzzzzzzzzz"}`))
	if nonHex["error"] != "Invalid Trakt Client ID format. Client ID should contain only hexadecimal characters (0-9, a-f)." {
		t.Fatalf("nonhex = %#v", nonHex)
	}
}

func TestSetupStep1Success(t *testing.T) {
	seerr := fakeSeerrWizard(t, `{"results":[{"id":1,"displayName":"Alice"}]}`, `{}`, http.StatusOK)
	fake := &setupTestStore{}
	cipher := testCipher(t)
	handler := setupHandler(t, fake, cipher)

	recorder := setupPost(t, handler, "/api/setup/step1/essential",
		fmt.Sprintf(`{"overseerr_url":%q,"overseerr_api_key":"secret-key","overseerr_user_id":"1","overseerr_4k":true}`, seerr.URL+"/"))
	body := seerrDecode(t, recorder)
	if body["valid"] != true || body["message"] != "Essential configuration saved successfully" {
		t.Fatalf("body = %#v", body)
	}

	saved := savedSettingMap(fake.saved)
	if len(saved) != 4 {
		t.Fatalf("saved = %#v", fake.saved)
	}
	if saved["overseerr_url"].Value != seerr.URL {
		t.Fatalf("url = %#v", saved["overseerr_url"])
	}
	apiKey := saved["overseerr_api_key"]
	if !apiKey.Encrypted || cipher.Decrypt(apiKey.Value) != "secret-key" {
		t.Fatalf("api key = %#v", apiKey)
	}
	if got := saved["overseerr_user_id"]; got.Value != "1" || got.SettingType != "string" {
		t.Fatalf("user id = %#v", got)
	}
	if got := saved["overseerr_4k"]; got.Value != "true" || got.SettingType != "boolean" {
		t.Fatalf("4k = %#v", got)
	}
}

func TestSetupStep1Errors(t *testing.T) {
	handler := setupHandler(t, &setupTestStore{}, testCipher(t))

	recorder := setupPost(t, handler, "/api/setup/step1/essential", `{}`)
	body := seerrDecode(t, recorder)
	errorsMap, _ := body["errors"].(map[string]any)
	if body["valid"] != false || errorsMap["overseerr_url"] != "Seerr URL is required" ||
		errorsMap["overseerr_api_key"] != "Seerr API Key is required" {
		t.Fatalf("body = %#v", body)
	}

	seerr := fakeSeerrWizard(t, `{"results":[{"id":1}]}`, `{}`, http.StatusOK)
	recorder = setupPost(t, handler, "/api/setup/step1/essential",
		fmt.Sprintf(`{"overseerr_url":%q,"overseerr_api_key":"key","overseerr_user_id":"9"}`, seerr.URL))
	body = seerrDecode(t, recorder)
	errorsMap, _ = body["errors"].(map[string]any)
	if body["valid"] != false || errorsMap["overseerr_user_id"] != "User ID 9 not found in Seerr." {
		t.Fatalf("body = %#v", body)
	}
}

func TestSetupStep2Success(t *testing.T) {
	trakt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer trakt.Close()
	oldURL := traktValidationURL
	traktValidationURL = trakt.URL
	t.Cleanup(func() { traktValidationURL = oldURL })

	fake := &setupTestStore{}
	cipher := testCipher(t)
	handler := setupHandler(t, fake, cipher)

	recorder := setupPost(t, handler, "/api/setup/step2/configuration",
		`{"trakt_client_id":"0123456789abcdef","sync_interval":24,"auto_sync":false,"timezone":"UTC"}`)
	body := seerrDecode(t, recorder)
	if body["valid"] != true || body["message"] != "Configuration saved successfully" {
		t.Fatalf("body = %#v", body)
	}

	saved := savedSettingMap(fake.saved)
	if len(saved) != 4 {
		t.Fatalf("saved = %#v", fake.saved)
	}
	if !saved["trakt_client_id"].Encrypted || cipher.Decrypt(saved["trakt_client_id"].Value) != "0123456789abcdef" {
		t.Fatalf("trakt id = %#v", saved["trakt_client_id"])
	}
	if got := saved["sync_interval"]; got.Value != "24" || got.SettingType != "integer" {
		t.Fatalf("sync_interval = %#v", got)
	}
	if got := saved["auto_sync"]; got.Value != "false" || got.SettingType != "boolean" {
		t.Fatalf("auto_sync = %#v", got)
	}
	if got := saved["timezone"]; got.Value != "UTC" {
		t.Fatalf("timezone = %#v", got)
	}
	if !fake.intervalOK || fake.interval != 24 {
		t.Fatalf("interval = %v (set %v)", fake.interval, fake.intervalOK)
	}
}

func TestSetupStep2Validation(t *testing.T) {
	trakt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer trakt.Close()
	oldURL := traktValidationURL
	traktValidationURL = trakt.URL
	t.Cleanup(func() { traktValidationURL = oldURL })

	handler := setupHandler(t, &setupTestStore{}, testCipher(t))
	cases := []struct {
		name  string
		body  string
		field string
		want  string
	}{
		{"interval low", `{"trakt_client_id":"0123456789abcdef","sync_interval":0}`, "sync_interval", "Sync interval must be between 1 and 168 hours"},
		{"interval high", `{"trakt_client_id":"0123456789abcdef","sync_interval":169}`, "sync_interval", "Sync interval must be between 1 and 168 hours"},
		{"interval text", `{"trakt_client_id":"0123456789abcdef","sync_interval":"soon"}`, "sync_interval", "Sync interval must be a number"},
		{"timezone", `{"trakt_client_id":"0123456789abcdef","sync_interval":24,"timezone":"Not/AZone"}`, "timezone", ""},
		{"gotify metadata", `{"trakt_client_id":"0123456789abcdef","sync_interval":24,"timezone":"UTC","gotify_url":"http://169.254.169.254"}`, "gotify_url", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := seerrDecode(t, setupPost(t, handler, "/api/setup/step2/configuration", tc.body))
			errorsMap, _ := body["errors"].(map[string]any)
			message, _ := errorsMap[tc.field].(string)
			if body["valid"] != false || message == "" {
				t.Fatalf("body = %#v", body)
			}
			if tc.want != "" && message != tc.want {
				t.Fatalf("%s = %q, want %q", tc.field, message, tc.want)
			}
		})
	}
}

func TestSetupStep3(t *testing.T) {
	fake := &setupTestStore{}
	handler := setupHandler(t, fake, testCipher(t))

	body := seerrDecode(t, setupPost(t, handler, "/api/setup/step3/content-sources", `{}`))
	errorsMap, _ := body["errors"].(map[string]any)
	if body["valid"] != false || errorsMap["general"] != "At least one content source is required" {
		t.Fatalf("body = %#v", body)
	}

	body = seerrDecode(t, setupPost(t, handler, "/api/setup/step3/content-sources",
		`{"imdb_lists":"ls1","trakt_special_lists":"trending:movies","trakt_special_items_limit":"bad","tmdb_key":""}`))
	if body["valid"] != true || body["message"] != "Content sources saved successfully" {
		t.Fatalf("body = %#v", body)
	}
	sources, _ := body["validated_sources"].([]any)
	if len(sources) != 2 || sources[0] != "Imdb" || sources[1] != "Trakt Special" {
		t.Fatalf("validated_sources = %#v", body["validated_sources"])
	}

	saved := savedSettingMap(fake.saved)
	if len(saved) != 11 {
		t.Fatalf("saved %d settings: %#v", len(saved), fake.saved)
	}
	if saved["imdb_lists"].Value != "ls1" {
		t.Fatalf("imdb_lists = %#v", saved["imdb_lists"])
	}
	if got := saved["trakt_special_items_limit"]; got.Value != "20" || got.SettingType != "integer" {
		t.Fatalf("limit = %#v", got)
	}
	if _, ok := saved["tmdb_key"]; ok {
		t.Fatalf("empty tmdb_key should not be saved")
	}
	for _, field := range []string{"trakt_lists", "letterboxd_lists", "anilist_lists", "mdblist_lists", "stevenlu_lists", "tmdb_lists", "tvdb_lists", "simkl_lists"} {
		if got, ok := saved[field]; !ok || got.Value != "" {
			t.Fatalf("%s = %#v, want empty string saved", field, got)
		}
	}
}

func setMigrationEnv(t *testing.T) {
	t.Helper()
	keys := []string{
		"SEERR_URL", "SEERR_API_KEY", "SEERR_USER_ID", "SEERR_4K",
		"OVERSEERR_URL", "OVERSEERR_API_KEY", "OVERSEERR_USER_ID", "OVERSEERR_4K",
		"TRAKT_CLIENT_ID", "SYNC_INTERVAL", "AUTOMATED_MODE", "TZ",
		"GOTIFY_URL", "GOTIFY_TOKEN",
		"FRONTEND_DOMAIN", "BACKEND_DOMAIN", "NUXT_PUBLIC_API_URL",
		"IMDB_LISTS", "IMDB_BROWSER_WS", "TRAKT_LISTS", "TRAKT_SPECIAL_LISTS", "TRAKT_SPECIAL_ITEMS_LIMIT",
		"LETTERBOXD_LISTS", "ANILIST_LISTS", "MDBLIST_LISTS", "STEVENLU_LISTS",
		"TMDB_KEY", "TMDB_LISTS", "TVDB_LISTS", "SIMKL_LISTS",
	}
	for _, key := range keys {
		t.Setenv(key, "")
	}
	// Legacy Seerr names win only when the current name is empty.
	t.Setenv("OVERSEERR_URL", "http://legacy-seerr.example")
	t.Setenv("OVERSEERR_API_KEY", "legacy-key")
	t.Setenv("OVERSEERR_USER_ID", "3")
	t.Setenv("SYNC_INTERVAL", "6")
	t.Setenv("AUTOMATED_MODE", "false")
	t.Setenv("TZ", "Europe/Amsterdam")
	t.Setenv("IMDB_LISTS", "ls1")
	t.Setenv("IMDB_BROWSER_WS", "ws://sockpuppetbrowser:3000/")
}

func TestSetupMigrateFromEnv(t *testing.T) {
	setMigrationEnv(t)
	fake := &setupTestStore{}
	handler := setupHandler(t, fake, testCipher(t))

	recorder := setupPost(t, handler, "/api/setup/migrate-from-env", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := seerrDecode(t, recorder)
	if body["success"] != true || body["message"] != "Successfully migrated 11 settings from .env to database" ||
		body["settings_migrated"] != float64(11) {
		t.Fatalf("body = %#v", body)
	}

	saved := savedSettingMap(fake.saved)
	if saved["overseerr_url"].Value != "http://legacy-seerr.example" {
		t.Fatalf("legacy url = %#v", saved["overseerr_url"])
	}
	if got := saved["overseerr_user_id"]; got.Value != "3" || got.SettingType != "string" {
		t.Fatalf("user id = %#v", got)
	}
	if got := saved["sync_interval"]; got.Value != "6" || got.SettingType != "integer" {
		t.Fatalf("sync_interval = %#v", got)
	}
	if got := saved["imdb_browser_ws"]; got.Value != "ws://sockpuppetbrowser:3000/" || got.SettingType != "string" {
		t.Fatalf("imdb_browser_ws = %#v", got)
	}
	if got := saved["timezone"]; got.Value != "Europe/Amsterdam" {
		t.Fatalf("timezone = %#v", got)
	}
	if _, ok := saved["auto_sync"]; ok {
		t.Fatalf("false auto_sync should have been skipped")
	}
	if _, ok := saved["overseerr_4k"]; ok {
		t.Fatalf("false 4k flag should have been skipped")
	}
	if fake.markCalls != 1 {
		t.Fatalf("MarkSetupComplete calls = %d", fake.markCalls)
	}
}

func TestSetupMigrateFromEnvBadInterval(t *testing.T) {
	setMigrationEnv(t)
	t.Setenv("SYNC_INTERVAL", "not-a-number")
	handler := setupHandler(t, &setupTestStore{}, testCipher(t))

	recorder := setupPost(t, handler, "/api/setup/migrate-from-env", "")
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", recorder.Code)
	}
}

func TestSetupMigrateFromEnvNothing(t *testing.T) {
	setMigrationEnv(t)
	// Everything that survives defaults is still truthy, so force the known
	// non-empty defaults to empty as well.
	for _, key := range []string{"OVERSEERR_URL", "OVERSEERR_API_KEY", "OVERSEERR_USER_ID", "SYNC_INTERVAL", "TZ", "IMDB_LISTS"} {
		t.Setenv(key, "")
	}
	fake := &setupTestStore{}
	handler := setupHandler(t, fake, testCipher(t))

	// Defaults still migrate (timezone/frontend/backend/nuxt/limit), so this
	// checks the count and that completion follows a non-zero migration.
	recorder := setupPost(t, handler, "/api/setup/migrate-from-env", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	if fake.markCalls != 1 {
		t.Fatalf("MarkSetupComplete calls = %d, want 1", fake.markCalls)
	}
}

func TestSetupComplete(t *testing.T) {
	fake := &setupTestStore{}
	handler := setupHandler(t, fake, testCipher(t))

	recorder := setupPost(t, handler, "/api/setup/complete", "")
	body := seerrDecode(t, recorder)
	if recorder.Code != http.StatusOK || body["success"] != true ||
		body["message"] != "Setup completed successfully. ListSync is ready to sync!" {
		t.Fatalf("code = %d, body = %#v", recorder.Code, body)
	}
	if fake.markCalls != 1 {
		t.Fatalf("MarkSetupComplete calls = %d", fake.markCalls)
	}
}

func TestSetupCompleteImportsConfiguredLists(t *testing.T) {
	t.Setenv("IMDB_LISTS", "ls456")
	fake := &setupTestStore{}
	handler := setupHandler(t, fake, testCipher(t))

	recorder := setupPost(t, handler, "/api/setup/complete", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.markCalls != 1 {
		t.Fatalf("MarkSetupComplete calls = %d", fake.markCalls)
	}
	if len(fake.savedList) != 1 {
		t.Fatalf("saved lists = %#v, want one imported imdb list", fake.savedList)
	}
	if row := fake.savedList[0]; row.ListType != "imdb" || row.ListID != "ls456" {
		t.Fatalf("imported row = %#v", row)
	}
}

func TestSetupCompleteSucceedsWhenImportFails(t *testing.T) {
	t.Setenv("IMDB_LISTS", "ls456")
	fake := &setupTestStore{listsErr: fmt.Errorf("db down")}
	handler := setupHandler(t, fake, testCipher(t))

	recorder := setupPost(t, handler, "/api/setup/complete", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func (*setupTestStore) RecordAudit(context.Context, store.AuditEntry) (int64, error) {
	return 0, nil
}

func (*setupTestStore) ListAudit(context.Context, store.AuditQuery) (store.AuditPage, error) {
	return store.AuditPage{}, nil
}
