package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync/atomic"
)

// Column upgrades for databases created by older releases.
//
// SQLite's CREATE TABLE IF NOT EXISTS never adds columns to an existing table,
// and Python's schema evolved with ALTER TABLE. The Go service ships no
// migrations from Python, so opening an old database must repair the column set
// itself: for each table below, PRAGMA table_info lists what exists and only the
// missing columns are added.
//
// Every definition is copied verbatim from the corresponding CREATE TABLE in
// schema.go, so a repaired old database matches a freshly created one. Only
// nullable columns (or ones with a default) are listed: ALTER TABLE ADD COLUMN
// cannot add a NOT NULL column without a default to a populated table, and the
// NOT NULL columns here are original columns no supported release lacked.
//
// Deliberately not ported from Python: remove_simkl_column, the source-list
// backfill and the BLOB image migration. They rewrite or delete data; this
// upgrade is additive only, leaves existing rows untouched and does not invent
// NULL backfills.
var schemaColumnUpgrades = []struct {
	table   string
	columns []struct {
		name       string
		definition string
	}
}{
	// Python's init_database ALTERed these onto an older lists table.
	{"lists", []struct{ name, definition string }{
		{"list_url", "TEXT"},
		{"item_count", "INTEGER DEFAULT 0"},
		{"last_synced", "TIMESTAMP"},
		{"poster_url", "TEXT"},
		{"poster_cached_at", "TIMESTAMP"},
		{"user_id", "TEXT DEFAULT '1'"},
	}},
	// ALTERed onto the original synced_items table over time.
	{"synced_items", []struct{ name, definition string }{
		{"year", "INTEGER"},
		{"tmdb_id", "TEXT"},
		{"poster_url", "TEXT"},
		{"poster_cached_at", "TIMESTAMP"},
		{"source_list_type", "TEXT"},
		{"source_list_id", "TEXT"},
	}},
	{"sync_history", []struct{ name, definition string }{
		{"last_heartbeat", "TIMESTAMP"},
	}},
	{"sync_items", []struct{ name, definition string }{
		{"error_details", "TEXT"},
	}},
	// Added inline in later releases; databases from before them lack these.
	{"cached_images", []struct{ name, definition string }{
		{"source", "TEXT"},
		{"width", "INTEGER"},
		{"height", "INTEGER"},
	}},
}

// schemaUpgradeAlters counts successful ALTERs; tests use it to prove a second
// open does no work.
var schemaUpgradeAlters atomic.Int64

// upgradeSchemaColumns adds every declared column an existing table lacks. It
// runs inside ensureSchema's transaction, so a failure rolls the whole upgrade
// back rather than leaving a half-altered schema.
func upgradeSchemaColumns(ctx context.Context, tx *sql.Tx) error {
	for _, table := range schemaColumnUpgrades {
		existing, err := tableColumns(ctx, tx, table.table)
		if err != nil {
			return fmt.Errorf("inspect columns of %s: %w", table.table, err)
		}
		for _, column := range table.columns {
			if existing[column.name] {
				continue
			}
			statement := fmt.Sprintf("ALTER TABLE %q ADD COLUMN %q %s",
				table.table, column.name, column.definition)
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("add column %s.%s: %w", table.table, column.name, err)
			}
			schemaUpgradeAlters.Add(1)
		}
	}
	return nil
}

// tableColumns returns the lower-cased column names PRAGMA reports for table.
func tableColumns(ctx context.Context, tx *sql.Tx, table string) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%q)", table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	columns := make(map[string]bool)
	for rows.Next() {
		var (
			cid        int
			name       string
			columnType string
			notNull    int
			defaultVal any
			primary    int
		)
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultVal, &primary); err != nil {
			return nil, err
		}
		columns[strings.ToLower(name)] = true
	}
	return columns, rows.Err()
}

// isCreateTable reports whether a schema statement creates a table. Tables are
// applied before the column upgrade so ALTERs never reference a missing table;
// indexes and seed rows are applied after, once every column they name exists.
func isCreateTable(statement string) bool {
	return strings.HasPrefix(strings.ToUpper(strings.TrimSpace(statement)), "CREATE TABLE")
}
