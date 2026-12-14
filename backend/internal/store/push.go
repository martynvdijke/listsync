package store

import (
	"context"
	"database/sql"
	"fmt"
)

// FCMTokenRegistration is one browser push (FCM) registration. It maps onto the
// fcm_tokens row the Python service stores.
type FCMTokenRegistration struct {
	Token     string
	UserEmail string
	UserName  string
	UserAgent string
}

// FCMTokenCounts is the global and per-user registration count reported by the
// push status endpoint. UserTokens is only meaningful when a user email was
// supplied (otherwise it is zero, matching the Python `email else 0` rule).
type FCMTokenCounts struct {
	Total      int
	UserTokens int
}

// RegisterFCMToken stores or refreshes one push registration token.
//
// It mirrors register_fcm_token: the token is the conflict key, and an existing
// row has its identity columns refreshed while created_at is preserved and
// last_seen advances. New rows let SQLite fill created_at and last_seen.
func (s *Store) RegisterFCMToken(ctx context.Context, r FCMTokenRegistration) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO fcm_tokens (token, user_email, user_name, user_agent)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(token) DO UPDATE SET
			user_email = excluded.user_email,
			user_name = excluded.user_name,
			user_agent = excluded.user_agent,
			last_seen = CURRENT_TIMESTAMP
	`, r.Token, r.UserEmail, r.UserName, r.UserAgent)
	if err != nil {
		return fmt.Errorf("register fcm token: %w", err)
	}
	return nil
}

// UnregisterFCMToken deletes one push registration token, scoped to a user when
// userEmail is non-empty. It returns how many rows were removed, matching
// unregister_fcm_token's rowcount.
func (s *Store) UnregisterFCMToken(ctx context.Context, token, userEmail string) (int, error) {
	var (
		result sql.Result
		err    error
	)
	if userEmail != "" {
		result, err = s.db.ExecContext(ctx,
			"DELETE FROM fcm_tokens WHERE token = ? AND user_email = ?", token, userEmail)
	} else {
		result, err = s.db.ExecContext(ctx,
			"DELETE FROM fcm_tokens WHERE token = ?", token)
	}
	if err != nil {
		return 0, fmt.Errorf("unregister fcm token: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("unregister fcm token rows affected: %w", err)
	}
	return int(affected), nil
}

// FCMTokenCounts counts push registrations: always the total, plus the count for
// userEmail when one is supplied.
func (s *Store) FCMTokenCounts(ctx context.Context, userEmail string) (FCMTokenCounts, error) {
	var counts FCMTokenCounts
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM fcm_tokens").Scan(&counts.Total); err != nil {
		return FCMTokenCounts{}, fmt.Errorf("count fcm tokens: %w", err)
	}
	if userEmail == "" {
		return counts, nil
	}
	if err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM fcm_tokens WHERE user_email = ?", userEmail,
	).Scan(&counts.UserTokens); err != nil {
		return FCMTokenCounts{}, fmt.Errorf("count user fcm tokens: %w", err)
	}
	return counts, nil
}

// ListFCMTokens returns every registered push token, newest first. It is used
// by the sync engine to fan a completion notification out to all browsers.
func (s *Store) ListFCMTokens(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT token FROM fcm_tokens ORDER BY last_seen DESC")
	if err != nil {
		return nil, fmt.Errorf("list fcm tokens: %w", err)
	}
	defer rows.Close()

	tokens := make([]string, 0)
	for rows.Next() {
		var token string
		if err := rows.Scan(&token); err != nil {
			return nil, fmt.Errorf("scan fcm token: %w", err)
		}
		tokens = append(tokens, token)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate fcm tokens: %w", err)
	}
	return tokens, nil
}
