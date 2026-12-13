package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"path/filepath"
	"sort"
	"testing"
)

// createAnalyticsTestDB builds the real ListSync tables the analytics queries
// read. It is deliberately separate from createTestDatabase, whose simplified
// schema lacks the reporting columns (source_list_*, display_name, sync_items).
func createAnalyticsTestDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "list_sync.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open analytics test db: %v", err)
	}
	defer db.Close()

	schema := `
		CREATE TABLE lists (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			list_type TEXT NOT NULL,
			list_id TEXT NOT NULL,
			list_url TEXT,
			item_count INTEGER DEFAULT 0,
			last_synced TIMESTAMP,
			poster_url TEXT,
			poster_cached_at TIMESTAMP,
			display_name TEXT NOT NULL,
			UNIQUE(list_type, list_id)
		);
		CREATE TABLE overseerr_users (
			id TEXT PRIMARY KEY,
			display_name TEXT NOT NULL,
			email TEXT,
			avatar TEXT,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			last_synced TIMESTAMP DEFAULT CURRENT_TIMESTAMP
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
		CREATE TABLE item_lists (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			item_id INTEGER NOT NULL,
			list_type TEXT NOT NULL,
			list_id TEXT NOT NULL,
			synced_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(item_id, list_type, list_id)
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
		t.Fatalf("create analytics schema: %v", err)
	}

	seed := `
		INSERT INTO lists (list_type, list_id, list_url, display_name)
		VALUES ('imdb', 'ur1', 'https://www.imdb.com/user/ur1/watchlist', 'My Watchlist'),
		       ('trakt', '42', 'https://trakt.tv/lists/42', 'Trakt List'),
		       ('imdb', 'ur2', 'https://www.imdb.com/user/ur2/watchlist', 'Second Watchlist');

		INSERT INTO overseerr_users (id, display_name) VALUES ('1', 'Martijn');

		INSERT INTO synced_items
			(id, title, media_type, year, imdb_id, overseerr_id, status, last_synced,
			 source_list_type, source_list_id)
		VALUES
			(1, 'Arrival', 'movie', 2016, 'tt2543164', 55, 'requested', '2026-11-03 12:00:00', 'imdb', 'ur1'),
			(2, 'Arrival', 'movie', 2016, 'tt2543164', NULL, 'already_available', '2026-11-04 12:00:00', 'imdb', 'ur9'),
			(3, 'Dune', 'movie', 2021, 'tt1160419', NULL, 'already_requested', '2026-11-02 12:00:00', 'imdb', 'ur1'),
			(4, 'Dune', 'movie', 2021, 'tt1160419', 77, 'already_requested', '2026-11-01 12:00:00', 'trakt', '42'),
			(5, 'Severance', 'tv', 2022, 'tt11280740', 56, 'available', '2026-11-01 12:00:00', 'trakt', '42'),
			(6, 'Severance', 'tv', 2022, 'tt11280740', 56, 'skipped', '2026-11-05 12:00:00', 'trakt', '42'),
			(7, 'Dark', 'tv', 2017, 'tt5753856', NULL, 'not_found', '2026-11-03 12:00:00', 'trakt', '42'),
			(8, 'Dark', 'tv', 2017, 'tt5753856', NULL, 'error', '2026-11-06 12:00:00', 'trakt', '42'),
			(9, 'Missing', 'movie', NULL, NULL, NULL, NULL, '2026-11-07 12:00:00', NULL, NULL),
			(10, 'Extra', 'movie', 2024, NULL, NULL, 'requested', '2026-11-08 12:00:00', 'trakt', '99');

		INSERT INTO item_lists (item_id, list_type, list_id, synced_at) VALUES
			(1, 'imdb', 'ur1', '2026-11-01 00:00:00'),
			(1, 'trakt', '42', '2026-11-02 00:00:00'),
			(2, 'imdb', 'ur9', '2026-11-02 00:00:00'),
			(3, 'imdb', 'ur1', '2026-11-02 00:00:00');

		INSERT INTO sync_history (id, session_id, sync_type, in_progress, start_time, end_time, status)
		VALUES (1, '20261108_100000_old', 'full', 0, '2026-11-08 10:00:00', '2026-11-08 10:05:00', 'completed'),
		       (2, '20261109_100000_new', 'full', 1, '2026-11-09 10:00:00', NULL, 'running');

		INSERT INTO sync_items (sync_id, title, media_type, status) VALUES
			(2, 'Dune', 'movie', 'requested'),
			(2, 'Dune', 'movie', 'requested'),
			(2, 'Arrival', 'movie', 'requested'),
			(2, 'Arrival', 'movie', 'requested'),
			(2, 'Arrival', 'movie', 'requested'),
			(2, 'Dark', 'tv', 'error'),
			(2, 'Extra', 'movie', 'request_failed'),
			(1, 'Old', 'movie', 'not_found');
	`
	if _, err := db.Exec(seed); err != nil {
		t.Fatalf("seed analytics db: %v", err)
	}
	return path
}

func openAnalyticsStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(createAnalyticsTestDB(t), "")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSyncStats(t *testing.T) {
	st := openAnalyticsStore(t)

	stats, err := st.SyncStats(context.Background())
	if err != nil {
		t.Fatalf("SyncStats() error = %v", err)
	}

	if stats.TotalProcessed != 6 {
		t.Errorf("TotalProcessed = %d, want 6", stats.TotalProcessed)
	}
	if stats.SuccessfulItems != 4 {
		t.Errorf("SuccessfulItems = %d, want 4", stats.SuccessfulItems)
	}
	if stats.TotalRequested != 2 {
		t.Errorf("TotalRequested = %d, want 2", stats.TotalRequested)
	}
	// Three sync_items rows match not_found/error/request_failed across both sessions.
	if stats.TotalErrors != 3 {
		t.Errorf("TotalErrors = %d, want 3", stats.TotalErrors)
	}
	if want := 4.0 / 6.0 * 100; math.Abs(stats.SuccessRate-want) > 1e-9 {
		t.Errorf("SuccessRate = %v, want %v", stats.SuccessRate, want)
	}
	// Dune x2 and Arrival x3 within the newest session (id 2).
	if stats.DuplicatesInCurrentSync != 3 {
		t.Errorf("DuplicatesInCurrentSync = %d, want 3", stats.DuplicatesInCurrentSync)
	}
	if stats.LastUpdated == nil || *stats.LastUpdated != "2026-11-08 10:05:00" {
		t.Errorf("LastUpdated = %v, want the newest completed end_time", stats.LastUpdated)
	}

	wantBreakdown := SyncStatsBreakdown{
		NewlyRequested:   2,
		AlreadyRequested: 1,
		Available:        1,
		Skipped:          0,
		Errors:           3,
	}
	if stats.Breakdown != wantBreakdown {
		t.Errorf("Breakdown = %#v, want %#v", stats.Breakdown, wantBreakdown)
	}

	encoded, err := json.Marshal(stats)
	if err != nil {
		t.Fatalf("marshal SyncStats: %v", err)
	}
	assertJSONKeys(t, encoded,
		"total_processed", "successful_items", "total_requested", "total_errors",
		"success_rate", "duplicates_in_current_sync", "last_updated", "breakdown",
	)
	var payload struct {
		Breakdown map[string]json.RawMessage `json:"breakdown"`
	}
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("unmarshal SyncStats: %v", err)
	}
	assertMapKeys(t, payload.Breakdown,
		"newly_requested", "already_requested", "available", "skipped", "errors",
	)
}

func TestDataQuality(t *testing.T) {
	st := openAnalyticsStore(t)

	quality, err := st.DataQuality(context.Background())
	if err != nil {
		t.Fatalf("DataQuality() error = %v", err)
	}

	if quality.TotalRawItems != 10 {
		t.Errorf("TotalRawItems = %d, want 10", quality.TotalRawItems)
	}
	if quality.TotalUniqueItems != 6 {
		t.Errorf("TotalUniqueItems = %d, want 6", quality.TotalUniqueItems)
	}
	if quality.DuplicatesFound != 4 {
		t.Errorf("DuplicatesFound = %d, want 4", quality.DuplicatesFound)
	}
	if quality.UniqueSuccessCount != 3 {
		t.Errorf("UniqueSuccessCount = %d, want 3", quality.UniqueSuccessCount)
	}
	if quality.UniqueFailureCount != 1 {
		t.Errorf("UniqueFailureCount = %d, want 1", quality.UniqueFailureCount)
	}
	if want := 50.0; math.Abs(quality.SuccessRate-want) > 1e-9 {
		t.Errorf("SuccessRate = %v, want %v", quality.SuccessRate, want)
	}

	wantStatuses := map[string]int{
		"requested":         2,
		"already_available": 1,
		"already_requested": 2,
		"available":         1,
		"skipped":           1,
		"not_found":         1,
		"error":             1,
		"":                  1, // the NULL status row
	}
	if len(quality.StatusBreakdown) != len(wantStatuses) {
		t.Errorf("StatusBreakdown = %#v, want %#v", quality.StatusBreakdown, wantStatuses)
	}
	for status, want := range wantStatuses {
		if got := quality.StatusBreakdown[status]; got != want {
			t.Errorf("StatusBreakdown[%q] = %d, want %d", status, got, want)
		}
	}

	// Ties on count break by title ascending: the four duplicated titles, then
	// the first alphabetically of the singletons.
	wantDuplicated := [][2]interface{}{
		{"Arrival", 2},
		{"Dark", 2},
		{"Dune", 2},
		{"Severance", 2},
		{"Extra", 1},
	}
	if len(quality.MostDuplicated) != len(wantDuplicated) {
		t.Fatalf("MostDuplicated = %#v, want %#v", quality.MostDuplicated, wantDuplicated)
	}
	for i, want := range wantDuplicated {
		got := quality.MostDuplicated[i]
		if got[0] != want[0] || got[1] != want[1] {
			t.Errorf("MostDuplicated[%d] = %#v, want %#v", i, got, want)
		}
	}
}

func TestStatusBreakdown(t *testing.T) {
	st := openAnalyticsStore(t)

	breakdown, err := st.StatusBreakdown(context.Background())
	if err != nil {
		t.Fatalf("StatusBreakdown() error = %v", err)
	}

	if breakdown.Successful.Count != 4 {
		t.Errorf("Successful.Count = %d, want 4", breakdown.Successful.Count)
	}
	if want := []string{"already_available", "already_requested", "available", "requested"}; !equalStrings(breakdown.Successful.Statuses, want) {
		t.Errorf("Successful.Statuses = %v, want %v", breakdown.Successful.Statuses, want)
	}
	if breakdown.Failed.Count != 1 {
		t.Errorf("Failed.Count = %d, want 1", breakdown.Failed.Count)
	}
	if want := []string{"not_found", "error"}; !equalStrings(breakdown.Failed.Statuses, want) {
		t.Errorf("Failed.Statuses = %v, want %v", breakdown.Failed.Statuses, want)
	}
	if breakdown.Other.Count != 1 {
		t.Errorf("Other.Count = %d, want 1 (the NULL status)", breakdown.Other.Count)
	}
	if want := []string{""}; !equalStrings(breakdown.Other.Statuses, want) {
		t.Errorf("Other.Statuses = %v, want %v", breakdown.Other.Statuses, want)
	}
}

func TestItemsFiltersAndPagination(t *testing.T) {
	st := openAnalyticsStore(t)

	all, err := st.Items(context.Background(), ItemsQuery{Page: 1, Limit: 2})
	if err != nil {
		t.Fatalf("Items() error = %v", err)
	}
	if all.Total != 10 || all.TotalPages != 5 || all.Page != 1 || all.Limit != 2 {
		t.Errorf("pagination = total %d pages %d page %d limit %d, want 10/5/1/2",
			all.Total, all.TotalPages, all.Page, all.Limit)
	}
	if len(all.Items) != 2 {
		t.Fatalf("len(Items) = %d, want 2", len(all.Items))
	}
	// Newest last_synced first; NULL last_synced would sort last in SQLite DESC.
	if all.Items[0].Title != "Extra" || all.Items[1].Title != "Missing" {
		t.Errorf("first page titles = %q, %q; want Extra, Missing", all.Items[0].Title, all.Items[1].Title)
	}
	if all.Items[0].ListSources == nil || len(all.Items[0].ListSources) != 1 {
		t.Fatalf("Extra list_sources = %#v, want the source_list fallback", all.Items[0].ListSources)
	}
	if src := all.Items[0].ListSources[0]; src.ListType != "trakt" || src.ListID != "99" || src.DisplayName != nil {
		t.Errorf("Extra list source = %#v, want trakt/99 with nil display_name", src)
	}
	if all.Items[1].ListSources == nil || len(all.Items[1].ListSources) != 0 {
		t.Errorf("Missing list_sources = %#v, want empty non-nil", all.Items[1].ListSources)
	}

	encoded, err := json.Marshal(all)
	if err != nil {
		t.Fatalf("marshal ItemsPage: %v", err)
	}
	assertJSONKeys(t, encoded, "items", "total", "page", "limit", "total_pages")
	var payload struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("unmarshal ItemsPage: %v", err)
	}
	if len(payload.Items) != 2 {
		t.Fatalf("decoded items = %d, want 2", len(payload.Items))
	}
	assertMapKeys(t, payload.Items[0],
		"id", "title", "media_type", "year", "imdb_id", "overseerr_id",
		"status", "last_synced", "list_sources",
	)

	requested, err := st.Items(context.Background(), ItemsQuery{Page: 1, Limit: 50, Status: "requested"})
	if err != nil {
		t.Fatalf("Items(status) error = %v", err)
	}
	if requested.Total != 2 || len(requested.Items) != 2 {
		t.Fatalf("requested total = %d items = %d, want 2/2", requested.Total, len(requested.Items))
	}
	if requested.Items[0].Title != "Extra" || requested.Items[1].Title != "Arrival" {
		t.Errorf("requested titles = %q, %q; want Extra, Arrival", requested.Items[0].Title, requested.Items[1].Title)
	}
	// Arrival's item_lists rows are newest first, with display_name resolved
	// from the lists table (and nil when the list row is missing).
	if got := requested.Items[1].ListSources; len(got) != 2 ||
		got[0].ListType != "trakt" || got[1].ListType != "imdb" {
		t.Fatalf("Arrival list_sources = %#v, want trakt then imdb", got)
	}
	if name := requested.Items[1].ListSources[0].DisplayName; name == nil || *name != "Trakt List" {
		t.Errorf("Arrival trakt display_name = %v, want Trakt List", name)
	}
	if name := requested.Items[1].ListSources[1].DisplayName; name == nil || *name != "My Watchlist" {
		t.Errorf("Arrival imdb display_name = %v, want My Watchlist", name)
	}

	tv, err := st.Items(context.Background(), ItemsQuery{Page: 1, Limit: 10, MediaType: "tv"})
	if err != nil {
		t.Fatalf("Items(media_type) error = %v", err)
	}
	if tv.Total != 4 || len(tv.Items) != 4 {
		t.Errorf("tv total = %d items = %d, want 4/4", tv.Total, len(tv.Items))
	}

	search, err := st.Items(context.Background(), ItemsQuery{Page: 1, Limit: 10, Search: "  ARR "})
	if err != nil {
		t.Fatalf("Items(search) error = %v", err)
	}
	if search.Total != 2 || len(search.Items) != 2 {
		t.Errorf("search total = %d items = %d, want 2/2", search.Total, len(search.Items))
	}
	for _, item := range search.Items {
		if item.Title != "Arrival" {
			t.Errorf("search returned %q, want Arrival", item.Title)
		}
	}

	empty, err := st.Items(context.Background(), ItemsQuery{Page: 9, Limit: 2, Status: "requested"})
	if err != nil {
		t.Fatalf("Items(empty page) error = %v", err)
	}
	if empty.TotalPages != 1 || len(empty.Items) != 0 || empty.Items == nil {
		t.Errorf("empty page = %#v, want non-nil empty items and 1 page", empty)
	}
}

func assertJSONKeys(t *testing.T, encoded []byte, want ...string) {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &raw); err != nil {
		t.Fatalf("unmarshal JSON object: %v", err)
	}
	assertMapKeys(t, raw, want...)
}

func assertMapKeys(t *testing.T, raw map[string]json.RawMessage, want ...string) {
	t.Helper()
	got := make([]string, 0, len(raw))
	for key := range raw {
		got = append(got, key)
	}
	sort.Strings(got)
	sortedWant := append([]string(nil), want...)
	sort.Strings(sortedWant)
	if !equalStrings(got, sortedWant) {
		t.Fatalf("JSON keys = %v, want %v", got, sortedWant)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
