package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// createSyncEngineTestDB builds a temp database with the real lists,
// synced_items (including the ALTER-added tmdb_id poster columns) and
// item_lists tables, applies an optional seed, and opens a Store against it.
func createSyncEngineTestDB(t *testing.T, seed string) *Store {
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
			user_id TEXT DEFAULT '1',
			poster_url TEXT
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
			FOREIGN KEY (item_id) REFERENCES synced_items(id) ON DELETE CASCADE,
			UNIQUE(item_id, list_type, list_id)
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

func TestShouldSyncItem(t *testing.T) {
	seed := `
		INSERT INTO synced_items (title, media_type, overseerr_id, last_synced) VALUES
			('Fresh', 'movie', 10, datetime('now', '-1 hours')),
			('Old', 'movie', 11, datetime('now', '-72 hours')),
			('NullWindow', 'movie', 12, NULL);
	`
	st := createSyncEngineTestDB(t, seed)
	ctx := context.Background()

	cases := []struct {
		name      string
		overseerr int64
		want      bool
	}{
		{"absent", 99, true},
		{"within 48h", 10, false},
		{"older than 48h", 11, true},
		{"null last_synced", 12, true},
	}
	for _, tc := range cases {
		got, err := st.ShouldSyncItem(ctx, tc.overseerr)
		if err != nil {
			t.Fatalf("%s: ShouldSyncItem(%d) error = %v", tc.name, tc.overseerr, err)
		}
		if got != tc.want {
			t.Fatalf("%s: ShouldSyncItem(%d) = %v, want %v", tc.name, tc.overseerr, got, tc.want)
		}
	}
}

func TestSaveSyncResultInsertThenUpdateByOverseerrID(t *testing.T) {
	st := createSyncEngineTestDB(t, "")
	ctx := context.Background()

	overseerr := int64(42)
	imdb := "tt0133093"
	tmdb := "603"
	year := int64(1999)
	sources := []SyncSourceList{
		{ListType: "imdb", ListID: "ls1", UserID: "2"},
		{ListType: "trakt", ListID: "users/x/lists/y", UserID: "3"},
	}
	p := SaveSyncResultParams{
		Title: "The Matrix", MediaType: "movie", Year: &year,
		IMDBID: &imdb, TMDBID: &tmdb, OverseerrID: &overseerr,
		Status: "requested", Sources: sources,
	}

	id, err := st.SaveSyncResult(ctx, p)
	if err != nil {
		t.Fatalf("SaveSyncResult(insert) error = %v", err)
	}
	if id <= 0 {
		t.Fatalf("SaveSyncResult(insert) id = %d, want > 0", id)
	}

	var (
		title, status, dbTMDB          *string
		sourceType, sourceID, lastSync *string
		dbOverseerr                    *int64
	)
	err = st.db.QueryRowContext(ctx, `
		SELECT title, status, tmdb_id, source_list_type, source_list_id,
		       overseerr_id, CAST(last_synced AS TEXT)
		FROM synced_items WHERE id = ?
	`, id).Scan(&title, &status, &dbTMDB, &sourceType, &sourceID, &dbOverseerr, &lastSync)
	if err != nil {
		t.Fatalf("read synced item: %v", err)
	}
	if title == nil || *title != "The Matrix" || status == nil || *status != "requested" {
		t.Fatalf("title/status = %v/%v", title, status)
	}
	if dbTMDB == nil || *dbTMDB != tmdb {
		t.Fatalf("tmdb_id = %v, want %q", dbTMDB, tmdb)
	}
	if sourceType == nil || *sourceType != "trakt" || sourceID == nil || *sourceID != "users/x/lists/y" {
		t.Fatalf("source list = %v/%v, want last source trakt/users/x/lists/y", sourceType, sourceID)
	}
	if dbOverseerr == nil || *dbOverseerr != overseerr || lastSync == nil {
		t.Fatalf("overseerr_id/last_synced = %v/%v", dbOverseerr, lastSync)
	}

	if got := countItemLists(t, st, id); got != 2 {
		t.Fatalf("item_lists rows = %d, want 2", got)
	}

	// Second save matches by overseerr_id and updates in place.
	p.Title = "The Matrix (updated)"
	p.Status = "available"
	p.Sources = []SyncSourceList{{ListType: "imdb", ListID: "ls1", UserID: "2"}}
	id2, err := st.SaveSyncResult(ctx, p)
	if err != nil {
		t.Fatalf("SaveSyncResult(update) error = %v", err)
	}
	if id2 != id {
		t.Fatalf("SaveSyncResult(update) id = %d, want %d", id2, id)
	}

	var (
		updatedTitle, updatedStatus *string
		updatedSource               *string
	)
	err = st.db.QueryRowContext(ctx, `
		SELECT title, status, source_list_id FROM synced_items WHERE id = ?
	`, id).Scan(&updatedTitle, &updatedStatus, &updatedSource)
	if err != nil {
		t.Fatalf("reread synced item: %v", err)
	}
	if updatedTitle == nil || *updatedTitle != "The Matrix (updated)" || updatedStatus == nil || *updatedStatus != "available" {
		t.Fatalf("updated title/status = %v/%v", updatedTitle, updatedStatus)
	}
	if updatedSource == nil || *updatedSource != "ls1" {
		t.Fatalf("updated source_list_id = %v, want ls1", updatedSource)
	}
	if got := countItemLists(t, st, id); got != 2 {
		t.Fatalf("item_lists rows after re-save = %d, want 2 (INSERT OR IGNORE)", got)
	}
}

func TestSaveSyncResultMatchesImdbAndTMDB(t *testing.T) {
	ctx := context.Background()

	t.Run("imdb", func(t *testing.T) {
		st := createSyncEngineTestDB(t, "")
		imdb := "tt0111161"
		idA, err := st.SaveSyncResult(ctx, SaveSyncResultParams{
			Title: "First", MediaType: "movie", IMDBID: &imdb, Status: "requested",
		})
		if err != nil {
			t.Fatalf("SaveSyncResult(first) error = %v", err)
		}
		idB, err := st.SaveSyncResult(ctx, SaveSyncResultParams{
			Title: "Second", MediaType: "movie", IMDBID: &imdb, Status: "requested",
		})
		if err != nil {
			t.Fatalf("SaveSyncResult(second) error = %v", err)
		}
		if idA != idB {
			t.Fatalf("imdb match ids = %d/%d, want same row", idA, idB)
		}
	})

	t.Run("tmdb", func(t *testing.T) {
		st := createSyncEngineTestDB(t, "")
		tmdb := "278"
		idA, err := st.SaveSyncResult(ctx, SaveSyncResultParams{
			Title: "First", MediaType: "movie", TMDBID: &tmdb, Status: "requested",
		})
		if err != nil {
			t.Fatalf("SaveSyncResult(first) error = %v", err)
		}
		idB, err := st.SaveSyncResult(ctx, SaveSyncResultParams{
			Title: "Second", MediaType: "movie", TMDBID: &tmdb, Status: "requested",
		})
		if err != nil {
			t.Fatalf("SaveSyncResult(second) error = %v", err)
		}
		if idA != idB {
			t.Fatalf("tmdb match ids = %d/%d, want same row", idA, idB)
		}
	})
}

func TestSaveSyncResultSkippedPreservesLastSynced(t *testing.T) {
	st := createSyncEngineTestDB(t, "")
	ctx := context.Background()

	overseerr := int64(7)
	p := SaveSyncResultParams{
		Title: "Existing", MediaType: "movie", OverseerrID: &overseerr, Status: "requested",
	}
	id, err := st.SaveSyncResult(ctx, p)
	if err != nil {
		t.Fatalf("SaveSyncResult(insert) error = %v", err)
	}
	if _, err := st.db.ExecContext(ctx,
		"UPDATE synced_items SET last_synced = '2020-01-02 03:04:05' WHERE id = ?", id); err != nil {
		t.Fatalf("pin last_synced: %v", err)
	}

	p.Title = "Existing (skipped)"
	p.Status = "skipped"
	id2, err := st.SaveSyncResult(ctx, p)
	if err != nil {
		t.Fatalf("SaveSyncResult(skipped) error = %v", err)
	}
	if id2 != id {
		t.Fatalf("skipped id = %d, want %d", id2, id)
	}

	var (
		title, status, lastSynced *string
	)
	err = st.db.QueryRowContext(ctx, `
		SELECT title, status, CAST(last_synced AS TEXT) FROM synced_items WHERE id = ?
	`, id).Scan(&title, &status, &lastSynced)
	if err != nil {
		t.Fatalf("read skipped item: %v", err)
	}
	if title == nil || *title != "Existing (skipped)" || status == nil || *status != "skipped" {
		t.Fatalf("skipped title/status = %v/%v", title, status)
	}
	if lastSynced == nil || *lastSynced != "2020-01-02 03:04:05" {
		t.Fatalf("skipped last_synced = %v, want unchanged 2020-01-02 03:04:05", lastSynced)
	}

	// A skipped status for an unknown item inserts it with CURRENT_TIMESTAMP.
	other := int64(8)
	newID, err := st.SaveSyncResult(ctx, SaveSyncResultParams{
		Title: "New skipped", MediaType: "movie", OverseerrID: &other, Status: "skipped",
	})
	if err != nil {
		t.Fatalf("SaveSyncResult(skipped insert) error = %v", err)
	}
	if newID <= 0 || newID == id {
		t.Fatalf("skipped insert id = %d, want a new row", newID)
	}
	var insertedLastSynced *string
	if err := st.db.QueryRowContext(ctx, `
		SELECT CAST(last_synced AS TEXT) FROM synced_items WHERE id = ?
	`, newID).Scan(&insertedLastSynced); err != nil {
		t.Fatalf("read skipped insert: %v", err)
	}
	if insertedLastSynced == nil {
		t.Fatal("skipped insert last_synced is NULL, want CURRENT_TIMESTAMP")
	}
}

func TestGetListUserID(t *testing.T) {
	seed := `
		INSERT INTO lists (list_type, list_id, user_id) VALUES
			('imdb', 'ls123', '5'),
			('trakt', 'users/u/lists/l', ''),
			('imdb', 'ls999', NULL);
	`
	st := createSyncEngineTestDB(t, seed)
	ctx := context.Background()

	cases := []struct {
		name     string
		listType string
		listID   string
		want     string
	}{
		{"bare id", "imdb", "ls123", "5"},
		{"url form", "imdb", "https://www.imdb.com/list/ls123/", "5"},
		{"other type bare", "trakt", "users/u/lists/l", ""},
		{"null user", "imdb", "ls999", ""},
		{"absent", "imdb", "ls000", ""},
	}
	for _, tc := range cases {
		got, err := st.GetListUserID(ctx, tc.listType, tc.listID)
		if err != nil {
			t.Fatalf("%s: GetListUserID() error = %v", tc.name, err)
		}
		if got != tc.want {
			t.Fatalf("%s: GetListUserID(%q,%q) = %q, want %q", tc.name, tc.listType, tc.listID, got, tc.want)
		}
	}
}

func TestUpdateListSyncInfo(t *testing.T) {
	seed := `
		INSERT INTO lists (list_type, list_id, item_count) VALUES
			('imdb', 'ls123', 0),
			('imdb', 'https://www.imdb.com/list/ls123/', 0),
			('trakt', 'users/u/lists/other', 0);
	`
	st := createSyncEngineTestDB(t, seed)
	ctx := context.Background()

	// URL form matches both stored IMDb rows.
	if err := st.UpdateListSyncInfo(ctx, "imdb", "https://www.imdb.com/list/ls123/", 7); err != nil {
		t.Fatalf("UpdateListSyncInfo() error = %v", err)
	}

	rows, err := st.db.QueryContext(ctx, `
		SELECT item_count, CAST(last_synced AS TEXT)
		FROM lists WHERE list_type = 'imdb' ORDER BY id
	`)
	if err != nil {
		t.Fatalf("read imdb lists: %v", err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var (
			itemCount  int64
			lastSynced *string
		)
		if err := rows.Scan(&itemCount, &lastSynced); err != nil {
			t.Fatalf("scan list: %v", err)
		}
		if itemCount != 7 {
			t.Fatalf("item_count = %d, want 7", itemCount)
		}
		if lastSynced == nil {
			t.Fatal("last_synced is NULL, want CURRENT_TIMESTAMP")
		}
		seen++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate lists: %v", err)
	}
	if seen != 2 {
		t.Fatalf("imdb rows checked = %d, want 2", seen)
	}

	// No match is not an error.
	if err := st.UpdateListSyncInfo(ctx, "imdb", "ls-does-not-exist", 3); err != nil {
		t.Fatalf("UpdateListSyncInfo(no match) error = %v", err)
	}
}

func TestUpdateItemPosterURL(t *testing.T) {
	seed := `
		INSERT INTO synced_items (title, media_type) VALUES ('Arrival', 'movie');
	`
	st := createSyncEngineTestDB(t, seed)
	ctx := context.Background()

	if err := st.UpdateItemPosterURL(ctx, 1, "https://img.example/poster.jpg"); err != nil {
		t.Fatalf("UpdateItemPosterURL() error = %v", err)
	}

	var (
		posterURL      *string
		posterCachedAt *string
	)
	err := st.db.QueryRowContext(ctx, `
		SELECT poster_url, CAST(poster_cached_at AS TEXT)
		FROM synced_items WHERE id = 1
	`).Scan(&posterURL, &posterCachedAt)
	if err != nil {
		t.Fatalf("read item: %v", err)
	}
	if posterURL == nil || *posterURL != "https://img.example/poster.jpg" {
		t.Fatalf("poster_url = %v", posterURL)
	}
	if posterCachedAt == nil {
		t.Fatal("poster_cached_at is NULL, want CURRENT_TIMESTAMP")
	}

	// Python's UPDATE is a silent no-op for an unknown id.
	if err := st.UpdateItemPosterURL(ctx, 999999, "https://img.example/other.jpg"); err != nil {
		t.Fatalf("UpdateItemPosterURL(unknown) error = %v", err)
	}
}

func countItemLists(t *testing.T, st *Store, itemID int64) int {
	t.Helper()
	var count int
	if err := st.db.QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM item_lists WHERE item_id = ?", itemID).Scan(&count); err != nil {
		t.Fatalf("count item_lists: %v", err)
	}
	return count
}
