package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// SettingRow is one application setting as stored in app_settings. It mirrors
// the Python (value, is_encrypted, setting_type) tuple plus the row metadata
// the API exposes.
type SettingRow struct {
	Key         string  `json:"key"`
	Value       string  `json:"value"`
	IsEncrypted bool    `json:"is_encrypted"`
	SettingType string  `json:"setting_type"`
	UpdatedAt   *string `json:"updated_at"`
	CreatedAt   *string `json:"created_at"`
}

// SaveSettingParams carries an already-stringified value. The caller owns
// encryption and setting_type selection; this layer only persists.
type SaveSettingParams struct {
	Key         string
	Value       string
	Encrypted   bool
	SettingType string
}

// settingColumns names the app_settings columns explicitly. Timestamps are
// CAST to TEXT so the driver hands back the raw "YYYY-MM-DD HH:MM:SS" text
// Python sees instead of RFC3339 time.Time values.
const settingColumns = `key, value, COALESCE(is_encrypted, 0),
	COALESCE(setting_type, 'string'), CAST(updated_at AS TEXT), CAST(created_at AS TEXT)`

func scanSettingRow(scanner rowScanner) (SettingRow, error) {
	var row SettingRow
	var encrypted int
	var settingType string
	var updatedAt, createdAt sql.NullString
	if err := scanner.Scan(
		&row.Key,
		&row.Value,
		&encrypted,
		&settingType,
		&updatedAt,
		&createdAt,
	); err != nil {
		return row, err
	}
	row.IsEncrypted = encrypted != 0
	// The column default only covers NULL; an explicitly stored empty string
	// is normalised here so callers never see an empty setting type.
	if settingType == "" {
		settingType = "string"
	}
	row.SettingType = settingType
	row.UpdatedAt = nullStringPtr(updatedAt)
	row.CreatedAt = nullStringPtr(createdAt)
	return row, nil
}

// AllSettings returns every row, ordered by key. Never nil.
func (s *Store) AllSettings(ctx context.Context) ([]SettingRow, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+settingColumns+" FROM app_settings ORDER BY key",
	)
	if err != nil {
		return nil, fmt.Errorf("query settings: %w", err)
	}
	defer rows.Close()

	settings := make([]SettingRow, 0)
	for rows.Next() {
		row, scanErr := scanSettingRow(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan setting: %w", scanErr)
		}
		settings = append(settings, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate settings: %w", err)
	}
	return settings, nil
}

// SaveSetting persists one setting. It deliberately uses INSERT OR REPLACE
// with updated_at only: SQLite deletes and reinserts the row, so created_at
// resets to the current time on every update. The Python service behaves the
// same way and the API depends on it, so this is not "fixed" into an upsert.
func (s *Store) SaveSetting(ctx context.Context, p SaveSettingParams) error {
	settingType := p.SettingType
	if settingType == "" {
		settingType = "string"
	}
	encrypted := 0
	if p.Encrypted {
		encrypted = 1
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT OR REPLACE INTO app_settings
		(key, value, is_encrypted, setting_type, updated_at)
		VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)
	`, p.Key, p.Value, encrypted, settingType); err != nil {
		return fmt.Errorf("save setting %q: %w", p.Key, err)
	}
	return nil
}

// DeleteSetting removes one setting, reporting whether a row matched.
func (s *Store) DeleteSetting(ctx context.Context, key string) (bool, error) {
	result, err := s.db.ExecContext(ctx, "DELETE FROM app_settings WHERE key = ?", key)
	if err != nil {
		return false, fmt.Errorf("delete setting %q: %w", key, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("delete setting %q: %w", key, err)
	}
	return affected > 0, nil
}

// CountSettings returns the number of stored settings.
func (s *Store) CountSettings(ctx context.Context) (int, error) {
	var count int
	if err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM app_settings",
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("count settings: %w", err)
	}
	return count, nil
}

// MarkSetupComplete records that the setup wizard finished. The seed insert
// keeps this working on a database where the setup_status row is missing, as
// the Python schema seeds (1, 0) during initialization.
func (s *Store) MarkSetupComplete(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("mark setup complete: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		"INSERT OR IGNORE INTO setup_status (id, is_completed) VALUES (1, 0)",
	); err != nil {
		return fmt.Errorf("mark setup complete: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE setup_status
		SET is_completed = 1, completed_at = CURRENT_TIMESTAMP
		WHERE id = 1
	`); err != nil {
		return fmt.Errorf("mark setup complete: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("mark setup complete: %w", err)
	}
	return nil
}

// SyncInterval returns the configured interval in hours, or 0 when the table
// is empty.
func (s *Store) SyncInterval(ctx context.Context) (float64, error) {
	var hours float64
	err := s.db.QueryRowContext(ctx,
		"SELECT interval_hours FROM sync_interval LIMIT 1",
	).Scan(&hours)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("load sync interval: %w", err)
	}
	return hours, nil
}

// SetSyncInterval replaces the single sync_interval row (DELETE then INSERT),
// atomically, matching configure_sync_interval.
func (s *Store) SetSyncInterval(ctx context.Context, hours float64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save sync interval: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "DELETE FROM sync_interval"); err != nil {
		return fmt.Errorf("save sync interval: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO sync_interval (interval_hours) VALUES (?)", hours,
	); err != nil {
		return fmt.Errorf("save sync interval: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("save sync interval: %w", err)
	}
	return nil
}
