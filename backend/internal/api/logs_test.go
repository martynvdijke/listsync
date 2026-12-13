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

const sampleLog = `2026-01-01 10:00:00,123 - INFO - Starting sync session
2026-01-01 10:00:01,456 - DEBUG - Fetching list trakt 42
2026-01-01 10:00:02,789 - ERROR - API request failed http
2026-01-01 10:00:03,000 - WARNING - Not found item
this line does not match
`

func writeLogFile(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "list_sync.log"), []byte(content), 0o644); err != nil {
		t.Fatalf("write log file: %v", err)
	}
	t.Setenv("LISTS_SYNC_DATA_DIR", dir)
	return dir
}

func requestJSON(t *testing.T, handler http.Handler, method, path string) (int, map[string]any) {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(method, path, nil))
	body := map[string]any{}
	if recorder.Body.Len() > 0 {
		body = decode(t, recorder)
	}
	return recorder.Code, body
}

func TestLogsEntriesHappyPath(t *testing.T) {
	writeLogFile(t, sampleLog)
	handler := newHandler(t, &fakeStore{}, api.Options{})

	status, body := requestJSON(t, handler, http.MethodGet, "/api/logs/entries")
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %#v", status, body)
	}
	assertKeys(t, body, "entries", "total_count", "has_more", "last_position", "pagination", "filters")
	if body["total_count"].(float64) != 4 || body["last_position"].(float64) != 5 {
		t.Errorf("counts = %v/%v", body["total_count"], body["last_position"])
	}
	if body["has_more"] != false {
		t.Errorf("has_more = %v", body["has_more"])
	}
	entries := body["entries"].([]any)
	if len(entries) != 4 {
		t.Fatalf("entries = %d", len(entries))
	}
	first := entries[0].(map[string]any)
	assertKeys(t, first, "id", "timestamp", "level", "category", "message", "raw_line", "media_info")
	if first["level"] != "WARNING" || first["category"] != "items" || first["timestamp"] != "2026-01-01T10:00:03" {
		t.Errorf("first = %#v", first)
	}
	if entries[1].(map[string]any)["category"] != "items" {
		t.Errorf("error category = %v", entries[1])
	}
	if entries[2].(map[string]any)["category"] != "fetching" {
		t.Errorf("debug category = %v", entries[2])
	}
	if entries[3].(map[string]any)["category"] != "sync" {
		t.Errorf("info category = %v", entries[3])
	}
	filters := body["filters"].(map[string]any)
	if filters["level"] != nil || filters["categories"] != nil || filters["search"] != nil || filters["sort_order"] != "desc" {
		t.Errorf("filters = %#v", filters)
	}
	assertKeys(t, body["pagination"].(map[string]any), "page", "limit", "total_items", "total_pages", "has_next", "has_prev")
}

func TestLogsEntriesFiltersAndPaging(t *testing.T) {
	writeLogFile(t, sampleLog)
	handler := newHandler(t, &fakeStore{}, api.Options{})

	_, body := requestJSON(t, handler, http.MethodGet, "/api/logs/entries?level=ERROR")
	if body["total_count"].(float64) != 1 {
		t.Errorf("level total = %v", body["total_count"])
	}
	if body["filters"].(map[string]any)["level"] != "ERROR" {
		t.Errorf("level echo = %#v", body["filters"])
	}

	_, body = requestJSON(t, handler, http.MethodGet, "/api/logs/entries?category=items&category=webhook&search=failed")
	if body["total_count"].(float64) != 1 {
		t.Errorf("category/search total = %v", body["total_count"])
	}
	categories := body["filters"].(map[string]any)["categories"].([]any)
	if len(categories) != 2 || categories[0] != "items" || categories[1] != "webhook" {
		t.Errorf("categories echo = %#v", categories)
	}

	_, body = requestJSON(t, handler, http.MethodGet, "/api/logs/entries?page=2&limit=2&sort_order=asc")
	if body["total_count"].(float64) != 4 || body["has_more"] != false {
		t.Errorf("paged body = %#v", body)
	}
	pagination := body["pagination"].(map[string]any)
	if pagination["page"].(float64) != 2 || pagination["limit"].(float64) != 2 || pagination["total_pages"].(float64) != 2 {
		t.Errorf("pagination = %#v", pagination)
	}
	entries := body["entries"].([]any)
	if len(entries) != 2 || entries[0].(map[string]any)["level"] != "ERROR" {
		t.Errorf("asc page 2 = %#v", entries)
	}
}

func TestLogsEntriesMissingFile(t *testing.T) {
	t.Setenv("LISTS_SYNC_DATA_DIR", t.TempDir())
	handler := newHandler(t, &fakeStore{}, api.Options{})

	status, body := requestJSON(t, handler, http.MethodGet, "/api/logs/entries")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if entries, ok := body["entries"].([]any); !ok || len(entries) != 0 {
		t.Errorf("entries = %#v", body["entries"])
	}
	if body["total_count"].(float64) != 0 || body["last_position"].(float64) != 0 || body["has_more"] != false {
		t.Errorf("body = %#v", body)
	}
}

func TestLogsLiveHappyPathAndPaging(t *testing.T) {
	writeLogFile(t, "one\ntwo\nthree\n")
	handler := newHandler(t, &fakeStore{}, api.Options{})

	status, body := requestJSON(t, handler, http.MethodGet, "/api/logs/live")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	assertKeys(t, body, "success", "lines", "total_lines", "file_size", "file_path", "page", "limit", "total_pages", "has_next", "has_prev", "sort_order")
	lines := body["lines"].([]any)
	if len(lines) != 3 || lines[0] != "three" || lines[2] != "one" {
		t.Errorf("desc lines = %#v", lines)
	}
	if body["total_lines"].(float64) != 3 || body["total_pages"].(float64) != 1 || body["sort_order"] != "desc" {
		t.Errorf("body = %#v", body)
	}

	_, body = requestJSON(t, handler, http.MethodGet, "/api/logs/live?page=2&limit=2&sort_order=asc")
	lines = body["lines"].([]any)
	if len(lines) != 1 || lines[0] != "three" {
		t.Errorf("asc page 2 = %#v", lines)
	}
	if body["has_prev"] != true || body["has_next"] != false {
		t.Errorf("flags = %#v", body)
	}
}

func TestLogsLiveMissingAndEmpty(t *testing.T) {
	t.Setenv("LISTS_SYNC_DATA_DIR", t.TempDir())
	handler := newHandler(t, &fakeStore{}, api.Options{})

	status, body := requestJSON(t, handler, http.MethodGet, "/api/logs/live")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if body["success"] != false || body["error"] != "No log file found" || body["total_lines"].(float64) != 0 {
		t.Errorf("missing body = %#v", body)
	}
	assertKeys(t, body, "success", "error", "lines", "total_lines", "page", "limit", "total_pages", "has_next", "has_prev")

	writeLogFile(t, "")
	_, body = requestJSON(t, handler, http.MethodGet, "/api/logs/live")
	if body["success"] != false || body["error"] != "No log file found" {
		t.Errorf("empty body = %#v", body)
	}
}

func TestLogsBackendHappyPathAndMissing(t *testing.T) {
	writeLogFile(t, "alpha\nbeta\n")
	handler := newHandler(t, &fakeStore{}, api.Options{})

	_, body := requestJSON(t, handler, http.MethodGet, "/api/logs/backend?sort_order=asc")
	if body["success"] != true {
		t.Fatalf("body = %#v", body)
	}
	lines := body["lines"].([]any)
	if len(lines) != 2 || lines[0] != "alpha" || lines[1] != "beta" {
		t.Errorf("lines = %#v", lines)
	}
	if !strings.HasSuffix(body["file_path"].(string), "list_sync.log") {
		t.Errorf("file_path = %v", body["file_path"])
	}

	t.Setenv("LISTS_SYNC_DATA_DIR", t.TempDir())
	handler = newHandler(t, &fakeStore{}, api.Options{})
	_, body = requestJSON(t, handler, http.MethodGet, "/api/logs/backend")
	if body["success"] != false || body["error"] != "Backend log file not found" {
		t.Errorf("missing = %#v", body)
	}
}

func TestLogsBackendEmptyFileStillSucceeds(t *testing.T) {
	writeLogFile(t, "")
	handler := newHandler(t, &fakeStore{}, api.Options{})

	_, body := requestJSON(t, handler, http.MethodGet, "/api/logs/backend")
	if body["success"] != true {
		t.Fatalf("body = %#v", body)
	}
	if body["total_lines"].(float64) != 1 {
		t.Errorf("total_lines = %v, want 1 (Python split of an empty string)", body["total_lines"])
	}
	lines := body["lines"].([]any)
	if len(lines) != 1 || lines[0] != "" {
		t.Errorf("lines = %#v", lines)
	}
}

func TestSyncHistoryRawLogs(t *testing.T) {
	writeLogFile(t, `2026-01-01 10:00:00,000 - INFO - before session
2026-01-01 10:05:00,000 - INFO - inside session
2026-01-01 10:10:00,000 - INFO - after session
`)
	start := "2026-01-01T10:01:00"
	end := "2026-01-01T10:06:00"
	st := &fakeStore{session: store.SyncSession{StartTimestamp: &start, EndTimestamp: &end}}
	handler := newHandler(t, st, api.Options{})

	status, body := requestJSON(t, handler, http.MethodGet, "/api/sync-history/session-1/raw-logs")
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %#v", status, body)
	}
	assertKeys(t, body, "session_id", "lines", "line_count", "start_timestamp", "end_timestamp")
	if body["session_id"] != "session-1" || body["line_count"].(float64) != 1 {
		t.Errorf("body = %#v", body)
	}
	lines := body["lines"].([]any)
	if len(lines) != 1 || !strings.Contains(lines[0].(string), "inside session") {
		t.Errorf("lines = %#v", lines)
	}
	if body["start_timestamp"] != start || body["end_timestamp"] != end {
		t.Errorf("timestamps = %#v", body)
	}
	if st.lastSessionID != "session-1" {
		t.Errorf("session id passed = %q", st.lastSessionID)
	}
}

func TestSyncHistoryRawLogsNotFound(t *testing.T) {
	st := &fakeStore{sessionErr: store.ErrNotFound}
	handler := newHandler(t, st, api.Options{})

	status, body := requestJSON(t, handler, http.MethodGet, "/api/sync-history/missing/raw-logs")
	if status != http.StatusNotFound || body["detail"] != "Session not found" {
		t.Fatalf("status/body = %d/%#v", status, body)
	}
}

func TestLogsBackendUsesOptionsDataDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "list_sync.log"), []byte("from options\n"), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}
	t.Setenv("LISTS_SYNC_DATA_DIR", t.TempDir())
	handler := newHandler(t, &fakeStore{}, api.Options{DataDir: dir})

	_, body := requestJSON(t, handler, http.MethodGet, "/api/logs/backend?sort_order=asc")
	if body["success"] != true {
		t.Fatalf("body = %#v", body)
	}
	lines := body["lines"].([]any)
	if len(lines) != 1 || lines[0] != "from options" {
		t.Errorf("lines = %#v", lines)
	}
}

func TestLogFileExistsReflectsRealFile(t *testing.T) {
	endpoints := []string{"/api/processed", "/api/successful", "/api/failures"}

	t.Run("missing file is false", func(t *testing.T) {
		t.Setenv("LISTS_SYNC_DATA_DIR", t.TempDir())
		handler := newHandler(t, &fakeStore{}, api.Options{})
		for _, path := range endpoints {
			_, body := requestJSON(t, handler, http.MethodGet, path)
			if body["log_file_exists"] != false {
				t.Errorf("%s log_file_exists = %#v, want false", path, body["log_file_exists"])
			}
		}
	})

	t.Run("present file is true", func(t *testing.T) {
		writeLogFile(t, sampleLog)
		handler := newHandler(t, &fakeStore{}, api.Options{})
		for _, path := range endpoints {
			_, body := requestJSON(t, handler, http.MethodGet, path)
			if body["log_file_exists"] != true {
				t.Errorf("%s log_file_exists = %#v, want true", path, body["log_file_exists"])
			}
		}
	})
}
