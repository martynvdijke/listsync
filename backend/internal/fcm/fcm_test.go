package fcm

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func writeTestServiceAccount(t *testing.T, key *rsa.PrivateKey, tokenURI string) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal private key: %v", err)
	}
	block := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	account := map[string]any{
		"type":         "service_account",
		"project_id":   "sa-project",
		"client_email": "push@sa-project.iam.gserviceaccount.com",
		"private_key":  string(block),
		"token_uri":    tokenURI,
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

type fcmRequestCapture struct {
	mu           sync.Mutex
	tokenCalls   int
	assertion    string
	authHeaders  []string
	contentTypes []string
	requests     []map[string]any
	paths        []string
}

func (c *fcmRequestCapture) record(r *http.Request, body map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.authHeaders = append(c.authHeaders, r.Header.Get("Authorization"))
	c.contentTypes = append(c.contentTypes, r.Header.Get("Content-Type"))
	c.paths = append(c.paths, r.URL.Path)
	c.requests = append(c.requests, body)
}

func newFCMTestServer(t *testing.T, respond func(token string) (int, string)) (*httptest.Server, *fcmRequestCapture, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	capture := &fcmRequestCapture{}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		capture.mu.Lock()
		capture.tokenCalls++
		capture.assertion = r.Form.Get("assertion")
		capture.mu.Unlock()
		_, _ = w.Write([]byte(`{"access_token":"access-123","expires_in":3600}`))
	})
	mux.HandleFunc("/v1/projects/", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(raw, &decoded)
		capture.record(r, decoded)
		token := ""
		if msg, ok := decoded["message"].(map[string]any); ok {
			token, _ = msg["token"].(string)
		}
		status, body := respond(token)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	return httptest.NewServer(mux), capture, key
}

func newTestSender(accountFile string, srv *httptest.Server, webLink string) *Sender {
	return &Sender{
		ServiceAccountFile: accountFile,
		TokenEndpoint:      srv.URL + "/token",
		SendURL:            srv.URL + "/v1/projects/%s/messages:send",
		ProjectID:          "test-project",
		WebLink:            webLink,
		HTTPClient:         srv.Client(),
		Now:                func() time.Time { return time.Unix(1700000000, 0).UTC() },
		Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestSenderPayloadAuthHeaderAndTokenFanOut(t *testing.T) {
	srv, capture, key := newFCMTestServer(t, func(string) (int, string) {
		return http.StatusOK, `{"name":"projects/test-project/messages/1"}`
	})
	defer srv.Close()

	accountFile := writeTestServiceAccount(t, key, "")
	sender := newTestSender(accountFile, srv, "https://listsync.example.com/app")
	msg := Message{
		Title: "🎬 ListSync Sync Complete",
		Body:  "Requested: 2",
		Data:  map[string]string{"type": "sync_complete", "single": "false"},
	}

	result, err := sender.Send(context.Background(), []string{"tok-1", "tok-2"}, msg)
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if result.Sent != 2 || result.Failed != 0 || len(result.StaleTokens) != 0 {
		t.Fatalf("result = %+v", result)
	}
	// A second Send reuses the cached OAuth token.
	if _, err := sender.Send(context.Background(), []string{"tok-3"}, msg); err != nil {
		t.Fatalf("second Send() error = %v", err)
	}

	capture.mu.Lock()
	defer capture.mu.Unlock()
	if capture.tokenCalls != 1 {
		t.Fatalf("token calls = %d, want 1 (cached per sender)", capture.tokenCalls)
	}
	if len(capture.requests) != 3 {
		t.Fatalf("FCM requests = %d, want 3", len(capture.requests))
	}
	seenTokens := map[string]bool{}
	for i, req := range capture.requests {
		if capture.authHeaders[i] != "Bearer access-123" {
			t.Errorf("authorization[%d] = %q", i, capture.authHeaders[i])
		}
		if capture.contentTypes[i] != "application/json" {
			t.Errorf("content-type[%d] = %q", i, capture.contentTypes[i])
		}
		if capture.paths[i] != "/v1/projects/test-project/messages:send" {
			t.Errorf("path[%d] = %q", i, capture.paths[i])
		}
		message := req["message"].(map[string]any)
		seenTokens[message["token"].(string)] = true
		notification := message["notification"].(map[string]any)
		if notification["title"] != msg.Title || notification["body"] != msg.Body {
			t.Errorf("notification[%d] = %#v", i, notification)
		}
		data := message["data"].(map[string]any)
		if data["type"] != "sync_complete" || data["single"] != "false" {
			t.Errorf("data[%d] = %#v", i, data)
		}
		webpush := message["webpush"].(map[string]any)
		webNotification := webpush["notification"].(map[string]any)
		if webNotification["title"] != msg.Title || webNotification["body"] != msg.Body || webNotification["icon"] != Icon {
			t.Errorf("webpush notification[%d] = %#v", i, webNotification)
		}
		options := webpush["fcm_options"].(map[string]any)
		if options["link"] != "https://listsync.example.com/app" {
			t.Errorf("fcm_options[%d] = %#v", i, options)
		}
	}
	for _, want := range []string{"tok-1", "tok-2", "tok-3"} {
		if !seenTokens[want] {
			t.Errorf("token %q was not fanned out; saw %v", want, seenTokens)
		}
	}

	// Verify the signed assertion Google's token endpoint received.
	parts := strings.Split(capture.assertion, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT parts = %d", len(parts))
	}
	headerJSON, _ := base64.RawURLEncoding.DecodeString(parts[0])
	var header map[string]any
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		t.Fatalf("decode JWT header: %v", err)
	}
	if header["alg"] != "RS256" || header["typ"] != "JWT" {
		t.Errorf("JWT header = %#v", header)
	}
	claimsJSON, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims map[string]any
	if err := json.Unmarshal(claimsJSON, &claims); err != nil {
		t.Fatalf("decode JWT claims: %v", err)
	}
	if claims["iss"] != "push@sa-project.iam.gserviceaccount.com" ||
		claims["aud"] != srv.URL+"/token" ||
		claims["scope"] != MessagingScope {
		t.Errorf("JWT claims = %#v", claims)
	}
	if int64(claims["exp"].(float64))-int64(claims["iat"].(float64)) != 3600 {
		t.Errorf("JWT lifetime = %#v", claims)
	}
	signature, _ := base64.RawURLEncoding.DecodeString(parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], signature); err != nil {
		t.Errorf("JWT signature invalid: %v", err)
	}
}

func TestSenderStaleTokenHandling(t *testing.T) {
	responses := map[string]struct {
		status int
		body   string
	}{
		"ok":      {http.StatusOK, `{"name":"messages/1"}`},
		"gone":    {http.StatusNotFound, `{"error":{"status":"NOT_FOUND"}}`},
		"unreg":   {http.StatusBadRequest, `{"error":{"status":"UNREGISTERED"}}`},
		"invalid": {http.StatusBadRequest, `{"error":{"status":"INVALID_ARGUMENT","message":"The registration token is not a valid FCM registration token"}}`},
		"payload": {http.StatusBadRequest, `{"error":{"status":"INVALID_ARGUMENT","message":"Invalid JSON payload received"}}`},
	}
	srv, _, key := newFCMTestServer(t, func(token string) (int, string) {
		resp := responses[token]
		return resp.status, resp.body
	})
	defer srv.Close()

	sender := newTestSender(writeTestServiceAccount(t, key, ""), srv, "")
	tokens := []string{"ok", "gone", "unreg", "invalid", "payload"}
	result, err := sender.Send(context.Background(), tokens, Message{Title: "t", Body: "b"})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if result.Sent != 1 || result.Failed != 4 {
		t.Fatalf("result = %+v, want sent 1 / failed 4", result)
	}
	stale := map[string]bool{}
	for _, token := range result.StaleTokens {
		stale[token] = true
	}
	for _, want := range []string{"gone", "unreg", "invalid"} {
		if !stale[want] {
			t.Errorf("token %q should be stale; got %v", want, result.StaleTokens)
		}
	}
	if stale["payload"] || stale["ok"] {
		t.Errorf("non-stale token marked stale: %v", result.StaleTokens)
	}
}

func TestIsStaleTokenResponse(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{"404", http.StatusNotFound, "", true},
		{"unregistered", http.StatusBadRequest, `{"error":{"status":"UNREGISTERED"}}`, true},
		{"invalid registration token", http.StatusBadRequest, `The registration token is not a valid FCM registration token`, true},
		{"other invalid argument", http.StatusBadRequest, `{"error":{"status":"INVALID_ARGUMENT","message":"Invalid JSON payload received"}}`, false},
		{"server error", http.StatusInternalServerError, `{"error":{"status":"INTERNAL"}}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsStaleTokenResponse(tc.status, tc.body); got != tc.want {
				t.Fatalf("IsStaleTokenResponse(%d, %q) = %v, want %v", tc.status, tc.body, got, tc.want)
			}
		})
	}
}

func TestBuildMessageWebLinkValidation(t *testing.T) {
	msg := Message{Title: "title", Body: "body", Data: map[string]string{"type": "test"}}
	withLinkPayload := BuildMessage("tok", msg, "https://listsync.example.com")
	withLink := withLinkPayload["message"].(map[string]any)["webpush"].(map[string]any)
	if options, ok := withLink["fcm_options"].(map[string]any); !ok || options["link"] != "https://listsync.example.com" {
		t.Fatalf("valid https link missing: %#v", withLink)
	}
	for _, invalid := range []string{"", "http://listsync.example.com", "not-a-url", "https://"} {
		payload := BuildMessage("tok", msg, invalid)
		webpush := payload["message"].(map[string]any)["webpush"].(map[string]any)
		if _, ok := webpush["fcm_options"]; ok {
			t.Errorf("link %q should not produce fcm_options: %#v", invalid, webpush)
		}
	}
}

func TestSenderErrors(t *testing.T) {
	t.Run("missing account", func(t *testing.T) {
		sender := &Sender{ServiceAccountFile: filepath.Join(t.TempDir(), "missing.json")}
		if _, err := sender.Send(context.Background(), []string{"tok"}, Message{}); err == nil {
			t.Fatal("expected an error for a missing service account")
		}
	})
	t.Run("bad account json", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "bad.json")
		if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
			t.Fatalf("write bad account: %v", err)
		}
		sender := &Sender{ServiceAccountFile: path}
		if _, err := sender.Send(context.Background(), []string{"tok"}, Message{}); err == nil {
			t.Fatal("expected an error for a malformed service account")
		}
	})
	t.Run("token endpoint non-json", func(t *testing.T) {
		srv, _, key := newFCMTestServer(t, func(string) (int, string) {
			return http.StatusOK, `{}`
		})
		defer srv.Close()
		sender := newTestSender(writeTestServiceAccount(t, key, ""), srv, "")
		// Point the token endpoint at a handler returning invalid JSON.
		sender.TokenEndpoint = srv.URL + "/token"
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("not-json"))
		}))
		defer bad.Close()
		sender.TokenEndpoint = bad.URL
		if _, err := sender.Send(context.Background(), []string{"tok"}, Message{}); err == nil {
			t.Fatal("expected an error for a non-JSON token response")
		}
	})
}
