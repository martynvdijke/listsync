package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"
)

// createSyncHistoryTestDB builds a temp database with the real sync_history
// and sync_items column set, seeds it, and opens a Store against it.
func createSyncHistoryTestDB(t *testing.T, seed string) *Store {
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
			error_details TEXT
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

// seedSyncHistory returns the fixture and the timestamps used to build it, so
// tests can derive date ranges and recent-window expectations.
func seedSyncHistory() (seed string, tA, tB, tC, tD time.Time) {
	now := time.Now().UTC()
	format := func(value time.Time) string {
		return value.UTC().Format("2006-01-02 15:04:05")
	}
	tA = now.Add(-2 * time.Hour)
	tB = now.Add(-3 * 24 * time.Hour)
	tC = now.Add(-10 * 24 * time.Hour)
	tD = now.Add(-40 * 24 * time.Hour)

	seed = fmt.Sprintf(`
		INSERT INTO sync_history
			(session_id, sync_type, in_progress, start_time, end_time, status, list_type, list_id, total_items)
		VALUES
			('sess-full', 'full', 0, '%s', '%s', 'completed', 'imdb', 'imdb:ur1,trakt:99', 4),
			('sess-single', 'single', 1, '%s', NULL, NULL, 'letterboxd', 'letterboxd:x', 2),
			('sess-empty', 'full', 0, '%s', '%s', 'completed', NULL, 'imdb:ls123', 2),
			('sess-old', 'single', 0, '%s', '%s', 'completed', 'trakt', 'trakt:77', 1);

		INSERT INTO sync_items
			(sync_id, title, media_type, year, status, list_type, list_id, processed_at, error_details)
		VALUES
			(1, 'Arrival', 'movie', 2016, 'requested', 'imdb', 'ur1', '%s', NULL),
			(1, 'Dune', 'movie', 2020, 'available', 'imdb', 'ur1', '%s', NULL),
			(1, 'Ghost', 'tv', NULL, 'not_found', 'trakt', '99', '%s', NULL),
			(1, 'Broken', 'movie', 2019, 'request_failed', 'trakt', '99', '%s', 'timeout'),
			(2, 'Pending', 'movie', 2024, 'already_requested', 'letterboxd', 'x', '%s', NULL),
			(2, 'Skipped', 'tv', 2021, 'skipped', 'letterboxd', 'x', '%s', NULL);
	`,
		format(tA), format(tA.Add(60*time.Second)),
		format(tB),
		format(tC), format(tC.Add(30*time.Second)),
		format(tD), format(tD.Add(10*time.Second)),
		format(tA.Add(10*time.Second)),
		format(tA.Add(20*time.Second)),
		format(tA.Add(30*time.Second)),
		format(tA.Add(40*time.Second)),
		format(tB.Add(5*time.Second)),
		format(tB.Add(10*time.Second)),
	)
	return seed, tA, tB, tC, tD
}

func TestSyncSessionsLimitOffsetAndFilters(t *testing.T) {
	seed, _, tB, tC, _ := seedSyncHistory()
	st := createSyncHistoryTestDB(t, seed)
	ctx := context.Background()

	page, err := st.SyncSessions(ctx, SyncSessionsQuery{Limit: 10})
	if err != nil {
		t.Fatalf("SyncSessions() error = %v", err)
	}
	if page.Total != 4 || len(page.Sessions) != 4 {
		t.Fatalf("SyncSessions() total/len = %d/%d, want 4/4", page.Total, len(page.Sessions))
	}
	wantOrder := []string{"sess-full", "sess-single", "sess-empty", "sess-old"}
	for i, want := range wantOrder {
		if page.Sessions[i].ID != want {
			t.Fatalf("session[%d].ID = %q, want %q", i, page.Sessions[i].ID, want)
		}
	}

	page, err = st.SyncSessions(ctx, SyncSessionsQuery{Limit: 2, Offset: 1})
	if err != nil {
		t.Fatalf("SyncSessions() paged error = %v", err)
	}
	if page.Total != 4 || len(page.Sessions) != 2 {
		t.Fatalf("paged total/len = %d/%d, want 4/2", page.Total, len(page.Sessions))
	}
	if page.Sessions[0].ID != "sess-single" || page.Sessions[1].ID != "sess-empty" {
		t.Fatalf("paged sessions = %q, %q", page.Sessions[0].ID, page.Sessions[1].ID)
	}
	if page.Limit != 2 || page.Offset != 1 {
		t.Fatalf("page limit/offset = %d/%d, want 2/1", page.Limit, page.Offset)
	}

	page, err = st.SyncSessions(ctx, SyncSessionsQuery{Limit: 10, SyncType: "full"})
	if err != nil {
		t.Fatalf("SyncSessions() full error = %v", err)
	}
	if page.Total != 2 || len(page.Sessions) != 2 {
		t.Fatalf("full total/len = %d/%d, want 2/2", page.Total, len(page.Sessions))
	}
	if page.Sessions[0].ID != "sess-full" || page.Sessions[1].ID != "sess-empty" {
		t.Fatalf("full sessions = %q, %q", page.Sessions[0].ID, page.Sessions[1].ID)
	}

	page, err = st.SyncSessions(ctx, SyncSessionsQuery{
		Limit:     10,
		StartDate: tC.Format("2006-01-02"),
		EndDate:   tB.Format("2006-01-02"),
	})
	if err != nil {
		t.Fatalf("SyncSessions() date error = %v", err)
	}
	if page.Total != 2 || len(page.Sessions) != 2 {
		t.Fatalf("date total/len = %d/%d, want 2/2", page.Total, len(page.Sessions))
	}
	if page.Sessions[0].ID != "sess-single" || page.Sessions[1].ID != "sess-empty" {
		t.Fatalf("date sessions = %q, %q", page.Sessions[0].ID, page.Sessions[1].ID)
	}
}

func TestSyncSessionByID(t *testing.T) {
	seed, _, _, _, _ := seedSyncHistory()
	st := createSyncHistoryTestDB(t, seed)
	ctx := context.Background()

	session, err := st.SyncSessionByID(ctx, "sess-full")
	if err != nil {
		t.Fatalf("SyncSessionByID() error = %v", err)
	}
	if session.ID != "sess-full" || session.Type != "full" || session.Status != "completed" {
		t.Fatalf("session header = %#v", session)
	}
	if session.TotalItems != 4 || session.ProcessedItems != 4 {
		t.Fatalf("total/processed = %d/%d, want 4/4", session.TotalItems, session.ProcessedItems)
	}
	if session.Duration == nil || *session.Duration != 60 {
		t.Fatalf("duration = %#v, want 60", session.Duration)
	}
	if session.TotalTimeSeconds == nil || *session.TotalTimeSeconds != 60 {
		t.Fatalf("total_time_seconds = %#v, want 60", session.TotalTimeSeconds)
	}
	wantResults := SyncSessionResults{Requested: 1, AlreadyAvailable: 1, NotFound: 1, Error: 1}
	if session.Results != wantResults {
		t.Fatalf("results = %#v, want %#v", session.Results, wantResults)
	}
	if len(session.Items) != 4 {
		t.Fatalf("len(items) = %d, want 4", len(session.Items))
	}
	first := session.Items[0]
	if first.Title != "Arrival" || first.Status != "requested" {
		t.Fatalf("first item = %#v", first)
	}
	if first.ProgressNumber != 1 || first.ProgressTotal != 4 {
		t.Fatalf("first progress = %d/%d, want 1/4", first.ProgressNumber, first.ProgressTotal)
	}
	if first.Year == nil || *first.Year != 2016 {
		t.Fatalf("first year = %#v, want 2016", first.Year)
	}
	if first.Timestamp == nil {
		t.Fatal("first timestamp is nil")
	}
	if first.MediaType != "movie" {
		t.Fatalf("first media type = %q", first.MediaType)
	}
	last := session.Items[3]
	if last.ProgressNumber != 4 || last.ProgressTotal != 4 || last.ErrorDetails == nil || *last.ErrorDetails != "timeout" {
		t.Fatalf("last item = %#v", last)
	}
	if len(session.Lists) != 2 ||
		session.Lists[0].Type != "imdb" || session.Lists[0].ID != "ur1" ||
		session.Lists[1].Type != "trakt" || session.Lists[1].ID != "99" {
		t.Fatalf("lists = %#v", session.Lists)
	}
	for _, list := range session.Lists {
		if list.URL != nil || list.ItemCount != 0 {
			t.Fatalf("list defaults = %#v", list)
		}
	}
	if len(session.Errors) != 1 || session.Errors[0].Title != "Broken" ||
		session.Errors[0].Error != "timeout" || session.Errors[0].Timestamp == nil {
		t.Fatalf("errors = %#v", session.Errors)
	}
	if len(session.NotFoundItems) != 1 || session.NotFoundItems[0] != "Ghost" {
		t.Fatalf("not_found_items = %#v", session.NotFoundItems)
	}

	inProgress, err := st.SyncSessionByID(ctx, "sess-single")
	if err != nil {
		t.Fatalf("SyncSessionByID(single) error = %v", err)
	}
	if inProgress.Status != "in_progress" || inProgress.EndTimestamp != nil ||
		inProgress.Duration != nil || inProgress.TotalTimeSeconds != nil {
		t.Fatalf("in-progress session = %#v", inProgress)
	}
	if inProgress.Results.AlreadyRequested != 1 || inProgress.Results.Skipped != 1 {
		t.Fatalf("in-progress results = %#v", inProgress.Results)
	}
	if len(inProgress.Lists) != 1 || inProgress.Lists[0].Type != "letterboxd" || inProgress.Lists[0].ID != "x" {
		t.Fatalf("in-progress lists = %#v", inProgress.Lists)
	}

	fallback, err := st.SyncSessionByID(ctx, "sess-empty")
	if err != nil {
		t.Fatalf("SyncSessionByID(empty) error = %v", err)
	}
	if fallback.TotalItems != 2 || fallback.ProcessedItems != 0 || len(fallback.Items) != 0 {
		t.Fatalf("fallback session counts = %#v", fallback)
	}
	if len(fallback.Lists) != 1 || fallback.Lists[0].Type != "imdb" || fallback.Lists[0].ID != "ls123" {
		t.Fatalf("fallback lists = %#v", fallback.Lists)
	}
	if fallback.Duration == nil || *fallback.Duration != 30 {
		t.Fatalf("fallback duration = %#v, want 30", fallback.Duration)
	}

	if _, err := st.SyncSessionByID(ctx, "does-not-exist"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SyncSessionByID(missing) error = %v, want ErrNotFound", err)
	}
}

func TestSyncHistoryStats(t *testing.T) {
	seed, _, _, _, _ := seedSyncHistory()
	st := createSyncHistoryTestDB(t, seed)

	stats, err := st.SyncHistoryStats(context.Background())
	if err != nil {
		t.Fatalf("SyncHistoryStats() error = %v", err)
	}
	if stats.TotalSessions != 4 || stats.FullSyncs != 2 || stats.SingleSyncs != 2 {
		t.Fatalf("session counts = %#v", stats)
	}
	if stats.TotalItemsProcessed != 6 {
		t.Fatalf("total_items_processed = %d, want 6", stats.TotalItemsProcessed)
	}
	if stats.TotalRequested != 1 {
		t.Fatalf("total_requested = %d, want 1", stats.TotalRequested)
	}
	if stats.TotalErrors != 2 {
		t.Fatalf("total_errors = %d, want 2", stats.TotalErrors)
	}
	if math.Abs(stats.SuccessRate-66.67) > 0.001 {
		t.Fatalf("success_rate = %v, want 66.67", stats.SuccessRate)
	}
	if math.Abs(stats.AvgItemsPerSync-1.5) > 0.001 {
		t.Fatalf("avg_items_per_sync = %v, want 1.5", stats.AvgItemsPerSync)
	}
	if stats.AvgDurationSeconds == nil || math.Abs(*stats.AvgDurationSeconds-33.33) > 0.001 {
		t.Fatalf("avg_duration_seconds = %#v, want 33.33", stats.AvgDurationSeconds)
	}
	wantRecent := SyncHistoryRecentStats{Last24H: 1, Last7D: 2, Last30D: 3}
	if stats.RecentStats != wantRecent {
		t.Fatalf("recent_stats = %#v, want %#v", stats.RecentStats, wantRecent)
	}
	if len(stats.MostSyncedLists) != 3 {
		t.Fatalf("most_synced_lists = %#v, want 3 entries", stats.MostSyncedLists)
	}
	counts := make(map[string]int)
	for _, entry := range stats.MostSyncedLists {
		counts[entry.List] = entry.Count
	}
	for _, want := range []string{"imdb:ur1", "trakt:99", "letterboxd:x"} {
		if counts[want] != 1 {
			t.Fatalf("most_synced_lists[%q] = %d, want 1 (all: %#v)", want, counts[want], stats.MostSyncedLists)
		}
	}
}

func TestSyncHistoryStatsEmpty(t *testing.T) {
	st := createSyncHistoryTestDB(t, "")
	stats, err := st.SyncHistoryStats(context.Background())
	if err != nil {
		t.Fatalf("SyncHistoryStats() error = %v", err)
	}
	if stats.TotalSessions != 0 || stats.MostSyncedLists == nil {
		t.Fatalf("empty stats = %#v", stats)
	}
	if len(stats.MostSyncedLists) != 0 {
		t.Fatalf("empty most_synced_lists = %#v, want empty", stats.MostSyncedLists)
	}
}

func TestSyncSessionJSONKeys(t *testing.T) {
	seed, _, _, _, _ := seedSyncHistory()
	st := createSyncHistoryTestDB(t, seed)

	session, err := st.SyncSessionByID(context.Background(), "sess-full")
	if err != nil {
		t.Fatalf("SyncSessionByID() error = %v", err)
	}
	encoded, err := json.Marshal(session)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}

	wantKeys := []string{
		"id", "type", "start_timestamp", "end_timestamp", "duration", "version",
		"total_items", "processed_items", "lists", "results", "items", "errors",
		"not_found_items", "average_time_ms", "total_time_seconds", "status",
	}
	if len(decoded) != len(wantKeys) {
		t.Fatalf("session JSON keys = %v, want %v", sortedKeys(decoded), wantKeys)
	}
	for _, key := range wantKeys {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("session JSON missing key %q (got %v)", key, sortedKeys(decoded))
		}
	}

	var results map[string]json.RawMessage
	if err := json.Unmarshal(decoded["results"], &results); err != nil {
		t.Fatalf("decode results: %v", err)
	}
	wantResults := []string{"requested", "already_available", "already_requested", "skipped", "not_found", "error"}
	if len(results) != len(wantResults) {
		t.Fatalf("results keys = %v, want %v", sortedKeys(results), wantResults)
	}
	for _, key := range wantResults {
		if _, ok := results[key]; !ok {
			t.Fatalf("results JSON missing key %q (got %v)", key, sortedKeys(results))
		}
	}

	// Slices must render as [] rather than null.
	for _, key := range []string{"lists", "items", "errors", "not_found_items"} {
		if string(decoded[key]) == "null" {
			t.Fatalf("%q rendered as null", key)
		}
	}
}

func sortedKeys(values map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	for i := 0; i < len(keys); i++ {
		for j := i + 1; j < len(keys); j++ {
			if keys[j] < keys[i] {
				keys[i], keys[j] = keys[j], keys[i]
			}
		}
	}
	return keys
}
