package api

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"github.com/martynvdijke/listsync/backend/internal/store"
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

// pushRouteStore only needs the unregister path; the embedded nil Store
// satisfies the rest of the interface for this handler-focused test.
type pushRouteStore struct {
	Store
	mu           sync.Mutex
	unregistered []string
}

func (p *pushRouteStore) UnregisterFCMToken(_ context.Context, token, _ string) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unregistered = append(p.unregistered, token)
	return 1, nil
}

type pushCapture struct {
	mu         sync.Mutex
	assertion  string
	authHeader string
	fcmBody    map[string]any
	tokenCalls int
	fcmCalls   int
}

func (c *pushCapture) token() (string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tokenCalls++
	return c.assertion, c.tokenCalls
}

func writeServiceAccount(t *testing.T, key *rsa.PrivateKey, tokenURI string) string {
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

func newPushTestServer(t *testing.T, tokenStatus, fcmStatus int, fcmBody string) (*httptest.Server, *pushCapture, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	capture := &pushCapture{}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		assertion, _ := capture.token()
		_ = r.ParseForm()
		capture.mu.Lock()
		capture.assertion = r.Form.Get("assertion")
		capture.mu.Unlock()
		_ = assertion
		if tokenStatus != http.StatusOK {
			w.WriteHeader(tokenStatus)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"access-123","expires_in":3600}`))
	})
	mux.HandleFunc("/v1/projects/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)
		capture.mu.Lock()
		capture.authHeader = r.Header.Get("Authorization")
		capture.fcmBody = decoded
		capture.fcmCalls++
		capture.mu.Unlock()
		w.WriteHeader(fcmStatus)
		_, _ = w.Write([]byte(fcmBody))
	})
	return httptest.NewServer(mux), capture, key
}

func withPushGlobals(t *testing.T, srv *httptest.Server, tokens []string) *pushCapture {
	t.Helper()
	capture := &pushCapture{}
	oldToken, oldSend := pushTokenEndpoint, pushFCMSendURL
	oldClient, oldNow := pushHTTPClient, pushNow
	oldDB, oldList := pushDatabasePath, pushListTokens
	t.Cleanup(func() {
		pushTokenEndpoint, pushFCMSendURL = oldToken, oldSend
		pushHTTPClient, pushNow = oldClient, oldNow
		pushDatabasePath, pushListTokens = oldDB, oldList
	})

	pushTokenEndpoint = srv.URL + "/token"
	pushFCMSendURL = srv.URL + "/v1/projects/%s/messages:send"
	pushHTTPClient = srv.Client()
	pushNow = func() time.Time { return time.Unix(1700000000, 0).UTC() }
	pushDatabasePath = func() string { return "/unused/list_sync.db" }
	pushListTokens = func(context.Context, string, string) ([]string, error) {
		return tokens, nil
	}
	return capture
}

func runPushTest(t *testing.T, st Store) (int, map[string]any) {
	t.Helper()
	return runPushTestAs(t, st, "")
}

// runPushTestAs drives the handler with the identity the auth gate would have
// placed in the request context. An empty email is the unknown-identity case.
func runPushTestAs(t *testing.T, st Store, email string) (int, map[string]any) {
	t.Helper()
	server := &server{
		store:  st,
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	request := httptest.NewRequest(http.MethodPost, "/api/notifications/push/test", nil)
	request = request.WithContext(context.WithValue(request.Context(), authContextKey{}, authIdentity{Email: email}))
	recorder := httptest.NewRecorder()
	server.handlePushTest(recorder, request)
	body := map[string]any{}
	if recorder.Body.Len() > 0 {
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %q: %v", recorder.Body.String(), err)
		}
	}
	return recorder.Code, body
}

func TestPushTestUnknownIdentityTargetsAllTokens(t *testing.T) {
	srv, _, key := newPushTestServer(t, http.StatusOK, http.StatusOK, `{"name":"projects/x/messages/1"}`)
	defer srv.Close()
	withPushGlobals(t, srv, []string{"tok-1"})
	var gotEmail string
	pushListTokens = func(_ context.Context, _ string, email string) ([]string, error) {
		gotEmail = email
		return []string{"tok-1"}, nil
	}
	t.Setenv("FCM_ENABLED", "true")
	t.Setenv("FCM_SERVICE_ACCOUNT_FILE", writeServiceAccount(t, key, ""))

	status, body := runPushTest(t, &pushRouteStore{})
	if status != http.StatusOK || body["success"] != true {
		t.Fatalf("status/body = %d/%#v", status, body)
	}
	if gotEmail != "" {
		t.Fatalf("token lookup email = %q, want empty (all tokens)", gotEmail)
	}
}

func TestPushTestKnownIdentityScopesToUser(t *testing.T) {
	srv, _, key := newPushTestServer(t, http.StatusOK, http.StatusOK, `{"name":"projects/x/messages/1"}`)
	defer srv.Close()
	withPushGlobals(t, srv, []string{"tok-1"})
	var gotEmail string
	pushListTokens = func(_ context.Context, _ string, email string) ([]string, error) {
		gotEmail = email
		return []string{"tok-1"}, nil
	}
	t.Setenv("FCM_ENABLED", "true")
	t.Setenv("FCM_SERVICE_ACCOUNT_FILE", writeServiceAccount(t, key, ""))

	status, body := runPushTestAs(t, &pushRouteStore{}, "a@b")
	if status != http.StatusOK || body["success"] != true {
		t.Fatalf("status/body = %d/%#v", status, body)
	}
	if gotEmail != "a@b" {
		t.Fatalf("token lookup email = %q, want a@b", gotEmail)
	}
}

func TestListFCMTokensScopesByEmail(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "push.db")
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE fcm_tokens (
		token TEXT PRIMARY KEY,
		user_email TEXT,
		last_seen TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO fcm_tokens (token, user_email) VALUES
		('tok-a', 'a@b'),
		('tok-c', 'c@d')`); err != nil {
		t.Fatalf("insert tokens: %v", err)
	}

	all, err := listFCMTokensFromDB(context.Background(), dbPath, "")
	if err != nil {
		t.Fatalf("list all tokens: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("all tokens = %#v, want 2", all)
	}
	scoped, err := listFCMTokensFromDB(context.Background(), dbPath, "a@b")
	if err != nil {
		t.Fatalf("list scoped tokens: %v", err)
	}
	if len(scoped) != 1 || scoped[0] != "tok-a" {
		t.Fatalf("scoped tokens = %#v, want [tok-a]", scoped)
	}
}

func TestPushTestSuccess(t *testing.T) {
	srv, capture, key := newPushTestServer(t, http.StatusOK, http.StatusOK, `{"name":"projects/x/messages/1"}`)
	defer srv.Close()
	withPushGlobals(t, srv, []string{"tok-1"})

	accountFile := writeServiceAccount(t, key, "")
	// The account's token_uri is empty, so the configured endpoint is used.
	t.Setenv("FCM_ENABLED", "true")
	t.Setenv("FCM_SERVICE_ACCOUNT_FILE", accountFile)
	t.Setenv("FCM_PROJECT_ID", "test-project")

	st := &pushRouteStore{}
	status, body := runPushTest(t, st)
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %#v", status, body)
	}
	if body["success"] != true || body["sent"].(float64) != 1 || body["failed"].(float64) != 0 || body["skipped"] != false {
		t.Errorf("body = %#v", body)
	}

	capture.mu.Lock()
	assertion := capture.assertion
	auth := capture.authHeader
	fcmBody := capture.fcmBody
	tokenCalls := capture.tokenCalls
	fcmCalls := capture.fcmCalls
	capture.mu.Unlock()
	if tokenCalls != 1 || fcmCalls != 1 {
		t.Errorf("calls = token %d, fcm %d", tokenCalls, fcmCalls)
	}
	if auth != "Bearer access-123" {
		t.Errorf("authorization = %q", auth)
	}

	parts := strings.Split(assertion, ".")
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
	if claims["iss"] != "push@sa-project.iam.gserviceaccount.com" || claims["aud"] != pushTokenEndpoint {
		t.Errorf("JWT claims = %#v", claims)
	}
	if claims["scope"] != pushMessagingScope {
		t.Errorf("JWT scope = %v", claims["scope"])
	}
	if int64(claims["exp"].(float64))-int64(claims["iat"].(float64)) != 3600 {
		t.Errorf("JWT lifetime = %#v", claims)
	}
	signature, _ := base64.RawURLEncoding.DecodeString(parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], signature); err != nil {
		t.Errorf("JWT signature invalid: %v", err)
	}

	message := fcmBody["message"].(map[string]any)
	if message["token"] != "tok-1" {
		t.Errorf("message token = %v", message["token"])
	}
	notification := message["notification"].(map[string]any)
	if notification["title"] != pushTestTitle || notification["body"] != pushTestBody {
		t.Errorf("notification = %#v", notification)
	}
	data := message["data"].(map[string]any)
	if data["type"] != "test" {
		t.Errorf("data = %#v", data)
	}
	webpush := message["webpush"].(map[string]any)
	webNotification := webpush["notification"].(map[string]any)
	if webNotification["icon"] != "/list-sync-logo.webp" || webNotification["title"] != pushTestTitle {
		t.Errorf("webpush notification = %#v", webNotification)
	}
}

func TestPushTestNotConfigured(t *testing.T) {
	t.Setenv("FCM_ENABLED", "false")
	t.Setenv("FCM_SERVICE_ACCOUNT_FILE", "")
	status, body := runPushTest(t, &pushRouteStore{})
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %#v", status, body)
	}
	if body["detail"] != "Push notifications are disabled (set FCM_ENABLED=true)." {
		t.Errorf("detail = %v", body["detail"])
	}
}

func TestPushTestNoTokens(t *testing.T) {
	srv, _, key := newPushTestServer(t, http.StatusOK, http.StatusOK, `{}`)
	defer srv.Close()
	withPushGlobals(t, srv, []string{})
	t.Setenv("FCM_ENABLED", "true")
	t.Setenv("FCM_SERVICE_ACCOUNT_FILE", writeServiceAccount(t, key, ""))

	status, body := runPushTest(t, &pushRouteStore{})
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %#v", status, body)
	}
	if body["detail"] != "No browser is registered for push notifications yet" {
		t.Errorf("detail = %v", body["detail"])
	}
}

func TestPushTestFCMRejected(t *testing.T) {
	srv, _, key := newPushTestServer(t, http.StatusOK, http.StatusInternalServerError, `{"error":"boom"}`)
	defer srv.Close()
	withPushGlobals(t, srv, []string{"tok-1"})
	t.Setenv("FCM_ENABLED", "true")
	t.Setenv("FCM_SERVICE_ACCOUNT_FILE", writeServiceAccount(t, key, ""))

	status, body := runPushTest(t, &pushRouteStore{})
	if status != http.StatusBadGateway {
		t.Fatalf("status = %d, body = %#v", status, body)
	}
	if body["detail"] != "Firebase rejected the test notification" {
		t.Errorf("detail = %v", body["detail"])
	}
}

func TestPushTestTokenEndpointFailure(t *testing.T) {
	srv, _, key := newPushTestServer(t, http.StatusInternalServerError, http.StatusOK, `{}`)
	defer srv.Close()
	withPushGlobals(t, srv, []string{"tok-1"})
	t.Setenv("FCM_ENABLED", "true")
	t.Setenv("FCM_SERVICE_ACCOUNT_FILE", writeServiceAccount(t, key, ""))

	status, body := runPushTest(t, &pushRouteStore{})
	if status != http.StatusBadGateway || body["detail"] != "Firebase rejected the test notification" {
		t.Fatalf("status/body = %d/%#v", status, body)
	}
}

func TestPushTestUnregisteredTokenRemoved(t *testing.T) {
	srv, _, key := newPushTestServer(t, http.StatusOK, http.StatusNotFound, `{"error":{"status":"UNREGISTERED"}}`)
	defer srv.Close()
	withPushGlobals(t, srv, []string{"stale-token"})
	t.Setenv("FCM_ENABLED", "true")
	t.Setenv("FCM_SERVICE_ACCOUNT_FILE", writeServiceAccount(t, key, ""))

	st := &pushRouteStore{}
	status, _ := runPushTest(t, st)
	if status != http.StatusBadGateway {
		t.Fatalf("status = %d", status)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.unregistered) != 1 || st.unregistered[0] != "stale-token" {
		t.Errorf("unregistered = %#v", st.unregistered)
	}
}

func TestPushTestBadServiceAccount(t *testing.T) {
	srv, _, _ := newPushTestServer(t, http.StatusOK, http.StatusOK, `{}`)
	defer srv.Close()
	withPushGlobals(t, srv, []string{"tok-1"})
	path := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatalf("write bad account: %v", err)
	}
	t.Setenv("FCM_ENABLED", "true")
	t.Setenv("FCM_SERVICE_ACCOUNT_FILE", path)

	status, body := runPushTest(t, &pushRouteStore{})
	if status != http.StatusBadGateway {
		t.Fatalf("status = %d, body = %#v", status, body)
	}
}

func TestPushTestInvalidArgumentPrunesOnlyRegistrationToken(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantPruned bool
	}{
		{
			name:       "generic invalid argument keeps token",
			body:       `{"error":{"status":"INVALID_ARGUMENT","message":"Invalid JSON payload received"}}`,
			wantPruned: false,
		},
		{
			name:       "invalid registration token prunes",
			body:       `{"error":{"status":"INVALID_ARGUMENT","message":"The registration token is not a valid FCM registration token"}}`,
			wantPruned: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, key := newPushTestServer(t, http.StatusOK, http.StatusBadRequest, tc.body)
			defer srv.Close()
			withPushGlobals(t, srv, []string{"tok-1"})
			t.Setenv("FCM_ENABLED", "true")
			t.Setenv("FCM_SERVICE_ACCOUNT_FILE", writeServiceAccount(t, key, ""))

			st := &pushRouteStore{}
			status, _ := runPushTest(t, st)
			if status != http.StatusBadGateway {
				t.Fatalf("status = %d", status)
			}
			st.mu.Lock()
			defer st.mu.Unlock()
			if tc.wantPruned {
				if len(st.unregistered) != 1 || st.unregistered[0] != "tok-1" {
					t.Errorf("unregistered = %#v, want [tok-1]", st.unregistered)
				}
			} else if len(st.unregistered) != 0 {
				t.Errorf("unregistered = %#v, want none", st.unregistered)
			}
		})
	}
}

func (*pushRouteStore) RecordAudit(context.Context, store.AuditEntry) (int64, error) {
	return 0, nil
}

func (*pushRouteStore) ListAudit(context.Context, store.AuditQuery) (store.AuditPage, error) {
	return store.AuditPage{}, nil
}
