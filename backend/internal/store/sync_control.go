package store

// Sync-history lifecycle and sync control.
//
// This file ports the mutable sync-tracking half of the Python API in
// list_sync/database.py: start_sync_in_db, heartbeat_sync_in_db,
// cancel_sync_in_db, clear_stale_syncs, update_sync_lists_in_db,
// end_sync_in_db, add_item_to_sync and get_current_sync_status.
//
// Deliberate deviations from the Python source (all forced by the pinned Go
// API or by SQLite foreign-key enforcement, which Python does not enable):
//   - StartSyncParams carries only session id, sync type and PID. Python's
//     start_sync_in_db also accepts list_type/list_id; callers set them
//     afterwards with UpdateSyncLists.
//   - UpdateSyncLists writes the already-resolved list_type/list_id values.
//     Python's update_sync_lists_in_db takes []dict and builds the
//     "type:list_id,..." summary itself.
//   - EndSync takes only an optional status. Python's end_sync_in_db also
//     writes total_items/items_requested/items_skipped/items_errors and
//     error_message; the Go signature has no counters to write, so existing
//     values are left untouched.
//   - HeartbeatSync/CancelSync/EndSync/UpdateSyncLists return ErrNotFound when
//     no row matched. Python returns a bool False for the same condition.
//   - The Store DSN enables foreign_keys(1), so AddSyncItem fails with an FK
//     error for an unknown sync_id or item_id. Python (without the pragma)
//     would silently insert such a row. That is the intended Go behaviour and
//     is not compensated here.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// defaultSyncStaleMinutes mirrors DEFAULT_SYNC_STALE_SECONDS (15 minutes) from
// list_sync/utils/sync_status.py, overridable with LISTSYNC_SYNC_STALE_MINUTES.
const fallbackSyncStaleMinutes = 15

// CurrentSync is the sync_history row reported as the running sync. Pointer
// fields are nil when the underlying column is NULL. Timestamps are the raw
// SQLite text ("YYYY-MM-DD HH:MM:SS", UTC), not driver RFC3339 values.
type CurrentSync struct {
	SessionID      string
	SyncType       string
	InProgress     bool
	StartTime      *string
	EndTime        *string
	Status         *string
	ListType       *string
	ListID         *string
	PID            *int64
	LastHeartbeat  *string
	TotalItems     int64
	ItemsRequested int64
	ItemsSkipped   int64
	ItemsErrors    int64
	ErrorMessage   *string
}

// StartSyncParams is the input to StartSync.
type StartSyncParams struct {
	SessionID string
	SyncType  string
	PID       *int64
}

// AddSyncItemParams is the input to AddSyncItem.
type AddSyncItemParams struct {
	SyncID       int64
	ItemID       *int64
	Title        *string
	MediaType    *string
	Year         *int64
	IMDBID       *string
	TMDBID       *string
	OverseerrID  *int64
	Status       *string
	ListType     *string
	ListID       *string
	ErrorDetails *string
}

// StartSync inserts a new running sync_history row and returns its id.
//
// Like Python's start_sync_in_db it first closes stale in-progress rows so a
// sync that died without cleanup cannot keep the dashboard "running" forever.
func (s *Store) StartSync(ctx context.Context, p StartSyncParams) (int64, error) {
	if _, err := s.ClearStaleSyncs(ctx, defaultSyncStaleMinutes()); err != nil {
		return 0, fmt.Errorf("clear stale syncs before start: %w", err)
	}

	// Python uses `pid or os.getpid()`: no PID (or a zero one) means the
	// current process.
	pid := int64(os.Getpid())
	if p.PID != nil && *p.PID != 0 {
		pid = *p.PID
	}

	res, err := s.db.ExecContext(ctx, `
		INSERT INTO sync_history (
			session_id, sync_type, in_progress, start_time,
			list_type, list_id, pid, status, last_heartbeat
		) VALUES (?, ?, 1, CURRENT_TIMESTAMP, NULL, NULL, ?, 'running', CURRENT_TIMESTAMP)
	`, p.SessionID, p.SyncType, pid)
	if err != nil {
		return 0, fmt.Errorf("insert sync_history: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("sync_history last insert id: %w", err)
	}
	return id, nil
}

// HeartbeatSync marks a running sync as still alive.
func (s *Store) HeartbeatSync(ctx context.Context, sessionID string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE sync_history
		SET last_heartbeat = CURRENT_TIMESTAMP
		WHERE session_id = ? AND in_progress = 1
	`, sessionID)
	if err != nil {
		return fmt.Errorf("heartbeat sync %q: %w", sessionID, err)
	}
	return requireAffected(res, sessionID)
}

// CancelSync marks a running sync as cancelled and no longer in progress.
func (s *Store) CancelSync(ctx context.Context, sessionID string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE sync_history
		SET in_progress = 0,
		    status = 'cancelled',
		    end_time = CURRENT_TIMESTAMP
		WHERE session_id = ? AND in_progress = 1
	`, sessionID)
	if err != nil {
		return fmt.Errorf("cancel sync %q: %w", sessionID, err)
	}
	return requireAffected(res, sessionID)
}

// ClearStaleSyncs closes in-progress rows whose sync is no longer running and
// returns how many were closed. staleMinutes is the inactivity threshold;
// values <= 0 fall back to the default (or LISTSYNC_SYNC_STALE_MINUTES).
//
// The predicate mirrors get_sync_staleness_reason: last activity is
// last_heartbeat (falling back to start_time); a row is stale when that is
// older than the threshold, or when its PID is dead and the row is at least a
// minute old.
func (s *Store) ClearStaleSyncs(ctx context.Context, staleMinutes int) (int, error) {
	if staleMinutes <= 0 {
		staleMinutes = defaultSyncStaleMinutes()
	}
	threshold := time.Duration(staleMinutes) * time.Minute
	now := time.Now().UTC()

	type staleCandidate struct {
		sessionID     string
		lastHeartbeat *string
		startTime     *string
		pid           *int64
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT session_id, CAST(last_heartbeat AS TEXT), CAST(start_time AS TEXT), pid
		FROM sync_history
		WHERE in_progress = 1
	`)
	if err != nil {
		return 0, fmt.Errorf("query in-progress syncs: %w", err)
	}

	candidates := make([]staleCandidate, 0)
	for rows.Next() {
		var c staleCandidate
		if err := rows.Scan(&c.sessionID, &c.lastHeartbeat, &c.startTime, &c.pid); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan in-progress sync: %w", err)
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("iterate in-progress syncs: %w", err)
	}
	// Close before updating: the pool has a single connection.
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("close in-progress sync rows: %w", err)
	}

	cleared := 0
	for _, c := range candidates {
		reason := staleReason(c.lastHeartbeat, c.startTime, c.pid, now, threshold)
		if reason == "" {
			continue
		}
		res, err := s.db.ExecContext(ctx, `
			UPDATE sync_history
			SET in_progress = 0,
			    status = 'interrupted',
			    end_time = COALESCE(end_time, CURRENT_TIMESTAMP),
			    error_message = COALESCE(error_message, ?)
			WHERE session_id = ? AND in_progress = 1
		`, "Sync did not finish: "+reason, c.sessionID)
		if err != nil {
			return cleared, fmt.Errorf("clear stale sync %q: %w", c.sessionID, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return cleared, fmt.Errorf("clear stale sync %q rows affected: %w", c.sessionID, err)
		}
		if n > 0 {
			cleared++
		}
	}
	return cleared, nil
}

// UpdateSyncLists writes the list summary columns for a session.
func (s *Store) UpdateSyncLists(ctx context.Context, sessionID, listType, listID string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE sync_history
		SET list_type = ?, list_id = ?
		WHERE session_id = ?
	`, listType, listID, sessionID)
	if err != nil {
		return fmt.Errorf("update sync lists %q: %w", sessionID, err)
	}
	return requireAffected(res, sessionID)
}

// EndSync finishes a sync. A nil status means the Python default, "completed".
func (s *Store) EndSync(ctx context.Context, sessionID string, status *string) error {
	finalStatus := "completed"
	if status != nil {
		finalStatus = *status
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE sync_history
		SET in_progress = 0,
		    end_time = CURRENT_TIMESTAMP,
		    status = ?
		WHERE session_id = ?
	`, finalStatus, sessionID)
	if err != nil {
		return fmt.Errorf("end sync %q: %w", sessionID, err)
	}
	return requireAffected(res, sessionID)
}

// AddSyncItem records one processed item for a sync run and returns its id.
func (s *Store) AddSyncItem(ctx context.Context, p AddSyncItemParams) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO sync_items (
			sync_id, item_id, title, media_type, year,
			imdb_id, tmdb_id, overseerr_id, status,
			list_type, list_id, error_details
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		p.SyncID, p.ItemID, p.Title, p.MediaType, p.Year,
		p.IMDBID, p.TMDBID, p.OverseerrID, p.Status,
		p.ListType, p.ListID, p.ErrorDetails,
	)
	if err != nil {
		return 0, fmt.Errorf("insert sync_item: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("sync_item last insert id: %w", err)
	}
	return id, nil
}

// CurrentSync returns the newest in-progress sync, or nil when none is running.
// When clearStale is true abandoned rows are closed first.
func (s *Store) CurrentSync(ctx context.Context, clearStale bool) (*CurrentSync, error) {
	if clearStale {
		if _, err := s.ClearStaleSyncs(ctx, defaultSyncStaleMinutes()); err != nil {
			return nil, fmt.Errorf("clear stale syncs: %w", err)
		}
	}

	var cs CurrentSync
	var inProgress int
	err := s.db.QueryRowContext(ctx, `
		SELECT session_id, sync_type, COALESCE(in_progress, 0),
		       CAST(start_time AS TEXT), CAST(end_time AS TEXT),
		       status, list_type, list_id, pid, CAST(last_heartbeat AS TEXT),
		       COALESCE(total_items, 0), COALESCE(items_requested, 0),
		       COALESCE(items_skipped, 0), COALESCE(items_errors, 0),
		       error_message
		FROM sync_history
		WHERE in_progress = 1
		ORDER BY start_time DESC
		LIMIT 1
	`).Scan(
		&cs.SessionID, &cs.SyncType, &inProgress,
		&cs.StartTime, &cs.EndTime,
		&cs.Status, &cs.ListType, &cs.ListID, &cs.PID, &cs.LastHeartbeat,
		&cs.TotalItems, &cs.ItemsRequested, &cs.ItemsSkipped, &cs.ItemsErrors,
		&cs.ErrorMessage,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query current sync: %w", err)
	}
	cs.InProgress = inProgress != 0
	return &cs, nil
}

// requireAffected turns an UPDATE that matched no row into ErrNotFound.
func requireAffected(res sql.Result, sessionID string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("sync session %q rows affected: %w", sessionID, err)
	}
	if n == 0 {
		return fmt.Errorf("sync session %q: %w", sessionID, ErrNotFound)
	}
	return nil
}

// staleReason mirrors get_sync_staleness_reason from sync_status.py.
func staleReason(lastHeartbeat, startTime *string, pid *int64, now time.Time, threshold time.Duration) string {
	var lastActivity time.Time
	haveActivity := false
	if lastHeartbeat != nil {
		if parsed, ok := parseDBTimestamp(*lastHeartbeat); ok {
			lastActivity, haveActivity = parsed, true
		}
	}
	if !haveActivity && startTime != nil {
		if parsed, ok := parseDBTimestamp(*startTime); ok {
			lastActivity, haveActivity = parsed, true
		}
	}

	var age time.Duration
	haveAge := false
	if haveActivity {
		age = now.Sub(lastActivity)
		haveAge = true
	}

	// A dead PID spots an abandoned row sooner. Python only trusts this once
	// the row is at least a minute old, so a sync that just wrote its row is
	// never mistaken for a dead one.
	if pid != nil && *pid > 0 && (!haveAge || age >= time.Minute) {
		if alive := pidIsAlive(*pid); alive != nil && !*alive {
			return fmt.Sprintf("process %d is no longer running", *pid)
		}
	}

	if haveAge && age > threshold {
		return fmt.Sprintf("no sync activity for %d minutes", int(age/time.Minute))
	}
	return ""
}

// parseDBTimestamp parses a SQLite timestamp as UTC. CURRENT_TIMESTAMP has
// second precision; the extra layouts cover rows written by other clients.
func parseDBTimestamp(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	if strings.HasSuffix(value, "Z") {
		value = value[:len(value)-1] + "+00:00"
	}
	layouts := []string{
		"2006-01-02 15:04:05",
		"2006-01-02 15:04:05.999999999",
		time.RFC3339Nano,
		"2006-01-02T15:04:05",
	}
	for _, layout := range layouts {
		if parsed, err := time.ParseInLocation(layout, value, time.UTC); err == nil {
			return parsed.UTC(), true
		}
	}
	return time.Time{}, false
}

// pidIsAlive reports whether pid exists: true, false, or nil when that cannot
// be determined (mirrors pid_is_alive in sync_status.py; only probed on
// non-Windows hosts).
func pidIsAlive(pid int64) *bool {
	if pid <= 0 || runtime.GOOS == "windows" {
		return nil
	}
	proc, err := os.FindProcess(int(pid))
	if err != nil {
		return nil
	}
	err = proc.Signal(syscall.Signal(0))
	if err == nil {
		alive := true
		return &alive
	}
	if errors.Is(err, os.ErrProcessDone) {
		alive := false
		return &alive
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		// POSIX errno values; the probe never runs on Windows.
		switch int(errno) {
		case 3: // ESRCH: no such process
			alive := false
			return &alive
		case 1: // EPERM: exists, owned by another user
			alive := true
			return &alive
		}
	}
	return nil
}

// defaultSyncStaleMinutes is the inactivity threshold used implicitly by
// StartSync and CurrentSync(clearStale=true).
func defaultSyncStaleMinutes() int {
	if raw := strings.TrimSpace(os.Getenv("LISTSYNC_SYNC_STALE_MINUTES")); raw != "" {
		if minutes, err := strconv.ParseFloat(raw, 64); err == nil && minutes > 0 {
			return int(minutes)
		}
	}
	return fallbackSyncStaleMinutes
}
