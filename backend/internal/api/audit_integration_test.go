package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/api"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

// TestAuditPersistsToSQLite exercises the real schema, the middleware and the
// query endpoint against a temporary ListSync database.
func TestAuditPersistsToSQLite(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "audit.db"), "")
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	handler, err := api.New(st, api.Options{APIToken: "secret-token"})
	if err != nil {
		t.Fatalf("api.New() error = %v", err)
	}

	// An unauthenticated mutation is recorded as denied.
	denied := httptest.NewRequest(http.MethodPost, "/api/lists", strings.NewReader(`{"list_type":"imdb","list_id":"ls0"}`))
	denied.RemoteAddr = "203.0.113.30:2222"
	deniedRecorder := httptest.NewRecorder()
	handler.ServeHTTP(deniedRecorder, denied)
	if deniedRecorder.Code != http.StatusUnauthorized {
		t.Fatalf("denied status = %d body = %s", deniedRecorder.Code, deniedRecorder.Body.String())
	}

	// An authenticated mutation uses the explicit rich event.
	request := httptest.NewRequest(http.MethodPost, "/api/lists", strings.NewReader(`{"list_type":"imdb","list_id":"ls42"}`))
	request.RemoteAddr = "203.0.113.31:3333"
	request.Header.Set("Authorization", "Bearer secret-token")
	request.Header.Set("User-Agent", "IntegrationAgent/1.0")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("create status = %d body = %s", recorder.Code, recorder.Body.String())
	}

	// The query API requires auth.
	query := httptest.NewRequest(http.MethodGet, "/api/audit", nil)
	query.RemoteAddr = "203.0.113.31:3333"
	queryRecorder := httptest.NewRecorder()
	handler.ServeHTTP(queryRecorder, query)
	if queryRecorder.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous query status = %d", queryRecorder.Code)
	}

	// Filter the real rows through the API.
	query = httptest.NewRequest(http.MethodGet, "/api/audit?action=list.create&entity_type=list&entity_id=imdb%3Als42", nil)
	query.RemoteAddr = "10.0.0.8:4444"
	query.Header.Set("Authorization", "Bearer secret-token")
	queryRecorder = httptest.NewRecorder()
	handler.ServeHTTP(queryRecorder, query)
	if queryRecorder.Code != http.StatusOK {
		t.Fatalf("query status = %d body = %s", queryRecorder.Code, queryRecorder.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(queryRecorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode query: %v", err)
	}
	if body["total"] != float64(1) {
		t.Fatalf("query body = %#v", body)
	}
	entries := body["entries"].([]any)
	entry := entries[0].(map[string]any)
	if entry["action"] != "list.create" || entry["actor_type"] != "api_token" ||
		entry["auth_method"] != "api_token" || entry["ip"] != "203.0.113.31" ||
		entry["entity_type"] != "list" || entry["entity_id"] != "imdb:ls42" ||
		entry["outcome"] != "success" || entry["http_status"] != float64(200) {
		t.Fatalf("entry = %#v", entry)
	}
	metadata := entry["metadata"].(map[string]any)
	if metadata["list_type"] != "imdb" || metadata["list_id"] != "ls42" {
		t.Fatalf("metadata = %#v", metadata)
	}
	serialized, _ := json.Marshal(entry)
	if strings.Contains(string(serialized), "secret-token") {
		t.Fatalf("token leaked into persisted audit row: %s", serialized)
	}

	// The denied request is persisted too, with actor anonymous and outcome denied.
	deniedPage, err := st.ListAudit(context.Background(), store.AuditQuery{Status: "denied"})
	if err != nil {
		t.Fatalf("ListAudit denied error = %v", err)
	}
	if deniedPage.Total != 1 || deniedPage.Entries[0].Action != "http.post.api.lists" ||
		deniedPage.Entries[0].HTTPStatus != http.StatusUnauthorized ||
		deniedPage.Entries[0].IP != "203.0.113.30" {
		t.Fatalf("denied rows = %#v", deniedPage.Entries)
	}
}
