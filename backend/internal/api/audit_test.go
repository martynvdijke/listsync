package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/api"
	"github.com/martynvdijke/listsync/backend/internal/secret"
	"github.com/martynvdijke/listsync/backend/internal/settings"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

func auditEntryJSON(t *testing.T, entry store.AuditEntry) string {
	t.Helper()
	encoded, err := json.Marshal(entry)
	if err != nil {
		t.Fatalf("marshal audit entry: %v", err)
	}
	return string(encoded)
}

func auditMetadata(t *testing.T, entry store.AuditEntry) map[string]any {
	t.Helper()
	decoded := map[string]any{}
	if err := json.Unmarshal([]byte(entry.Metadata), &decoded); err != nil {
		t.Fatalf("decode metadata %q: %v", entry.Metadata, err)
	}
	return decoded
}

func TestAuditFallbackRecordsFailureWithoutBodyOrSecret(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{})

	request := httptest.NewRequest(http.MethodPost, "/api/lists",
		strings.NewReader(`{"list_type":"imdb","secret_body_field":"BODY_SECRET_VALUE"}`))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = "203.0.113.9:4321"
	request.Header.Set("User-Agent", "AuditTest/1.0")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.auditEntries) != 1 {
		t.Fatalf("audit entries = %#v, want 1 fallback row", fake.auditEntries)
	}
	entry := fake.auditEntries[0]
	if entry.Action != "http.post.api.lists" || entry.Outcome != "failure" || entry.HTTPStatus != http.StatusUnprocessableEntity {
		t.Fatalf("entry = %#v", entry)
	}
	if entry.ActorType != "anonymous" || entry.AuthMethod != "none" || entry.IP != "203.0.113.9" {
		t.Fatalf("actor/ip = %#v", entry)
	}
	if entry.UserAgent != "AuditTest/1.0" {
		t.Fatalf("user agent = %q", entry.UserAgent)
	}
	serialized := auditEntryJSON(t, entry)
	if strings.Contains(serialized, "BODY_SECRET_VALUE") || strings.Contains(serialized, "secret_body_field") {
		t.Fatalf("request body leaked into audit: %s", serialized)
	}
	metadata := auditMetadata(t, entry)
	if metadata["route"] != "POST /api/lists" || metadata["fallback"] != true {
		t.Fatalf("metadata = %#v", metadata)
	}
}

func TestAuditFallbackRecordsAuthDenial(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, forwardOptions())

	recorder := authRequest(t, handler, http.MethodPost, "/api/lists",
		`{"list_type":"imdb","list_id":"ls1"}`, "192.0.2.10:5555", map[string]string{
			"remote-email": "spoofed@example.test",
		})
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.auditEntries) != 1 {
		t.Fatalf("audit entries = %#v", fake.auditEntries)
	}
	entry := fake.auditEntries[0]
	if entry.Outcome != "denied" || entry.HTTPStatus != http.StatusUnauthorized || entry.Action != "http.post.api.lists" {
		t.Fatalf("entry = %#v", entry)
	}
	if entry.ActorUsername != "" || entry.ActorType != "anonymous" {
		t.Fatalf("untrusted identity must not be snapshotted: %#v", entry)
	}
	if entry.IP != "192.0.2.10" {
		t.Fatalf("ip = %q", entry.IP)
	}
}

func TestAuditFallbackRecordsRouteTemplate(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{})

	recorder := postJSON(t, handler, http.MethodPost, "/api/setup/test/trakt", `{}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.auditEntries) != 1 {
		t.Fatalf("audit entries = %#v", fake.auditEntries)
	}
	entry := fake.auditEntries[0]
	if entry.Action != "http.post.api.setup.test.trakt" || entry.Outcome != "success" || entry.HTTPStatus != http.StatusOK {
		t.Fatalf("entry = %#v", entry)
	}
}

func TestAuditExplicitListCreateHasActorIPEntityAndNoDoubleRow(t *testing.T) {
	fake := &fakeStore{seerrUsers: []store.SeerrUser{{ID: "1", DisplayName: "Martijn"}}}
	handler := newHandler(t, fake, forwardOptions())

	recorder := authRequest(t, handler, http.MethodPost, "/api/lists",
		`{"list_type":"imdb","list_id":"ls1","user_id":"1"}`, "10.1.2.3:5555", map[string]string{
			"remote-email":    "Alice@Example.Test",
			"remote-name":     "Alice",
			"X-Forwarded-For": "198.51.100.7, 10.0.0.2",
			"User-Agent":      "AliceBrowser/2.0",
		})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.auditEntries) != 1 {
		t.Fatalf("audit entries = %#v, want exactly one explicit row", fake.auditEntries)
	}
	entry := fake.auditEntries[0]
	if entry.Action != "list.create" || entry.Outcome != "success" || entry.HTTPStatus != http.StatusOK {
		t.Fatalf("entry = %#v", entry)
	}
	if entry.ActorType != "user" || entry.ActorID != "alice@example.test" ||
		entry.ActorUsername != "alice@example.test" || entry.ActorName != "Alice" ||
		entry.AuthMethod != "forward" {
		t.Fatalf("actor = %#v", entry)
	}
	if entry.IP != "198.51.100.7" {
		t.Fatalf("trusted proxy XFF not used: ip = %q", entry.IP)
	}
	if entry.UserAgent != "AliceBrowser/2.0" {
		t.Fatalf("user agent = %q", entry.UserAgent)
	}
	if entry.EntityType != "list" || entry.EntityID != "imdb:ls1" {
		t.Fatalf("entity = %s/%s", entry.EntityType, entry.EntityID)
	}
	metadata := auditMetadata(t, entry)
	if metadata["list_type"] != "imdb" || metadata["list_id"] != "ls1" || metadata["user_id"] != "1" {
		t.Fatalf("metadata = %#v", metadata)
	}
	if _, hasFallback := metadata["fallback"]; hasFallback {
		t.Fatalf("explicit event marked as fallback: %#v", metadata)
	}
	if !strings.Contains(entry.Summary, "Alice") || !strings.Contains(entry.Summary, "ls1") {
		t.Fatalf("summary = %q", entry.Summary)
	}
}

func TestAuditIgnoresForwardedForFromUntrustedPeer(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{})

	request := httptest.NewRequest(http.MethodPatch, "/api/lists/imdb/ls1/user", strings.NewReader(`{"user_id":"2"}`))
	request.RemoteAddr = "203.0.113.9:9999"
	request.Header.Set("X-Forwarded-For", "1.2.3.4")
	request.Header.Set("X-Real-IP", "5.6.7.8")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if len(fake.auditEntries) != 1 {
		t.Fatalf("audit entries = %#v", fake.auditEntries)
	}
	if got := fake.auditEntries[0].IP; got != "203.0.113.9" {
		t.Fatalf("ip = %q, spoofed headers must be ignored", got)
	}
}

func TestAuditTokenAuthNeverPersistsToken(t *testing.T) {
	fake := &fakeStore{seerrUsers: []store.SeerrUser{{ID: "1", DisplayName: "Martijn"}}}
	handler := newHandler(t, fake, api.Options{APIToken: "super-secret-api-token"})

	request := httptest.NewRequest(http.MethodPost, "/api/lists", strings.NewReader(`{"list_type":"imdb","list_id":"ls1"}`))
	request.Header.Set("Authorization", "Bearer super-secret-api-token")
	request.RemoteAddr = "203.0.113.20:1111"
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.auditEntries) != 1 {
		t.Fatalf("audit entries = %#v", fake.auditEntries)
	}
	entry := fake.auditEntries[0]
	if entry.ActorType != "api_token" || entry.AuthMethod != "api_token" || entry.ActorUsername != "api-token" {
		t.Fatalf("actor = %#v", entry)
	}
	if strings.Contains(auditEntryJSON(t, entry), "super-secret-api-token") {
		t.Fatalf("token leaked into audit: %#v", entry)
	}
}

func TestAuditSettingsUpdateRedactsSecrets(t *testing.T) {
	fake := &fakeStore{}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 7)
	}
	cipher, err := secret.NewCipher(key)
	if err != nil {
		t.Fatalf("NewCipher() error = %v", err)
	}
	handler := newHandler(t, fake, api.Options{Settings: settings.NewReader(nil, cipher, nil)})

	recorder := postJSON(t, handler, http.MethodPost, "/api/settings/config", `{
		"overseerr_api_key": "ULTRA_SECRET_KEY_VALUE",
		"tmdb_key": "TMDB_SECRET_KEY",
		"sync_interval": 12,
		"auto_sync": true
	}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.auditEntries) != 1 {
		t.Fatalf("audit entries = %#v", fake.auditEntries)
	}
	entry := fake.auditEntries[0]
	if entry.Action != "settings.update" || entry.EntityType != "settings" || entry.EntityID != "config" {
		t.Fatalf("entry = %#v", entry)
	}
	serialized := auditEntryJSON(t, entry)
	for _, secretValue := range []string{"ULTRA_SECRET_KEY_VALUE", "TMDB_SECRET_KEY"} {
		if strings.Contains(serialized, secretValue) {
			t.Fatalf("secret %q leaked into audit: %s", secretValue, serialized)
		}
	}
	metadata := auditMetadata(t, entry)
	keys, _ := metadata["keys"].([]any)
	if len(keys) != 4 {
		t.Fatalf("keys metadata = %#v", metadata["keys"])
	}
	sensitive, _ := metadata["sensitive_keys"].([]any)
	if len(sensitive) != 2 {
		t.Fatalf("sensitive_keys = %#v", metadata["sensitive_keys"])
	}
}

func TestAuditPushRegisterNeverPersistsToken(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{})

	recorder := postJSON(t, handler, http.MethodPost, "/api/notifications/push/register",
		`{"token":"FCM_TOKEN_SECRET_XYZ"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.auditEntries) != 1 {
		t.Fatalf("audit entries = %#v", fake.auditEntries)
	}
	entry := fake.auditEntries[0]
	if entry.Action != "push.register" || entry.EntityType != "push_device" {
		t.Fatalf("entry = %#v", entry)
	}
	if strings.Contains(auditEntryJSON(t, entry), "FCM_TOKEN_SECRET_XYZ") {
		t.Fatalf("push token leaked into audit: %#v", entry)
	}
}

func TestAuditSyncIntervalUpdateEvent(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{})

	recorder := postJSON(t, handler, http.MethodPut, "/api/sync-interval", `{"interval_hours":6}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.auditEntries) != 1 {
		t.Fatalf("audit entries = %#v", fake.auditEntries)
	}
	entry := fake.auditEntries[0]
	if entry.Action != "sync.interval.update" || entry.EntityType != "settings" || entry.EntityID != "sync_interval" {
		t.Fatalf("entry = %#v", entry)
	}
	metadata := auditMetadata(t, entry)
	if metadata["interval_hours"] != float64(6) {
		t.Fatalf("metadata = %#v", metadata)
	}
}

func TestAuditLogoutEvent(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{})

	recorder := postJSON(t, handler, http.MethodPost, "/auth/logout", ``)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.auditEntries) != 1 {
		t.Fatalf("audit entries = %#v", fake.auditEntries)
	}
	entry := fake.auditEntries[0]
	if entry.Action != "auth.logout" || entry.Outcome != "success" {
		t.Fatalf("entry = %#v", entry)
	}
}

func TestAuditOIDCLoginAndCallbackEvents(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{
		OIDC: provider.config(strings.Repeat("k", 32), []string{"allowed@example.test"}),
	})

	state, transaction, _ := oidcLogin(t, handler, provider, "/dashboard")
	callbackRecorder := oidcCallback(t, handler, state, transaction)
	if callbackRecorder.Code != http.StatusFound || callbackRecorder.Header().Get("Location") != "/dashboard" {
		t.Fatalf("callback = %d %q", callbackRecorder.Code, callbackRecorder.Header().Get("Location"))
	}

	actions := map[string]store.AuditEntry{}
	for _, entry := range fake.auditEntries {
		actions[entry.Action] = entry
	}
	start, ok := actions["auth.oidc.login.start"]
	if !ok {
		t.Fatalf("missing login start event: %#v", fake.auditEntries)
	}
	if start.IP != "192.0.2.10" || start.AuthMethod != "oidc" {
		t.Fatalf("login start = %#v", start)
	}
	success, ok := actions["auth.oidc.callback.success"]
	if !ok {
		t.Fatalf("missing callback success event: %#v", fake.auditEntries)
	}
	if success.ActorUsername != "allowed@example.test" || success.ActorName != "Allowed User" ||
		success.AuthMethod != "oidc" || success.Outcome != "success" || success.EntityType != "user" {
		t.Fatalf("callback success = %#v", success)
	}
	if success.IP != "192.0.2.10" {
		t.Fatalf("callback ip = %q", success.IP)
	}
	for _, entry := range fake.auditEntries {
		serialized := auditEntryJSON(t, entry)
		for _, forbidden := range []string{"access-token", "code=", "state=", "transaction"} {
			if strings.Contains(serialized, forbidden) {
				t.Fatalf("OIDC secret %q leaked into audit: %s", forbidden, serialized)
			}
		}
		if strings.HasPrefix(entry.Action, "http.get.auth.oidc") {
			t.Fatalf("explicit OIDC event was double-logged by fallback: %#v", entry)
		}
	}

	// Failure path: wrong state still emits a failure event and no fallback.
	fake.auditEntries = nil
	state2, transaction2, _ := oidcLogin(t, handler, provider, "/")
	_ = state2
	failureRecorder := oidcCallback(t, handler, "wrong-state", transaction2)
	if failureRecorder.Code != http.StatusFound {
		t.Fatalf("failure callback status = %d", failureRecorder.Code)
	}
	var failure *store.AuditEntry
	for i := range fake.auditEntries {
		if fake.auditEntries[i].Action == "auth.login.failure" {
			failure = &fake.auditEntries[i]
		}
		if strings.HasPrefix(fake.auditEntries[i].Action, "http.get.auth.oidc") {
			t.Fatalf("failure was double-logged by fallback: %#v", fake.auditEntries[i])
		}
	}
	if failure == nil || failure.Outcome != "failure" || failure.AuthMethod != "oidc" {
		t.Fatalf("failure events = %#v", fake.auditEntries)
	}
	if auditMetadata(t, *failure)["reason"] != "invalid_state" {
		t.Fatalf("failure metadata = %#v", failure)
	}
}

func TestAuditQueryAPIAuthAndFilters(t *testing.T) {
	fake := &fakeStore{}
	fake.auditEntries = []store.AuditEntry{
		{ID: 1, CreatedAt: "2026-01-01T10:00:00Z", ActorUsername: "alice@example.test", Action: "list.create",
			EntityType: "list", EntityID: "imdb:l1", IP: "198.51.100.1", Metadata: `{"list_type":"imdb"}`, Outcome: "success", Status: "success"},
		{ID: 2, CreatedAt: "2026-01-02T10:00:00Z", ActorUsername: "bob@example.test", Action: "list.delete",
			EntityType: "list", EntityID: "imdb:l2", IP: "198.51.100.2", Metadata: `{"list_type":"imdb"}`, Outcome: "success", Status: "success"},
	}
	handler := newHandler(t, fake, forwardOptions())

	anonymous := authRequest(t, handler, http.MethodGet, "/api/audit", "", "192.0.2.10:5555", nil)
	if anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d body = %s", anonymous.Code, anonymous.Body.String())
	}

	response := authRequest(t, handler, http.MethodGet,
		"/api/audit?actor=alice&action=list.create&entity_type=list&entity_id=imdb%3Al1&ip=198.51.100.1&status=success&from=2026-01-01&to=2026-01-31&limit=10&offset=0",
		"", "10.0.0.5:5555", map[string]string{"remote-email": "viewer@example.test"})
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", response.Code, response.Body.String())
	}
	if len(fake.auditQueries) != 1 {
		t.Fatalf("audit queries = %#v", fake.auditQueries)
	}
	q := fake.auditQueries[0]
	if q.Actor != "alice" || q.Action != "list.create" || q.EntityType != "list" ||
		q.EntityID != "imdb:l1" || q.IP != "198.51.100.1" || q.Status != "success" ||
		q.From != "2026-01-01" || q.To != "2026-01-31" || q.Limit != 10 || q.Offset != 0 {
		t.Fatalf("query = %#v", q)
	}
	body := decode(t, response)
	if body["total"] != float64(2) || body["limit"] != float64(10) || body["offset"] != float64(0) {
		t.Fatalf("body = %#v", body)
	}
	entries, ok := body["entries"].([]any)
	if !ok || len(entries) != 2 {
		t.Fatalf("entries = %#v", body["entries"])
	}
	first := entries[0].(map[string]any)
	if first["action"] != "list.delete" || first["actor_username"] != "bob@example.test" {
		t.Fatalf("newest first entry = %#v", first)
	}
	metadata, ok := first["metadata"].(map[string]any)
	if !ok || metadata["list_type"] != "imdb" {
		t.Fatalf("metadata = %#v", first["metadata"])
	}

	invalid := authRequest(t, handler, http.MethodGet, "/api/audit?limit=1000", "",
		"10.0.0.5:5555", map[string]string{"remote-email": "viewer@example.test"})
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid limit status = %d body = %s", invalid.Code, invalid.Body.String())
	}
}
