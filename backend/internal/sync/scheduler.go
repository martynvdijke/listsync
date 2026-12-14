package sync

// Scheduler: the automated sync loop and its request queue.
//
// Ports automated_sync/perform_sync from list_sync/main.py. The request files
// are written and read by this process only: Trigger/TriggerSingle hand work to
// the loop instead of signalling another binary.
//
//	<data>/sync_requests/single_sync_<ts>_<suffix>.json  {"list_type","list_id",...}
//	<data>/single_list_sync_request.json                 legacy form
//	<data>/cancel_requests.json                          session -> {"cancel_requested":true}
//	                                                     plus a top-level "pause_until" string
//
// Nothing here signals processes: there is no separate worker, and Cancel
// cancels the in-process run's context.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Errors returned by the controller-facing methods.
var (
	// ErrAlreadyRunning is returned when a trigger arrives during a run.
	ErrAlreadyRunning = errors.New("a sync is already running")
	// ErrNoRun is returned when a cancel arrives without an in-flight run.
	ErrNoRun = errors.New("no sync is currently running")
)

// SchedulerOptions configures the automated loop.
type SchedulerOptions struct {
	Interval      time.Duration                                    // 0 disables the timed loop
	DataDir       string                                           // sync_requests/ and cancel_requests.json
	FreshInterval func(ctx context.Context) (time.Duration, error) // re-read each loop, optional
	Logger        *slog.Logger

	// RunOptions are applied to every run the scheduler starts: the timed and
	// triggered full syncs, and the single-list syncs queued through request
	// files. Is4K and DefaultUserID therefore come from one place instead of
	// defaulting per run.
	RunOptions RunOptions

	// FreshRunOptions, when set, is called immediately before each run (the
	// initial full sync, every interval/triggered run, and each queued
	// single-list sync). Its result is used for that run only, so a settings
	// change takes effect without restarting the process. On error the
	// scheduler logs and falls back to RunOptions.
	FreshRunOptions func(ctx context.Context) (RunOptions, error)

	// PauseInterval, when set, resolves the post-cancel pause from the raw
	// configured interval (0 means "use the minimum"). Nil falls back to
	// FreshInterval and then Interval.
	PauseInterval func(ctx context.Context) (time.Duration, error)
}

// Scheduler runs full syncs on a timer or trigger and processes queued
// single-list request files.
type Scheduler struct {
	sessions *Sessions
	st       SessionStore
	opts     SchedulerOptions
	logger   *slog.Logger
	dataDir  string

	wake  chan struct{}
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error

	// mu guards runCancel, the cancel function of the in-flight run. It is nil
	// between runs, so the running check itself never needs a database read.
	mu        sync.Mutex
	runCancel context.CancelFunc
}

// NewScheduler builds a Scheduler.
func NewScheduler(sessions *Sessions, st SessionStore, opts SchedulerOptions) *Scheduler {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	dataDir := opts.DataDir
	if dataDir == "" {
		dataDir = resolveDataDir()
	}
	return &Scheduler{
		sessions: sessions,
		st:       st,
		opts:     opts,
		logger:   logger,
		dataDir:  dataDir,
		wake:     make(chan struct{}, 1),
		now:      time.Now,
		sleep:    sleepContext,
	}
}

// Run clears stale sessions, performs one immediate full sync, then loops until
// ctx is cancelled. Per-iteration errors are logged and the loop continues.
func (s *Scheduler) Run(ctx context.Context) error {
	if _, err := s.st.ClearStaleSyncs(ctx, 15); err != nil {
		s.logger.Warn("clear stale syncs", "error", err)
	}

	// Startup always forces a full sync, so queued single-list requests are
	// left for the next pass (Python's perform_sync(force_full_sync=True)).
	if err := s.runOnce(ctx, true); err != nil && ctx.Err() == nil {
		s.logger.Error("initial sync failed", "error", err)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	for {
		interval := s.opts.Interval
		if s.opts.FreshInterval != nil {
			if fresh, err := s.opts.FreshInterval(ctx); err != nil {
				s.logger.Warn("read sync interval", "error", err)
			} else {
				interval = fresh
			}
		}

		var timer *time.Timer
		var timerC <-chan time.Time
		if interval > 0 {
			timer = time.NewTimer(interval)
			timerC = timer.C
		}

		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return ctx.Err()
		case <-s.wake:
			if timer != nil {
				timer.Stop()
			}
			if err := s.runOnce(ctx, false); err != nil && ctx.Err() == nil {
				s.logger.Error("sync run failed", "error", err)
			}
		case <-timerC:
			if err := s.runOnce(ctx, false); err != nil && ctx.Err() == nil {
				s.logger.Error("scheduled sync failed", "error", err)
			}
		}

		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

// Trigger requests an immediate full sync. It refuses while a run is in
// progress so the API can report success:false instead of queueing silently.
func (s *Scheduler) Trigger(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.isRunning() {
		return ErrAlreadyRunning
	}
	s.wakeNow()
	return nil
}

// TriggerSingle queues one list for an immediate sync using the same request
// file the scheduler processes, then wakes the loop.
func (s *Scheduler) TriggerSingle(ctx context.Context, listType, listID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.isRunning() {
		return ErrAlreadyRunning
	}
	if err := s.writeRequestFile(ListRef{ListType: listType, ListID: listID}); err != nil {
		return fmt.Errorf("write sync request: %w", err)
	}
	s.wakeNow()
	return nil
}

// Cancel cancels the in-flight run's context. The session code notices and
// records EndSync("cancelled") with the results it already has; this method
// never writes sync_history. It then pauses the scheduler for the configured
// interval (minimum one hour), matching the retired Python cancel path.
func (s *Scheduler) Cancel(ctx context.Context, jobID string) error {
	s.mu.Lock()
	cancel := s.runCancel
	s.mu.Unlock()
	if cancel == nil {
		return ErrNoRun
	}
	s.logger.Info("sync cancellation requested", "job_id", jobID)
	cancel()
	s.pauseAfterCancel(ctx)
	return nil
}

// Running reports the in-process run. The session id and sync type come from
// the current session row; they stay empty when the store has no row yet.
func (s *Scheduler) Running() (bool, string, string) {
	if !s.isRunning() {
		return false, "", ""
	}
	current, err := s.st.CurrentSync(context.Background(), false)
	if err != nil || current == nil {
		return true, "", ""
	}
	return true, current.SessionID, current.SyncType
}

// isRunning reports whether a run is in flight.
func (s *Scheduler) isRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runCancel != nil
}

// setRunCancel records the cancel function of the run that just started.
func (s *Scheduler) setRunCancel(cancel context.CancelFunc) {
	s.mu.Lock()
	s.runCancel = cancel
	s.mu.Unlock()
}

// clearRunCancel forgets the run's cancel function once it has finished.
func (s *Scheduler) clearRunCancel() {
	s.mu.Lock()
	s.runCancel = nil
	s.mu.Unlock()
}

// wakeNow wakes the loop without blocking if a wake is already pending.
func (s *Scheduler) wakeNow() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// pauseAfterCancel applies the post-cancel pause: the configured interval,
// never less than an hour.
func (s *Scheduler) pauseAfterCancel(ctx context.Context) {
	interval := s.opts.Interval
	switch {
	case s.opts.PauseInterval != nil:
		if fresh, err := s.opts.PauseInterval(ctx); err != nil {
			s.logger.Warn("read sync interval for cancellation pause", "error", err)
		} else {
			interval = fresh
		}
	case s.opts.FreshInterval != nil:
		if fresh, err := s.opts.FreshInterval(ctx); err != nil {
			s.logger.Warn("read sync interval for cancellation pause", "error", err)
		} else {
			interval = fresh
		}
	}
	if interval < time.Hour {
		interval = time.Hour
	}
	s.Pause(s.now().Add(interval))
}

// Pause records a pause-until timestamp in cancel_requests.json.
func (s *Scheduler) Pause(until time.Time) {
	data := s.readCancelFile()
	data["pause_until"] = formatTimestamp(until.UTC())
	s.writeCancelFile(data)
}

// runOnce is one perform_sync pass. forceFull skips the request-file scan.
// The run gets its own cancellable context so Cancel can unwind it through the
// session code's normal cancellation path.
func (s *Scheduler) runOnce(ctx context.Context, forceFull bool) error {
	if err := s.waitPause(ctx); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	runCtx, cancel := context.WithCancel(ctx)
	s.setRunCancel(cancel)
	defer func() {
		cancel()
		s.clearRunCancel()
	}()

	if !forceFull {
		queued := s.collectQueuedRequests()
		if len(queued) > 0 {
			s.logger.Info("processing queued sync requests", "count", len(queued))
			for _, request := range queued {
				if runCtx.Err() != nil {
					return runCtx.Err()
				}
				s.logger.Debug("processing queued single list sync", "list", listKey(request.list))
				if _, err := s.sessions.SyncSingleList(runCtx, request.list, s.runOptions(runCtx)); err != nil {
					s.logger.Error("queued single list sync failed", "list", listKey(request.list), "error", err)
				}
				s.removeRequest(request.file)
			}
			return nil
		}
	}

	_, err := s.sessions.RunSync(runCtx, s.runOptions(runCtx))
	return err
}

// runOptions resolves the options for one run. A FreshRunOptions failure is
// logged and the static RunOptions are used, so a transient settings read never
// stops the loop.
func (s *Scheduler) runOptions(ctx context.Context) RunOptions {
	if s.opts.FreshRunOptions == nil {
		return s.opts.RunOptions
	}
	fresh, err := s.opts.FreshRunOptions(ctx)
	if err != nil {
		s.logger.Warn("read fresh run options; using static defaults", "error", err)
		return s.opts.RunOptions
	}
	return fresh
}

// waitPause sleeps out a pending pause_until and then clears it.
func (s *Scheduler) waitPause(ctx context.Context) error {
	data := s.readCancelFile()
	raw, ok := data["pause_until"]
	if !ok {
		return nil
	}
	text, _ := raw.(string)
	until, err := parsePause(text)
	if err != nil {
		s.logger.Warn("ignoring invalid pause_until", "value", text, "error", err)
		s.clearPause()
		return nil
	}
	now := s.now().UTC()
	if now.Before(until) {
		remaining := until.Sub(now)
		s.logger.Info("sync paused", "until", until.Format(time.RFC3339), "remaining", remaining)
		if err := s.sleep(ctx, remaining); err != nil {
			return err
		}
	}
	s.clearPause()
	return nil
}

func (s *Scheduler) clearPause() {
	data := s.readCancelFile()
	if _, ok := data["pause_until"]; !ok {
		return
	}
	delete(data, "pause_until")
	s.writeCancelFile(data)
}

// queuedRequest is one request file awaiting processing.
type queuedRequest struct {
	list ListRef
	file string
}

// collectQueuedRequests reads sync_requests/single_sync_*.json in filename
// order and the legacy single_list_sync_request.json. Malformed files are
// removed; the legacy file is skipped when the same list is already queued.
func (s *Scheduler) collectQueuedRequests() []queuedRequest {
	requestsDir := filepath.Join(s.dataDir, "sync_requests")
	entries, err := os.ReadDir(requestsDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.logger.Warn("read sync requests directory", "dir", requestsDir, "error", err)
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, "single_sync_") && strings.HasSuffix(name, ".json") {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	queued := make([]queuedRequest, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		file := filepath.Join(requestsDir, name)
		list, ok := readRequestFile(file)
		if !ok {
			s.logger.Warn("removed invalid sync request file", "file", file)
			s.removeRequest(file)
			continue
		}
		queued = append(queued, queuedRequest{list: list, file: file})
		seen[listKey(list)] = struct{}{}
	}

	legacy := filepath.Join(s.dataDir, "single_list_sync_request.json")
	if _, err := os.Stat(legacy); err == nil {
		list, ok := readRequestFile(legacy)
		switch {
		case !ok:
			s.logger.Warn("removed invalid legacy sync request file", "file", legacy)
			s.removeRequest(legacy)
		case hasList(seen, list):
			// The same list is already queued: drop the duplicate file so it
			// is not synced twice.
			s.removeRequest(legacy)
		default:
			queued = append(queued, queuedRequest{list: list, file: legacy})
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		s.logger.Warn("stat legacy sync request file", "file", legacy, "error", err)
	}

	return queued
}

func hasList(seen map[string]struct{}, list ListRef) bool {
	_, ok := seen[listKey(list)]
	return ok
}

// requestFileShape is the JSON both binaries exchange.
type requestFileShape struct {
	ListType  string `json:"list_type"`
	ListID    string `json:"list_id"`
	Timestamp string `json:"timestamp,omitempty"`
}

// readRequestFile parses one request file, reporting whether it was valid.
func readRequestFile(path string) (ListRef, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ListRef{}, false
	}
	var request requestFileShape
	if err := json.Unmarshal(raw, &request); err != nil {
		return ListRef{}, false
	}
	if strings.TrimSpace(request.ListType) == "" || strings.TrimSpace(request.ListID) == "" {
		return ListRef{}, false
	}
	return ListRef{ListType: request.ListType, ListID: request.ListID}, true
}

// writeRequestFile writes a single-list request in the API's format.
func (s *Scheduler) writeRequestFile(list ListRef) error {
	requestsDir := filepath.Join(s.dataDir, "sync_requests")
	if err := os.MkdirAll(requestsDir, 0o755); err != nil {
		return err
	}
	now := s.now().UTC()
	payload, err := json.Marshal(requestFileShape{
		ListType:  list.ListType,
		ListID:    list.ListID,
		Timestamp: formatTimestamp(now),
	})
	if err != nil {
		return err
	}
	name := fmt.Sprintf("single_sync_%s_%s.json", now.Format("20060102_150405"), randomSuffix())
	return os.WriteFile(filepath.Join(requestsDir, name), payload, 0o644)
}

// removeRequest deletes a processed request file; a missing file is fine.
func (s *Scheduler) removeRequest(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.logger.Warn("remove sync request file", "file", path, "error", err)
	}
}

// readCancelFile reads cancel_requests.json, tolerating absence and damage.
func (s *Scheduler) readCancelFile() map[string]any {
	data := map[string]any{}
	raw, err := os.ReadFile(filepath.Join(s.dataDir, "cancel_requests.json"))
	if err != nil {
		return data
	}
	if err := json.Unmarshal(raw, &data); err != nil || data == nil {
		return map[string]any{}
	}
	return data
}

// writeCancelFile replaces cancel_requests.json, preserving every other entry
// (per-session cancel flags included). Failures are logged only.
func (s *Scheduler) writeCancelFile(data map[string]any) {
	if err := os.MkdirAll(s.dataDir, 0o755); err != nil {
		s.logger.Warn("create data directory", "dir", s.dataDir, "error", err)
		return
	}
	raw, err := json.Marshal(data)
	if err != nil {
		s.logger.Warn("encode cancel requests", "error", err)
		return
	}
	if err := os.WriteFile(filepath.Join(s.dataDir, "cancel_requests.json"), raw, 0o644); err != nil {
		s.logger.Warn("write cancel requests", "error", err)
	}
}

// formatTimestamp matches the API's seerrTimestamp: local wall time with
// microseconds only when present.
func formatTimestamp(t time.Time) string {
	base := t.Format("2006-01-02T15:04:05")
	if micros := t.Nanosecond() / 1000; micros != 0 {
		return fmt.Sprintf("%s.%06d", base, micros)
	}
	return base
}

// parsePause accepts the timestamp forms Python's datetime.fromisoformat and
// the Go API produce.
func parsePause(text string) (time.Time, error) {
	layouts := []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02T15:04:05"}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, text); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognised timestamp %q", text)
}

// resolveDataDir follows the convention used by the API: LISTS_SYNC_DATA_DIR,
// else the directory of LISTS_SYNC_DB, else "data".
func resolveDataDir() string {
	if dir := os.Getenv("LISTS_SYNC_DATA_DIR"); dir != "" {
		return dir
	}
	db := os.Getenv("LISTS_SYNC_DB")
	if db == "" {
		db = filepath.Join("data", "list_sync.db")
	}
	return filepath.Dir(db)
}

// randomSuffix returns 8 lowercase hex characters for a request filename.
func randomSuffix() string {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%08x", uint32(time.Now().UnixNano()))
	}
	return hex.EncodeToString(buf)
}

// sleepContext waits for d or ctx cancellation.
func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
