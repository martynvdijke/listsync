package sync

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type gotifyCapture struct {
	method   string
	path     string
	token    string
	title    string
	message  string
	priority float64
}

func TestGotifySyncCompletePayload(t *testing.T) {
	captures := make(chan gotifyCapture, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Title    string  `json:"title"`
			Message  string  `json:"message"`
			Priority float64 `json:"priority"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		captures <- gotifyCapture{
			method:   r.Method,
			path:     r.URL.Path,
			token:    r.URL.Query().Get("token"),
			title:    payload.Title,
			message:  payload.Message,
			priority: payload.Priority,
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	notifier := &GotifyNotifier{URL: server.URL + "/", Token: "secret"}
	results := &Results{Requested: 3, Errors: 1}

	notifier.SyncComplete(context.Background(), false, results)
	notifier.SyncComplete(context.Background(), true, results)

	first := <-captures
	if first.method != http.MethodPost || first.path != "/message" || first.token != "secret" {
		t.Fatalf("request = %+v", first)
	}
	if first.title != "🎬 ListSync Sync Complete" {
		t.Fatalf("title = %q", first.title)
	}
	if first.priority != 0 {
		t.Fatalf("priority = %v", first.priority)
	}
	if first.message == "" {
		t.Fatalf("empty message")
	}

	second := <-captures
	if second.title != "📋 ListSync Single List Complete" {
		t.Fatalf("single title = %q", second.title)
	}
}

func TestGotifyFailureIsLoggedOnly(t *testing.T) {
	restore := silenceLogs(t)
	defer restore()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	notifier := &GotifyNotifier{URL: server.URL, Token: "secret"}
	notifier.SyncComplete(context.Background(), false, &Results{}) // must not panic
}

func TestGotifyTimeoutIsBounded(t *testing.T) {
	restore := silenceLogs(t)
	defer restore()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	notifier := &GotifyNotifier{
		URL:    server.URL,
		Token:  "secret",
		Client: &http.Client{Timeout: 20 * time.Millisecond},
	}
	start := time.Now()
	notifier.SyncComplete(context.Background(), false, &Results{})
	if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
		t.Fatalf("notifier blocked for %v", elapsed)
	}
}

func TestNewGotifyFromSettings(t *testing.T) {
	cases := []struct {
		name     string
		settings map[string]string
		want     bool
	}{
		{
			name:     "enabled",
			settings: map[string]string{"gotify_enabled": "true", "gotify_url": "http://gotify", "gotify_token": "t"},
			want:     true,
		},
		{
			name:     "enabled numeric",
			settings: map[string]string{"gotify_enabled": "1", "gotify_url": "http://gotify", "gotify_token": "t"},
			want:     true,
		},
		{
			name:     "disabled",
			settings: map[string]string{"gotify_enabled": "false", "gotify_url": "http://gotify", "gotify_token": "t"},
			want:     false,
		},
		{
			name:     "missing token",
			settings: map[string]string{"gotify_enabled": "true", "gotify_url": "http://gotify"},
			want:     false,
		},
		{
			name:     "empty settings",
			settings: map[string]string{},
			want:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			get := func(key string) string { return tc.settings[key] }
			notifier := NewGotifyFromSettings(get)
			if (notifier != nil) != tc.want {
				t.Fatalf("NewGotifyFromSettings = %+v, want non-nil %v", notifier, tc.want)
			}
		})
	}

	if notifier := NewGotifyFromSettings(nil); notifier != nil {
		t.Fatalf("nil getter returned %+v", notifier)
	}
}

func TestNoopNotifier(t *testing.T) {
	var notifier NoopNotifier
	notifier.SyncComplete(context.Background(), true, nil)
}

func silenceLogs(t *testing.T) func() {
	t.Helper()
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	return func() { slog.SetDefault(previous) }
}
