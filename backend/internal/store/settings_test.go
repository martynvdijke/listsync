package store

import (
	"context"
	"database/sql"
	"math"
	"path/filepath"
	"regexp"
	"testing"
)

// createSettingsTestDB builds a temp database with the real app_settings,
// setup_status and sync_interval DDL (full column sets with their defaults).
// The lists table is included only because Open verifies it exists.
func createSettingsTestDB(t *testing.T) string {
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
			user_display_name TEXT
		);
		CREATE TABLE app_settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			is_encrypted INTEGER DEFAULT 0,
			setting_type TEXT DEFAULT 'string',
			updated_at TEXT DEFAULT CURRENT_TIMESTAMP,
			created_at TEXT DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE setup_status (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			is_completed INTEGER DEFAULT 0,
			completed_at TEXT,
			setup_version TEXT DEFAULT '1.0'
		);
		CREATE TABLE sync_interval (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			interval_hours REAL NOT NULL
		);
	`
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		t.Fatalf("create schema: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close seed db: %v", err)
	}
	return path
}

// openSettingsStore opens a Store against a path from createSettingsTestDB.
func openSettingsStore(t *testing.T, path string) *Store {
	t.Helper()
	st, err := Open(path, "")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// execSettingsSQL runs one statement against a database file directly, for
// fixtures that must exist before (or beside) the Store.
func execSettingsSQL(t *testing.T, path, statement string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(statement); err != nil {
		t.Fatalf("exec fixture: %v", err)
	}
}

var sqliteTimestampText = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$`)

func TestSettingSaveAndReadBack(t *testing.T) {
	st := openSettingsStore(t, createSettingsTestDB(t))
	ctx := context.Background()

	fixtures := []SaveSettingParams{
		{Key: "app_name", Value: "ListSync", SettingType: "string"},
		{Key: "api_key", Value: "ciphertext", Encrypted: true, SettingType: "string"},
		{Key: "max_items", Value: "50", SettingType: "integer"},
		{Key: "threshold", Value: "0.75", SettingType: "float"},
		{Key: "enabled", Value: "true", SettingType: "boolean"},
	}
	for _, fixture := range fixtures {
		if err := st.SaveSetting(ctx, fixture); err != nil {
			t.Fatalf("SaveSetting(%q) error = %v", fixture.Key, err)
		}
	}

	settings, err := st.AllSettings(ctx)
	if err != nil {
		t.Fatalf("AllSettings() error = %v", err)
	}
	if len(settings) != len(fixtures) {
		t.Fatalf("len(settings) = %d, want %d", len(settings), len(fixtures))
	}

	byKey := make(map[string]SettingRow, len(settings))
	for _, row := range settings {
		byKey[row.Key] = row
	}
	for _, fixture := range fixtures {
		row, ok := byKey[fixture.Key]
		if !ok {
			t.Fatalf("setting %q missing from AllSettings()", fixture.Key)
		}
		if row.Value != fixture.Value {
			t.Fatalf("setting %q value = %q, want %q", fixture.Key, row.Value, fixture.Value)
		}
		if row.SettingType != fixture.SettingType {
			t.Fatalf("setting %q type = %q, want %q", fixture.Key, row.SettingType, fixture.SettingType)
		}
		if row.IsEncrypted != fixture.Encrypted {
			t.Fatalf("setting %q encrypted = %v, want %v", fixture.Key, row.IsEncrypted, fixture.Encrypted)
		}
		if row.UpdatedAt == nil {
			t.Fatalf("setting %q updated_at is nil", fixture.Key)
		}
		if row.CreatedAt == nil {
			t.Fatalf("setting %q created_at is nil", fixture.Key)
		}
	}
}

func TestSettingSettingTypeDefaultsToString(t *testing.T) {
	st := openSettingsStore(t, createSettingsTestDB(t))
	ctx := context.Background()

	// An explicitly empty setting type must not be stored as an empty string.
	if err := st.SaveSetting(ctx, SaveSettingParams{Key: "bare", Value: "value"}); err != nil {
		t.Fatalf("SaveSetting() error = %v", err)
	}

	settings, err := st.AllSettings(ctx)
	if err != nil {
		t.Fatalf("AllSettings() error = %v", err)
	}
	if len(settings) != 1 {
		t.Fatalf("len(settings) = %d, want 1", len(settings))
	}
	if settings[0].SettingType != "string" {
		t.Fatalf("setting_type = %q, want string", settings[0].SettingType)
	}
}

func TestSettingUpdatedAtIsRawSQLiteText(t *testing.T) {
	st := openSettingsStore(t, createSettingsTestDB(t))
	ctx := context.Background()

	if err := st.SaveSetting(ctx, SaveSettingParams{Key: "app_name", Value: "ListSync"}); err != nil {
		t.Fatalf("SaveSetting() error = %v", err)
	}

	settings, err := st.AllSettings(ctx)
	if err != nil {
		t.Fatalf("AllSettings() error = %v", err)
	}
	if len(settings) != 1 {
		t.Fatalf("len(settings) = %d, want 1", len(settings))
	}
	if settings[0].UpdatedAt == nil {
		t.Fatal("updated_at is nil")
	}
	if !sqliteTimestampText.MatchString(*settings[0].UpdatedAt) {
		t.Fatalf("updated_at = %q, want raw SQLite text YYYY-MM-DD HH:MM:SS", *settings[0].UpdatedAt)
	}
}

func TestSettingReplaceKeepsSingleRow(t *testing.T) {
	st := openSettingsStore(t, createSettingsTestDB(t))
	ctx := context.Background()

	if err := st.SaveSetting(ctx, SaveSettingParams{Key: "max_items", Value: "10", SettingType: "integer"}); err != nil {
		t.Fatalf("first SaveSetting() error = %v", err)
	}
	first, err := st.AllSettings(ctx)
	if err != nil {
		t.Fatalf("AllSettings() error = %v", err)
	}
	if len(first) != 1 || first[0].CreatedAt == nil {
		t.Fatalf("after first save = %#v", first)
	}

	if err := st.SaveSetting(ctx, SaveSettingParams{Key: "max_items", Value: "20", SettingType: "integer"}); err != nil {
		t.Fatalf("second SaveSetting() error = %v", err)
	}
	second, err := st.AllSettings(ctx)
	if err != nil {
		t.Fatalf("AllSettings() error = %v", err)
	}
	if len(second) != 1 {
		t.Fatalf("len(settings) after replace = %d, want 1", len(second))
	}
	if second[0].Value != "20" {
		t.Fatalf("value after replace = %q, want 20", second[0].Value)
	}
	if second[0].CreatedAt == nil {
		t.Fatal("created_at after replace is nil")
	}

	count, err := st.CountSettings(ctx)
	if err != nil {
		t.Fatalf("CountSettings() error = %v", err)
	}
	if count != 1 {
		t.Fatalf("CountSettings() = %d, want 1", count)
	}
}

func TestSettingsAllSettingsEmptyAndOrdering(t *testing.T) {
	st := openSettingsStore(t, createSettingsTestDB(t))
	ctx := context.Background()

	empty, err := st.AllSettings(ctx)
	if err != nil {
		t.Fatalf("AllSettings() empty error = %v", err)
	}
	if empty == nil {
		t.Fatal("AllSettings() returned nil on an empty table")
	}
	if len(empty) != 0 {
		t.Fatalf("len(empty) = %d, want 0", len(empty))
	}

	for _, key := range []string{"zeta", "alpha", "mike"} {
		if err := st.SaveSetting(ctx, SaveSettingParams{Key: key, Value: key}); err != nil {
			t.Fatalf("SaveSetting(%q) error = %v", key, err)
		}
	}

	settings, err := st.AllSettings(ctx)
	if err != nil {
		t.Fatalf("AllSettings() error = %v", err)
	}
	want := []string{"alpha", "mike", "zeta"}
	if len(settings) != len(want) {
		t.Fatalf("len(settings) = %d, want %d", len(settings), len(want))
	}
	for i, key := range want {
		if settings[i].Key != key {
			t.Fatalf("settings[%d].Key = %q, want %q", i, settings[i].Key, key)
		}
	}
}

func TestSettingDelete(t *testing.T) {
	st := openSettingsStore(t, createSettingsTestDB(t))
	ctx := context.Background()

	if err := st.SaveSetting(ctx, SaveSettingParams{Key: "app_name", Value: "ListSync"}); err != nil {
		t.Fatalf("SaveSetting() error = %v", err)
	}

	deleted, err := st.DeleteSetting(ctx, "app_name")
	if err != nil {
		t.Fatalf("DeleteSetting() error = %v", err)
	}
	if !deleted {
		t.Fatal("DeleteSetting() = false, want true")
	}

	deleted, err = st.DeleteSetting(ctx, "app_name")
	if err != nil {
		t.Fatalf("DeleteSetting() second error = %v", err)
	}
	if deleted {
		t.Fatal("DeleteSetting() second = true, want false")
	}
}

func TestSettingCount(t *testing.T) {
	st := openSettingsStore(t, createSettingsTestDB(t))
	ctx := context.Background()

	count, err := st.CountSettings(ctx)
	if err != nil {
		t.Fatalf("CountSettings() error = %v", err)
	}
	if count != 0 {
		t.Fatalf("CountSettings() = %d, want 0", count)
	}

	for i, key := range []string{"a", "b", "c", "d"} {
		if err := st.SaveSetting(ctx, SaveSettingParams{Key: key, Value: key}); err != nil {
			t.Fatalf("SaveSetting(%q) error = %v", key, err)
		}
		count, err = st.CountSettings(ctx)
		if err != nil {
			t.Fatalf("CountSettings() error = %v", err)
		}
		if count != i+1 {
			t.Fatalf("CountSettings() = %d, want %d", count, i+1)
		}
	}
}

func TestSetupMarkCompleteSeededRow(t *testing.T) {
	path := createSettingsTestDB(t)
	execSettingsSQL(t, path, "INSERT INTO setup_status (id, is_completed) VALUES (1, 0)")
	st := openSettingsStore(t, path)
	ctx := context.Background()

	if err := st.MarkSetupComplete(ctx); err != nil {
		t.Fatalf("MarkSetupComplete() error = %v", err)
	}

	var completed int
	var completedAt *string
	if err := st.db.QueryRowContext(ctx,
		"SELECT is_completed, CAST(completed_at AS TEXT) FROM setup_status WHERE id = 1",
	).Scan(&completed, &completedAt); err != nil {
		t.Fatalf("read setup_status: %v", err)
	}
	if completed != 1 {
		t.Fatalf("is_completed = %d, want 1", completed)
	}
	if completedAt == nil {
		t.Fatal("completed_at is nil after MarkSetupComplete()")
	}
	if !sqliteTimestampText.MatchString(*completedAt) {
		t.Fatalf("completed_at = %q, want raw SQLite text", *completedAt)
	}
}

func TestSetupMarkCompleteWithoutRow(t *testing.T) {
	st := openSettingsStore(t, createSettingsTestDB(t))
	ctx := context.Background()

	if err := st.MarkSetupComplete(ctx); err != nil {
		t.Fatalf("MarkSetupComplete() error = %v", err)
	}

	var completed int
	var completedAt *string
	if err := st.db.QueryRowContext(ctx,
		"SELECT is_completed, CAST(completed_at AS TEXT) FROM setup_status WHERE id = 1",
	).Scan(&completed, &completedAt); err != nil {
		t.Fatalf("read setup_status: %v", err)
	}
	if completed != 1 {
		t.Fatalf("is_completed = %d, want 1", completed)
	}
	if completedAt == nil {
		t.Fatal("completed_at is nil after MarkSetupComplete()")
	}
}

func TestSyncInterval(t *testing.T) {
	st := openSettingsStore(t, createSettingsTestDB(t))
	ctx := context.Background()

	hours, err := st.SyncInterval(ctx)
	if err != nil {
		t.Fatalf("SyncInterval() empty error = %v", err)
	}
	if hours != 0 {
		t.Fatalf("SyncInterval() on empty table = %v, want 0", hours)
	}

	if err := st.SetSyncInterval(ctx, 12.5); err != nil {
		t.Fatalf("SetSyncInterval(12.5) error = %v", err)
	}
	hours, err = st.SyncInterval(ctx)
	if err != nil {
		t.Fatalf("SyncInterval() error = %v", err)
	}
	if math.Abs(hours-12.5) > 1e-9 {
		t.Fatalf("SyncInterval() = %v, want 12.5", hours)
	}

	if err := st.SetSyncInterval(ctx, 6); err != nil {
		t.Fatalf("SetSyncInterval(6) error = %v", err)
	}
	hours, err = st.SyncInterval(ctx)
	if err != nil {
		t.Fatalf("SyncInterval() error = %v", err)
	}
	if math.Abs(hours-6) > 1e-9 {
		t.Fatalf("SyncInterval() = %v, want 6", hours)
	}

	var rows int
	if err := st.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sync_interval").Scan(&rows); err != nil {
		t.Fatalf("count sync_interval: %v", err)
	}
	if rows != 1 {
		t.Fatalf("sync_interval row count = %d, want 1", rows)
	}
}
