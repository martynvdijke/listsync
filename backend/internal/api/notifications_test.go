package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/api"
	"github.com/martynvdijke/listsync/backend/internal/settings"
)

// notificationTester builds a tester with an isolated settings reader. The
// getenv callback only needs to answer GOTIFY_URL/GOTIFY_TOKEN.
func notificationTester(t *testing.T, getenv func(string) string) *api.NotificationTester {
	t.Helper()
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	return &api.NotificationTester{
		Settings: settings.NewReader(nil, nil, getenv),
		Client:   &http.Client{Timeout: 2 * time.Second},
		Now:      func() time.Time { return time.Date(2026, 12, 13, 9, 8, 7, 0, time.UTC) },
		Logger:   discardLogger(),
	}
}

func postNotification(t *testing.T, tester http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/notifications/test", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	tester.ServeHTTP(recorder, request)
	return recorder
}

func TestNotificationTestGotifySuccess(t *testing.T) {
	type capture struct {
		method string
		path   string
		token  string
		body   map[string]any
	}
	captured := make(chan capture, 1)
	gotify := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		captured <- capture{
			method: r.Method,
			path:   r.URL.Path,
			token:  r.URL.Query().Get("token"),
			body:   payload,
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer gotify.Close()

	body, _ := json.Marshal(map[string]any{
		"service": "gotify",
		"url":     gotify.URL + "/",
		"token":   "secret-token",
	})
	recorder := postNotification(t, notificationTester(t, nil), string(body))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		Success   bool   `json:"success"`
		Message   string `json:"message"`
		Timestamp string `json:"timestamp"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode body %q: %v", recorder.Body.String(), err)
	}
	if !response.Success {
		t.Fatal("success = false")
	}
	if response.Message != "Test notification sent successfully! Check your Gotify server." {
		t.Fatalf("message = %q", response.Message)
	}
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d$`).MatchString(response.Timestamp) {
		t.Fatalf("timestamp = %q", response.Timestamp)
	}
	if response.Timestamp != "2026-12-13 09:08:07" {
		t.Fatalf("timestamp = %q, want the injected clock", response.Timestamp)
	}

	request := <-captured
	if request.method != http.MethodPost || request.path != "/message" {
		t.Fatalf("request = %s %s", request.method, request.path)
	}
	if request.token != "secret-token" {
		t.Fatalf("token = %q", request.token)
	}
	if request.body["title"] != "🧪 Gotify Integration Test" {
		t.Fatalf("title = %v", request.body["title"])
	}
	if request.body["message"] != "If you see this message, Gotify notifications are working correctly! ✅" {
		t.Fatalf("message = %v", request.body["message"])
	}
	if priority, ok := request.body["priority"].(float64); !ok || priority != 0 {
		t.Fatalf("priority = %v", request.body["priority"])
	}
}

func TestNotificationTestDefaultsFromSettings(t *testing.T) {
	gotify := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{}`)
	}))
	defer gotify.Close()

	getenv := func(key string) string {
		switch key {
		case "GOTIFY_URL":
			return gotify.URL
		case "GOTIFY_TOKEN":
			return "configured-token"
		default:
			return ""
		}
	}
	recorder := postNotification(t, notificationTester(t, getenv), `{}`)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestNotificationTestMissingBodyIs400(t *testing.T) {
	recorder := postNotification(t, notificationTester(t, nil), "")
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if detail := proxyErrorDetail(t, recorder); detail != "Gotify URL is required. Please provide a URL or set GOTIFY_URL in your environment variables." {
		t.Fatalf("detail = %q", detail)
	}
}

func TestNotificationTestValidationMatrix(t *testing.T) {
	tests := []struct {
		name   string
		body   map[string]any
		status int
		detail string
	}{
		{
			name:   "missing url",
			body:   map[string]any{"service": "gotify"},
			status: http.StatusBadRequest,
			detail: "Gotify URL is required. Please provide a URL or set GOTIFY_URL in your environment variables.",
		},
		{
			name:   "missing token",
			body:   map[string]any{"service": "gotify", "url": "http://127.0.0.1:9"},
			status: http.StatusBadRequest,
			detail: "Gotify token is required. Please provide a token or set GOTIFY_TOKEN in your environment variables.",
		},
		{
			name:   "unsupported service",
			body:   map[string]any{"service": "slack", "url": "http://127.0.0.1:9", "token": "t"},
			status: http.StatusBadRequest,
			detail: "Unsupported notification service: slack",
		},
		{
			name:   "service is not trimmed",
			body:   map[string]any{"service": " GOTIFY ", "url": "http://127.0.0.1:9", "token": "t"},
			status: http.StatusBadRequest,
			detail: "Unsupported notification service:  gotify ",
		},
		{
			name:   "invalid url scheme",
			body:   map[string]any{"service": "gotify", "url": "ftp://example.com", "token": "t"},
			status: http.StatusBadRequest,
			detail: "Invalid Gotify URL: URL scheme 'ftp' is not allowed - only http and https are",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			encoded, _ := json.Marshal(test.body)
			recorder := postNotification(t, notificationTester(t, nil), string(encoded))
			if recorder.Code != test.status {
				t.Fatalf("status = %d, want %d; body = %s", recorder.Code, test.status, recorder.Body.String())
			}
			if detail := proxyErrorDetail(t, recorder); detail != test.detail {
				t.Fatalf("detail = %q, want %q", detail, test.detail)
			}
		})
	}
}

func TestNotificationTestInvalidBodyIs400(t *testing.T) {
	recorder := postNotification(t, notificationTester(t, nil), "{not json")
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if detail := proxyErrorDetail(t, recorder); detail != "Invalid request body" {
		t.Fatalf("detail = %q", detail)
	}
}

func TestNotificationTestTimeoutIs504(t *testing.T) {
	gotify := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(300 * time.Millisecond):
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer gotify.Close()

	tester := notificationTester(t, nil)
	tester.Client = &http.Client{Timeout: 40 * time.Millisecond}

	body, _ := json.Marshal(map[string]any{"service": "gotify", "url": gotify.URL, "token": "t"})
	recorder := postNotification(t, tester, string(body))

	if recorder.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want 504; body = %s", recorder.Code, recorder.Body.String())
	}
	if detail := proxyErrorDetail(t, recorder); detail != "Gotify request timed out" {
		t.Fatalf("detail = %q", detail)
	}
}

func TestNotificationTestRouteIsRegistered(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})
	recorder := postNotification(t, handler, `{"service":"slack"}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if detail := proxyErrorDetail(t, recorder); detail != "Unsupported notification service: slack" {
		t.Fatalf("detail = %q", detail)
	}
}

func TestNotificationTestUpstreamFailureIs500(t *testing.T) {
	gotify := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer gotify.Close()

	body, _ := json.Marshal(map[string]any{"service": "gotify", "url": gotify.URL, "token": "t"})
	recorder := postNotification(t, notificationTester(t, nil), string(body))

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body = %s", recorder.Code, recorder.Body.String())
	}
	detail := proxyErrorDetail(t, recorder)
	if !strings.HasPrefix(detail, "Failed to send Gotify notification: ") || !strings.Contains(detail, "(Status: 500)") {
		t.Fatalf("detail = %q", detail)
	}
}
