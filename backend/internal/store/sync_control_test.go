package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// createSyncControlTestDB builds a temp database with the real sync_history,
// sync_items and synced_items column sets (including the ALTER-added
// last_heartbeat, error_details and tmdb_id columns), applies an optional
// seed, and opens a Store against it.
func createSyncControlTestDB(t *testing.T, seed string) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "list_sync.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}

	schema := `
		CREATE TABLE lists (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			list_type TEXT NOT NULL,
			list_id TEXT NOT NULL,
			list_url TEXT,
			item_count INTEGER DEFAULT 0,
			last_synced TIMESTAMP,
			user_id TEXT DEFAULT '1'
		);
		CREATE TABLE synced_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL,
			media_type TEXT NOT NULL,
			year INTEGER,
			imdb_id TEXT,
			tmdb_id TEXT,
			overseerr_id INTEGER,
			status TEXT,
			last_synced TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			poster_url TEXT,
			poster_cached_at TIMESTAMP,
			source_list_type TEXT,
			source_list_id TEXT
		);
		CREATE TABLE sync_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT UNIQUE NOT NULL,
			sync_type TEXT NOT NULL,
			in_progress INTEGER DEFAULT 1,
			start_time TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			end_time TIMESTAMP,
			status TEXT,
			list_type TEXT,
			list_id TEXT,
			pid INTEGER,
			last_heartbeat TIMESTAMP,
			total_items INTEGER DEFAULT 0,
			items_requested INTEGER DEFAULT 0,
			items_skipped INTEGER DEFAULT 0,
			items_errors INTEGER DEFAULT 0,
			error_message TEXT
		);
		CREATE TABLE sync_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			sync_id INTEGER NOT NULL,
			item_id INTEGER,
			title TEXT,
			media_type TEXT,
			year INTEGER,
			imdb_id TEXT,
			tmdb_id TEXT,
			overseerr_id INTEGER,
			status TEXT,
			list_type TEXT,
			list_id TEXT,
			processed_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			error_details TEXT,
			FOREIGN KEY (sync_id) REFERENCES sync_history(id) ON DELETE CASCADE,
			FOREIGN KEY (item_id) REFERENCES synced_items(id) ON DELETE SET NULL
		);
	`
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		t.Fatalf("create schema: %v", err)
	}
	if seed != "" {
		if _, err := db.Exec(seed); err != nil {
			db.Close()
			t.Fatalf("seed db: %v", err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close seed db: %v", err)
	}

	st, err := Open(path, "")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSyncControlLifecycle(t *testing.T) {
	st := createSyncControlTestDB(t, "")
	ctx := context.Background()

	id, err := st.StartSync(ctx, StartSyncParams{SessionID: "sess-1", SyncType: "full"})
	if err != nil {
		t.Fatalf("StartSync() error = %v", err)
	}
	if id <= 0 {
		t.Fatalf("StartSync() id = %d, want > 0", id)
	}

	cur, err := st.CurrentSync(ctx, true)
	if err != nil {
		t.Fatalf("CurrentSync() error = %v", err)
	}
	if cur == nil {
		t.Fatal("CurrentSync() = nil, want running sync")
	}
	if cur.SessionID != "sess-1" || cur.SyncType != "full" || !cur.InProgress {
		t.Fatalf("CurrentSync() = %+v, want running sess-1/full", cur)
	}
	if cur.Status == nil || *cur.Status != "running" {
		t.Fatalf("CurrentSync().Status = %v, want running", cur.Status)
	}
	if cur.StartTime == nil || !strings.Contains(*cur.StartTime, " ") || strings.Contains(*cur.StartTime, "T") {
		t.Fatalf("CurrentSync().StartTime = %v, want raw SQLite text", cur.StartTime)
	}

	if err := st.HeartbeatSync(ctx, "sess-1"); err != nil {
		t.Fatalf("HeartbeatSync() error = %v", err)
	}

	if err := st.UpdateSyncLists(ctx, "sess-1", "imdb", "imdb:u1"); err != nil {
		t.Fatalf("UpdateSyncLists() error = %v", err)
	}
	cur, err = st.CurrentSync(ctx, false)
	if err != nil {
		t.Fatalf("CurrentSync() after update error = %v", err)
	}
	if cur == nil || cur.ListType == nil || *cur.ListType != "imdb" || cur.ListID == nil || *cur.ListID != "imdb:u1" {
		t.Fatalf("CurrentSync() lists = %+v, want imdb/imdb:u1", cur)
	}

	status := "completed"
	if err := st.EndSync(ctx, "sess-1", &status); err != nil {
		t.Fatalf("EndSync() error = %v", err)
	}
	cur, err = st.CurrentSync(ctx, false)
	if err != nil {
		t.Fatalf("CurrentSync() after end error = %v", err)
	}
	if cur != nil {
		t.Fatalf("CurrentSync() after end = %+v, want nil", cur)
	}

	var (
		inProgress int
		dbStatus   *string
		endTime    *string
	)
	err = st.db.QueryRowContext(ctx, `
		SELECT in_progress, status, CAST(end_time AS TEXT)
		FROM sync_history WHERE session_id = 'sess-1'
	`).Scan(&inProgress, &dbStatus, &endTime)
	if err != nil {
		t.Fatalf("read ended sync: %v", err)
	}
	if inProgress != 0 || dbStatus == nil || *dbStatus != "completed" || endTime == nil {
		t.Fatalf("ended row = in_progress:%d status:%v end:%v, want 0/completed/set", inProgress, dbStatus, endTime)
	}
}

func TestCancelSync(t *testing.T) {
	st := createSyncControlTestDB(t, "")
	ctx := context.Background()

	if _, err := st.StartSync(ctx, StartSyncParams{SessionID: "sess-cancel", SyncType: "single"}); err != nil {
		t.Fatalf("StartSync() error = %v", err)
	}
	if err := st.CancelSync(ctx, "sess-cancel"); err != nil {
		t.Fatalf("CancelSync() error = %v", err)
	}

	cur, err := st.CurrentSync(ctx, false)
	if err != nil {
		t.Fatalf("CurrentSync() error = %v", err)
	}
	if cur != nil {
		t.Fatalf("CurrentSync() after cancel = %+v, want nil", cur)
	}

	var (
		inProgress int
		status     *string
		endTime    *string
	)
	err = st.db.QueryRowContext(ctx, `
		SELECT in_progress, status, CAST(end_time AS TEXT)
		FROM sync_history WHERE session_id = 'sess-cancel'
	`).Scan(&inProgress, &status, &endTime)
	if err != nil {
		t.Fatalf("read cancelled sync: %v", err)
	}
	if inProgress != 0 || status == nil || *status != "cancelled" || endTime == nil {
		t.Fatalf("cancelled row = in_progress:%d status:%v end:%v, want 0/cancelled/set", inProgress, status, endTime)
	}
}

func TestClearStaleSyncs(t *testing.T) {
	seed := `
		INSERT INTO sync_history
			(session_id, sync_type, in_progress, start_time, status, last_heartbeat)
		VALUES
			('sess-stale', 'full', 1, datetime('now', '-40 minutes'), 'running', datetime('now', '-30 minutes')),
			('sess-fresh', 'full', 1, datetime('now'), 'running', datetime('now')),
			('sess-done', 'full', 0, datetime('now', '-90 minutes'), 'completed', datetime('now', '-89 minutes'));
	`
	st := createSyncControlTestDB(t, seed)
	ctx := context.Background()

	cleared, err := st.ClearStaleSyncs(ctx, 15)
	if err != nil {
		t.Fatalf("ClearStaleSyncs() error = %v", err)
	}
	if cleared != 1 {
		t.Fatalf("ClearStaleSyncs() = %d, want 1", cleared)
	}

	var (
		inProgress int
		status     *string
		errorMsg   *string
		endTime    *string
	)
	err = st.db.QueryRowContext(ctx, `
		SELECT in_progress, status, error_message, CAST(end_time AS TEXT)
		FROM sync_history WHERE session_id = 'sess-stale'
	`).Scan(&inProgress, &status, &errorMsg, &endTime)
	if err != nil {
		t.Fatalf("read stale row: %v", err)
	}
	if inProgress != 0 || status == nil || *status != "interrupted" {
		t.Fatalf("stale row = in_progress:%d status:%v, want 0/interrupted", inProgress, status)
	}
	if errorMsg == nil || !strings.HasPrefix(*errorMsg, "Sync did not finish: ") {
		t.Fatalf("stale row error_message = %v, want 'Sync did not finish: ...'", errorMsg)
	}
	if endTime == nil {
		t.Fatal("stale row end_time is NULL, want set")
	}

	var freshInProgress int
	if err := st.db.QueryRowContext(ctx, `
		SELECT in_progress FROM sync_history WHERE session_id = 'sess-fresh'
	`).Scan(&freshInProgress); err != nil {
		t.Fatalf("read fresh row: %v", err)
	}
	if freshInProgress != 1 {
		t.Fatalf("fresh row in_progress = %d, want 1 (untouched)", freshInProgress)
	}

	var doneStatus *string
	if err := st.db.QueryRowContext(ctx, `
		SELECT status FROM sync_history WHERE session_id = 'sess-done'
	`).Scan(&doneStatus); err != nil {
		t.Fatalf("read completed row: %v", err)
	}
	if doneStatus == nil || *doneStatus != "completed" {
		t.Fatalf("completed row status = %v, want completed", doneStatus)
	}
}

func TestCurrentSyncDoesNotClearWhenNotAsked(t *testing.T) {
	seed := `
		INSERT INTO sync_history
			(session_id, sync_type, in_progress, start_time, status, last_heartbeat)
		VALUES
			('sess-stale', 'full', 1, datetime('now', '-40 minutes'), 'running', datetime('now', '-30 minutes'));
	`
	st := createSyncControlTestDB(t, seed)
	ctx := context.Background()

	cur, err := st.CurrentSync(ctx, false)
	if err != nil {
		t.Fatalf("CurrentSync(false) error = %v", err)
	}
	if cur == nil || cur.SessionID != "sess-stale" || !cur.InProgress {
		t.Fatalf("CurrentSync(false) = %+v, want the stale in-progress row", cur)
	}

	var inProgress int
	if err := st.db.QueryRowContext(ctx, `
		SELECT in_progress FROM sync_history WHERE session_id = 'sess-stale'
	`).Scan(&inProgress); err != nil {
		t.Fatalf("read row: %v", err)
	}
	if inProgress != 1 {
		t.Fatalf("in_progress = %d after CurrentSync(false), want 1 (no mutation)", inProgress)
	}
}

func TestCurrentSyncClearsStaleWhenAsked(t *testing.T) {
	seed := `
		INSERT INTO sync_history
			(session_id, sync_type, in_progress, start_time, status, last_heartbeat)
		VALUES
			('sess-stale', 'full', 1, datetime('now', '-40 minutes'), 'running', datetime('now', '-30 minutes'));
	`
	st := createSyncControlTestDB(t, seed)
	ctx := context.Background()

	cur, err := st.CurrentSync(ctx, true)
	if err != nil {
		t.Fatalf("CurrentSync(true) error = %v", err)
	}
	if cur != nil {
		t.Fatalf("CurrentSync(true) = %+v, want nil after clearing stale", cur)
	}

	var status *string
	if err := st.db.QueryRowContext(ctx, `
		SELECT status FROM sync_history WHERE session_id = 'sess-stale'
	`).Scan(&status); err != nil {
		t.Fatalf("read row: %v", err)
	}
	if status == nil || *status != "interrupted" {
		t.Fatalf("status after clear = %v, want interrupted", status)
	}
}

func TestCurrentSyncNone(t *testing.T) {
	st := createSyncControlTestDB(t, "")
	ctx := context.Background()

	cur, err := st.CurrentSync(ctx, true)
	if err != nil {
		t.Fatalf("CurrentSync() error = %v", err)
	}
	if cur != nil {
		t.Fatalf("CurrentSync() = %+v, want nil, nil", cur)
	}
}

func TestAddSyncItem(t *testing.T) {
	st := createSyncControlTestDB(t, `
		INSERT INTO synced_items (title, media_type) VALUES ('Arrival', 'movie');
	`)
	ctx := context.Background()

	syncID, err := st.StartSync(ctx, StartSyncParams{SessionID: "sess-item", SyncType: "single"})
	if err != nil {
		t.Fatalf("StartSync() error = %v", err)
	}
	itemID := int64(1)
	title := "Arrival"
	mediaType := "movie"
	year := int64(2016)
	status := "requested"
	listType := "imdb"
	listID := "imdb:u1"

	rowID, err := st.AddSyncItem(ctx, AddSyncItemParams{
		SyncID:    syncID,
		ItemID:    &itemID,
		Title:     &title,
		MediaType: &mediaType,
		Year:      &year,
		Status:    &status,
		ListType:  &listType,
		ListID:    &listID,
	})
	if err != nil {
		t.Fatalf("AddSyncItem() error = %v", err)
	}
	if rowID <= 0 {
		t.Fatalf("AddSyncItem() id = %d, want > 0", rowID)
	}

	var (
		dbSyncID, dbItemID *int64
		dbTitle, dbStatus  *string
		dbYear             *int64
	)
	err = st.db.QueryRowContext(ctx, `
		SELECT sync_id, item_id, title, status, year
		FROM sync_items WHERE id = ?
	`, rowID).Scan(&dbSyncID, &dbItemID, &dbTitle, &dbStatus, &dbYear)
	if err != nil {
		t.Fatalf("read sync_item: %v", err)
	}
	if dbSyncID == nil || *dbSyncID != syncID || dbItemID == nil || *dbItemID != itemID {
		t.Fatalf("sync_item sync_id/item_id = %v/%v, want %d/%d", dbSyncID, dbItemID, syncID, itemID)
	}
	if dbTitle == nil || *dbTitle != title || dbStatus == nil || *dbStatus != status || dbYear == nil || *dbYear != year {
		t.Fatalf("sync_item title/status/year = %v/%v/%v", dbTitle, dbStatus, dbYear)
	}

	// FK enforcement: an unknown sync_id is rejected.
	if _, err := st.AddSyncItem(ctx, AddSyncItemParams{SyncID: 999999, Title: &title}); err == nil {
		t.Fatal("AddSyncItem() with unknown sync_id error = nil, want FK error")
	}

	// FK enforcement: an unknown item_id is rejected.
	missingItem := int64(999999)
	if _, err := st.AddSyncItem(ctx, AddSyncItemParams{
		SyncID: syncID, ItemID: &missingItem, Title: &title,
	}); err == nil {
		t.Fatal("AddSyncItem() with unknown item_id error = nil, want FK error")
	}
}

func TestUpdateSyncListsMissingSession(t *testing.T) {
	st := createSyncControlTestDB(t, "")
	ctx := context.Background()

	err := st.UpdateSyncLists(ctx, "does-not-exist", "imdb", "imdb:u1")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateSyncLists() error = %v, want ErrNotFound", err)
	}
}

func TestSyncControlLifecycleMethodsNotFound(t *testing.T) {
	st := createSyncControlTestDB(t, "")
	ctx := context.Background()

	if err := st.HeartbeatSync(ctx, "does-not-exist"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("HeartbeatSync() error = %v, want ErrNotFound", err)
	}
	if err := st.CancelSync(ctx, "does-not-exist"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CancelSync() error = %v, want ErrNotFound", err)
	}
	if err := st.EndSync(ctx, "does-not-exist", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("EndSync() error = %v, want ErrNotFound", err)
	}
}

func TestEndSyncDefaultsToCompleted(t *testing.T) {
	st := createSyncControlTestDB(t, "")
	ctx := context.Background()

	if _, err := st.StartSync(ctx, StartSyncParams{SessionID: "sess-end", SyncType: "full"}); err != nil {
		t.Fatalf("StartSync() error = %v", err)
	}
	if err := st.EndSync(ctx, "sess-end", nil); err != nil {
		t.Fatalf("EndSync(nil) error = %v", err)
	}

	var status *string
	if err := st.db.QueryRowContext(ctx, `
		SELECT status FROM sync_history WHERE session_id = 'sess-end'
	`).Scan(&status); err != nil {
		t.Fatalf("read row: %v", err)
	}
	if status == nil || *status != "completed" {
		t.Fatalf("status = %v, want completed", status)
	}
}
