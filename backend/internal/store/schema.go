package store

import (
	"context"
	"fmt"
)

// schemaStatements is the complete ListSync schema, ported from the DDL in
// list_sync/database.py (init_database and create_settings_tables).
//
// The Go service now owns schema creation. Python is no longer required to
// initialise a database: opening an empty file with store.Open creates the same
// shape Python's create-then-ALTER sequence produces, and a database Python
// migrated earlier keeps its rows because every statement is idempotent
// (CREATE ... IF NOT EXISTS / INSERT OR IGNORE).
//
// Columns Python added later with ALTER TABLE are declared inline so a fresh
// database matches a migrated one: lists.user_id/poster_*, synced_items.tmdb_id
// and source_list_*, sync_history.last_heartbeat, sync_items.error_details.
var schemaStatements = []string{
	// Lists and their per-list Seerr requester.
	`CREATE TABLE IF NOT EXISTS lists (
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
	)`,

	// Every title ListSync has handled, with its cached poster and the list it
	// was most recently seen in. Column order follows Python's CREATE followed
	// by ALTER TABLE (tmdb_id and poster/source columns were added later).
	`CREATE TABLE IF NOT EXISTS synced_items (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		title TEXT NOT NULL,
		media_type TEXT NOT NULL,
		year INTEGER,
		imdb_id TEXT,
		overseerr_id INTEGER,
		status TEXT,
		last_synced TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		tmdb_id TEXT,
		poster_url TEXT,
		poster_cached_at TIMESTAMP,
		source_list_type TEXT,
		source_list_id TEXT
	)`,

	// The sync interval is a single value, but Python models it as a table so
	// historical rows survive a failed update.
	`CREATE TABLE IF NOT EXISTS sync_interval (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		interval_hours REAL NOT NULL
	)`,

	// Many-to-many: one item can arrive from several lists.
	`CREATE TABLE IF NOT EXISTS item_lists (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		item_id INTEGER NOT NULL,
		list_type TEXT NOT NULL,
		list_id TEXT NOT NULL,
		synced_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (item_id) REFERENCES synced_items(id) ON DELETE CASCADE,
		UNIQUE(item_id, list_type, list_id)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_item_lists_item_id ON item_lists(item_id)`,
	`CREATE INDEX IF NOT EXISTS idx_item_lists_list ON item_lists(list_type, list_id)`,

	// One row per sync run. last_heartbeat lets a dead in-progress row be told
	// apart from one that is still working; it is last because Python adds it
	// with ALTER TABLE after the original columns.
	`CREATE TABLE IF NOT EXISTS sync_history (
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
		error_message TEXT,
		last_heartbeat TIMESTAMP
	)`,
	`CREATE INDEX IF NOT EXISTS idx_sync_history_in_progress ON sync_history(in_progress)`,
	`CREATE INDEX IF NOT EXISTS idx_sync_history_session_id ON sync_history(session_id)`,
	`CREATE INDEX IF NOT EXISTS idx_sync_history_start_time ON sync_history(start_time DESC)`,

	// One row per item processed in a run, including the failure detail the
	// reporting views read.
	`CREATE TABLE IF NOT EXISTS sync_items (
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
		error_details TEXT,
		FOREIGN KEY (sync_id) REFERENCES sync_history(id) ON DELETE CASCADE,
		FOREIGN KEY (item_id) REFERENCES synced_items(id) ON DELETE SET NULL
	)`,
	`CREATE INDEX IF NOT EXISTS idx_sync_items_sync_id ON sync_items(sync_id)`,
	`CREATE INDEX IF NOT EXISTS idx_sync_items_item_id ON sync_items(item_id)`,
	`CREATE INDEX IF NOT EXISTS idx_sync_items_processed_at ON sync_items(processed_at DESC)`,

	// Cached Seerr users, used for per-list permission display.
	`CREATE TABLE IF NOT EXISTS overseerr_users (
		id TEXT PRIMARY KEY,
		display_name TEXT NOT NULL,
		email TEXT,
		avatar TEXT,
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		last_synced TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	)`,

	// Image cache: either a file on disk (local_path) or the legacy BLOB
	// (image_data), one row per source URL.
	`CREATE TABLE IF NOT EXISTS cached_images (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		image_url TEXT NOT NULL UNIQUE,
		local_path TEXT,
		image_data BLOB,
		mime_type TEXT,
		file_size INTEGER,
		cached_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		last_accessed TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		source TEXT,
		width INTEGER,
		height INTEGER
	)`,
	`CREATE INDEX IF NOT EXISTS idx_cached_images_url ON cached_images(image_url)`,
	`CREATE INDEX IF NOT EXISTS idx_cached_images_accessed ON cached_images(last_accessed)`,
	`CREATE INDEX IF NOT EXISTS idx_cached_images_source ON cached_images(source)`,

	// Database-backed configuration.
	`CREATE TABLE IF NOT EXISTS app_settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		is_encrypted INTEGER DEFAULT 0,
		setting_type TEXT DEFAULT 'string',
		updated_at TEXT DEFAULT CURRENT_TIMESTAMP,
		created_at TEXT DEFAULT CURRENT_TIMESTAMP
	)`,
	`CREATE TABLE IF NOT EXISTS setup_status (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		is_completed INTEGER DEFAULT 0,
		completed_at TEXT,
		setup_version TEXT DEFAULT '1.0'
	)`,
	`INSERT OR IGNORE INTO setup_status (id, is_completed) VALUES (1, 0)`,

	// Browser push registrations, one row per FCM token.
	`CREATE TABLE IF NOT EXISTS fcm_tokens (
		token TEXT PRIMARY KEY,
		user_email TEXT NOT NULL DEFAULT '',
		user_name TEXT NOT NULL DEFAULT '',
		user_agent TEXT NOT NULL DEFAULT '',
		created_at TEXT DEFAULT CURRENT_TIMESTAMP,
		last_seen TEXT DEFAULT CURRENT_TIMESTAMP
	)`,
	`CREATE INDEX IF NOT EXISTS idx_fcm_tokens_user ON fcm_tokens(user_email)`,

	// Append-only account and operation audit trail. Actor identity is a
	// snapshot so renames/deletions never rewrite history; metadata is a JSON
	// object containing only allow-listed, non-secret detail.
	`CREATE TABLE IF NOT EXISTS audit_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		created_at TEXT NOT NULL,
		actor_type TEXT NOT NULL DEFAULT '',
		actor_id TEXT NOT NULL DEFAULT '',
		actor_username TEXT NOT NULL DEFAULT '',
		actor_name TEXT NOT NULL DEFAULT '',
		actor_role TEXT NOT NULL DEFAULT '',
		auth_method TEXT NOT NULL DEFAULT '',
		ip TEXT NOT NULL DEFAULT '',
		user_agent TEXT NOT NULL DEFAULT '',
		action TEXT NOT NULL,
		entity_type TEXT NOT NULL DEFAULT '',
		entity_id TEXT NOT NULL DEFAULT '',
		summary TEXT NOT NULL DEFAULT '',
		metadata TEXT NOT NULL DEFAULT '{}',
		outcome TEXT NOT NULL DEFAULT 'success',
		status TEXT NOT NULL DEFAULT 'success',
		http_status INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE INDEX IF NOT EXISTS idx_audit_log_created_at ON audit_log(created_at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_audit_log_actor ON audit_log(actor_username, actor_id)`,
	`CREATE INDEX IF NOT EXISTS idx_audit_log_action ON audit_log(action)`,
	`CREATE INDEX IF NOT EXISTS idx_audit_log_entity ON audit_log(entity_type, entity_id)`,
	`CREATE INDEX IF NOT EXISTS idx_audit_log_ip ON audit_log(ip)`,
}

// ensureSchema creates any missing ListSync tables and indexes, then verifies
// the lists table is queryable. It is idempotent, so a second open is a no-op,
// and it repairs a database that has only some of the tables.
//
// DDL is run one statement at a time in a transaction because the SQLite driver
// does not guarantee multi-statement Exec semantics.
func (s *Store) ensureSchema(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin schema transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Pass 1: create missing tables. Pass 2: add columns a table from an older
	// release is missing. Pass 3: indexes and seed rows, which may name those
	// columns, so they must run after the upgrade.
	for _, statement := range schemaStatements {
		if !isCreateTable(statement) {
			continue
		}
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply schema statement %q: %w", firstLine(statement), err)
		}
	}
	if err := upgradeSchemaColumns(ctx, tx); err != nil {
		return fmt.Errorf("upgrade schema columns: %w", err)
	}
	for _, statement := range schemaStatements {
		if isCreateTable(statement) {
			continue
		}
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply schema statement %q: %w", firstLine(statement), err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit schema: %w", err)
	}

	// Cheap sanity check: the lists table must be readable. A failure here
	// means the file is not usable as a ListSync database even after the DDL.
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM lists").Scan(&count); err != nil {
		return fmt.Errorf("lists table is not queryable: %w", err)
	}
	return nil
}

// firstLine trims a multi-line DDL statement to a short label for errors.
func firstLine(statement string) string {
	for index, char := range statement {
		if char == '\n' {
			return statement[:index]
		}
	}
	return statement
}
