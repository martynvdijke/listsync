package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// createPushTestDB creates a temp SQLite database with the Python fcm_tokens
// schema (plus the lists table Open requires) and returns its path.
func createPushTestDB(t *testing.T) string {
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
		CREATE TABLE fcm_tokens (
			token TEXT PRIMARY KEY,
			user_email TEXT NOT NULL DEFAULT '',
			user_name TEXT NOT NULL DEFAULT '',
			user_agent TEXT NOT NULL DEFAULT '',
			created_at TEXT DEFAULT CURRENT_TIMESTAMP,
			last_seen TEXT DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX idx_fcm_tokens_user ON fcm_tokens(user_email);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	return path
}

func openPushStore(t *testing.T, path string) *Store {
	t.Helper()
	st, err := Open(path, "")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestRegisterFCMTokenInsertAndUpsert(t *testing.T) {
	st := openPushStore(t, createPushTestDB(t))
	ctx := context.Background()

	if err := st.RegisterFCMToken(ctx, FCMTokenRegistration{
		Token:     "token-a",
		UserEmail: "first@example.test",
		UserName:  "First",
		UserAgent: "ua-1",
	}); err != nil {
		t.Fatalf("RegisterFCMToken() insert error = %v", err)
	}

	var (
		email, name, agent, createdAt string
	)
	if err := st.db.QueryRowContext(ctx,
		"SELECT user_email, user_name, user_agent, CAST(created_at AS TEXT) FROM fcm_tokens WHERE token = 'token-a'",
	).Scan(&email, &name, &agent, &createdAt); err != nil {
		t.Fatalf("read inserted token: %v", err)
	}
	if email != "first@example.test" || name != "First" || agent != "ua-1" {
		t.Fatalf("inserted identity = %q/%q/%q", email, name, agent)
	}

	// Age the row so the upsert's last_seen refresh is observable.
	if _, err := st.db.ExecContext(ctx,
		"UPDATE fcm_tokens SET created_at = '2000-01-01 00:00:00', last_seen = '2000-01-01 00:00:00' WHERE token = 'token-a'",
	); err != nil {
		t.Fatalf("age token row: %v", err)
	}

	if err := st.RegisterFCMToken(ctx, FCMTokenRegistration{
		Token:     "token-a",
		UserEmail: "second@example.test",
		UserName:  "Second",
		UserAgent: "ua-2",
	}); err != nil {
		t.Fatalf("RegisterFCMToken() upsert error = %v", err)
	}

	var (
		count          int
		upsertCreated  string
		upsertLastSeen string
	)
	if err := st.db.QueryRowContext(ctx,
		"SELECT COUNT(*), CAST(created_at AS TEXT), CAST(last_seen AS TEXT) FROM fcm_tokens",
	).Scan(&count, &upsertCreated, &upsertLastSeen); err != nil {
		t.Fatalf("read upserted token: %v", err)
	}
	if count != 1 {
		t.Fatalf("row count = %d, want 1 (token is the conflict key)", count)
	}
	if err := st.db.QueryRowContext(ctx,
		"SELECT user_email, user_name, user_agent FROM fcm_tokens WHERE token = 'token-a'",
	).Scan(&email, &name, &agent); err != nil {
		t.Fatalf("read refreshed identity: %v", err)
	}
	if email != "second@example.test" || name != "Second" || agent != "ua-2" {
		t.Fatalf("refreshed identity = %q/%q/%q", email, name, agent)
	}
	if upsertCreated != "2000-01-01 00:00:00" {
		t.Fatalf("created_at = %q, want preserved by the upsert", upsertCreated)
	}
	if upsertLastSeen == "2000-01-01 00:00:00" {
		t.Fatal("last_seen was not refreshed by the upsert")
	}
}

func TestFCMTokenCounts(t *testing.T) {
	st := openPushStore(t, createPushTestDB(t))
	ctx := context.Background()

	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO fcm_tokens (token, user_email) VALUES
			('a', 'one@example.test'),
			('b', 'one@example.test'),
			('c', 'two@example.test'),
			('d', '');
	`); err != nil {
		t.Fatalf("seed tokens: %v", err)
	}

	counts, err := st.FCMTokenCounts(ctx, "one@example.test")
	if err != nil {
		t.Fatalf("FCMTokenCounts() error = %v", err)
	}
	if counts.Total != 4 || counts.UserTokens != 2 {
		t.Fatalf("counts = %#v, want total 4 / user 2", counts)
	}

	counts, err = st.FCMTokenCounts(ctx, "")
	if err != nil {
		t.Fatalf("FCMTokenCounts(empty) error = %v", err)
	}
	if counts.Total != 4 || counts.UserTokens != 0 {
		t.Fatalf("counts(empty) = %#v, want total 4 / user 0", counts)
	}
}

func TestUnregisterFCMToken(t *testing.T) {
	st := openPushStore(t, createPushTestDB(t))
	ctx := context.Background()

	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO fcm_tokens (token, user_email) VALUES
			('a', 'one@example.test'),
			('b', 'two@example.test');
	`); err != nil {
		t.Fatalf("seed tokens: %v", err)
	}

	// Scoped to a non-matching user removes nothing.
	removed, err := st.UnregisterFCMToken(ctx, "a", "two@example.test")
	if err != nil {
		t.Fatalf("UnregisterFCMToken() scoped error = %v", err)
	}
	if removed != 0 {
		t.Fatalf("scoped removed = %d, want 0", removed)
	}

	removed, err = st.UnregisterFCMToken(ctx, "a", "one@example.test")
	if err != nil {
		t.Fatalf("UnregisterFCMToken() matching error = %v", err)
	}
	if removed != 1 {
		t.Fatalf("matching removed = %d, want 1", removed)
	}

	// No email deletes by token regardless of owner.
	removed, err = st.UnregisterFCMToken(ctx, "b", "")
	if err != nil {
		t.Fatalf("UnregisterFCMToken() unscoped error = %v", err)
	}
	if removed != 1 {
		t.Fatalf("unscoped removed = %d, want 1", removed)
	}

	removed, err = st.UnregisterFCMToken(ctx, "b", "")
	if err != nil {
		t.Fatalf("UnregisterFCMToken() repeat error = %v", err)
	}
	if removed != 0 {
		t.Fatalf("repeat removed = %d, want 0", removed)
	}
}

func TestListFCMTokens(t *testing.T) {
	st := openPushStore(t, createPushTestDB(t))
	ctx := context.Background()

	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO fcm_tokens (token, user_email, last_seen) VALUES
			('old', 'one@example.test', '2024-01-01 00:00:00'),
			('newest', 'two@example.test', '2024-01-03 00:00:00'),
			('middle', '', '2024-01-02 00:00:00');
	`); err != nil {
		t.Fatalf("seed tokens: %v", err)
	}

	tokens, err := st.ListFCMTokens(ctx)
	if err != nil {
		t.Fatalf("ListFCMTokens() error = %v", err)
	}
	want := []string{"newest", "middle", "old"}
	if len(tokens) != len(want) {
		t.Fatalf("tokens = %#v, want %#v", tokens, want)
	}
	for i := range want {
		if tokens[i] != want[i] {
			t.Fatalf("tokens = %#v, want %#v", tokens, want)
		}
	}
}
