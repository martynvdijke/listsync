// Sync-control API: manual trigger, process discovery, live status and cancel.
//
// Data directory: Python hard-codes ./data. This port resolves
// LISTS_SYNC_DATA_DIR first, then the directory of LISTS_SYNC_DB (default
// "data/list_sync.db"), so the API and the database always agree on where
// request/cancel files live.
//
// Everything external is a package-level variable (clock, data dir, process
// lister, signal sender, liveness probe, sleeper) so tests never signal a real
// process or write into the repository's data directory.
package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var (
	syncControlDataDir       = resolveSyncControlDataDir
	syncControlNow           = time.Now
	syncControlListProcesses = listListsyncProcesses
	syncControlProcessInfo   = readProcessInfo
	syncControlSignal        = sendProcessSignal
	syncControlProcessExists = processExists
	syncControlSleep         = time.Sleep
)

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

// listsyncProcess is one discovered worker process.
type listsyncProcess struct {
	PID     int
	Cmdline []string
	Status  string
	Created string
}

// processDetails is the per-process data the status endpoint reports.
type processDetails struct {
	Status        string
	MemoryPercent float64
	CPUPercent    float64
}

// handleSyncTrigger ports POST /api/sync/trigger. It writes a request file for
// single-list syncs and signals every worker; it never touches the database.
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

	processes := syncControlListProcesses()
	if len(processes) == 0 {
		writeError(w, http.StatusNotFound,
			"No ListSync process found. Please ensure ListSync is running in automated mode.")
		return
	}

	dataDir := syncControlDataDir()
	if syncType == "single" && len(targetList) > 0 {
		now := syncControlNow()
		requestData := map[string]any{
			"list_type":    targetList["list_type"],
			"list_id":      targetList["list_id"],
			"timestamp":    seerrTimestamp(now),
			"requested_by": "web_ui",
		}
		requestsDir := filepath.Join(dataDir, "sync_requests")
		if err := os.MkdirAll(requestsDir, 0o755); err != nil {
			s.internalError(w, r, "create sync requests directory", err)
			return
		}
		requestFile := filepath.Join(requestsDir,
			fmt.Sprintf("single_sync_%s_%s.json", now.Format("20060102_150405"), randomSuffix()))
		if err := writeJSONFile(requestFile, requestData); err != nil {
			s.internalError(w, r, "write single sync request", err)
			return
		}
		if err := writeJSONFile(filepath.Join(dataDir, "single_list_sync_request.json"), requestData); err != nil {
			s.internalError(w, r, "write legacy sync request", err)
			return
		}
		_ = os.Setenv("SINGLE_LIST_SYNC", "true")
		if text, ok := targetList["list_type"].(string); ok {
			_ = os.Setenv("SINGLE_LIST_TYPE", text)
		}
		if text, ok := targetList["list_id"].(string); ok {
			_ = os.Setenv("SINGLE_LIST_ID", text)
		}
	} else {
		legacy := filepath.Join(dataDir, "single_list_sync_request.json")
		if err := os.Remove(legacy); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.logger.Debug("remove legacy sync request", "error", err)
		}
		_ = os.Unsetenv("SINGLE_LIST_SYNC")
		_ = os.Unsetenv("SINGLE_LIST_TYPE")
		_ = os.Unsetenv("SINGLE_LIST_ID")
	}

	// Manual trigger runs immediately: drop any pause left by a cancellation.
	clearPauseUntil(dataDir)

	signalsSent := make([]map[string]any, 0, len(processes))
	signalErrors := make([]map[string]any, 0)
	for _, process := range processes {
		if err := syncControlSignal(process.PID, syscall.SIGUSR1); err != nil {
			signalErrors = append(signalErrors, map[string]any{"pid": process.PID, "error": signalErrorText(err)})
			continue
		}
		signalsSent = append(signalsSent, map[string]any{
			"pid":     process.PID,
			"cmdline": process.Cmdline,
			"status":  "signal_sent",
		})
	}
	if len(signalsSent) == 0 && len(signalErrors) > 0 {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"detail": "Failed to send signals to any ListSync process: " + formatSignalErrors(signalErrors),
		})
		return
	}

	var target any
	if syncType == "single" {
		target = targetList
	}
	var errs any
	if len(signalErrors) > 0 {
		errs = signalErrors
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":      true,
		"sync_type":    syncType,
		"target_list":  target,
		"message":      fmt.Sprintf("Manual %s sync triggered successfully for %d process(es)", syncType, len(signalsSent)),
		"signals_sent": signalsSent,
		"errors":       errs,
		"note":         "Sync should start immediately if ListSync is running in automated mode",
		"method":       map[bool]string{true: "file_based", false: "signal_only"}[syncType == "single"],
		"timestamp":    seerrTimestamp(syncControlNow()),
	})
}

// handleSyncSingle ports POST /api/sync/single: same payload, same behaviour.
func (s *server) handleSyncSingle(w http.ResponseWriter, r *http.Request) {
	s.handleSyncTrigger(w, r)
}

// handleSyncStatus ports GET /api/sync/status (process discovery only).
func (s *server) handleSyncStatus(w http.ResponseWriter, r *http.Request) {
	processes := syncControlListProcesses()
	info := make([]map[string]any, 0, len(processes))
	for _, process := range processes {
		details, err := syncControlProcessInfo(process.PID)
		if err != nil {
			info = append(info, map[string]any{
				"pid":        process.PID,
				"status":     "unknown",
				"created":    process.Created,
				"cmdline":    process.Cmdline,
				"error":      err.Error(),
				"can_signal": false,
			})
			continue
		}
		status := details.Status
		if status == "" {
			status = process.Status
		}
		info = append(info, map[string]any{
			"pid":            process.PID,
			"status":         status,
			"created":        process.Created,
			"cmdline":        process.Cmdline,
			"memory_percent": details.MemoryPercent,
			"cpu_percent":    details.CPUPercent,
			"can_signal":     true,
		})
	}

	syncMethod := "none"
	if len(processes) > 0 {
		syncMethod = "signal"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"processes_found":  len(processes),
		"processes":        info,
		"can_trigger_sync": len(processes) > 0,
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

// handleSyncCancel ports POST /api/sync/{job_id}/cancel.
func (s *server) handleSyncCancel(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("job_id")
	now := syncControlNow()

	current, err := s.store.CurrentSync(r.Context(), true)
	if err != nil {
		s.logger.Error("load sync for cancel", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "Failed to cancel sync: "+err.Error())
		return
	}
	if current == nil || !current.InProgress {
		writeJSON(w, http.StatusOK, map[string]any{
			"success":   false,
			"message":   "No sync is currently running",
			"job_id":    jobID,
			"timestamp": seerrTimestamp(now),
		})
		return
	}

	dataDir := syncControlDataDir()
	sessionID := current.SessionID
	targetPID := current.PID

	setCancelRequest(dataDir, sessionID)

	if targetPID == nil || *targetPID <= 0 || !syncControlProcessExists(int(*targetPID)) {
		for _, process := range syncControlListProcesses() {
			if syncControlProcessExists(process.PID) {
				pid := int64(process.PID)
				targetPID = &pid
				break
			}
		}
	}

	terminated := false
	var terminationMethod any
	if targetPID != nil {
		pid := int(*targetPID)
		if err := syncControlSignal(pid, syscall.SIGTERM); err == nil {
			terminationMethod = "SIGTERM"
		}
		for i := 0; i < 10; i++ {
			syncControlSleep(500 * time.Millisecond)
			if !syncControlProcessExists(pid) {
				terminated = true
				break
			}
		}
		if !terminated {
			if err := syncControlSignal(pid, syscall.SIGKILL); err == nil {
				terminationMethod = "SIGKILL"
			}
			for i := 0; i < 6; i++ {
				syncControlSleep(500 * time.Millisecond)
				if !syncControlProcessExists(pid) {
					terminated = true
					break
				}
			}
		}
	}

	var pauseUntil any
	if sessionID != "" {
		if err := s.store.EndSync(r.Context(), sessionID, stringPtr("cancelled")); err != nil {
			// Python logs and keeps the response; the cancel flag/pause stay as-is.
			s.logger.Error("mark cancelled sync ended", "session", sessionID, "error", err)
		} else {
			clearCancelRequest(dataDir, sessionID)
			interval, intervalErr := s.store.SyncInterval(r.Context())
			if intervalErr != nil {
				s.logger.Warn("load interval for cancellation pause", "error", intervalErr)
			}
			if interval <= 0 {
				interval = 1
			}
			pause := now.UTC().Add(time.Duration(interval * float64(time.Hour)))
			pauseText := seerrTimestamp(pause)
			setPauseUntil(dataDir, pauseText)
			pauseUntil = pauseText
		}
	}

	var targetPIDValue any
	if targetPID != nil {
		targetPIDValue = *targetPID
	}
	message := "Cancellation requested; process may still be shutting down"
	if terminated {
		message = "Sync cancelled"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":            terminated,
		"message":            message,
		"job_id":             jobID,
		"terminated":         terminated,
		"termination_method": terminationMethod,
		"target_pid":         targetPIDValue,
		"session_id":         sessionID,
		"pause_until":        pauseUntil,
		"timestamp":          seerrTimestamp(syncControlNow()),
	})
}

// ---- cancel-request file -------------------------------------------------

// cancelRequests mirrors the Python JSON file: session ids map to
// {"cancel_requested": true}, plus a top-level "pause_until" string.
type cancelRequests map[string]any

func readCancelRequests(dataDir string) cancelRequests {
	data := cancelRequests{}
	raw, err := os.ReadFile(filepath.Join(dataDir, "cancel_requests.json"))
	if err != nil {
		return data
	}
	if err := json.Unmarshal(raw, &data); err != nil || data == nil {
		return cancelRequests{}
	}
	return data
}

// writeCancelRequests fails silently, like _write_cancel_requests.
func writeCancelRequests(dataDir string, data cancelRequests) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dataDir, "cancel_requests.json"), raw, 0o644)
}

func setCancelRequest(dataDir, sessionID string) {
	if sessionID == "" {
		return
	}
	data := readCancelRequests(dataDir)
	data[sessionID] = map[string]any{"cancel_requested": true}
	writeCancelRequests(dataDir, data)
}

func clearCancelRequest(dataDir, sessionID string) {
	data := readCancelRequests(dataDir)
	if _, ok := data[sessionID]; !ok {
		return
	}
	delete(data, sessionID)
	writeCancelRequests(dataDir, data)
}

func setPauseUntil(dataDir, value string) {
	data := readCancelRequests(dataDir)
	data["pause_until"] = value
	writeCancelRequests(dataDir, data)
}

func clearPauseUntil(dataDir string) {
	data := readCancelRequests(dataDir)
	if _, ok := data["pause_until"]; !ok {
		return
	}
	delete(data, "pause_until")
	writeCancelRequests(dataDir, data)
}

// ---- process discovery ---------------------------------------------------

// listListsyncProcesses scans /proc for python processes whose command line
// mentions ListSync, excluding the API server itself.
func listListsyncProcesses() []listsyncProcess {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return []listsyncProcess{}
	}
	processes := make([]listsyncProcess, 0)
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		cmdline := splitCmdline(raw)
		if !isListsyncCmdline(cmdline) {
			continue
		}
		process := listsyncProcess{PID: pid, Cmdline: cmdline, Status: "unknown"}
		process.Created, process.Status = readProcessStat(pid)
		processes = append(processes, process)
	}
	return processes
}

// isListsyncCmdline is the Python filter: python + list_sync/listsync, but not
// the API process (api_server.py).
func isListsyncCmdline(cmdline []string) bool {
	joined := strings.ToLower(strings.Join(cmdline, " "))
	if !strings.Contains(joined, "python") {
		return false
	}
	if !strings.Contains(joined, "list_sync") && !strings.Contains(joined, "listsync") {
		return false
	}
	return !strings.Contains(joined, "api_server.py")
}

func splitCmdline(raw []byte) []string {
	trimmed := strings.TrimRight(string(raw), "\x00")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\x00")
}

// readProcessStat approximates psutil's status/created fields from
// /proc/<pid>/stat. HZ is assumed to be 100 (the Linux default); a different
// CONFIG_HZ only skews the reported creation time.
func readProcessStat(pid int) (string, string) {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return "", "unknown"
	}
	text := string(raw)
	closeIdx := strings.LastIndex(text, ")")
	if closeIdx < 0 || closeIdx+2 >= len(text) {
		return "", "unknown"
	}
	fields := strings.Fields(text[closeIdx+2:])
	if len(fields) < 20 {
		return "", "unknown"
	}
	status := statStateName(fields[0])
	if btime, ok := bootTime(); ok {
		if ticks, err := strconv.ParseInt(fields[19], 10, 64); err == nil {
			return seerrTimestamp(time.Unix(btime+ticks/100, 0)), status
		}
	}
	return "", status
}

// readProcessInfo approximates psutil's memory_percent (RSS / MemTotal) and
// cpu_percent (lifetime utime+stime / process age; psutil's first sample is 0).
func readProcessInfo(pid int) (processDetails, error) {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return processDetails{}, err
	}
	text := string(raw)
	closeIdx := strings.LastIndex(text, ")")
	if closeIdx < 0 || closeIdx+2 >= len(text) {
		return processDetails{}, fmt.Errorf("malformed stat for pid %d", pid)
	}
	fields := strings.Fields(text[closeIdx+2:])
	if len(fields) < 20 {
		return processDetails{}, fmt.Errorf("short stat for pid %d", pid)
	}

	details := processDetails{Status: statStateName(fields[0])}
	if statm, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "statm")); err == nil {
		parts := strings.Fields(string(statm))
		if len(parts) >= 2 {
			if resident, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
				if totalKB, ok := totalMemoryKB(); ok && totalKB > 0 {
					usedKB := resident * int64(os.Getpagesize()) / 1024
					details.MemoryPercent = float64(usedKB) / float64(totalKB) * 100
				}
			}
		}
	}
	if btime, ok := bootTime(); ok {
		if ticks, err := strconv.ParseInt(fields[19], 10, 64); err == nil {
			started := time.Unix(btime+ticks/100, 0)
			age := syncControlNow().Sub(started).Seconds()
			utime, _ := strconv.ParseInt(fields[11], 10, 64)
			stime, _ := strconv.ParseInt(fields[12], 10, 64)
			if age > 0 {
				details.CPUPercent = float64(utime+stime) / 100 / age * 100
			}
		}
	}
	return details, nil
}

func statStateName(state string) string {
	switch state {
	case "R":
		return "running"
	case "S":
		return "sleeping"
	case "D":
		return "disk-sleep"
	case "Z":
		return "zombie"
	case "T":
		return "stopped"
	case "t":
		return "tracing-stop"
	case "X", "x":
		return "dead"
	case "I":
		return "idle"
	default:
		return "unknown"
	}
}

func bootTime() (int64, bool) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "btime ") {
			continue
		}
		value, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "btime ")), 10, 64)
		if err != nil {
			return 0, false
		}
		return value, true
	}
	return 0, false
}

func totalMemoryKB() (int64, bool) {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0, false
		}
		value, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return 0, false
		}
		return value, true
	}
	return 0, false
}

// sendProcessSignal is the only place a real signal is sent. SIGUSR1, SIGTERM
// and SIGKILL are POSIX-only; the API image is Linux, and tests stub this.
func sendProcessSignal(pid int, signal syscall.Signal) error {
	return syscall.Kill(pid, signal)
}

// formatSignalErrors renders the Python f-string's list-of-dicts repr.
func formatSignalErrors(errs []map[string]any) string {
	parts := make([]string, 0, len(errs))
	for _, entry := range errs {
		parts = append(parts, fmt.Sprintf("{'pid': %v, 'error': '%v'}", entry["pid"], entry["error"]))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func signalErrorText(err error) string {
	switch {
	case errors.Is(err, syscall.ESRCH):
		return "Process not found (may have exited)"
	case errors.Is(err, syscall.EPERM):
		return "Permission denied (insufficient privileges)"
	default:
		return err.Error()
	}
}

// processExists uses the signal-0 probe (no psutil in the Go service).
func processExists(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err == nil {
		return true
	}
	return errors.Is(err, syscall.EPERM)
}

// ---- helpers -------------------------------------------------------------

func writeJSONFile(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

func randomSuffix() string {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%08x", syncControlNow().UnixNano()&0xFFFFFFFF)
	}
	return hex.EncodeToString(buf)
}

func stringPtr(value string) *string { return &value }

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
