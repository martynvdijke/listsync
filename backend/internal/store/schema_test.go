package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// expectedTables is every table Python's init_database/create_settings_tables
// creates. The Go schema must produce the same set.
var expectedTables = []string{
	"lists",
	"synced_items",
	"sync_interval",
	"item_lists",
	"sync_history",
	"sync_items",
	"overseerr_users",
	"cached_images",
	"app_settings",
	"setup_status",
	"fcm_tokens",
	"audit_log",
}

var expectedIndexes = []string{
	"idx_item_lists_item_id",
	"idx_item_lists_list",
	"idx_sync_history_in_progress",
	"idx_sync_history_session_id",
	"idx_sync_history_start_time",
	"idx_sync_items_sync_id",
	"idx_sync_items_item_id",
	"idx_sync_items_processed_at",
	"idx_cached_images_url",
	"idx_cached_images_accessed",
	"idx_cached_images_source",
	"idx_fcm_tokens_user",
	"idx_audit_log_created_at",
	"idx_audit_log_actor",
	"idx_audit_log_action",
	"idx_audit_log_entity",
	"idx_audit_log_ip",
}

// fullListsDDL is the lists table as Python leaves it after its ALTER
// migrations; used to simulate a database created before Go took over.
const fullListsDDL = `
	CREATE TABLE lists (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		list_type TEXT NOT NULL,
		list_id TEXT NOT NULL,
		list_url TEXT,
		item_count INTEGER DEFAULT 0,
		last_synced TIMESTAMP,
		poster_url TEXT,
		poster_cached_at TIMESTAMP,
		user_id TEXT DEFAULT '1',
		UNIQUE(list_type, list_id)
	)
`

func sqliteNames(t *testing.T, path, kind string) map[string]bool {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open for sqlite_master: %v", err)
	}
	defer db.Close()

	rows, err := db.Query("SELECT name FROM sqlite_master WHERE type = ?", kind)
	if err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	defer rows.Close()

	names := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan sqlite_master: %v", err)
		}
		names[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate sqlite_master: %v", err)
	}
	return names
}

func assertSchemaObjects(t *testing.T, path string) {
	t.Helper()
	tables := sqliteNames(t, path, "table")
	for _, name := range expectedTables {
		if !tables[name] {
			t.Errorf("missing table %q", name)
		}
	}
	indexes := sqliteNames(t, path, "index")
	// The UNIQUE constraints also create auto-indexes; only the explicit ones
	// are expected by name.
	for _, name := range expectedIndexes {
		if !indexes[name] {
			t.Errorf("missing index %q", name)
		}
	}
}

func TestOpenCreatesCompleteSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fresh.db")

	st, err := Open(path, "")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	assertSchemaObjects(t, path)

	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open seeded db: %v", err)
	}
	defer db.Close()

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM setup_status WHERE id = 1").Scan(&count); err != nil {
		t.Fatalf("query setup_status: %v", err)
	}
	if count != 1 {
		t.Fatalf("setup_status id=1 row count = %d, want 1", count)
	}
}

func TestOpenTwiceIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "twice.db")

	first, err := Open(path, "")
	if err != nil {
		t.Fatalf("first Open() error = %v", err)
	}
	ctx := context.Background()
	if err := first.SaveList(ctx, SaveListParams{
		ListType: "imdb",
		ListID:   "ls123",
		ListURL:  "https://www.imdb.com/list/ls123",
		UserID:   "1",
	}); err != nil {
		t.Fatalf("SaveList() error = %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}

	second, err := Open(path, "")
	if err != nil {
		t.Fatalf("second Open() error = %v", err)
	}
	defer second.Close()

	lists, err := second.Lists(ctx)
	if err != nil {
		t.Fatalf("Lists() error = %v", err)
	}
	if len(lists) != 1 || lists[0].ListID != "ls123" {
		t.Fatalf("lists after reopen = %#v", lists)
	}
	assertSchemaObjects(t, path)
}

func TestOpenKeepsDataFromPreCreatedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preexisting.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := db.Exec(fullListsDDL); err != nil {
		t.Fatalf("create lists: %v", err)
	}
	if _, err := db.Exec(`
		INSERT INTO lists (list_type, list_id, list_url, item_count, user_id)
		VALUES ('trakt', '123', 'https://trakt.tv/lists/123', 7, '2')
	`); err != nil {
		t.Fatalf("seed lists: %v", err)
	}
	_ = db.Close()

	st, err := Open(path, "")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer st.Close()

	lists, err := st.Lists(context.Background())
	if err != nil {
		t.Fatalf("Lists() error = %v", err)
	}
	if len(lists) != 1 || lists[0].ListID != "123" || lists[0].ItemCount != 7 || lists[0].UserID != "2" {
		t.Fatalf("lists = %#v", lists)
	}
	assertSchemaObjects(t, path)
}

func TestOpenRepairsDatabaseWithOnlyListsTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "partial.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := db.Exec(fullListsDDL); err != nil {
		t.Fatalf("create lists: %v", err)
	}
	if _, err := db.Exec("INSERT INTO lists (list_type, list_id, user_id) VALUES ('imdb', 'ls9', '3')"); err != nil {
		t.Fatalf("seed lists: %v", err)
	}
	_ = db.Close()

	st, err := Open(path, "")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer st.Close()

	// Every other table now exists...
	assertSchemaObjects(t, path)

	// ...and the pre-existing row is untouched.
	lists, err := st.Lists(context.Background())
	if err != nil {
		t.Fatalf("Lists() error = %v", err)
	}
	if len(lists) != 1 || lists[0].ListID != "ls9" || lists[0].UserID != "3" {
		t.Fatalf("lists = %#v", lists)
	}

	// A repaired database is also usable through a table that just appeared.
	if _, err := st.SyncInterval(context.Background()); err != nil {
		t.Fatalf("SyncInterval() on repaired schema error = %v", err)
	}
}
