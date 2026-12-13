package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// createSeerrTestDB creates a temp SQLite database with the Python
// overseerr_users schema (plus the lists table Open requires) and returns its
// path.
func createSeerrTestDB(t *testing.T) string {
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
			user_id TEXT DEFAULT '1'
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

// openSeerrStore opens a Store over the temp database and closes it on cleanup.
func openSeerrStore(t *testing.T, path string) *Store {
	t.Helper()
	st, err := Open(path, "")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSaveSeerrUsersReplacesAllRows(t *testing.T) {
	path := createSeerrTestDB(t)
	st := openSeerrStore(t, path)
	ctx := context.Background()

	email := "old@example.com"
	if err := st.SaveSeerrUsers(ctx, []SeerrUser{
		{ID: "1", DisplayName: "Old", Email: &email},
	}); err != nil {
		t.Fatalf("first SaveSeerrUsers() error = %v", err)
	}

	newEmail := "new@example.com"
	avatar := "/api/images/proxy?url=https%3A%2F%2Fseerr.example%2Favatar%2Fabc"
	if err := st.SaveSeerrUsers(ctx, []SeerrUser{
		{ID: "3", DisplayName: "Third", Email: &newEmail, Avatar: &avatar},
		{ID: "2", DisplayName: "Second"},
	}); err != nil {
		t.Fatalf("second SaveSeerrUsers() error = %v", err)
	}

	users, err := st.SeerrUsers(ctx)
	if err != nil {
		t.Fatalf("SeerrUsers() error = %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("user count = %d, want 2 (old row replaced)", len(users))
	}
	// Ordered by CAST(id AS INTEGER).
	if users[0].ID != "2" || users[1].ID != "3" {
		t.Fatalf("order = [%s %s], want [2 3]", users[0].ID, users[1].ID)
	}
	if users[1].DisplayName != "Third" {
		t.Fatalf("display_name = %q", users[1].DisplayName)
	}
	if users[1].Email == nil || *users[1].Email != newEmail {
		t.Fatalf("email = %#v, want %q", users[1].Email, newEmail)
	}
	if users[1].Avatar == nil || *users[1].Avatar != avatar {
		t.Fatalf("avatar = %#v, want %q", users[1].Avatar, avatar)
	}
	// A nil pointer is persisted as SQLite NULL; the sync handler supplies ""
	// pointers for absent Seerr fields, matching Python's user.get(key, "").
	if users[0].Email != nil {
		t.Fatalf("missing email = %#v, want NULL", users[0].Email)
	}
	if users[0].Avatar != nil {
		t.Fatalf("missing avatar = %#v, want NULL", users[0].Avatar)
	}
	// Python sets last_synced = CURRENT_TIMESTAMP on insert.
	if users[0].LastSynced == nil || *users[0].LastSynced == "" {
		t.Fatalf("last_synced = %#v, want a timestamp", users[0].LastSynced)
	}
}

func TestSaveSeerrUsersEmptyClearsTable(t *testing.T) {
	path := createSeerrTestDB(t)
	st := openSeerrStore(t, path)
	ctx := context.Background()

	if err := st.SaveSeerrUsers(ctx, []SeerrUser{{ID: "1", DisplayName: "One"}}); err != nil {
		t.Fatalf("seed SaveSeerrUsers() error = %v", err)
	}
	if err := st.SaveSeerrUsers(ctx, nil); err != nil {
		t.Fatalf("clearing SaveSeerrUsers() error = %v", err)
	}

	users, err := st.SeerrUsers(ctx)
	if err != nil {
		t.Fatalf("SeerrUsers() error = %v", err)
	}
	if len(users) != 0 {
		t.Fatalf("user count = %d, want 0", len(users))
	}
}
