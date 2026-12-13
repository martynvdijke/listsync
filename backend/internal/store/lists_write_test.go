package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// createListWriteTestDB creates a temp SQLite database with the full Python
// column set for the lists and overseerr_users tables and returns its path.
func createListWriteTestDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "list_sync.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open test db: %v", err)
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
			user_id TEXT DEFAULT '1',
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
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	return path
}

func seedListWriteDB(t *testing.T, path, seed string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open seed db: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(seed); err != nil {
		t.Fatalf("seed db: %v", err)
	}
}

func openListWriteStore(t *testing.T, path string) *Store {
	t.Helper()
	st, err := Open(path, "")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSaveListInsertAndUpsert(t *testing.T) {
	path := createListWriteTestDB(t)
	st := openListWriteStore(t, path)
	ctx := context.Background()

	if err := st.SaveList(ctx, SaveListParams{
		ListType: "imdb",
		ListID:   "https://www.imdb.com/list/ls123/",
		ListURL:  "https://www.imdb.com/list/ls123/",
		UserID:   "2",
	}); err != nil {
		t.Fatalf("SaveList() insert error = %v", err)
	}

	var count int
	var storedID, storedURL, userID string
	var itemCount int
	if err := st.db.QueryRowContext(ctx,
		"SELECT COUNT(*), list_id, list_url, item_count, user_id FROM lists",
	).Scan(&count, &storedID, &storedURL, &itemCount, &userID); err != nil {
		t.Fatalf("read inserted list: %v", err)
	}
	if count != 1 {
		t.Fatalf("row count = %d, want 1", count)
	}
	if storedID != "https://www.imdb.com/list/ls123" {
		t.Fatalf("stored list_id = %q", storedID)
	}
	if storedURL != "https://www.imdb.com/list/ls123/" {
		t.Fatalf("stored list_url = %q", storedURL)
	}
	if itemCount != 0 || userID != "2" {
		t.Fatalf("item_count/user_id = %d/%q, want 0/2", itemCount, userID)
	}

	// Re-saving by the bare ID must match the URL row canonically, update it in
	// place, keep a single row, and leave the stored list_id form untouched.
	if err := st.SaveList(ctx, SaveListParams{
		ListType: "imdb",
		ListID:   "ls123",
		ListURL:  "https://example.test/new-url",
		UserID:   "5",
	}); err != nil {
		t.Fatalf("SaveList() upsert error = %v", err)
	}

	var rowID int64
	if err := st.db.QueryRowContext(ctx,
		"SELECT COUNT(*), list_id, list_url, item_count, user_id FROM lists",
	).Scan(&count, &storedID, &storedURL, &itemCount, &userID); err != nil {
		t.Fatalf("read upserted list: %v", err)
	}
	if count != 1 {
		t.Fatalf("row count after upsert = %d, want 1", count)
	}
	if storedID != "https://www.imdb.com/list/ls123" {
		t.Fatalf("stored list_id after upsert = %q, want unchanged", storedID)
	}
	if storedURL != "https://example.test/new-url" {
		t.Fatalf("stored list_url after upsert = %q", storedURL)
	}
	if itemCount != 0 || userID != "5" {
		t.Fatalf("after upsert item_count/user_id = %d/%q, want 0/5", itemCount, userID)
	}
	if err := st.db.QueryRowContext(ctx, "SELECT id FROM lists").Scan(&rowID); err != nil {
		t.Fatalf("read row id: %v", err)
	}

	// A bare-ID insert, then an upsert via that list's full URL, must also
	// collapse onto the existing row.
	if err := st.SaveList(ctx, SaveListParams{
		ListType: "imdb", ListID: "ls999", ListURL: "https://www.imdb.com/list/ls999/", UserID: "1",
	}); err != nil {
		t.Fatalf("SaveList() second insert error = %v", err)
	}
	if err := st.SaveList(ctx, SaveListParams{
		ListType: "imdb", ListID: "https://www.imdb.com/list/ls999/", ListURL: "https://updated", UserID: "9",
	}); err != nil {
		t.Fatalf("SaveList() second upsert error = %v", err)
	}
	if err := st.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM lists WHERE list_type = 'imdb' AND (list_id = 'ls999' OR list_id = 'https://www.imdb.com/list/ls999')",
	).Scan(&count); err != nil {
		t.Fatalf("count ls999 rows: %v", err)
	}
	if count != 1 {
		t.Fatalf("ls999 rows = %d, want 1", count)
	}
	var lsUser string
	if err := st.db.QueryRowContext(ctx, "SELECT user_id FROM lists WHERE list_id = 'ls999'").Scan(&lsUser); err != nil {
		t.Fatalf("read ls999 user: %v", err)
	}
	if lsUser != "9" {
		t.Fatalf("ls999 user = %q, want 9", lsUser)
	}
}

func TestUpdateListUserMatchesFullURLAndDuplicates(t *testing.T) {
	path := createListWriteTestDB(t)
	seedListWriteDB(t, path, `
		INSERT INTO lists (list_type, list_id, list_url, item_count, user_id) VALUES
			('imdb', 'ls123', 'https://www.imdb.com/list/ls123/', 0, '1'),
			('imdb', 'https://www.imdb.com/list/ls123/', 'https://www.imdb.com/list/ls123/', 0, '1');
	`)
	st := openListWriteStore(t, path)
	ctx := context.Background()

	updated, err := st.UpdateListUser(ctx, "imdb", "https://www.imdb.com/list/ls123/", "7")
	if err != nil {
		t.Fatalf("UpdateListUser() error = %v", err)
	}
	if !updated {
		t.Fatal("UpdateListUser() = false, want true")
	}
	var count int
	if err := st.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM lists WHERE user_id = '7'",
	).Scan(&count); err != nil {
		t.Fatalf("count updated rows: %v", err)
	}
	if count != 2 {
		t.Fatalf("rows with user 7 = %d, want 2 (both duplicate rows)", count)
	}

	updated, err = st.UpdateListUser(ctx, "trakt", "does-not-exist", "7")
	if err != nil {
		t.Fatalf("UpdateListUser() missing error = %v", err)
	}
	if updated {
		t.Fatal("UpdateListUser() missing = true, want false")
	}
}

func TestDeleteListExactMatch(t *testing.T) {
	path := createListWriteTestDB(t)
	seedListWriteDB(t, path, `
		INSERT INTO lists (list_type, list_id, list_url, item_count, user_id) VALUES
			('imdb', 'ls123', 'https://www.imdb.com/list/ls123/', 0, '1'),
			('imdb', 'https://www.imdb.com/list/ls123/', 'https://www.imdb.com/list/ls123/', 0, '1');
	`)
	st := openListWriteStore(t, path)
	ctx := context.Background()

	deleted, err := st.DeleteList(ctx, "imdb", "ls123")
	if err != nil {
		t.Fatalf("DeleteList() error = %v", err)
	}
	if !deleted {
		t.Fatal("DeleteList() = false, want true")
	}
	var remaining int
	if err := st.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM lists").Scan(&remaining); err != nil {
		t.Fatalf("count lists: %v", err)
	}
	if remaining != 1 {
		t.Fatalf("remaining rows = %d, want 1 (URL row must survive)", remaining)
	}

	// Exact, case-sensitive matching: the bare ID is gone now.
	deleted, err = st.DeleteList(ctx, "imdb", "ls123")
	if err != nil {
		t.Fatalf("DeleteList() repeat error = %v", err)
	}
	if deleted {
		t.Fatal("DeleteList() repeat = true, want false")
	}
	deleted, err = st.DeleteList(ctx, "imdb", "LS123")
	if err != nil {
		t.Fatalf("DeleteList() uppercase error = %v", err)
	}
	if deleted {
		t.Fatal("DeleteList() uppercase = true, want false (no normalisation)")
	}

	deleted, err = st.DeleteList(ctx, "imdb", "https://www.imdb.com/list/ls123/")
	if err != nil {
		t.Fatalf("DeleteList() URL error = %v", err)
	}
	if !deleted {
		t.Fatal("DeleteList() URL = false, want true")
	}
	deleted, err = st.DeleteList(ctx, "imdb", "https://www.imdb.com/list/ls123/")
	if err != nil {
		t.Fatalf("DeleteList() final error = %v", err)
	}
	if deleted {
		t.Fatal("DeleteList() final = true, want false")
	}
}

func TestSeerrUsersOrderingAndRawTimestamps(t *testing.T) {
	path := createListWriteTestDB(t)
	seedListWriteDB(t, path, `
		INSERT INTO overseerr_users (id, display_name, email, avatar, created_at, last_synced) VALUES
			('10', 'Ten', 'ten@example.test', 'https://img/ten.png', '2025-12-31 00:00:00', '2026-01-02 03:04:05'),
			('2', 'Two', NULL, NULL, '2025-12-31 00:00:00', NULL);
	`)
	st := openListWriteStore(t, path)

	users, err := st.SeerrUsers(context.Background())
	if err != nil {
		t.Fatalf("SeerrUsers() error = %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("len(users) = %d, want 2", len(users))
	}
	if users[0].ID != "2" || users[1].ID != "10" {
		t.Fatalf("order = %q, %q; want 2 then 10", users[0].ID, users[1].ID)
	}
	if users[0].DisplayName != "Two" {
		t.Fatalf("users[0].DisplayName = %q", users[0].DisplayName)
	}
	if users[0].Email != nil || users[0].Avatar != nil || users[0].LastSynced != nil {
		t.Fatalf("users[0] nullable fields = %#v", users[0])
	}
	if users[1].Email == nil || *users[1].Email != "ten@example.test" {
		t.Fatalf("users[1].Email = %#v", users[1].Email)
	}
	if users[1].Avatar == nil || *users[1].Avatar != "https://img/ten.png" {
		t.Fatalf("users[1].Avatar = %#v", users[1].Avatar)
	}
	if users[1].LastSynced == nil || *users[1].LastSynced != "2026-01-02 03:04:05" {
		t.Fatalf("users[1].LastSynced = %#v, want raw SQLite text", users[1].LastSynced)
	}
}

func TestSeerrUsersEmptyIsNonNil(t *testing.T) {
	path := createListWriteTestDB(t)
	st := openListWriteStore(t, path)

	users, err := st.SeerrUsers(context.Background())
	if err != nil {
		t.Fatalf("SeerrUsers() error = %v", err)
	}
	if users == nil {
		t.Fatal("SeerrUsers() = nil, want non-nil empty slice")
	}
	if len(users) != 0 {
		t.Fatalf("len(users) = %d, want 0", len(users))
	}
}
