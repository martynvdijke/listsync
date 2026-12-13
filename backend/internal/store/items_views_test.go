package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func createViewsTestDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "list_sync.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open views test db: %v", err)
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
			display_name TEXT
		);
		CREATE TABLE synced_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT,
			media_type TEXT,
			year INTEGER,
			imdb_id TEXT,
			tmdb_id TEXT,
			overseerr_id INTEGER,
			status TEXT,
			last_synced TIMESTAMP,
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
			list_id TEXT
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
		t.Fatalf("create views schema: %v", err)
	}

	seed := `
		INSERT INTO lists (list_type, list_id, display_name) VALUES
			('imdb', 'ur1', 'Watchlist'),
			('trakt', '42', 'Trakt List');

		INSERT INTO synced_items
			(id, title, media_type, year, imdb_id, tmdb_id, overseerr_id, status, last_synced,
			 poster_url, source_list_type, source_list_id)
		VALUES
			(1, 'Dune', 'movie', 2021, 'tt1', '111', 10, 'requested', '2026-01-02 10:02:00', 'p1', 'imdb', 'ur1'),
			(2, 'Dune', 'movie', 2021, 'tt1', '111', NULL, 'already_available', '2026-01-03 10:00:00', NULL, 'imdb', 'ur9'),
			(3, 'Arrival', 'movie', 2016, 'tt3', '333', 30, 'already_available', '2026-01-01 10:00:00', NULL, 'trakt', '42'),
			(4, 'Severance', 'tv', 2022, 'tt4', '444', 40, 'skipped', '2026-01-04 10:00:00', 'p4', 'trakt', '42'),
			(5, 'Missing', 'movie', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL),
			(6, 'Dune', 'movie', 2021, 'tt1', '111', 99, 'requested', '2026-01-05 10:00:00', 'p6', 'imdb', 'ur1');

		INSERT INTO item_lists (item_id, list_type, list_id, synced_at) VALUES
			(1, 'imdb', 'ur1', '2026-01-01 00:00:00'),
			(1, 'trakt', '42', '2026-01-02 00:00:00'),
			(3, 'trakt', '42', '2026-01-03 00:00:00');

		INSERT INTO sync_history (id, session_id, sync_type, in_progress, start_time, end_time, status)
		VALUES
			(1, 's1', 'full', 0, '2026-01-01 10:00:00', '2026-01-01 10:05:00', 'completed'),
			(2, 's2', 'full', 1, '2026-01-02 10:00:00', NULL, 'running');

		INSERT INTO sync_items
			(id, sync_id, item_id, title, media_type, year, imdb_id, tmdb_id, overseerr_id,
			 status, list_type, list_id, processed_at, error_details)
		VALUES
			(1, 1, 1, 'Dune', 'movie', 2021, 'tt1', '111', 10, 'requested', 'imdb', 'ur1', '2026-01-01 10:01:00', NULL),
			(2, 1, NULL, 'Dark', 'tv', 2017, 'tt2', NULL, NULL, 'not_found', 'imdb', 'ur1', '2026-01-01 10:02:00', 'missing'),
			(3, 2, 3, 'Arrival', 'movie', 2016, 'tt3', '333', 30, 'already_available', 'trakt', '42', '2026-01-02 10:01:00', NULL),
			(4, 2, 1, 'Dune', 'movie', 2021, 'tt1', '111', 10, 'error', 'trakt', '42', '2026-01-02 10:02:00', 'boom'),
			(5, 2, NULL, 'Extra', 'movie', NULL, NULL, NULL, NULL, 'request_failed', NULL, NULL, '2026-01-02 10:03:00', NULL);
	`
	if _, err := db.Exec(seed); err != nil {
		t.Fatalf("seed views db: %v", err)
	}
	return path
}

func openViewsStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(createViewsTestDB(t), "")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func openEmptyViewsStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(createViewsTestDB(t), "")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.db.Exec("DELETE FROM sync_items; DELETE FROM sync_history; DELETE FROM item_lists; DELETE FROM synced_items;"); err != nil {
		t.Fatalf("clear views db: %v", err)
	}
	return st
}

func TestSyncItemsQuery(t *testing.T) {
	st := openViewsStore(t)
	ctx := context.Background()

	all, err := st.SyncItems(ctx, SyncItemsQuery{})
	if err != nil {
		t.Fatalf("SyncItems() error = %v", err)
	}
	if all.Total != 5 || len(all.Items) != 5 {
		t.Fatalf("total/items = %d/%d, want 5/5", all.Total, len(all.Items))
	}
	if all.MovieCount != 4 || all.TVCount != 1 {
		t.Errorf("movie/tv = %d/%d, want 4/1", all.MovieCount, all.TVCount)
	}
	if len(all.Sessions) != 2 || all.Sessions[0] != "s2" || all.Sessions[1] != "s1" {
		t.Errorf("sessions = %#v, want [s2 s1]", all.Sessions)
	}
	if all.LastSyncComplete == nil || *all.LastSyncComplete != "2026-01-01T10:05:00" {
		t.Errorf("last sync complete = %v", all.LastSyncComplete)
	}
	// Newest first.
	if all.Items[0].ID != 5 || all.Items[4].ID != 1 {
		t.Errorf("order = %d..%d, want 5..1", all.Items[0].ID, all.Items[4].ID)
	}
	dune := all.Items[4]
	if dune.ProcessedAt == nil || *dune.ProcessedAt != "2026-01-01T10:01:00" {
		t.Errorf("processed_at = %q, want ISO", *dune.ProcessedAt)
	}
	if dune.ItemNumber != 1 || dune.TotalItems != 2 {
		t.Errorf("item numbers = %d/%d, want 1/2", dune.ItemNumber, dune.TotalItems)
	}
	if dune.SyncSession == nil || *dune.SyncSession != "s1" {
		t.Errorf("sync session = %v", dune.SyncSession)
	}

	failures, err := st.SyncItems(ctx, SyncItemsQuery{Statuses: []string{"not_found", "error", "request_failed"}})
	if err != nil {
		t.Fatalf("SyncItems(failures) error = %v", err)
	}
	if failures.Total != 3 {
		t.Errorf("failure total = %d, want 3", failures.Total)
	}
	if failures.Items[0].ErrorDetails != nil {
		t.Errorf("Extra error_details = %v, want nil", *failures.Items[0].ErrorDetails)
	}

	search, err := st.SyncItems(ctx, SyncItemsQuery{Search: "  DUNE "})
	if err != nil {
		t.Fatalf("SyncItems(search) error = %v", err)
	}
	if search.Total != 2 {
		t.Errorf("search total = %d, want 2", search.Total)
	}

	tv, err := st.SyncItems(ctx, SyncItemsQuery{MediaType: "tv"})
	if err != nil {
		t.Fatalf("SyncItems(tv) error = %v", err)
	}
	if tv.Total != 1 || tv.Items[0].ID != 2 {
		t.Errorf("tv = %#v", tv.Items)
	}

	list, err := st.SyncItems(ctx, SyncItemsQuery{ListType: "imdb", ListID: "ur1"})
	if err != nil {
		t.Fatalf("SyncItems(list) error = %v", err)
	}
	if list.Total != 2 {
		t.Errorf("list total = %d, want 2", list.Total)
	}

	limit, offset := 2, 1
	page, err := st.SyncItems(ctx, SyncItemsQuery{Limit: &limit, Offset: &offset})
	if err != nil {
		t.Fatalf("SyncItems(paged) error = %v", err)
	}
	if len(page.Items) != 2 || page.Items[0].ID != 4 || page.Items[1].ID != 3 {
		t.Fatalf("paged ids = %d,%d, want 4,3", page.Items[0].ID, page.Items[1].ID)
	}
	if page.Total != 5 {
		t.Errorf("paged total = %d, want 5", page.Total)
	}

	zero := 0
	empty, err := st.SyncItems(ctx, SyncItemsQuery{Limit: &zero})
	if err != nil {
		t.Fatalf("SyncItems(limit 0) error = %v", err)
	}
	if len(empty.Items) != 0 || empty.Total != 5 {
		t.Errorf("limit 0 = %d items, total %d, want 0/5", len(empty.Items), empty.Total)
	}
}

func TestSyncItemsEmpty(t *testing.T) {
	st := openEmptyViewsStore(t)
	page, err := st.SyncItems(context.Background(), SyncItemsQuery{})
	if err != nil {
		t.Fatalf("SyncItems() error = %v", err)
	}
	if page.Total != 0 || page.Items == nil || len(page.Items) != 0 {
		t.Errorf("empty page = %#v", page)
	}
	if page.Sessions == nil || len(page.Sessions) != 0 {
		t.Errorf("empty sessions = %#v", page.Sessions)
	}
}

func TestRequestedItemsQuery(t *testing.T) {
	st := openViewsStore(t)
	ctx := context.Background()

	page, err := st.RequestedItems(ctx, RequestedItemsQuery{Limit: 1, Offset: 0})
	if err != nil {
		t.Fatalf("RequestedItems() error = %v", err)
	}
	if page.TotalItems != 2 || page.TotalCount != 2 {
		t.Errorf("totals = %d/%d, want 2/2", page.TotalItems, page.TotalCount)
	}
	if len(page.Items) != 1 || page.Items[0].ID != 6 {
		t.Fatalf("items = %#v, want newest id 6", page.Items)
	}

	searched, err := st.RequestedItems(ctx, RequestedItemsQuery{Search: " dune ", MediaType: "movie", Limit: 50})
	if err != nil {
		t.Fatalf("RequestedItems(search) error = %v", err)
	}
	if searched.TotalItems != 2 {
		t.Errorf("search total = %d, want 2", searched.TotalItems)
	}

	status, err := st.RequestedItems(ctx, RequestedItemsQuery{StatusFilter: "already_available", Limit: 50})
	if err != nil {
		t.Fatalf("RequestedItems(status) error = %v", err)
	}
	if status.TotalItems != 0 || status.TotalCount != 2 {
		t.Errorf("status filtered = %d/%d, want 0/2", status.TotalItems, status.TotalCount)
	}
}

func TestRequestedItemsEmpty(t *testing.T) {
	st := openEmptyViewsStore(t)
	page, err := st.RequestedItems(context.Background(), RequestedItemsQuery{Limit: 50})
	if err != nil {
		t.Fatalf("RequestedItems() error = %v", err)
	}
	if page.TotalItems != 0 || page.TotalCount != 0 || page.Items == nil || len(page.Items) != 0 {
		t.Errorf("empty requested = %#v", page)
	}
}

func TestEnrichedItemsDedupAndPaging(t *testing.T) {
	st := openViewsStore(t)
	ctx := context.Background()

	page, err := st.EnrichedItems(ctx, EnrichedItemsQuery{Page: 1, Limit: 10})
	if err != nil {
		t.Fatalf("EnrichedItems() error = %v", err)
	}
	if page.Total != 4 || len(page.Items) != 4 {
		t.Fatalf("total/items = %d/%d, want 4/4", page.Total, len(page.Items))
	}
	if page.TotalPages != 1 {
		t.Errorf("total pages = %d, want 1", page.TotalPages)
	}
	// Dedup keeps id 6 for Dune (same status priority, newer), ordered by last_synced.
	wantOrder := []int64{6, 4, 3, 5}
	for i, want := range wantOrder {
		if page.Items[i].ID != want {
			t.Errorf("item[%d] id = %d, want %d", i, page.Items[i].ID, want)
		}
	}
	dune := page.Items[0]
	if dune.TMDbID != int64(111) {
		t.Errorf("tmdb_id = %#v, want int 111", dune.TMDbID)
	}
	if dune.PosterURL == nil || *dune.PosterURL != "p6" {
		t.Errorf("poster = %v, want p6", dune.PosterURL)
	}
	if dune.ListSources == nil || len(dune.ListSources) != 1 || dune.ListSources[0].ListType != "imdb" || dune.ListSources[0].ListID != "ur1" {
		t.Errorf("dune list sources = %#v", dune.ListSources)
	}
	arrival := page.Items[2]
	if len(arrival.ListSources) != 1 || arrival.ListSources[0].DisplayName == nil || *arrival.ListSources[0].DisplayName != "Trakt List" {
		t.Errorf("arrival list sources = %#v", arrival.ListSources)
	}
	missing := page.Items[3]
	if missing.ListSources == nil || len(missing.ListSources) != 0 {
		t.Errorf("missing list sources = %#v", missing.ListSources)
	}

	second, err := st.EnrichedItems(ctx, EnrichedItemsQuery{Page: 2, Limit: 2})
	if err != nil {
		t.Fatalf("EnrichedItems(page 2) error = %v", err)
	}
	if len(second.Items) != 2 || second.Items[0].ID != 3 || second.Items[1].ID != 5 {
		t.Fatalf("page 2 = %#v", second.Items)
	}

	filtered, err := st.EnrichedItems(ctx, EnrichedItemsQuery{
		Page:             1,
		Limit:            10,
		ListType:         "imdb",
		ListID:           "ur1",
		NormalizedListID: NormalizeListID("imdb", "https://www.imdb.com/list/ur1/"),
	})
	if err != nil {
		t.Fatalf("EnrichedItems(filter) error = %v", err)
	}
	if filtered.Total != 1 || len(filtered.Items) != 1 || filtered.Items[0].ID != 6 {
		t.Fatalf("filtered = %#v", filtered)
	}
}

func TestEnrichedItemsEmpty(t *testing.T) {
	st := openEmptyViewsStore(t)
	page, err := st.EnrichedItems(context.Background(), EnrichedItemsQuery{Page: 1, Limit: 50})
	if err != nil {
		t.Fatalf("EnrichedItems() error = %v", err)
	}
	if page.Total != 0 || page.Items == nil || len(page.Items) != 0 || page.TotalPages != 0 {
		t.Errorf("empty enriched = %#v", page)
	}
}

func TestNormalizeListID(t *testing.T) {
	cases := []struct {
		listType string
		input    string
		want     string
	}{
		{"imdb", "https://www.imdb.com/list/ls123456789/", "ls123456789"},
		{"imdb", "https://www.imdb.com/user/ur35378749/watchlist", "ur35378749"},
		{"trakt", "https://trakt.tv/lists/42/", "trakt.tv/lists/42"},
	}
	for _, tc := range cases {
		if got := NormalizeListID(tc.listType, tc.input); got != tc.want {
			t.Errorf("NormalizeListID(%q, %q) = %q, want %q", tc.listType, tc.input, got, tc.want)
		}
	}
}
