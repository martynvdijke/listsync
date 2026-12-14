package sync

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/fcm"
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

type fakeFCMStore struct {
	tokens        []string
	listErr       error
	unregistered  []string
	unregisterErr error
}

func (f *fakeFCMStore) ListFCMTokens(context.Context) ([]string, error) {
	return f.tokens, f.listErr
}

func (f *fakeFCMStore) UnregisterFCMToken(_ context.Context, token, _ string) (int, error) {
	f.unregistered = append(f.unregistered, token)
	return 1, f.unregisterErr
}

func writeFCMServiceAccount(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal private key: %v", err)
	}
	block := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	account := map[string]any{
		"type":         "service_account",
		"project_id":   "test-project",
		"client_email": "push@test-project.iam.gserviceaccount.com",
		"private_key":  string(block),
		"token_uri":    "",
	}
	payload, err := json.Marshal(account)
	if err != nil {
		t.Fatalf("marshal service account: %v", err)
	}
	path := filepath.Join(t.TempDir(), "service-account.json")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatalf("write service account: %v", err)
	}
	return path
}

type syncFCMCapture struct {
	mu          sync.Mutex
	tokenCalls  int
	auths       []string
	messages    []map[string]any
	status      int
	body        string
	tokenStatus int
	tokenBody   string
}

func newSyncFCMServer(t *testing.T, capture *syncFCMCapture) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		capture.mu.Lock()
		capture.tokenCalls++
		status, body := capture.tokenStatus, capture.tokenBody
		capture.mu.Unlock()
		if status == 0 {
			status = http.StatusOK
		}
		if body == "" {
			body = `{"access_token":"access-123","expires_in":3600}`
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	mux.HandleFunc("/v1/projects/", func(w http.ResponseWriter, r *http.Request) {
		var decoded map[string]any
		_ = json.NewDecoder(r.Body).Decode(&decoded)
		capture.mu.Lock()
		capture.auths = append(capture.auths, r.Header.Get("Authorization"))
		capture.messages = append(capture.messages, decoded)
		status, body := capture.status, capture.body
		capture.mu.Unlock()
		if status == 0 {
			status = http.StatusOK
		}
		if body == "" {
			body = `{"name":"projects/test-project/messages/1"}`
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	return httptest.NewServer(mux)
}

func syncFCMSender(accountFile string, srv *httptest.Server) *fcm.Sender {
	return &fcm.Sender{
		ServiceAccountFile: accountFile,
		TokenEndpoint:      srv.URL + "/token",
		SendURL:            srv.URL + "/v1/projects/%s/messages:send",
		ProjectID:          "test-project",
		WebLink:            "https://listsync.example.com",
		HTTPClient:         srv.Client(),
		Now:                func() time.Time { return time.Unix(1700000000, 0).UTC() },
		Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestFCMNotifierSyncCompletePayloadAndFanOut(t *testing.T) {
	capture := &syncFCMCapture{}
	srv := newSyncFCMServer(t, capture)
	defer srv.Close()

	store := &fakeFCMStore{tokens: []string{"tok-1", "tok-2"}}
	notifier := NewFCMNotifier(store, syncFCMSender(writeFCMServiceAccount(t), srv), nil)
	results := &Results{Requested: 3, Errors: 1}

	notifier.SyncComplete(context.Background(), false, results)
	notifier.SyncComplete(context.Background(), true, results)

	capture.mu.Lock()
	defer capture.mu.Unlock()
	if capture.tokenCalls != 1 {
		t.Fatalf("token calls = %d, want 1 (cached across syncs)", capture.tokenCalls)
	}
	if len(capture.messages) != 4 {
		t.Fatalf("FCM messages = %d, want 4", len(capture.messages))
	}
	for i, body := range capture.messages {
		if capture.auths[i] != "Bearer access-123" {
			t.Errorf("auth[%d] = %q", i, capture.auths[i])
		}
		message := body["message"].(map[string]any)
		notification := message["notification"].(map[string]any)
		data := message["data"].(map[string]any)
		if data["type"] != "sync_complete" {
			t.Errorf("data[%d] = %#v", i, data)
		}
		if notification["body"] != resultsMessage(results) {
			t.Errorf("body[%d] = %q, want %q", i, notification["body"], resultsMessage(results))
		}
		if i < 2 {
			if notification["title"] != "🎬 ListSync Sync Complete" || data["single"] != "false" {
				t.Errorf("full notification[%d] = %#v data = %#v", i, notification, data)
			}
		} else {
			if notification["title"] != "📋 ListSync Single List Complete" || data["single"] != "true" {
				t.Errorf("single notification[%d] = %#v data = %#v", i, notification, data)
			}
		}
		webpush := message["webpush"].(map[string]any)
		webNotification := webpush["notification"].(map[string]any)
		if webNotification["icon"] != fcm.Icon {
			t.Errorf("webpush icon[%d] = %v", i, webNotification["icon"])
		}
		options := webpush["fcm_options"].(map[string]any)
		if options["link"] != "https://listsync.example.com" {
			t.Errorf("webpush link[%d] = %#v", i, options)
		}
	}
}

func TestFCMNotifierNoTokensNoOp(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	notifier := NewFCMNotifier(&fakeFCMStore{tokens: nil}, syncFCMSender(writeFCMServiceAccount(t), srv), nil)
	notifier.SyncComplete(context.Background(), false, &Results{})
	if calls != 0 {
		t.Fatalf("HTTP calls = %d, want 0 when no tokens", calls)
	}
}

func TestNewFCMNotifierFromEnv(t *testing.T) {
	file := writeFCMServiceAccount(t)
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"disabled", map[string]string{"FCM_ENABLED": "false", "FCM_SERVICE_ACCOUNT_FILE": file}, false},
		{"enabled missing file", map[string]string{"FCM_ENABLED": "true", "FCM_SERVICE_ACCOUNT_FILE": filepath.Join(t.TempDir(), "nope.json")}, false},
		{"enabled no path", map[string]string{"FCM_ENABLED": "true"}, false},
		{"enabled configured", map[string]string{"FCM_ENABLED": "true", "FCM_SERVICE_ACCOUNT_FILE": file, "FCM_PROJECT_ID": "proj", "FCM_WEB_LINK": "https://listsync.example.com"}, true},
		{"google credentials fallback", map[string]string{"FCM_ENABLED": "true", "GOOGLE_APPLICATION_CREDENTIALS": file}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			get := func(key string) string { return tc.env[key] }
			notifier := NewFCMNotifierFromEnv(&fakeFCMStore{}, get, nil)
			if (notifier != nil) != tc.want {
				t.Fatalf("NewFCMNotifierFromEnv = %+v, want non-nil %v", notifier, tc.want)
			}
			if notifier != nil {
				if notifier.sender.ServiceAccountFile != file {
					t.Errorf("account file = %q, want %q", notifier.sender.ServiceAccountFile, file)
				}
				if tc.env["FCM_PROJECT_ID"] != "" && notifier.sender.ProjectID != "proj" {
					t.Errorf("project = %q, want proj", notifier.sender.ProjectID)
				}
				if tc.env["FCM_WEB_LINK"] != "" && notifier.sender.WebLink != "https://listsync.example.com" {
					t.Errorf("web link = %q", notifier.sender.WebLink)
				}
			}
		})
	}
	if notifier := NewFCMNotifierFromEnv(nil, nil, nil); notifier != nil {
		t.Fatalf("nil store returned %+v", notifier)
	}
}

func TestFCMNotifierStaleTokenRemoved(t *testing.T) {
	capture := &syncFCMCapture{status: http.StatusNotFound, body: `{"error":{"status":"UNREGISTERED"}}`}
	srv := newSyncFCMServer(t, capture)
	defer srv.Close()

	store := &fakeFCMStore{tokens: []string{"stale-token"}}
	notifier := NewFCMNotifier(store, syncFCMSender(writeFCMServiceAccount(t), srv), nil)
	notifier.SyncComplete(context.Background(), true, &Results{})

	if len(store.unregistered) != 1 || store.unregistered[0] != "stale-token" {
		t.Fatalf("unregistered = %#v, want [stale-token]", store.unregistered)
	}
}

func TestFCMNotifierErrorsSwallowed(t *testing.T) {
	restore := silenceLogs(t)
	defer restore()

	t.Run("token list error", func(t *testing.T) {
		store := &fakeFCMStore{listErr: errors.New("db down")}
		notifier := NewFCMNotifier(store, &fcm.Sender{ServiceAccountFile: "unused"}, nil)
		notifier.SyncComplete(context.Background(), false, &Results{}) // must not panic
	})
	t.Run("token endpoint json decoder error", func(t *testing.T) {
		capture := &syncFCMCapture{tokenBody: "not-json"}
		srv := newSyncFCMServer(t, capture)
		defer srv.Close()
		store := &fakeFCMStore{tokens: []string{"tok-1"}}
		notifier := NewFCMNotifier(store, syncFCMSender(writeFCMServiceAccount(t), srv), nil)
		notifier.SyncComplete(context.Background(), false, &Results{}) // must not panic
		if len(store.unregistered) != 0 {
			t.Fatalf("unregistered = %#v, want none", store.unregistered)
		}
	})
	t.Run("unregister error", func(t *testing.T) {
		capture := &syncFCMCapture{status: http.StatusNotFound}
		srv := newSyncFCMServer(t, capture)
		defer srv.Close()
		store := &fakeFCMStore{tokens: []string{"tok-1"}, unregisterErr: errors.New("delete failed")}
		notifier := NewFCMNotifier(store, syncFCMSender(writeFCMServiceAccount(t), srv), nil)
		notifier.SyncComplete(context.Background(), false, &Results{}) // must not panic
	})
}

type recordingNotifier struct {
	mu      sync.Mutex
	calls   []bool
	results []*Results
}

func (r *recordingNotifier) SyncComplete(_ context.Context, single bool, results *Results) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, single)
	r.results = append(r.results, results)
}

func TestMultiNotifierFansOutToAll(t *testing.T) {
	first := &recordingNotifier{}
	second := &recordingNotifier{}
	notifier := NewMultiNotifier(first, nil, second)
	results := &Results{Requested: 2}

	notifier.SyncComplete(context.Background(), true, results)

	for name, recorder := range map[string]*recordingNotifier{"first": first, "second": second} {
		if len(recorder.calls) != 1 || !recorder.calls[0] || recorder.results[0] != results {
			t.Errorf("%s calls = %+v, want one single sync with the results", name, recorder.calls)
		}
	}
	var nilMulti *MultiNotifier
	nilMulti.SyncComplete(context.Background(), false, nil) // must not panic
}
