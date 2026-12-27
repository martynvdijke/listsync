// Gotify test notification: POST /api/notifications/test.
//
// Ports list_sync/web/routers/settings.py test_notification. The endpoint takes
// an optional {service, url, token} body, defaults to the configured Gotify
// server, validates the URL and reports the result.
//
// It does not reuse internal/sync's GotifyNotifier: that notifier is
// fire-and-forget (it swallows every error because a notification must never
// affect a sync), while this route must surface timeouts as 504 and upstream
// failures as 500 with a specific message and payload.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/settings"
	"github.com/martynvdijke/listsync/backend/internal/validate"
)

const (
	notificationTestTimeout = 10 * time.Second
	notificationTestTitle   = "🧪 Gotify Integration Test"
	notificationTestMessage = "If you see this message, Gotify notifications are working correctly! ✅"
)

// notificationTestHTTPClient is the production client (Python passes
// timeout=10 to requests).
var notificationTestHTTPClient = &http.Client{Timeout: notificationTestTimeout}

// notificationSettings is the settings read this route needs. *settings.Reader
// satisfies it.
type notificationSettings interface {
	Raw(ctx context.Context) (settings.Values, error)
}

// NotificationTester serves POST /api/notifications/test.
//
// The fields are exported so tests can point it at a fake Gotify server, force
// a short timeout and control the clock without reaching the network or the
// real settings store.
type NotificationTester struct {
	Settings notificationSettings
	Client   *http.Client
	Validate func(gotifyURL string) error
	Now      func() time.Time
	Logger   *slog.Logger
}

// handleNotificationTest wires the route's dependencies.
func (s *server) handleNotificationTest(w http.ResponseWriter, r *http.Request) {
	recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	tester := &NotificationTester{Settings: s.settings, Logger: s.logger}
	tester.ServeHTTP(recorder, r)

	outcome := "success"
	switch {
	case recorder.status >= 200 && recorder.status < 300:
		outcome = "success"
	case recorder.status == http.StatusUnauthorized || recorder.status == http.StatusForbidden:
		outcome = "denied"
	default:
		outcome = "failure"
	}
	s.recordAudit(r, auditEvent{
		Action:     "notification.test",
		EntityType: "notification",
		EntityID:   "gotify",
		Summary:    fmt.Sprintf("%s sent a Gotify test notification (%d)", s.actorLabel(r), recorder.status),
		Metadata: map[string]any{
			"service":     "gotify",
			"http_status": recorder.status,
		},
		HTTPStatus: recorder.status,
		Outcome:    outcome,
	})
}

type notificationTestSuccess struct {
	Success   bool   `json:"success"`
	Message   string `json:"message"`
	Timestamp string `json:"timestamp"`
}

type gotifyTestPayload struct {
	Title    string `json:"title"`
	Message  string `json:"message"`
	Priority int    `json:"priority"`
}

func (t *NotificationTester) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	payload, ok := notificationTestBody(w, r)
	if !ok {
		return
	}

	service := notificationServiceName(payload)
	if service != "gotify" {
		writeError(w, http.StatusBadRequest, "Unsupported notification service: "+service)
		return
	}

	// Python defaults to GOTIFY_URL/GOTIFY_TOKEN in the environment. The
	// settings reader resolves the DB first and then the environment, so the
	// stored dashboard settings work here too.
	var configured settings.Values
	if t.Settings != nil {
		values, err := t.Settings.Raw(r.Context())
		if err != nil {
			t.log("load notification settings", "error", err)
		}
		configured = values
	}

	gotifyURL := strings.TrimSpace(firstNonEmpty(stringPayload(payload, "url"), configured.GotifyURL))
	token := strings.TrimSpace(firstNonEmpty(stringPayload(payload, "token"), configured.GotifyToken))

	if gotifyURL == "" {
		writeError(w, http.StatusBadRequest,
			"Gotify URL is required. Please provide a URL or set GOTIFY_URL in your environment variables.")
		return
	}
	if token == "" {
		writeError(w, http.StatusBadRequest,
			"Gotify token is required. Please provide a token or set GOTIFY_TOKEN in your environment variables.")
		return
	}

	check := t.Validate
	if check == nil {
		check = func(value string) error { return validate.CheckOutboundURL(value, true) }
	}
	if err := check(gotifyURL); err != nil {
		t.log("blocked gotify test", "url", gotifyURL, "reason", err)
		writeError(w, http.StatusBadRequest, "Invalid Gotify URL: "+err.Error())
		return
	}

	now := time.Now()
	if t.Now != nil {
		now = t.Now()
	}
	// Python stamps the timestamp before it sends, in local time.
	timestamp := now.Format("2006-01-02 15:04:05")

	status, detail, timedOut := t.send(r.Context(), gotifyURL, token)
	switch {
	case timedOut:
		writeError(w, http.StatusGatewayTimeout, "Gotify request timed out")
		return
	case status != 0:
		writeError(w, http.StatusInternalServerError, detail)
		return
	}

	writeJSON(w, http.StatusOK, notificationTestSuccess{
		Success:   true,
		Message:   "Test notification sent successfully! Check your Gotify server.",
		Timestamp: timestamp,
	})
}

// send posts the test message. A non-zero status is a failure the caller turns
// into a 500; timedOut distinguishes the 504 branch.
func (t *NotificationTester) send(ctx context.Context, gotifyURL, token string) (int, string, bool) {
	body, err := json.Marshal(gotifyTestPayload{
		Title:    notificationTestTitle,
		Message:  notificationTestMessage,
		Priority: 0,
	})
	if err != nil {
		return 0, "Failed to send Gotify notification: " + err.Error(), false
	}

	target := strings.TrimRight(gotifyURL, "/") + "/message?token=" + url.QueryEscape(token)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, "Failed to send Gotify notification: " + err.Error(), false
	}
	request.Header.Set("Content-Type", "application/json")

	client := t.Client
	if client == nil {
		client = notificationTestHTTPClient
	}

	response, err := client.Do(request)
	if err != nil {
		if isTimeoutError(err) {
			return 0, "", true
		}
		t.log("send gotify test", "error", err)
		return 0, "Failed to send Gotify notification: " + err.Error(), false
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.Copy(io.Discard, response.Body)

	if response.StatusCode >= http.StatusBadRequest {
		// requests' HTTPError text includes the URL (and therefore the token);
		// this port keeps the status only.
		return response.StatusCode, fmt.Sprintf("Failed to send Gotify notification: %d %s (Status: %d)",
			response.StatusCode, http.StatusText(response.StatusCode), response.StatusCode), false
	}
	return 0, "", false
}

// notificationTestBody decodes the optional body. A missing body is {}.
func notificationTestBody(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	var payload map[string]any
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return nil, false
	}
	if payload == nil {
		payload = map[string]any{}
	}
	return payload, true
}

// notificationServiceName is Python's str(payload.get("service") or "gotify").lower().
func notificationServiceName(payload map[string]any) string {
	raw, present := payload["service"]
	if !present || raw == nil {
		return "gotify"
	}
	switch value := raw.(type) {
	case string:
		if value == "" {
			return "gotify"
		}
		return strings.ToLower(value)
	case bool:
		if !value {
			return "gotify"
		}
		return "true"
	case json.Number:
		return strings.ToLower(value.String())
	default:
		return strings.ToLower(fmt.Sprint(value))
	}
}

// stringPayload returns a string body field, or "" when it is absent or not a
// string. Python would raise (and 500) on a non-string; treating it as absent
// produces the more useful "required" 400.
func stringPayload(payload map[string]any, key string) string {
	value, ok := payload[key].(string)
	if !ok {
		return ""
	}
	return value
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func (t *NotificationTester) log(message string, args ...any) {
	if t.Logger != nil {
		t.Logger.Debug(message, args...)
	}
}
