package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/settings"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

// seerrTestStore implements only the two methods the Seerr handlers touch. The
// embedded nil Store satisfies the rest of the API interface.
type seerrTestStore struct {
	Store

	users    []store.SeerrUser
	usersErr error

	saved     []store.SeerrUser
	saveErr   error
	saveCalls int
}

func (s *seerrTestStore) SeerrUsers(context.Context) ([]store.SeerrUser, error) {
	return s.users, s.usersErr
}

func (s *seerrTestStore) SaveSeerrUsers(_ context.Context, users []store.SeerrUser) error {
	s.saveCalls++
	s.saved = users
	return s.saveErr
}

// seerrTestSettings is the narrow settings.Store used by *settings.Reader.
type seerrTestSettings struct {
	rows []store.SettingRow
}

func (s *seerrTestSettings) CountSettings(context.Context) (int, error) {
	return len(s.rows), nil
}

func (s *seerrTestSettings) AllSettings(context.Context) ([]store.SettingRow, error) {
	return s.rows, nil
}

func seerrPtr(value string) *string { return &value }

func seerrSetting(key, value string) store.SettingRow {
	return store.SettingRow{Key: key, Value: value, SettingType: "string"}
}

func configuredSeerrSettings(baseURL, apiKey string) *settings.Reader {
	return settings.NewReader(&seerrTestSettings{rows: []store.SettingRow{
		seerrSetting("overseerr_url", baseURL),
		seerrSetting("overseerr_api_key", apiKey),
		seerrSetting("overseerr_user_id", "7"),
	}}, nil, nil)
}

func seerrHandler(t *testing.T, st Store, reader *settings.Reader) http.Handler {
	t.Helper()
	handler, err := New(st, Options{Settings: reader})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return handler
}

func seerrRequest(t *testing.T, handler http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(method, target, nil))
	return recorder
}

func seerrDecode(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response %q: %v", recorder.Body.String(), err)
	}
	return body
}

func TestSeerrQuoteMatchesPython(t *testing.T) {
	// Python: quote("https://seerr.example.com/avatar/abc", safe="")
	want := "https%3A%2F%2Fseerr.example.com%2Favatar%2Fabc"
	if got := seerrQuote("https://seerr.example.com/avatar/abc"); got != want {
		t.Fatalf("seerrQuote() = %q, want %q", got, want)
	}
	if got := seerrAvatarURL("https://seerr.example.com", "/avatar/abc"); got != "/api/images/proxy?url="+want {
		t.Fatalf("seerrAvatarURL() = %q", got)
	}
	// Already-absolute URLs are proxied the same way.
	if got := seerrAvatarURL("https://seerr.example.com", "https://seerr.example.com/avatar/abc"); got != "/api/images/proxy?url="+want {
		t.Fatalf("absolute seerrAvatarURL() = %q", got)
	}
	// Unreserved characters stay literal; space and reserved ones are escaped.
	if got := seerrQuote("a b~c"); got != "a%20b~c" {
		t.Fatalf("seerrQuote(space) = %q", got)
	}
}

func TestSeerrUsersListsStoredRows(t *testing.T) {
	email := "a@example.com"
	fake := &seerrTestStore{users: []store.SeerrUser{
		{ID: "1", DisplayName: "Alice", Email: &email, Avatar: seerrPtr("")},
		{ID: "2", DisplayName: "Bob"},
	}}
	handler := seerrHandler(t, fake, configuredSeerrSettings("https://seerr.example.com", "key"))

	recorder := seerrRequest(t, handler, http.MethodGet, "/api/overseerr/users")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := seerrDecode(t, recorder)
	if body["success"] != true || body["count"] != float64(2) {
		t.Fatalf("body = %#v", body)
	}
	users, ok := body["users"].([]any)
	if !ok || len(users) != 2 {
		t.Fatalf("users = %#v", body["users"])
	}
	first := users[0].(map[string]any)
	if first["id"] != "1" || first["display_name"] != "Alice" || first["email"] != email {
		t.Fatalf("first user = %#v", first)
	}
	if _, hasLastSynced := first["last_synced"]; !hasLastSynced {
		t.Fatalf("last_synced missing from %#v", first)
	}
}

func TestSeerrUsersSyncPaginatesAndReplaces(t *testing.T) {
	var skips []string
	seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "secret-key" {
			t.Errorf("X-Api-Key = %q", r.Header.Get("X-Api-Key"))
		}
		if r.URL.Path != "/api/v1/user" {
			t.Errorf("path = %q", r.URL.Path)
		}
		skip := r.URL.Query().Get("skip")
		skips = append(skips, skip)
		w.Header().Set("Content-Type", "application/json")
		switch skip {
		case "0":
			fmt.Fprint(w, `{
				"results": [
					{"id": 1, "displayName": "Alice", "email": "a@example.com", "avatar": "/avatar/a"},
					{"id": 2, "username": "bob", "email": "b@example.com", "avatar": null}
				],
				"pageInfo": {"pages": 2, "page": 1}
			}`)
		case "100":
			fmt.Fprint(w, `{
				"results": [
					{"id": 10, "displayName": null, "username": "carol", "email": "c@example.com", "avatar": "https://cdn.example.com/x.png"}
				],
				"pageInfo": {"pages": 2, "page": 2}
			}`)
		default:
			t.Errorf("unexpected skip = %q", skip)
			fmt.Fprint(w, `{"results": [], "pageInfo": {"pages": 1}}`)
		}
	}))
	defer seerr.Close()

	fake := &seerrTestStore{}
	handler := seerrHandler(t, fake, configuredSeerrSettings(seerr.URL, "secret-key"))

	recorder := seerrRequest(t, handler, http.MethodPost, "/api/overseerr/users/sync")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}

	if len(skips) != 2 || skips[0] != "0" || skips[1] != "100" {
		t.Fatalf("skips = %#v, want [0 100]", skips)
	}

	body := seerrDecode(t, recorder)
	if body["success"] != true || body["message"] != "Successfully synced 3 users" || body["count"] != float64(3) {
		t.Fatalf("body = %#v", body)
	}

	users, ok := body["users"].([]any)
	if !ok || len(users) != 3 {
		t.Fatalf("users = %#v", body["users"])
	}
	alice := users[0].(map[string]any)
	wantAliceAvatar := "/api/images/proxy?url=" + seerrQuote(seerr.URL+"/avatar/a")
	if alice["id"] != "1" || alice["display_name"] != "Alice" || alice["avatar"] != wantAliceAvatar {
		t.Fatalf("alice = %#v, want avatar %q", alice, wantAliceAvatar)
	}
	bob := users[1].(map[string]any)
	if bob["display_name"] != "bob" || bob["avatar"] != "" {
		t.Fatalf("bob = %#v", bob)
	}
	carol := users[2].(map[string]any)
	wantCarolAvatar := "/api/images/proxy?url=" + seerrQuote("https://cdn.example.com/x.png")
	if carol["id"] != "10" || carol["display_name"] != "carol" || carol["avatar"] != wantCarolAvatar {
		t.Fatalf("carol = %#v", carol)
	}
	// The sync response does not include last_synced.
	if _, ok := alice["last_synced"]; ok {
		t.Fatalf("sync response leaked last_synced: %#v", alice)
	}

	// One full replace with all three rows.
	if fake.saveCalls != 1 || len(fake.saved) != 3 {
		t.Fatalf("save calls/rows = %d/%d, want 1/3", fake.saveCalls, len(fake.saved))
	}
	if fake.saved[0].ID != "1" || fake.saved[0].DisplayName != "Alice" {
		t.Fatalf("saved first = %#v", fake.saved[0])
	}
	if fake.saved[0].Avatar == nil || *fake.saved[0].Avatar != wantAliceAvatar {
		t.Fatalf("saved avatar = %#v", fake.saved[0].Avatar)
	}
}

func TestSeerrUsersSyncErrorMapping(t *testing.T) {
	cases := []struct {
		name       string
		seerrCode  int
		wantStatus int
		wantDetail string
	}{
		{"bad key", http.StatusUnauthorized, http.StatusUnauthorized, "Invalid Seerr API key"},
		{"forbidden", http.StatusForbidden, http.StatusForbidden, "Seerr API key lacks permissions"},
		{"server error", http.StatusInternalServerError, http.StatusInternalServerError, "Failed to sync Seerr users"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.seerrCode)
				fmt.Fprint(w, "nope")
			}))
			defer seerr.Close()

			fake := &seerrTestStore{}
			handler := seerrHandler(t, fake, configuredSeerrSettings(seerr.URL, "secret-key"))

			recorder := seerrRequest(t, handler, http.MethodPost, "/api/overseerr/users/sync")
			if recorder.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", recorder.Code, tc.wantStatus, recorder.Body.String())
			}
			body := seerrDecode(t, recorder)
			if body["detail"] != tc.wantDetail {
				t.Fatalf("detail = %#v, want %q", body["detail"], tc.wantDetail)
			}
			if fake.saveCalls != 0 {
				t.Fatalf("store saved after a failed sync")
			}
		})
	}
}

func TestSeerrUsersSyncNotConfigured(t *testing.T) {
	t.Setenv("OVERSEERR_URL", "")
	t.Setenv("OVERSEERR_API_KEY", "")

	fake := &seerrTestStore{}
	reader := settings.NewReader(&seerrTestSettings{}, nil, nil)
	handler := seerrHandler(t, fake, reader)

	recorder := seerrRequest(t, handler, http.MethodPost, "/api/overseerr/users/sync")
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["detail"] != "Seerr URL and API key must be configured" {
		t.Fatalf("detail = %#v", body["detail"])
	}
}

func TestSeerrStatusConnected(t *testing.T) {
	seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/status" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.Header.Get("X-Api-Key") != "secret-key" {
			t.Errorf("X-Api-Key = %q", r.Header.Get("X-Api-Key"))
		}
		fmt.Fprint(w, `{"version":"1.33.0","updateAvailable":true,"commitsBehind":4,"restartRequired":false}`)
	}))
	defer seerr.Close()

	handler := seerrHandler(t, &seerrTestStore{}, configuredSeerrSettings(seerr.URL+"/", "secret-key"))

	recorder := seerrRequest(t, handler, http.MethodGet, "/api/overseerr/status")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["isConnected"] != true || body["version"] != "1.33.0" ||
		body["updateAvailable"] != true || body["commitsBehind"] != float64(4) ||
		body["restartRequired"] != false {
		t.Fatalf("body = %#v", body)
	}
	lastChecked, ok := body["lastChecked"].(string)
	if !ok || lastChecked == "" || strings.ContainsAny(lastChecked, "Z+") || !strings.Contains(lastChecked, "T") {
		t.Fatalf("lastChecked = %#v, want naive local ISO", body["lastChecked"])
	}
}

func TestSeerrStatusNotConnected(t *testing.T) {
	cases := []struct {
		name     string
		code     int
		body     string
		wantPart string
	}{
		{"http error", http.StatusBadGateway, "upstream down", "HTTP 502: upstream down"},
		{"bad json", http.StatusOK, "{not json", "Unexpected error:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.code)
				fmt.Fprint(w, tc.body)
			}))
			defer seerr.Close()

			handler := seerrHandler(t, &seerrTestStore{}, configuredSeerrSettings(seerr.URL, "secret-key"))
			recorder := seerrRequest(t, handler, http.MethodGet, "/api/overseerr/status")
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", recorder.Code)
			}
			body := seerrDecode(t, recorder)
			if body["isConnected"] != false {
				t.Fatalf("isConnected = %#v", body["isConnected"])
			}
			message, _ := body["error"].(string)
			if !strings.Contains(message, tc.wantPart) {
				t.Fatalf("error = %q, want it to contain %q", message, tc.wantPart)
			}
			if _, ok := body["lastChecked"].(string); !ok {
				t.Fatalf("lastChecked missing: %#v", body)
			}
		})
	}
}

func TestSeerrStatusNotConfigured(t *testing.T) {
	t.Setenv("OVERSEERR_URL", "")
	t.Setenv("OVERSEERR_API_KEY", "")

	handler := seerrHandler(t, &seerrTestStore{}, settings.NewReader(&seerrTestSettings{}, nil, nil))
	recorder := seerrRequest(t, handler, http.MethodGet, "/api/overseerr/status")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["isConnected"] != false || body["error"] != "Seerr URL or API key not configured" {
		t.Fatalf("body = %#v", body)
	}
}

func TestSeerrConfigConfigured(t *testing.T) {
	handler := seerrHandler(t, &seerrTestStore{}, configuredSeerrSettings("https://seerr.example.com/", "key"))

	recorder := seerrRequest(t, handler, http.MethodGet, "/api/overseerr/config")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["configured"] != true || body["base_url"] != "https://seerr.example.com" || body["user_id"] != "7" {
		t.Fatalf("body = %#v", body)
	}
	if _, ok := body["error"]; ok {
		t.Fatalf("configured response should not carry an error: %#v", body)
	}
}

func TestSeerrConfigNotConfigured(t *testing.T) {
	t.Setenv("OVERSEERR_URL", "")
	t.Setenv("OVERSEERR_API_KEY", "")

	handler := seerrHandler(t, &seerrTestStore{}, settings.NewReader(&seerrTestSettings{}, nil, nil))
	recorder := seerrRequest(t, handler, http.MethodGet, "/api/overseerr/config")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["configured"] != false || body["base_url"] != nil || body["error"] != "Seerr URL not configured" {
		t.Fatalf("body = %#v", body)
	}
}

func (*seerrTestStore) RecordAudit(context.Context, store.AuditEntry) (int64, error) {
	return 0, nil
}

func (*seerrTestStore) ListAudit(context.Context, store.AuditQuery) (store.AuditPage, error) {
	return store.AuditPage{}, nil
}
