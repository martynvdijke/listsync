package store

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
)

// SaveListParams carries one list row to upsert.
type SaveListParams struct {
	ListType string
	ListID   string
	ListURL  string
	UserID   string
}

// SeerrUser mirrors a row of overseerr_users.
type SeerrUser struct {
	ID          string  `json:"id"`
	DisplayName string  `json:"display_name"`
	Email       *string `json:"email"`
	Avatar      *string `json:"avatar"`
	LastSynced  *string `json:"last_synced"`
}

var (
	imdbListTokenPattern = regexp.MustCompile(`\b(ls\d+|ur\d+)\b`)
	imdbChartPattern     = regexp.MustCompile(`/chart/([a-z0-9_-]+)`)
)

// listQueryer is satisfied by both *sql.DB and *sql.Tx.
type listQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// normalizeListID reduces a list identifier to the canonical form the Python
// normalize_list_id helper produces. The same list may be stored as a bare ID
// or as the full URL a user pasted.
func normalizeListID(listType, listID string) string {
	if listID == "" {
		return ""
	}
	key := strings.TrimRight(strings.TrimSpace(listID), "/")
	lowered := strings.ToLower(key)

	if strings.EqualFold(listType, "imdb") {
		if match := imdbListTokenPattern.FindStringSubmatch(lowered); match != nil {
			return match[1]
		}
		if match := imdbChartPattern.FindStringSubmatch(lowered); match != nil {
			return match[1]
		}
		return lowered
	}

	for _, prefix := range []string{"https://", "http://"} {
		if strings.HasPrefix(lowered, prefix) {
			lowered = strings.TrimPrefix(lowered, prefix)
			break
		}
	}
	return strings.TrimPrefix(lowered, "www.")
}

// listIDToSave applies the Python save_list_id storage rules: full URLs for
// IMDb/Trakt/MDBList are kept (minus a trailing slash), everything else is
// stored as supplied.
func listIDToSave(listType, listID string) string {
	lowerType := strings.ToLower(listType)
	isURL := strings.HasPrefix(listID, "http://") || strings.HasPrefix(listID, "https://")
	if isURL && (lowerType == "imdb" || lowerType == "trakt" || lowerType == "mdblist") {
		return strings.TrimRight(listID, "/")
	}
	return listID
}

type listMatch struct {
	rowID  int64
	listID string
}

// findListRows returns every row matching a type and ID, exact matches first,
// then rows whose canonical form matches. This tolerates the legacy duplicate
// rows where one holds the bare ID and another the full URL.
func findListRows(ctx context.Context, q listQueryer, listType, listID string) ([]listMatch, error) {
	matches := make([]listMatch, 0)

	rows, err := q.QueryContext(ctx,
		"SELECT rowid, list_id FROM lists WHERE list_type = ? AND list_id = ?",
		listType, listID,
	)
	if err != nil {
		return nil, fmt.Errorf("query exact list rows: %w", err)
	}
	for rows.Next() {
		var match listMatch
		if err := rows.Scan(&match.rowID, &match.listID); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan exact list row: %w", err)
		}
		matches = append(matches, match)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate exact list rows: %w", err)
	}
	rows.Close()

	target := normalizeListID(listType, listID)
	if target == "" {
		return matches, nil
	}

	seen := make(map[int64]bool, len(matches))
	for _, match := range matches {
		seen[match.rowID] = true
	}

	rows, err = q.QueryContext(ctx,
		"SELECT rowid, list_id FROM lists WHERE list_type = ?", listType,
	)
	if err != nil {
		return nil, fmt.Errorf("query list rows: %w", err)
	}
	for rows.Next() {
		var match listMatch
		if err := rows.Scan(&match.rowID, &match.listID); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan list row: %w", err)
		}
		if seen[match.rowID] {
			continue
		}
		if normalizeListID(listType, match.listID) == target {
			seen[match.rowID] = true
			matches = append(matches, match)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate list rows: %w", err)
	}
	rows.Close()

	return matches, nil
}

// SaveList upserts one list row, preserving columns this call does not supply
// (last_synced, cached poster, and the stored list_id form).
func (s *Store) SaveList(ctx context.Context, p SaveListParams) error {
	idToSave := listIDToSave(p.ListType, p.ListID)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin save list transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	matches, err := findListRows(ctx, tx, p.ListType, idToSave)
	if err != nil {
		return err
	}

	if len(matches) > 0 {
		if _, err := tx.ExecContext(ctx,
			"UPDATE lists SET list_url = ?, item_count = ?, user_id = ? WHERE rowid = ?",
			p.ListURL, 0, p.UserID, matches[0].rowID,
		); err != nil {
			return fmt.Errorf("update list: %w", err)
		}
	} else {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO lists (list_type, list_id, list_url, item_count, user_id) VALUES (?, ?, ?, ?, ?)",
			p.ListType, idToSave, p.ListURL, 0, p.UserID,
		); err != nil {
			return fmt.Errorf("insert list: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit save list: %w", err)
	}
	return nil
}

// UpdateListUser reassigns the Seerr user for every row matching the list,
// tolerating bare-ID and full-URL forms.
func (s *Store) UpdateListUser(ctx context.Context, listType, listID, userID string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin update list user transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	matches, err := findListRows(ctx, tx, listType, listID)
	if err != nil {
		return false, err
	}
	if len(matches) == 0 {
		return false, nil
	}

	for _, match := range matches {
		if _, err := tx.ExecContext(ctx,
			"UPDATE lists SET user_id = ? WHERE rowid = ?",
			userID, match.rowID,
		); err != nil {
			return false, fmt.Errorf("update list user: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit update list user: %w", err)
	}
	return true, nil
}

// DeleteList deletes rows by exact list_type and list_id strings, with no
// normalisation (matching the Python delete_list behaviour).
func (s *Store) DeleteList(ctx context.Context, listType, listID string) (bool, error) {
	result, err := s.db.ExecContext(ctx,
		"DELETE FROM lists WHERE list_type = ? AND list_id = ?",
		listType, listID,
	)
	if err != nil {
		return false, fmt.Errorf("delete list: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("delete list rows affected: %w", err)
	}
	return affected > 0, nil
}

// SeerrUsers returns every known Seerr user ordered by numeric ID. Timestamps
// are cast to TEXT so they scan as the raw SQLite value.
func (s *Store) SeerrUsers(ctx context.Context) ([]SeerrUser, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, display_name, email, avatar, CAST(last_synced AS TEXT)
		FROM overseerr_users
		ORDER BY CAST(id AS INTEGER)
	`)
	if err != nil {
		return nil, fmt.Errorf("query seerr users: %w", err)
	}
	defer rows.Close()

	users := make([]SeerrUser, 0)
	for rows.Next() {
		var user SeerrUser
		var email, avatar, lastSynced sql.NullString
		if err := rows.Scan(&user.ID, &user.DisplayName, &email, &avatar, &lastSynced); err != nil {
			return nil, fmt.Errorf("scan seerr user: %w", err)
		}
		if email.Valid {
			value := email.String
			user.Email = &value
		}
		if avatar.Valid {
			value := avatar.String
			user.Avatar = &value
		}
		if lastSynced.Valid {
			value := lastSynced.String
			user.LastSynced = &value
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate seerr users: %w", err)
	}
	return users, nil
}
