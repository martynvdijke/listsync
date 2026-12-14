package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// oldSchemaDDL simulates a database from an earlier release: the original
// columns only, before Python's later ALTER TABLE additions. It deliberately
// omits fcm_tokens so missing-table repair is exercised at the same time.
const oldSchemaDDL = `
CREATE TABLE lists (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	list_type TEXT NOT NULL,
	list_id TEXT NOT NULL,
	list_url TEXT,
	item_count INTEGER DEFAULT 0,
	last_synced TIMESTAMP,
	UNIQUE(list_type, list_id)
);
CREATE TABLE synced_items (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	title TEXT NOT NULL,
	media_type TEXT NOT NULL,
	year INTEGER,
	imdb_id TEXT,
	overseerr_id INTEGER,
	status TEXT,
	last_synced TIMESTAMP DEFAULT CURRENT_TIMESTAMP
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
	processed_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE cached_images (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	image_url TEXT NOT NULL UNIQUE,
	local_path TEXT,
	image_data BLOB,
	mime_type TEXT,
	file_size INTEGER,
	cached_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
	last_accessed TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);
INSERT INTO lists (id, list_type, list_id, item_count) VALUES (1, 'imdb', 'top', 250);
INSERT INTO synced_items (id, title, media_type, year, imdb_id)
	VALUES (1, 'The Shawshank Redemption', 'movie', 1994, 'tt0111161');
INSERT INTO sync_history (id, session_id, sync_type, status) VALUES (1, 'sess-old', 'full', 'completed');
INSERT INTO sync_items (id, sync_id, item_id, title, media_type, status)
	VALUES (1, 1, 1, 'The Shawshank Redemption', 'movie', 'requested');
INSERT INTO cached_images (id, image_url) VALUES (1, 'https://example.test/poster.jpg');
`

type columnSpec struct {
	name       string
	columnType string
	defaultVal string
}

func pragmaColumns(t *testing.T, db *sql.DB, table string) map[string]columnSpec {
	t.Helper()
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		t.Fatalf("PRAGMA table_info(%s): %v", table, err)
	}
	defer rows.Close()
	columns := make(map[string]columnSpec)
	for rows.Next() {
		var (
			cid        int
			name       string
			columnType string
			notNull    int
			defaultVal sql.NullString
			primary    int
		)
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultVal, &primary); err != nil {
			t.Fatalf("scan table_info(%s): %v", table, err)
		}
		columns[name] = columnSpec{name: name, columnType: columnType, defaultVal: defaultVal.String}
	}
	return columns
}

func TestOpenUpgradesOlderSchemaColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open old db: %v", err)
	}
	if _, err := db.Exec(oldSchemaDDL); err != nil {
		t.Fatalf("create old schema: %v", err)
	}
	_ = db.Close()

	schemaUpgradeAlters.Store(0)
	st, err := Open(path, "")
	if err != nil {
		t.Fatalf("Open() old db error = %v", err)
	}
	defer st.Close()
	if added := schemaUpgradeAlters.Load(); added == 0 {
		t.Fatal("Open() added no columns to the old schema")
	}

	check, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("reopen for checks: %v", err)
	}
	defer check.Close()

	want := map[string][]columnSpec{
		"lists": {
			{"user_id", "TEXT", "'1'"},
			{"poster_url", "TEXT", ""},
			{"poster_cached_at", "TIMESTAMP", ""},
		},
		"synced_items": {
			{"tmdb_id", "TEXT", ""},
			{"poster_url", "TEXT", ""},
			{"poster_cached_at", "TIMESTAMP", ""},
			{"source_list_type", "TEXT", ""},
			{"source_list_id", "TEXT", ""},
		},
		"sync_history": {{"last_heartbeat", "TIMESTAMP", ""}},
		"sync_items":   {{"error_details", "TEXT", ""}},
		"cached_images": {
			{"source", "TEXT", ""},
			{"width", "INTEGER", ""},
			{"height", "INTEGER", ""},
		},
	}
	for table, specs := range want {
		columns := pragmaColumns(t, check, table)
		for _, spec := range specs {
			got, ok := columns[spec.name]
			if !ok {
				t.Errorf("%s.%s missing after upgrade", table, spec.name)
				continue
			}
			if got.columnType != spec.columnType {
				t.Errorf("%s.%s type = %q, want %q", table, spec.name, got.columnType, spec.columnType)
			}
			if got.defaultVal != spec.defaultVal {
				t.Errorf("%s.%s default = %q, want %q", table, spec.name, got.defaultVal, spec.defaultVal)
			}
		}
	}

	// A live query touching every upgraded column must work, and the old row
	// values must be untouched.
	var (
		listID, listType string
		itemCount        int
		userID           sql.NullString
		posterURL        sql.NullString
	)
	if err := check.QueryRow(`
		SELECT list_id, list_type, item_count, user_id, poster_url
		FROM lists WHERE id = 1`).Scan(&listID, &listType, &itemCount, &userID, &posterURL); err != nil {
		t.Fatalf("query upgraded lists columns: %v", err)
	}
	if listID != "top" || listType != "imdb" || itemCount != 250 || userID.String != "1" {
		t.Fatalf("lists row changed: id=%q type=%q count=%d user=%q", listID, listType, itemCount, userID.String)
	}

	var title string
	var year sql.NullInt64
	var tmdbID, sourceType sql.NullString
	if err := check.QueryRow(`
		SELECT title, year, tmdb_id, source_list_type FROM synced_items WHERE id = 1`).
		Scan(&title, &year, &tmdbID, &sourceType); err != nil {
		t.Fatalf("query upgraded synced_items columns: %v", err)
	}
	if title != "The Shawshank Redemption" || !year.Valid || year.Int64 != 1994 {
		t.Fatalf("synced_items row changed: title=%q year=%v", title, year)
	}

	var heartbeat sql.NullString
	if err := check.QueryRow("SELECT last_heartbeat FROM sync_history WHERE id = 1").Scan(&heartbeat); err != nil {
		t.Fatalf("query last_heartbeat: %v", err)
	}
	var details sql.NullString
	if err := check.QueryRow("SELECT error_details FROM sync_items WHERE id = 1").Scan(&details); err != nil {
		t.Fatalf("query error_details: %v", err)
	}
	var width sql.NullInt64
	if err := check.QueryRow("SELECT width, height, source FROM cached_images WHERE id = 1").
		Scan(&width, new(sql.NullInt64), new(sql.NullString)); err != nil {
		t.Fatalf("query cached_images columns: %v", err)
	}
	rows, err := check.Query("SELECT token, user_email FROM fcm_tokens")
	if err != nil {
		t.Fatalf("fcm_tokens table was not created: %v", err)
	}
	_ = rows.Close()

	assertSchemaObjects(t, path)
}

func TestOpenCurrentSchemaPerformsNoColumnUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "current.db")
	first, err := Open(path, "")
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	ctx := context.Background()
	if err := first.SaveList(ctx, SaveListParams{
		ListType: "imdb", ListID: "top", ListURL: "https://www.imdb.com/chart/top", UserID: "7",
	}); err != nil {
		t.Fatalf("SaveList: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}

	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open for schema_version: %v", err)
	}
	var before int
	if err := db.QueryRow("PRAGMA schema_version").Scan(&before); err != nil {
		t.Fatalf("read schema_version: %v", err)
	}
	_ = db.Close()

	schemaUpgradeAlters.Store(0)
	second, err := Open(path, "")
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	defer second.Close()
	if added := schemaUpgradeAlters.Load(); added != 0 {
		t.Fatalf("second Open performed %d column ALTERs, want 0", added)
	}

	db, err = sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("reopen for schema_version: %v", err)
	}
	defer db.Close()
	var after int
	if err := db.QueryRow("PRAGMA schema_version").Scan(&after); err != nil {
		t.Fatalf("read schema_version: %v", err)
	}
	if after != before {
		t.Fatalf("schema_version changed on idempotent Open: %d -> %d", before, after)
	}

	lists, err := second.Lists(ctx)
	if err != nil {
		t.Fatalf("Lists: %v", err)
	}
	if len(lists) != 1 || lists[0].UserID != "7" {
		t.Fatalf("lists after reopen = %#v", lists)
	}
}
