package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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
	endErr      error
	ended       string
	endStatus   *string
	interval    float64
	intervalErr error
}

func (s *syncTestStore) CurrentSync(_ context.Context, clearStale bool) (*store.CurrentSync, error) {
	s.clearStale = clearStale
	return s.current, s.currentErr
}

func (s *syncTestStore) EndSync(_ context.Context, sessionID string, status *string) error {
	s.ended = sessionID
	s.endStatus = status
	return s.endErr
}

func (s *syncTestStore) SyncInterval(context.Context) (float64, error) {
	return s.interval, s.intervalErr
}

type syncFixture struct {
	dataDir   string
	now       time.Time
	processes []listsyncProcess
	info      map[int]processDetails
	infoErr   map[int]error
	signal    func(int, syscall.Signal) error
	exists    func(int) bool
	sleep     func(time.Duration)
	signals   []sentSignal
	pidAlive  bool
}

type sentSignal struct {
	pid int
	sig syscall.Signal
}

func newSyncFixture(t *testing.T) *syncFixture {
	t.Helper()
	f := &syncFixture{
		dataDir:  t.TempDir(),
		now:      time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		info:     map[int]processDetails{},
		infoErr:  map[int]error{},
		pidAlive: true,
	}
	f.signal = func(pid int, sig syscall.Signal) error {
		f.signals = append(f.signals, sentSignal{pid, sig})
		return nil
	}
	f.exists = func(int) bool { return true }
	f.sleep = func(time.Duration) {}
	oldDir, oldNow := syncControlDataDir, syncControlNow
	oldList, oldInfo := syncControlListProcesses, syncControlProcessInfo
	oldSig, oldExists, oldSleep := syncControlSignal, syncControlProcessExists, syncControlSleep
	syncControlDataDir = func() string { return f.dataDir }
	syncControlNow = func() time.Time { return f.now }
	syncControlListProcesses = func() []listsyncProcess { return f.processes }
	syncControlProcessInfo = func(pid int) (processDetails, error) {
		if err, ok := f.infoErr[pid]; ok {
			return processDetails{}, err
		}
		return f.info[pid], nil
	}
	syncControlSignal = func(pid int, sig syscall.Signal) error { return f.signal(pid, sig) }
	syncControlProcessExists = func(pid int) bool { return f.exists(pid) }
	syncControlSleep = func(d time.Duration) { f.sleep(d) }
	t.Cleanup(func() {
		syncControlDataDir, syncControlNow = oldDir, oldNow
		syncControlListProcesses, syncControlProcessInfo = oldList, oldInfo
		syncControlSignal, syncControlProcessExists, syncControlSleep = oldSig, oldExists, oldSleep
		for _, key := range []string{"SINGLE_LIST_SYNC", "SINGLE_LIST_TYPE", "SINGLE_LIST_ID"} {
			_ = os.Unsetenv(key)
		}
	})
	return f
}

func syncRequest(t *testing.T, handler http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func readJSONFile(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return data
}

func TestSyncTriggerNoProcesses(t *testing.T) {
	newSyncFixture(t)
	handler := seerrHandler(t, &syncTestStore{}, nil)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/trigger", "{}")
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["detail"] != "No ListSync process found. Please ensure ListSync is running in automated mode." {
		t.Fatalf("detail = %#v", body["detail"])
	}
}

func TestSyncTriggerSingleWritesFiles(t *testing.T) {
	f := newSyncFixture(t)
	f.processes = []listsyncProcess{{PID: 4242, Cmdline: []string{"python", "-m", "list_sync"}, Status: "sleeping"}}
	// A stale pause must be cleared by a manual trigger.
	writeCancelRequests(f.dataDir, cancelRequests{"pause_until": "2026-01-01T00:00:00"})

	handler := seerrHandler(t, &syncTestStore{}, nil)
	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/trigger",
		`{"list_type":"imdb","list_id":"ls123"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}

	body := seerrDecode(t, recorder)
	if body["success"] != true || body["sync_type"] != "single" ||
		body["message"] != "Manual single sync triggered successfully for 1 process(es)" ||
		body["method"] != "file_based" ||
		body["note"] != "Sync should start immediately if ListSync is running in automated mode" ||
		body["timestamp"] != "2026-01-02T03:04:05" {
		t.Fatalf("body = %#v", body)
	}
	target, _ := body["target_list"].(map[string]any)
	if target["list_type"] != "imdb" || target["list_id"] != "ls123" {
		t.Fatalf("target_list = %#v", body["target_list"])
	}
	signals, _ := body["signals_sent"].([]any)
	if len(signals) != 1 {
		t.Fatalf("signals_sent = %#v", body["signals_sent"])
	}
	sent := signals[0].(map[string]any)
	if sent["pid"] != float64(4242) || sent["status"] != "signal_sent" {
		t.Fatalf("signal = %#v", sent)
	}
	if cmds, _ := sent["cmdline"].([]any); len(cmds) != 3 || cmds[0] != "python" {
		t.Fatalf("cmdline = %#v", sent["cmdline"])
	}
	if value, ok := body["errors"]; !ok || value != nil {
		t.Fatalf("errors = %#v, want explicit null", body["errors"])
	}
	if len(f.signals) != 1 || f.signals[0] != (sentSignal{4242, syscall.SIGUSR1}) {
		t.Fatalf("signals = %#v", f.signals)
	}

	entries, err := os.ReadDir(filepath.Join(f.dataDir, "sync_requests"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("sync_requests entries = %#v, err %v", entries, err)
	}
	name := entries[0].Name()
	if !strings.HasPrefix(name, "single_sync_20260102_030405_") || !strings.HasSuffix(name, ".json") {
		t.Fatalf("request file name = %q", name)
	}
	requestData := readJSONFile(t, filepath.Join(f.dataDir, "sync_requests", name))
	if requestData["list_type"] != "imdb" || requestData["list_id"] != "ls123" ||
		requestData["timestamp"] != "2026-01-02T03:04:05" || requestData["requested_by"] != "web_ui" {
		t.Fatalf("request data = %#v", requestData)
	}
	legacy := readJSONFile(t, filepath.Join(f.dataDir, "single_list_sync_request.json"))
	if legacy["list_id"] != "ls123" {
		t.Fatalf("legacy = %#v", legacy)
	}
	if _, ok := readCancelRequests(f.dataDir)["pause_until"]; ok {
		t.Fatalf("pause_until was not cleared")
	}
	if os.Getenv("SINGLE_LIST_SYNC") != "true" || os.Getenv("SINGLE_LIST_ID") != "ls123" {
		t.Fatalf("single-list environment fallbacks not set")
	}
}

func TestSyncTriggerFullRemovesLegacy(t *testing.T) {
	f := newSyncFixture(t)
	f.processes = []listsyncProcess{{PID: 11, Cmdline: []string{"python", "list_sync"}, Status: "sleeping"}}
	if err := writeJSONFile(filepath.Join(f.dataDir, "single_list_sync_request.json"), map[string]any{"list_id": "old"}); err != nil {
		t.Fatalf("seed legacy: %v", err)
	}

	handler := seerrHandler(t, &syncTestStore{}, nil)
	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/trigger", "")
	body := seerrDecode(t, recorder)
	if body["sync_type"] != "all" || body["method"] != "signal_only" || body["target_list"] != nil {
		t.Fatalf("body = %#v", body)
	}
	if _, err := os.Stat(filepath.Join(f.dataDir, "single_list_sync_request.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy request file still exists (err %v)", err)
	}
	if len(f.signals) != 1 || f.signals[0].sig != syscall.SIGUSR1 {
		t.Fatalf("signals = %#v", f.signals)
	}
}

func TestSyncTriggerNestedSingle(t *testing.T) {
	f := newSyncFixture(t)
	f.processes = []listsyncProcess{{PID: 7, Cmdline: []string{"python", "list_sync"}}}
	handler := seerrHandler(t, &syncTestStore{}, nil)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/trigger",
		`{"type":"single","list":{"list_type":"trakt","list_id":"trending"}}`)
	body := seerrDecode(t, recorder)
	if body["sync_type"] != "single" || body["method"] != "file_based" {
		t.Fatalf("body = %#v", body)
	}
	target := body["target_list"].(map[string]any)
	if target["list_type"] != "trakt" {
		t.Fatalf("target = %#v", target)
	}
	if _, err := os.Stat(filepath.Join(f.dataDir, "sync_requests")); err != nil {
		t.Fatalf("request dir missing: %v", err)
	}
}

func TestSyncTriggerPartialSignalFailure(t *testing.T) {
	f := newSyncFixture(t)
	f.processes = []listsyncProcess{
		{PID: 1, Cmdline: []string{"python", "list_sync"}},
		{PID: 2, Cmdline: []string{"python", "list_sync"}},
	}
	f.signal = func(pid int, sig syscall.Signal) error {
		f.signals = append(f.signals, sentSignal{pid, sig})
		if pid == 2 {
			return syscall.ESRCH
		}
		return nil
	}

	handler := seerrHandler(t, &syncTestStore{}, nil)
	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/trigger", "{}")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	signals, _ := body["signals_sent"].([]any)
	errs, _ := body["errors"].([]any)
	if len(signals) != 1 || len(errs) != 1 {
		t.Fatalf("signals/errors = %#v / %#v", body["signals_sent"], body["errors"])
	}
	entry := errs[0].(map[string]any)
	if entry["pid"] != float64(2) || entry["error"] != "Process not found (may have exited)" {
		t.Fatalf("error entry = %#v", entry)
	}
}

func TestSyncTriggerAllSignalsFail(t *testing.T) {
	f := newSyncFixture(t)
	f.processes = []listsyncProcess{{PID: 3, Cmdline: []string{"python", "list_sync"}}}
	f.signal = func(int, syscall.Signal) error { return syscall.ESRCH }

	handler := seerrHandler(t, &syncTestStore{}, nil)
	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/trigger", "{}")
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	detail, _ := body["detail"].(string)
	if !strings.HasPrefix(detail, "Failed to send signals to any ListSync process:") {
		t.Fatalf("detail = %#v", body["detail"])
	}
}

func TestSyncSingleDelegatesToTrigger(t *testing.T) {
	f := newSyncFixture(t)
	f.processes = []listsyncProcess{{PID: 5, Cmdline: []string{"python", "list_sync"}}}
	handler := seerrHandler(t, &syncTestStore{}, nil)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/single",
		`{"list_type":"imdb","list_id":"ls9"}`)
	body := seerrDecode(t, recorder)
	if recorder.Code != http.StatusOK || body["sync_type"] != "single" {
		t.Fatalf("code = %d, body = %#v", recorder.Code, body)
	}
}

func TestSyncStatus(t *testing.T) {
	f := newSyncFixture(t)
	f.processes = []listsyncProcess{
		{PID: 10, Cmdline: []string{"python", "list_sync"}, Status: "sleeping", Created: "2026-01-02T00:00:00"},
		{PID: 20, Cmdline: []string{"python", "listsync"}, Status: "running"},
	}
	f.info[10] = processDetails{Status: "sleeping", MemoryPercent: 1.5, CPUPercent: 0.25}
	f.infoErr[20] = errors.New("process gone")

	handler := seerrHandler(t, &syncTestStore{}, nil)
	recorder := syncRequest(t, handler, http.MethodGet, "/api/sync/status", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["processes_found"] != float64(2) || body["can_trigger_sync"] != true ||
		body["sync_method"] != "signal" || body["timestamp"] != "2026-01-02T03:04:05" {
		t.Fatalf("body = %#v", body)
	}
	processes := body["processes"].([]any)
	first := processes[0].(map[string]any)
	if first["pid"] != float64(10) || first["status"] != "sleeping" ||
		first["memory_percent"] != 1.5 || first["cpu_percent"] != 0.25 ||
		first["can_signal"] != true || first["created"] != "2026-01-02T00:00:00" {
		t.Fatalf("first = %#v", first)
	}
	if cmds := first["cmdline"].([]any); len(cmds) != 2 {
		t.Fatalf("cmdline = %#v", first["cmdline"])
	}
	second := processes[1].(map[string]any)
	if second["status"] != "unknown" || second["can_signal"] != false || second["error"] != "process gone" {
		t.Fatalf("second = %#v", second)
	}
	if _, ok := second["memory_percent"]; ok {
		t.Fatalf("errored process should omit memory_percent: %#v", second)
	}
}

func TestSyncStatusEmpty(t *testing.T) {
	newSyncFixture(t)
	handler := seerrHandler(t, &syncTestStore{}, nil)
	body := seerrDecode(t, syncRequest(t, handler, http.MethodGet, "/api/sync/status", ""))
	processes, ok := body["processes"].([]any)
	if !ok || len(processes) != 0 {
		t.Fatalf("processes = %#v, want empty array", body["processes"])
	}
	if body["can_trigger_sync"] != false || body["sync_method"] != "none" {
		t.Fatalf("body = %#v", body)
	}
}

func TestListsyncCmdlineFilter(t *testing.T) {
	cases := []struct {
		cmdline []string
		want    bool
	}{
		{[]string{"python", "-m", "list_sync"}, true},
		{[]string{"/usr/bin/python3", "listsync.py"}, true},
		{[]string{"python", "api_server.py", "list_sync"}, false},
		{[]string{"node", "list_sync"}, false},
		{[]string{"python", "other.py"}, false},
	}
	for _, tc := range cases {
		if got := isListsyncCmdline(tc.cmdline); got != tc.want {
			t.Fatalf("isListsyncCmdline(%v) = %v, want %v", tc.cmdline, got, tc.want)
		}
	}
}

func TestSyncStatusLive(t *testing.T) {
	newSyncFixture(t)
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
			handler := seerrHandler(t, tc.store, nil)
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
	newSyncFixture(t)
	handler := seerrHandler(t, &syncTestStore{}, nil)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/job-9/cancel", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["success"] != false || body["message"] != "No sync is currently running" ||
		body["job_id"] != "job-9" || body["timestamp"] != "2026-01-02T03:04:05" {
		t.Fatalf("body = %#v", body)
	}
}

func runningSyncStore() *syncTestStore {
	pid := int64(100)
	start := "2026-01-02 02:04:05"
	return &syncTestStore{
		current: &store.CurrentSync{
			SessionID: "session-1", SyncType: "full", InProgress: true, StartTime: &start, PID: &pid,
		},
		interval: 2,
	}
}

func TestSyncCancelSIGTERM(t *testing.T) {
	f := newSyncFixture(t)
	f.pidAlive = true
	f.exists = func(int) bool { return f.pidAlive }
	f.sleep = func(time.Duration) { f.pidAlive = false }
	st := runningSyncStore()
	handler := seerrHandler(t, st, nil)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/job-1/cancel", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := seerrDecode(t, recorder)
	if body["success"] != true || body["terminated"] != true ||
		body["message"] != "Sync cancelled" || body["termination_method"] != "SIGTERM" ||
		body["target_pid"] != float64(100) || body["session_id"] != "session-1" ||
		body["job_id"] != "job-1" || body["pause_until"] != "2026-01-02T05:04:05" {
		t.Fatalf("body = %#v", body)
	}
	if len(f.signals) == 0 || f.signals[0].sig != syscall.SIGTERM {
		t.Fatalf("signals = %#v", f.signals)
	}
	if st.ended != "session-1" || st.endStatus == nil || *st.endStatus != "cancelled" {
		t.Fatalf("EndSync = %q/%#v", st.ended, st.endStatus)
	}
	data := readCancelRequests(f.dataDir)
	if _, ok := data["session-1"]; ok {
		t.Fatalf("cancel flag was not cleared: %#v", data)
	}
	if data["pause_until"] != "2026-01-02T05:04:05" {
		t.Fatalf("pause_until = %#v", data["pause_until"])
	}
}

func TestSyncCancelEscalatesToSIGKILL(t *testing.T) {
	f := newSyncFixture(t)
	f.exists = func(int) bool { return f.pidAlive }
	f.signal = func(pid int, sig syscall.Signal) error {
		f.signals = append(f.signals, sentSignal{pid, sig})
		if sig == syscall.SIGKILL {
			f.pidAlive = false
		}
		return nil
	}
	st := runningSyncStore()
	handler := seerrHandler(t, st, nil)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/job-2/cancel", "")
	body := seerrDecode(t, recorder)
	if body["terminated"] != true || body["termination_method"] != "SIGKILL" {
		t.Fatalf("body = %#v", body)
	}
	if len(f.signals) != 2 || f.signals[0].sig != syscall.SIGTERM || f.signals[1].sig != syscall.SIGKILL {
		t.Fatalf("signals = %#v", f.signals)
	}
}

func TestSyncCancelEndSyncError(t *testing.T) {
	f := newSyncFixture(t)
	f.sleep = func(time.Duration) { f.pidAlive = false }
	f.exists = func(int) bool { return f.pidAlive }
	st := runningSyncStore()
	st.endErr = errors.New("db down")
	handler := seerrHandler(t, st, nil)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/job-3/cancel", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["success"] != true || body["terminated"] != true || body["pause_until"] != nil {
		t.Fatalf("body = %#v", body)
	}
	// Python skips clearing the flag when end_sync_in_db raises.
	if _, ok := readCancelRequests(f.dataDir)["session-1"]; !ok {
		t.Fatalf("cancel flag should remain after EndSync failure")
	}
}

func TestSyncCancelStoreError(t *testing.T) {
	newSyncFixture(t)
	handler := seerrHandler(t, &syncTestStore{currentErr: errors.New("db down")}, nil)

	recorder := syncRequest(t, handler, http.MethodPost, "/api/sync/job-4/cancel", "")
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", recorder.Code)
	}
	if body := seerrDecode(t, recorder); body["detail"] != "Failed to cancel sync: db down" {
		t.Fatalf("detail = %#v", body["detail"])
	}
}

func TestSyncCancelFallsBackToDiscoveredPID(t *testing.T) {
	f := newSyncFixture(t)
	st := runningSyncStore()
	st.current.PID = nil
	f.processes = []listsyncProcess{{PID: 321, Cmdline: []string{"python", "list_sync"}}}
	f.exists = func(pid int) bool { return pid == 321 }
	f.sleep = func(time.Duration) { f.pidAlive = false }
	f.exists = func(pid int) bool { return pid == 321 && f.pidAlive }
	handler := seerrHandler(t, st, nil)

	body := seerrDecode(t, syncRequest(t, handler, http.MethodPost, "/api/sync/job-5/cancel", ""))
	if body["target_pid"] != float64(321) {
		t.Fatalf("target_pid = %#v", body["target_pid"])
	}
	if len(f.signals) == 0 || f.signals[0].pid != 321 {
		t.Fatalf("signals = %#v", f.signals)
	}
}
