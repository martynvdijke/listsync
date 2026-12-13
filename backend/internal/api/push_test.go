package api_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/api"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

func pushRequest(t *testing.T, method, target, body string) *http.Request {
	t.Helper()
	return httptest.NewRequest(method, target, strings.NewReader(body))
}

func TestPushStatusShape(t *testing.T) {
	serviceAccount := filepath.Join(t.TempDir(), "service-account.json")
	if err := os.WriteFile(serviceAccount, []byte("{}"), 0o600); err != nil {
		t.Fatalf("write service account: %v", err)
	}
	t.Setenv("FCM_ENABLED", "true")
	t.Setenv("FCM_SERVICE_ACCOUNT_FILE", serviceAccount)
	t.Setenv("FCM_PROJECT_ID", "custom-project")
	t.Setenv("FCM_VAPID_PUBLIC_KEY", "  vapid-key  ")

	fake := &fakeStore{fcmCounts: store.FCMTokenCounts{Total: 5, UserTokens: 2}}
	handler := newHandler(t, fake, forwardOptions())

	request := pushRequest(t, http.MethodGet, "/api/notifications/push/status", "")
	request.RemoteAddr = "10.1.2.3:5555"
	request.Header.Set("remote-email", "  User@Example.Test ")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["enabled"] != true || body["configured"] != true {
		t.Fatalf("enabled/configured = %#v", body)
	}
	if body["project_id"] != "custom-project" || body["vapid_public_key"] != "vapid-key" {
		t.Fatalf("project/vapid = %#v", body)
	}
	if body["error"] != nil {
		t.Fatalf("error = %#v, want null", body["error"])
	}
	if body["token_count"] != float64(5) || body["user_token_count"] != float64(2) {
		t.Fatalf("counts = %#v", body)
	}
	if body["identity_known"] != true {
		t.Fatalf("identity_known = %#v, want true", body["identity_known"])
	}
	if fake.lastFCMCountEmail != "user@example.test" {
		t.Fatalf("identity email = %q", fake.lastFCMCountEmail)
	}
}

func TestPushStatusUnknownIdentityUsesTotalCount(t *testing.T) {
	fake := &fakeStore{fcmCounts: store.FCMTokenCounts{Total: 9}}
	handler := newHandler(t, fake, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/notifications/push/status", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["identity_known"] != false {
		t.Fatalf("identity_known = %#v, want false", body["identity_known"])
	}
	if body["token_count"] != float64(9) || body["user_token_count"] != float64(9) {
		t.Fatalf("counts = %#v, want the total for both", body)
	}
	if fake.lastFCMCountEmail != "" {
		t.Fatalf("identity email = %q, want empty", fake.lastFCMCountEmail)
	}
}

func TestPushStatusDefaultsWhenDisabled(t *testing.T) {
	t.Setenv("FCM_ENABLED", "")
	t.Setenv("FCM_SERVICE_ACCOUNT_FILE", "")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	t.Setenv("FCM_PROJECT_ID", "")
	t.Setenv("FCM_VAPID_PUBLIC_KEY", "")

	handler := newHandler(t, &fakeStore{}, api.Options{})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/notifications/push/status", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["enabled"] != false || body["configured"] != false {
		t.Fatalf("enabled/configured = %#v", body)
	}
	if body["project_id"] != "apps-c1341" {
		t.Fatalf("default project = %#v", body["project_id"])
	}
	if body["vapid_public_key"] != "" {
		t.Fatalf("vapid = %#v", body["vapid_public_key"])
	}
	if body["error"] != "Push notifications are disabled (set FCM_ENABLED=true)." {
		t.Fatalf("error = %#v", body["error"])
	}
	if body["token_count"] != float64(0) || body["user_token_count"] != float64(0) {
		t.Fatalf("counts = %#v", body)
	}
	if body["identity_known"] != false {
		t.Fatalf("identity_known = %#v, want false", body["identity_known"])
	}
}

func TestPushRegisterStoresIdentityAndCounts(t *testing.T) {
	fake := &fakeStore{fcmCounts: store.FCMTokenCounts{Total: 5, UserTokens: 3}}
	handler := newHandler(t, fake, forwardOptions())

	request := pushRequest(t, http.MethodPost, "/api/notifications/push/register", `{"token":"tok-1"}`)
	request.RemoteAddr = "10.1.2.3:5555"
	request.Header.Set("remote-email", "User@Example.Test")
	request.Header.Set("remote-name", "  Example User ")
	request.Header.Set("User-Agent", "MyBrowser/1.0")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["success"] != true || body["token_count"] != float64(3) {
		t.Fatalf("body = %#v", body)
	}
	if body["identity_known"] != true {
		t.Fatalf("identity_known = %#v, want true", body["identity_known"])
	}
	want := store.FCMTokenRegistration{
		Token:     "tok-1",
		UserEmail: "user@example.test",
		UserName:  "Example User",
		UserAgent: "MyBrowser/1.0",
	}
	if fake.lastFCMRegister != want {
		t.Fatalf("registration = %#v, want %#v", fake.lastFCMRegister, want)
	}
}

func TestPushRegisterIgnoresForgedIdentityHeader(t *testing.T) {
	fake := &fakeStore{fcmCounts: store.FCMTokenCounts{Total: 7}}
	handler := newHandler(t, fake, api.Options{})

	request := pushRequest(t, http.MethodPost, "/api/notifications/push/register", `{"token":"tok-2"}`)
	request.Header.Set("x-listsync-user", "victim@example.com")
	request.Header.Set("x-listsync-user-name", "Victim")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["token_count"] != float64(7) || body["identity_known"] != false {
		t.Fatalf("body = %#v, want total count and unknown identity", body)
	}
	if fake.lastFCMRegister.UserEmail != "" || fake.lastFCMRegister.UserName != "" {
		t.Fatalf("stored identity = %q/%q, want empty", fake.lastFCMRegister.UserEmail, fake.lastFCMRegister.UserName)
	}
}

func TestPushRegisterUserAgentIgnoresForgedHeader(t *testing.T) {
	fake := &fakeStore{fcmCounts: store.FCMTokenCounts{Total: 1, UserTokens: 1}}
	handler := newHandler(t, fake, api.Options{})

	request := pushRequest(t, http.MethodPost, "/api/notifications/push/register",
		`{"token":"tok-3","user_agent":"payload-ua"}`)
	request.Header.Set("User-Agent", "RealBrowser/2.0")
	request.Header.Set("x-listsync-user-agent", "ForgedAgent")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.lastFCMRegister.UserAgent != "RealBrowser/2.0" {
		t.Fatalf("user agent = %q, want the request's real User-Agent", fake.lastFCMRegister.UserAgent)
	}
	if fake.lastFCMRegister.UserEmail != "" {
		t.Fatalf("email = %q, want empty", fake.lastFCMRegister.UserEmail)
	}
}

func TestPushRegisterUnknownIdentityUsesTotalCount(t *testing.T) {
	fake := &fakeStore{fcmCounts: store.FCMTokenCounts{Total: 7, UserTokens: 0}}
	handler := newHandler(t, fake, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, pushRequest(t, http.MethodPost, "/api/notifications/push/register",
		`{"token":"tok-2","user_agent":"payload-ua"}`))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["token_count"] != float64(7) || body["identity_known"] != false {
		t.Fatalf("body = %#v", body)
	}
	if fake.lastFCMRegister.UserEmail != "" {
		t.Fatalf("email = %q, want empty", fake.lastFCMRegister.UserEmail)
	}
}

func TestPushRegisterValidation(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})

	cases := []struct {
		name   string
		body   string
		status int
		detail string
	}{
		{"missing token", `{}`, http.StatusBadRequest, "A push registration token is required"},
		{"blank token", `{"token":"   "}`, http.StatusBadRequest, "A push registration token is required"},
		{"empty body", ``, http.StatusBadRequest, "A push registration token is required"},
		{"malformed json", `{not json`, http.StatusBadRequest, "A push registration token is required"},
		{"non-object body", `["token"]`, http.StatusBadRequest, "Invalid request body"},
		{"json null", `null`, http.StatusBadRequest, "Invalid request body"},
		{"too long", `{"token":"` + strings.Repeat("a", 4097) + `"}`, http.StatusBadRequest, "Push registration token is too long"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, pushRequest(t, http.MethodPost, "/api/notifications/push/register", tc.body))
			if recorder.Code != tc.status {
				t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
			}
			if body := decode(t, recorder); body["detail"] != tc.detail {
				t.Fatalf("detail = %#v, want %q", body["detail"], tc.detail)
			}
		})
	}
}

func TestPushRegisterStoreFailure(t *testing.T) {
	handler := newHandler(t, &fakeStore{registerFCMErr: os.ErrPermission}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, pushRequest(t, http.MethodPost, "/api/notifications/push/register", `{"token":"tok"}`))

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if body := decode(t, recorder); body["detail"] != "Could not store the push registration" {
		t.Fatalf("detail = %#v", body["detail"])
	}
}

func TestPushUnregister(t *testing.T) {
	fake := &fakeStore{unregisterRemoved: 2}
	handler := newHandler(t, fake, forwardOptions())

	request := pushRequest(t, http.MethodPost, "/api/notifications/push/unregister", `{"token":"tok-9"}`)
	request.RemoteAddr = "10.1.2.3:5555"
	request.Header.Set("remote-email", "Owner@Example.Test")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["success"] != true || body["removed"] != float64(2) {
		t.Fatalf("body = %#v", body)
	}
	if fake.lastUnregToken != "tok-9" || fake.lastUnregEmail != "owner@example.test" {
		t.Fatalf("unregister args = %q/%q", fake.lastUnregToken, fake.lastUnregEmail)
	}
}

func TestPushUnregisterValidation(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, pushRequest(t, http.MethodPost, "/api/notifications/push/unregister", `{}`))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if body := decode(t, recorder); body["detail"] != "A push registration token is required" {
		t.Fatalf("detail = %#v", body["detail"])
	}
}
