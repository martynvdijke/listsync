package store

import (
	"context"
	"database/sql"
	"fmt"
)

// SaveSeerrUsers replaces the whole overseerr_users table in one transaction.
//
// It mirrors Python's save_seerr_users: DELETE every row, then insert the new
// set with last_synced = CURRENT_TIMESTAMP. An empty slice is valid and simply
// clears the table.
func (s *Store) SaveSeerrUsers(ctx context.Context, users []SeerrUser) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin seerr users transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "DELETE FROM overseerr_users"); err != nil {
		return fmt.Errorf("clear seerr users: %w", err)
	}

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO overseerr_users (id, display_name, email, avatar, last_synced)
		VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)
	`)
	if err != nil {
		return fmt.Errorf("prepare seerr user insert: %w", err)
	}
	defer stmt.Close()

	for _, user := range users {
		var email, avatar sql.NullString
		if user.Email != nil {
			email = sql.NullString{String: *user.Email, Valid: true}
		}
		if user.Avatar != nil {
			avatar = sql.NullString{String: *user.Avatar, Valid: true}
		}
		// Python inserts "" for a missing email/avatar, and NULL only when the
		// value itself was None. NullString reproduces that split.
		if _, err := stmt.ExecContext(ctx, user.ID, user.DisplayName, email, avatar); err != nil {
			return fmt.Errorf("insert seerr user %q: %w", user.ID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit seerr users: %w", err)
	}
	return nil
}
