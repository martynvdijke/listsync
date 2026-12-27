// Sync-control API: manual trigger, status and cancel.
//
// Syncs run in this process (internal/sync's Scheduler). The API therefore
// talks to a SyncController instead of discovering worker processes or sending
// UNIX signals: there is no Python worker to signal, and scanning the process
// table for "python ... listsync" would match the container's supervisor and
// signal PID 1.
//
// Data directory: the resolveSyncControlDataDir precedence (LISTS_SYNC_DATA_DIR,
// then the directory of LISTS_SYNC_DB) is shared with the log/image helpers.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SyncController is the narrow sync surface the API holds. internal/sync's
// Scheduler implements it; nil is valid and means the engine is not running.
type SyncController interface {
	Trigger(ctx context.Context) error                                // request an immediate full sync
	TriggerSingle(ctx context.Context, listType, listID string) error // request one list
	Cancel(ctx context.Context, jobID string) error                   // cancel the in-flight run, if any
	Running() (bool, string, string)                                  // running, sessionID, syncType
}

// syncControlNow is a variable so handler tests can pin the clock.
var syncControlNow = time.Now

// resolveSyncControlDataDir applies the documented precedence.
func resolveSyncControlDataDir() string {
	if dir := os.Getenv("LISTS_SYNC_DATA_DIR"); dir != "" {
		return dir
	}
	db := os.Getenv("LISTS_SYNC_DB")
	if db == "" {
		db = filepath.Join("data", "list_sync.db")
	}
	return filepath.Dir(db)
}

// handleSyncTrigger ports POST /api/sync/trigger and POST /api/sync/single. It
// asks the in-process controller for a run; it never signals a process and
// never writes sync_history.
func (s *server) handleSyncTrigger(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.internalError(w, r, "read sync trigger body", err)
		return
	}
	var request map[string]any
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &request); err != nil {
			writeError(w, http.StatusBadRequest, "Request body must be a JSON object")
			return
		}
	}

	syncType := "all"
	var targetList map[string]any

	if request != nil {
		listType := request["list_type"]
		listID := request["list_id"]
		if pythonTruthy(listType) && pythonTruthy(listID) {
			targetList = map[string]any{"list_type": listType, "list_id": listID}
			syncType = "single"
		} else {
			syncType = "all"
			if raw, ok := request["type"]; ok {
				if text, isString := raw.(string); isString && text != "" {
					syncType = text
				}
			}
			if raw, ok := request["list"].(map[string]any); ok {
				targetList = raw
			}
		}
	}
	if targetList != nil && syncType != "single" {
		syncType = "single"
	}

	if s.syncController == nil {
		writeError(w, http.StatusNotFound,
			"No ListSync process found. Please ensure ListSync is running in automated mode.")
		return
	}

	var triggerErr error
	if syncType == "single" {
		listType, _ := targetList["list_type"].(string)
		listID, _ := targetList["list_id"].(string)
		if listType != "" && listID != "" {
			triggerErr = s.syncController.TriggerSingle(r.Context(), listType, listID)
		} else {
			// A single request without a usable list falls back to a full sync,
			// exactly as the previous handler treated an incomplete target.
			syncType = "all"
			targetList = nil
			triggerErr = s.syncController.Trigger(r.Context())
		}
	} else {
		triggerErr = s.syncController.Trigger(r.Context())
	}

	var target any
	if syncType == "single" {
		target = targetList
	}

	success := triggerErr == nil
	message := fmt.Sprintf("Manual %s sync triggered successfully", syncType)
	if triggerErr != nil {
		message = triggerErr.Error()
	}

	action := "sync.trigger"
	if syncType == "single" {
		action = "sync.single"
	}
	outcome := "success"
	if triggerErr != nil {
		outcome = "failure"
	}
	entityID := ""
	metadata := map[string]any{
		"sync_type": syncType,
		"success":   success,
	}
	if syncType == "single" && targetList != nil {
		lt, _ := targetList["list_type"].(string)
		li, _ := targetList["list_id"].(string)
		entityID = lt + ":" + li
		metadata["list_type"] = lt
		metadata["list_id"] = li
	}
	if triggerErr != nil {
		metadata["error"] = triggerErr.Error()
	}
	s.recordAudit(r, auditEvent{
		Action:     action,
		EntityType: "sync",
		EntityID:   entityID,
		Summary:    fmt.Sprintf("%s triggered %s sync%s", s.actorLabel(r), syncType, map[bool]string{true: " (failed)", false: ""}[triggerErr != nil]),
		Metadata:   metadata,
		HTTPStatus: http.StatusOK,
		Outcome:    outcome,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"success":      success,
		"sync_type":    syncType,
		"target_list":  target,
		"message":      message,
		"signals_sent": []any{},
		"errors":       nil,
		"note":         "Sync runs in this process",
		"method":       "in-process",
		"timestamp":    seerrTimestamp(syncControlNow()),
	})
}

// handleSyncSingle ports POST /api/sync/single: same payload, same behaviour.
func (s *server) handleSyncSingle(w http.ResponseWriter, r *http.Request) {
	s.handleSyncTrigger(w, r)
}

// handleSyncStatus ports GET /api/sync/status. It reports the in-process engine
// (zero or one entry) instead of discovered worker processes.
func (s *server) handleSyncStatus(w http.ResponseWriter, r *http.Request) {
	running := false
	processes := make([]any, 0, 1)
	if s.syncController != nil {
		running, _, _ = s.syncController.Running()
		status := "idle"
		if running {
			status = "running"
		}
		processes = append(processes, map[string]any{
			"pid":        os.Getpid(),
			"status":     status,
			"cmdline":    append([]string(nil), os.Args...),
			"can_signal": false,
		})
	}

	syncMethod := "none"
	canTrigger := false
	if s.syncController != nil {
		syncMethod = "in-process"
		canTrigger = !running
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"processes_found":  len(processes),
		"processes":        processes,
		"can_trigger_sync": canTrigger,
		"sync_method":      syncMethod,
		"timestamp":        seerrTimestamp(syncControlNow()),
	})
}

// handleSyncStatusLive ports GET /api/sync/status/live. It always answers 200.
func (s *server) handleSyncStatusLive(w http.ResponseWriter, r *http.Request) {
	now := syncControlNow()
	current, err := s.store.CurrentSync(r.Context(), true)
	if err != nil {
		s.logger.Error("load live sync status", "path", r.URL.Path, "error", err)
		writeJSON(w, http.StatusOK, map[string]any{
			"is_running": false,
			"status":     "error",
			"error":      err.Error(),
			"timestamp":  seerrTimestamp(now),
		})
		return
	}

	if current == nil || !current.InProgress {
		writeJSON(w, http.StatusOK, map[string]any{
			"is_running":       false,
			"status":           "idle",
			"sync_type":        nil,
			"session_id":       nil,
			"start_time":       nil,
			"duration_seconds": nil,
			"list_type":        nil,
			"list_id":          nil,
			"pid":              nil,
			"timestamp":        seerrTimestamp(now),
		})
		return
	}

	syncType := current.SyncType
	status := "running"
	if syncType != "" {
		status = "running_" + syncType
	}
	var duration any
	if current.StartTime != nil {
		if started, ok := parseSyncDBTime(*current.StartTime); ok {
			duration = int64(now.UTC().Sub(started).Seconds())
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"is_running":       true,
		"status":           status,
		"sync_type":        current.SyncType,
		"session_id":       current.SessionID,
		"start_time":       current.StartTime,
		"duration_seconds": duration,
		"list_type":        current.ListType,
		"list_id":          current.ListID,
		"pid":              current.PID,
		"timestamp":        seerrTimestamp(now),
	})
}

// handleSyncCancel ports POST /api/sync/{job_id}/cancel. It cancels the run's
// context through the controller; the session code records the "cancelled"
// status, so the API never writes sync_history itself.
func (s *server) handleSyncCancel(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("job_id")
	now := syncControlNow()

	running := false
	sessionID := ""
	if s.syncController != nil {
		running, sessionID, _ = s.syncController.Running()
	}
	if !running {
		s.recordAudit(r, auditEvent{
			Action:     "sync.cancel",
			EntityType: "sync",
			EntityID:   jobID,
			Summary:    fmt.Sprintf("%s attempted to cancel sync %s but no sync was running", s.actorLabel(r), jobID),
			Metadata:   map[string]any{"job_id": jobID, "success": false, "reason": "no_sync_running"},
			HTTPStatus: http.StatusOK,
			Outcome:    "failure",
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"success":   false,
			"message":   "No sync is currently running",
			"job_id":    jobID,
			"timestamp": seerrTimestamp(now),
		})
		return
	}

	if err := s.syncController.Cancel(r.Context(), jobID); err != nil {
		s.recordAudit(r, auditEvent{
			Action:     "sync.cancel",
			EntityType: "sync",
			EntityID:   jobID,
			Summary:    fmt.Sprintf("%s failed to cancel sync %s", s.actorLabel(r), jobID),
			Metadata:   map[string]any{"job_id": jobID, "session_id": sessionID, "success": false, "error": err.Error()},
			HTTPStatus: http.StatusOK,
			Outcome:    "failure",
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"success":   false,
			"message":   err.Error(),
			"job_id":    jobID,
			"timestamp": seerrTimestamp(now),
		})
		return
	}

	// The controller pauses the scheduler after a cancel using the configured
	// interval (minimum one hour). Report the same timestamp here.
	interval, intervalErr := s.store.SyncInterval(r.Context())
	if intervalErr != nil {
		s.logger.Warn("load interval for cancellation pause", "error", intervalErr)
	}
	if interval <= 0 {
		interval = 1
	}
	pause := now.UTC().Add(time.Duration(interval * float64(time.Hour)))

	s.recordAudit(r, auditEvent{
		Action:     "sync.cancel",
		EntityType: "sync",
		EntityID:   jobID,
		Summary:    fmt.Sprintf("%s cancelled sync %s", s.actorLabel(r), jobID),
		Metadata:   map[string]any{"job_id": jobID, "session_id": sessionID, "success": true},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"success":            true,
		"message":            "Sync cancelled",
		"job_id":             jobID,
		"terminated":         true,
		"termination_method": "in-process",
		"target_pid":         nil,
		"session_id":         sessionID,
		"pause_until":        seerrTimestamp(pause),
		"timestamp":          seerrTimestamp(now),
	})
}

// parseSyncDBTime reads the raw SQLite UTC timestamp text.
func parseSyncDBTime(value string) (time.Time, bool) {
	text := strings.TrimSpace(value)
	if text == "" {
		return time.Time{}, false
	}
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, text); err == nil {
			return parsed.UTC(), true
		}
	}
	return time.Time{}, false
}
