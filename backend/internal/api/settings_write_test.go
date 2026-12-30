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

// writeTestStore records settings writes; the embedded Store covers the rest.
type writeTestStore struct {
	Store

	saved       []store.SaveSettingParams
	saveErr     error
	interval    float64
	intervalSet bool
	intervalErr error

	lists       []store.List
	listsErr    error
	savedList   []store.SaveListParams
	saveListErr error
	updates     [][3]string
	updateErr   error
}

func (s *writeTestStore) Lists(context.Context) ([]store.List, error) {
	return s.lists, s.listsErr
}

func (s *writeTestStore) SaveList(_ context.Context, p store.SaveListParams) error {
	if s.saveListErr != nil {
		return s.saveListErr
	}
	s.savedList = append(s.savedList, p)
	return nil
}

func (s *writeTestStore) UpdateListUser(_ context.Context, listType, listID, userID string) (bool, error) {
	if s.updateErr != nil {
		return false, s.updateErr
	}
	s.updates = append(s.updates, [3]string{listType, listID, userID})
	return true, nil
}

func (s *writeTestStore) SaveSetting(_ context.Context, p store.SaveSettingParams) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.saved = append(s.saved, p)
	return nil
}

func (s *writeTestStore) SetSyncInterval(_ context.Context, hours float64) error {
	s.interval = hours
	s.intervalSet = true
	return s.intervalErr
}

func testCipher(t *testing.T) *secret.Cipher {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	cipher, err := secret.NewCipher(key)
	if err != nil {
		t.Fatalf("NewCipher() error = %v", err)
	}
	return cipher
}

func settingsWriteHandler(t *testing.T, st Store, cipher *secret.Cipher) http.Handler {
	t.Helper()
	reader := settings.NewReader(&seerrTestSettings{}, cipher, nil)
	return seerrHandler(t, st, reader)
}

func settingsWritePost(t *testing.T, handler http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/settings/config", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestSettingsWriteSuccess(t *testing.T) {
	fake := &writeTestStore{}
	cipher := testCipher(t)
	handler := settingsWriteHandler(t, fake, cipher)

	recorder := settingsWritePost(t, handler, `{
		"overseerr_api_key": "real-secret-key",
		"auto_sync": true,
		"sync_interval": 24,
		"some_float": 24.0,
		"some_null": null,
		"timezone": "UTC"
	}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := seerrDecode(t, recorder)
	if body["success"] != true ||
		body["message"] != "Settings saved successfully to database. Changes are active immediately!" ||
		body["settings_updated"] != float64(6) {
		t.Fatalf("body = %#v", body)
	}

	saved := map[string]store.SaveSettingParams{}
	for _, row := range fake.saved {
		saved[row.Key] = row
	}
	if len(saved) != 6 {
		t.Fatalf("saved %d settings, want 6: %#v", len(saved), fake.saved)
	}

	if got := saved["auto_sync"]; got.Value != "true" || got.SettingType != "boolean" || got.Encrypted {
		t.Fatalf("auto_sync = %#v", got)
	}
	if got := saved["sync_interval"]; got.Value != "24" || got.SettingType != "integer" {
		t.Fatalf("sync_interval = %#v", got)
	}
	if got := saved["some_float"]; got.Value != "24.0" || got.SettingType != "float" {
		t.Fatalf("some_float = %#v", got)
	}
	if got := saved["some_null"]; got.Value != "None" || got.SettingType != "string" {
		t.Fatalf("some_null = %#v", got)
	}
	if got := saved["timezone"]; got.Value != "UTC" || got.SettingType != "string" {
		t.Fatalf("timezone = %#v", got)
	}

	apiKey := saved["overseerr_api_key"]
	if !apiKey.Encrypted || apiKey.SettingType != "string" {
		t.Fatalf("overseerr_api_key = %#v, want encrypted string", apiKey)
	}
	if apiKey.Value == "real-secret-key" {
		t.Fatalf("api key saved in plaintext")
	}
	if decrypted := cipher.Decrypt(apiKey.Value); decrypted != "real-secret-key" {
		t.Fatalf("decrypt(saved api key) = %q", decrypted)
	}

	// sync_interval side effect.
	if !fake.intervalSet || fake.interval != 24 {
		t.Fatalf("SetSyncInterval = %v (set %v), want 24", fake.interval, fake.intervalSet)
	}
}

func TestSettingsWriteSkipsMaskedSensitive(t *testing.T) {
	fake := &writeTestStore{}
	handler := settingsWriteHandler(t, fake, testCipher(t))

	recorder := settingsWritePost(t, handler, `{"overseerr_api_key": "****abcd", "timezone": "UTC", "trakt_client_id": "****"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if body := seerrDecode(t, recorder); body["settings_updated"] != float64(3) {
		t.Fatalf("settings_updated = %#v, want 3 (masked values still counted)", body["settings_updated"])
	}
	if len(fake.saved) != 1 || fake.saved[0].Key != "timezone" {
		t.Fatalf("saved = %#v, want only timezone", fake.saved)
	}
}

func TestSettingsWriteMaskedNonSensitiveIsSaved(t *testing.T) {
	fake := &writeTestStore{}
	handler := settingsWriteHandler(t, fake, testCipher(t))

	recorder := settingsWritePost(t, handler, `{"imdb_lists": "****"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.saved) != 1 || fake.saved[0].Value != "****" {
		t.Fatalf("saved = %#v", fake.saved)
	}
}

func TestSettingsWriteValidationFailure(t *testing.T) {
	fake := &writeTestStore{}
	handler := settingsWriteHandler(t, fake, testCipher(t))

	recorder := settingsWritePost(t, handler, `{"sync_interval": 0, "timezone": "Not/AZone"}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	detail, ok := body["detail"].(map[string]any)
	if !ok {
		t.Fatalf("detail = %#v, want an object", body["detail"])
	}
	if detail["message"] != "Some settings were rejected" {
		t.Fatalf("message = %#v", detail["message"])
	}
	errors, ok := detail["errors"].(map[string]any)
	if !ok || len(errors) != 2 {
		t.Fatalf("errors = %#v", detail["errors"])
	}
	if errors["sync_interval"] != "Sync interval must be between 1 and 168 hours" {
		t.Fatalf("sync_interval error = %#v", errors["sync_interval"])
	}
	if _, ok := errors["timezone"].(string); !ok {
		t.Fatalf("timezone error = %#v", errors["timezone"])
	}
	if len(fake.saved) != 0 {
		t.Fatalf("saved after validation failure: %#v", fake.saved)
	}
}

func TestSettingsWriteURLCheck(t *testing.T) {
	fake := &writeTestStore{}
	handler := settingsWriteHandler(t, fake, testCipher(t))

	recorder := settingsWritePost(t, handler, `{"overseerr_url": "http://169.254.169.254"}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	detail := body["detail"].(map[string]any)
	errors, _ := detail["errors"].(map[string]any)
	message, _ := errors["overseerr_url"].(string)
	if !strings.Contains(message, "Seerr URL rejected:") {
		t.Fatalf("overseerr_url error = %q", message)
	}
}

func TestSettingsWriteImdbBrowserWS(t *testing.T) {
	fake := &writeTestStore{}
	handler := settingsWriteHandler(t, fake, testCipher(t))

	recorder := settingsWritePost(t, handler, `{"imdb_browser_ws": "wss://sockpuppetbrowser:3000/"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.saved) != 1 || fake.saved[0].Key != "imdb_browser_ws" ||
		fake.saved[0].Value != "wss://sockpuppetbrowser:3000/" ||
		fake.saved[0].SettingType != "string" || fake.saved[0].Encrypted {
		t.Fatalf("saved = %#v, want plaintext string imdb_browser_ws", fake.saved)
	}

	// A non-WebSocket URL is rejected and nothing is saved.
	fake = &writeTestStore{}
	handler = settingsWriteHandler(t, fake, testCipher(t))
	recorder = settingsWritePost(t, handler, `{"imdb_browser_ws": "http://sockpuppetbrowser:3000/"}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	detail, _ := body["detail"].(map[string]any)
	errors, _ := detail["errors"].(map[string]any)
	if errors["imdb_browser_ws"] != "IMDb browser WebSocket URL must be a valid ws:// or wss:// URL" {
		t.Fatalf("imdb_browser_ws error = %#v", errors["imdb_browser_ws"])
	}
	if len(fake.saved) != 0 {
		t.Fatalf("saved after validation failure: %#v", fake.saved)
	}
}

func TestSettingsWriteStoreError(t *testing.T) {
	fake := &writeTestStore{saveErr: fmt.Errorf("db down")}
	handler := settingsWriteHandler(t, fake, testCipher(t))

	recorder := settingsWritePost(t, handler, `{"timezone": "UTC"}`)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", recorder.Code)
	}
	if body := seerrDecode(t, recorder); body["detail"] != "internal server error" {
		t.Fatalf("detail = %#v", body["detail"])
	}
}

func TestSettingsWriteInvalidBody(t *testing.T) {
	handler := settingsWriteHandler(t, &writeTestStore{}, testCipher(t))
	recorder := settingsWritePost(t, handler, `{not json`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", recorder.Code)
	}
	if body := seerrDecode(t, recorder); body["detail"] == nil {
		t.Fatalf("no detail in %#v", body)
	}
}

func TestSettingsWriteImportsConfiguredLists(t *testing.T) {
	t.Setenv("IMDB_LISTS", "ls123")
	fake := &writeTestStore{}
	handler := settingsWriteHandler(t, fake, testCipher(t))

	recorder := settingsWritePost(t, handler, `{"imdb_lists": "ls123"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.savedList) != 1 {
		t.Fatalf("saved lists = %#v, want one imported imdb list", fake.savedList)
	}
	row := fake.savedList[0]
	if row.ListType != "imdb" || row.ListID != "ls123" || row.ListURL != "https://www.imdb.com/list/ls123" {
		t.Fatalf("imported row = %#v", row)
	}
}

func TestSettingsWriteImportFailureDoesNotFailSave(t *testing.T) {
	t.Setenv("IMDB_LISTS", "ls123")
	fake := &writeTestStore{listsErr: fmt.Errorf("db down")}
	handler := settingsWriteHandler(t, fake, testCipher(t))

	recorder := settingsWritePost(t, handler, `{"imdb_lists": "ls123"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func (*writeTestStore) RecordAudit(context.Context, store.AuditEntry) (int64, error) {
	return 0, nil
}

func (*writeTestStore) ListAudit(context.Context, store.AuditQuery) (store.AuditPage, error) {
	return store.AuditPage{}, nil
}
