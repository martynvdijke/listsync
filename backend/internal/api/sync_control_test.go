package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/store"
)

// syncTestStore implements the sync-control/interval methods the handlers use.
type syncTestStore struct {
	Store

	current     *store.CurrentSync
	currentErr  error
	clearStale  bool
	interval    float64
	intervalErr error
}

func (s *syncTestStore) CurrentSync(_ context.Context, clearStale bool) (*store.CurrentSync, error) {
	s.clearStale = clearStale
	return s.current, s.currentErr
}

func (s *syncTestStore) SyncInterval(context.Context) (float64, error) {
	return s.interval, s.intervalErr
}

// fakeSyncController records calls and returns configured errors. It never
// touches a process or a signal.
type fakeSyncController struct {
	running   bool
	sessionID string
	syncType  string

	triggerErr error
	singleErr  error
	cancelErr  error

	triggers int
	singles  [][2]string
	cancels  []string
}

func (f *fakeSyncController) Trigger(context.Context) error {
	f.triggers++
	return f.triggerErr
}

func (f *fakeSyncController) TriggerSingle(_ context.Context, listType, listID string) error {
	f.singles = append(f.singles, [2]string{listType, listID})
	return f.singleErr
}

func (f *fakeSyncController) Cancel(_ context.Context, jobID string) error {
	f.cancels = append(f.cancels, jobID)
	return f.cancelErr
}

func (f *fakeSyncController) Running() (bool, string, string) {
	return f.running, f.sessionID, f.syncType
}

func stringPtr(value string) *string { return &value }

func pinSyncClock(t *testing.T) time.Time {
	t.Helper()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	previous := syncControlNow
	syncControlNow = func() time.Time { return now }
	t.Cleanup(func() { syncControlNow = previous })
	return now
}

func syncHandler(t *testing.T, st Store, ctrl SyncController) http.Handler {
	t.Helper()
	handler, err := New(st, Options{Sync: ctrl})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return handler
}

func syncRequest(t *testing.T, handler http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestSyncTriggerNoController(t *testing.T) {
	pinSyncClock(t)
	handler := syncHandler(t, &syncTestStore{}, nil)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/trigger", "{}")
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["detail"] != "No ListSync process found. Please ensure ListSync is running in automated mode." {
		t.Fatalf("detail = %#v", body["detail"])
	}
}

func TestSyncTriggerInProcess(t *testing.T) {
	pinSyncClock(t)
	ctrl := &fakeSyncController{}
	handler := syncHandler(t, &syncTestStore{}, ctrl)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/trigger", "{}")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := seerrDecode(t, recorder)
	if body["success"] != true || body["sync_type"] != "all" ||
		body["message"] != "Manual all sync triggered successfully" ||
		body["method"] != "in-process" || body["note"] != "Sync runs in this process" ||
		body["target_list"] != nil || body["timestamp"] != "2026-01-02T03:04:05" {
		t.Fatalf("body = %#v", body)
	}
	signals, ok := body["signals_sent"].([]any)
	if !ok || len(signals) != 0 {
		t.Fatalf("signals_sent = %#v, want an empty array", body["signals_sent"])
	}
	if value, present := body["errors"]; !present || value != nil {
		t.Fatalf("errors = %#v (present %v), want explicit null", value, present)
	}
	if ctrl.triggers != 1 || len(ctrl.singles) != 0 {
		t.Fatalf("triggers=%d singles=%v", ctrl.triggers, ctrl.singles)
	}
}

func TestSyncTriggerSingleInProcess(t *testing.T) {
	pinSyncClock(t)
	ctrl := &fakeSyncController{}
	handler := syncHandler(t, &syncTestStore{}, ctrl)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/trigger",
		`{"list_type":"imdb","list_id":"ls123"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := seerrDecode(t, recorder)
	if body["success"] != true || body["sync_type"] != "single" ||
		body["method"] != "in-process" ||
		body["message"] != "Manual single sync triggered successfully" {
		t.Fatalf("body = %#v", body)
	}
	target, _ := body["target_list"].(map[string]any)
	if target["list_type"] != "imdb" || target["list_id"] != "ls123" {
		t.Fatalf("target_list = %#v", body["target_list"])
	}
	if len(ctrl.singles) != 1 || ctrl.singles[0] != [2]string{"imdb", "ls123"} || ctrl.triggers != 0 {
		t.Fatalf("singles=%v triggers=%d", ctrl.singles, ctrl.triggers)
	}
	if signals, _ := body["signals_sent"].([]any); len(signals) != 0 {
		t.Fatalf("signals_sent = %#v", body["signals_sent"])
	}
}

func TestSyncTriggerNestedSingle(t *testing.T) {
	pinSyncClock(t)
	ctrl := &fakeSyncController{}
	handler := syncHandler(t, &syncTestStore{}, ctrl)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/trigger",
		`{"type":"single","list":{"list_type":"trakt","list_id":"trending"}}`)
	body := seerrDecode(t, recorder)
	if body["sync_type"] != "single" {
		t.Fatalf("body = %#v", body)
	}
	if len(ctrl.singles) != 1 || ctrl.singles[0] != [2]string{"trakt", "trending"} {
		t.Fatalf("singles = %#v", ctrl.singles)
	}
}

func TestSyncTriggerRefusedWhileRunning(t *testing.T) {
	pinSyncClock(t)
	ctrl := &fakeSyncController{triggerErr: errors.New("a sync is already running")}
	handler := syncHandler(t, &syncTestStore{}, ctrl)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/trigger", "{}")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 refusal", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["success"] != false || body["message"] != "a sync is already running" ||
		body["method"] != "in-process" {
		t.Fatalf("body = %#v", body)
	}
	if signals, _ := body["signals_sent"].([]any); len(signals) != 0 {
		t.Fatalf("signals_sent = %#v", body["signals_sent"])
	}
}

func TestSyncSingleDelegatesToTrigger(t *testing.T) {
	pinSyncClock(t)
	ctrl := &fakeSyncController{}
	handler := syncHandler(t, &syncTestStore{}, ctrl)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/single",
		`{"list_type":"imdb","list_id":"ls9"}`)
	body := seerrDecode(t, recorder)
	if recorder.Code != http.StatusOK || body["sync_type"] != "single" {
		t.Fatalf("code = %d, body = %#v", recorder.Code, body)
	}
	if len(ctrl.singles) != 1 || ctrl.singles[0] != [2]string{"imdb", "ls9"} {
		t.Fatalf("singles = %#v", ctrl.singles)
	}
}

func TestSyncStatusNoController(t *testing.T) {
	pinSyncClock(t)
	handler := syncHandler(t, &syncTestStore{}, nil)

	recorder := syncRequest(t, handler, http.MethodGet, "/api/sync/status", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["processes_found"] != float64(0) || body["can_trigger_sync"] != false ||
		body["sync_method"] != "none" || body["timestamp"] != "2026-01-02T03:04:05" {
		t.Fatalf("body = %#v", body)
	}
	processes, ok := body["processes"].([]any)
	if !ok || len(processes) != 0 {
		t.Fatalf("processes = %#v, want empty array", body["processes"])
	}
}

func TestSyncStatusInProcessEngine(t *testing.T) {
	pinSyncClock(t)
	t.Run("idle", func(t *testing.T) {
		ctrl := &fakeSyncController{running: false}
		handler := syncHandler(t, &syncTestStore{}, ctrl)
		body := seerrDecode(t, syncRequest(t, handler, http.MethodGet, "/api/sync/status", ""))

		if body["processes_found"] != float64(1) || body["can_trigger_sync"] != true ||
			body["sync_method"] != "in-process" {
			t.Fatalf("body = %#v", body)
		}
		processes := body["processes"].([]any)
		if len(processes) != 1 {
			t.Fatalf("processes = %#v", body["processes"])
		}
		entry := processes[0].(map[string]any)
		if entry["pid"] != float64(os.Getpid()) || entry["status"] != "idle" ||
			entry["can_signal"] != false {
			t.Fatalf("entry = %#v", entry)
		}
		cmdline, ok := entry["cmdline"].([]any)
		if !ok || len(cmdline) == 0 || cmdline[0] != os.Args[0] {
			t.Fatalf("cmdline = %#v, want honest os.Args", entry["cmdline"])
		}
	})

	t.Run("running", func(t *testing.T) {
		ctrl := &fakeSyncController{running: true, sessionID: "s1", syncType: "full"}
		handler := syncHandler(t, &syncTestStore{}, ctrl)
		body := seerrDecode(t, syncRequest(t, handler, http.MethodGet, "/api/sync/status", ""))

		if body["can_trigger_sync"] != false || body["sync_method"] != "in-process" {
			t.Fatalf("body = %#v", body)
		}
		entry := body["processes"].([]any)[0].(map[string]any)
		if entry["status"] != "running" || entry["can_signal"] != false {
			t.Fatalf("entry = %#v", entry)
		}
	})
}

func TestSyncStatusLive(t *testing.T) {
	pinSyncClock(t)
	start := "2026-01-02 02:04:05"
	pid := int64(77)
	cases := []struct {
		name   string
		store  *syncTestStore
		checks map[string]any
	}{
		{
			name:  "idle",
			store: &syncTestStore{},
			checks: map[string]any{
				"is_running": false, "status": "idle", "sync_type": nil, "session_id": nil,
				"start_time": nil, "duration_seconds": nil, "list_type": nil, "list_id": nil, "pid": nil,
				"timestamp": "2026-01-02T03:04:05",
			},
		},
		{
			name: "running",
			store: &syncTestStore{current: &store.CurrentSync{
				SessionID: "s1", SyncType: "full", InProgress: true, StartTime: &start, PID: &pid,
			}},
			checks: map[string]any{
				"is_running": true, "status": "running_full", "sync_type": "full",
				"session_id": "s1", "start_time": start, "duration_seconds": float64(3600),
				"list_type": nil, "list_id": nil, "pid": float64(77),
			},
		},
		{
			name: "running without type",
			store: &syncTestStore{current: &store.CurrentSync{
				SessionID: "s2", InProgress: true, StartTime: &start,
			}},
			checks: map[string]any{"is_running": true, "status": "running", "sync_type": ""},
		},
		{
			name: "unparsable start",
			store: &syncTestStore{current: &store.CurrentSync{
				SessionID: "s3", SyncType: "single", InProgress: true, StartTime: stringPtr("nonsense"),
			}},
			checks: map[string]any{"duration_seconds": nil, "status": "running_single"},
		},
		{
			name:  "error",
			store: &syncTestStore{currentErr: errors.New("db down")},
			checks: map[string]any{
				"is_running": false, "status": "error", "error": "db down",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := syncHandler(t, tc.store, nil)
			recorder := syncRequest(t, handler, http.MethodGet, "/api/sync/status/live", "")
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", recorder.Code)
			}
			body := seerrDecode(t, recorder)
			for key, want := range tc.checks {
				if got, ok := body[key]; !ok || got != want {
					t.Fatalf("%s = %#v (present %v), want %#v; body %#v", key, got, ok, want, body)
				}
			}
			if !tc.store.clearStale {
				t.Fatalf("CurrentSync was not asked to clear stale rows")
			}
		})
	}
}

func TestSyncCancelNotRunning(t *testing.T) {
	pinSyncClock(t)

	for _, tc := range []struct {
		name string
		ctrl SyncController
	}{
		{name: "no controller", ctrl: nil},
		{name: "idle controller", ctrl: &fakeSyncController{running: false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := syncHandler(t, &syncTestStore{}, tc.ctrl)
			recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/job-9/cancel", "")
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d", recorder.Code)
			}
			body := seerrDecode(t, recorder)
			if body["success"] != false || body["message"] != "No sync is currently running" ||
				body["job_id"] != "job-9" || body["timestamp"] != "2026-01-02T03:04:05" {
				t.Fatalf("body = %#v", body)
			}
		})
	}
}

func TestSyncCancelRunning(t *testing.T) {
	pinSyncClock(t)
	ctrl := &fakeSyncController{running: true, sessionID: "session-1", syncType: "full"}
	handler := syncHandler(t, &syncTestStore{interval: 2}, ctrl)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/job-1/cancel", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := seerrDecode(t, recorder)
	if body["success"] != true || body["terminated"] != true ||
		body["message"] != "Sync cancelled" || body["termination_method"] != "in-process" ||
		body["target_pid"] != nil || body["session_id"] != "session-1" ||
		body["job_id"] != "job-1" || body["pause_until"] != "2026-01-02T05:04:05" {
		t.Fatalf("body = %#v", body)
	}
	if len(ctrl.cancels) != 1 || ctrl.cancels[0] != "job-1" {
		t.Fatalf("cancels = %#v", ctrl.cancels)
	}
}

func TestSyncCancelControllerError(t *testing.T) {
	pinSyncClock(t)
	ctrl := &fakeSyncController{running: true, sessionID: "s", cancelErr: errors.New("cannot cancel")}
	handler := syncHandler(t, &syncTestStore{interval: 1}, ctrl)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/job-2/cancel", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["success"] != false || body["message"] != "cannot cancel" {
		t.Fatalf("body = %#v", body)
	}
}

func TestSyncCancelMinimumPause(t *testing.T) {
	pinSyncClock(t)
	ctrl := &fakeSyncController{running: true, sessionID: "s"}
	// A zero/negative interval floors the pause at one hour.
	handler := syncHandler(t, &syncTestStore{interval: 0}, ctrl)

	body := seerrDecode(t, syncRequest(t, handler, http.MethodPost, "/api/sync/job-3/cancel", ""))
	if body["pause_until"] != "2026-01-02T04:04:05" {
		t.Fatalf("pause_until = %#v", body["pause_until"])
	}
}

func TestSyncControlResponsesAreJSON(t *testing.T) {
	pinSyncClock(t)
	handler := syncHandler(t, &syncTestStore{}, &fakeSyncController{})

	for _, target := range []string{"/api/sync/trigger", "/api/sync/status"} {
		method := http.MethodPost
		if strings.HasSuffix(target, "/status") {
			method = http.MethodGet
		}
		recorder := syncRequest(t, handler, method, target, "{}")
		if got := recorder.Header().Get("Content-Type"); got != "application/json" {
			t.Fatalf("%s content type = %q", target, got)
		}
		var body map[string]any
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s decode: %v", target, err)
		}
	}
}

func (*syncTestStore) RecordAudit(context.Context, store.AuditEntry) (int64, error) {
	return 0, nil
}

func (*syncTestStore) ListAudit(context.Context, store.AuditQuery) (store.AuditPage, error) {
	return store.AuditPage{}, nil
}
