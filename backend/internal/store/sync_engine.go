package store

// Sync-engine persistence primitives.
//
// Ports the following helpers from list_sync/database.py:
//   - should_sync_item (48-hour window keyed only on overseerr_id)
//   - save_sync_result (identity chain overseerr_id -> imdb_id -> tmdb_id,
//     skipped-vs-normal upsert semantics, and item_lists linkage)
//   - get_list_user_id
//   - update_list_sync_info
//   - update_item_poster_url
//
// Deliberate divergences from Python, all required by the pinned Go API:
//   - GetListUserID returns "" for a list whose user_id is NULL; Python
//     substitutes DEFAULT_REQUESTER_USER_ID ("1"). The caller owns that
//     fallback here.
//   - UpdateListSyncInfo uses the same id/URL tolerant matching as
//     GetListUserID and updates every matching row. Python's
//     update_list_sync_info matches the stored list_id exactly and updates
//     that single row.
//   - UpdateItemPosterURL also sets poster_cached_at = CURRENT_TIMESTAMP,
//     exactly as Python's update_item_poster_url does. (The task text claimed
//     otherwise; the Python source at database.py ~2087-2103 sets it.)
//   - UpdateItemPosterURL and UpdateListSyncInfo report no error when no row
//     matches, matching Python's silent no-op.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// SyncSourceList is one list an item was seen in.
type SyncSourceList struct {
	ListType string
	ListID   string
	UserID   string
}

// SaveSyncResultParams is the input to SaveSyncResult.
type SaveSyncResultParams struct {
	Title       string
	MediaType   string
	Year        *int64
	IMDBID      *string
	TMDBID      *string // written to the TEXT column; nil stays NULL
	OverseerrID *int64
	Status      string
	Sources     []SyncSourceList
}

// ShouldSyncItem reports whether an item with this Seerr id was last synced
// more than 48 hours ago (or never). Only overseerr_id is considered, and the
// window is evaluated by SQLite in UTC.
func (s *Store) ShouldSyncItem(ctx context.Context, overseerrID int64) (bool, error) {
	var lastSynced *string
	err := s.db.QueryRowContext(ctx, `
		SELECT CAST(last_synced AS TEXT) FROM synced_items
		WHERE overseerr_id = ?
		AND last_synced > datetime('now', '-48 hours')
	`, overseerrID).Scan(&lastSynced)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("query should sync item %d: %w", overseerrID, err)
	}
	return false, nil
}

// SaveSyncResult upserts a synced_items row and links it to every source list,
// returning the synced_items.id. It runs in a single transaction.
func (s *Store) SaveSyncResult(ctx context.Context, p SaveSyncResultParams) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin save sync result: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	itemID, err := findSyncItemID(ctx, tx, p)
	if err != nil {
		return 0, err
	}

	// The "last source wins" pair, exactly as Python writes list_type/list_id.
	var sourceType, sourceID *string
	if n := len(p.Sources); n > 0 {
		last := p.Sources[n-1]
		sourceType, sourceID = &last.ListType, &last.ListID
	}

	if p.Status == "skipped" {
		if itemID != 0 {
			// Skipped items keep their existing last_synced.
			if _, err := tx.ExecContext(ctx, `
				UPDATE synced_items
				SET status = ?, title = ?, media_type = ?, year = ?,
				    imdb_id = ?, tmdb_id = ?,
				    source_list_type = ?, source_list_id = ?
				WHERE id = ?
			`, p.Status, p.Title, p.MediaType, p.Year, p.IMDBID, p.TMDBID,
				sourceType, sourceID, itemID); err != nil {
				return 0, fmt.Errorf("update skipped sync item %d: %w", itemID, err)
			}
		} else {
			id, err := insertSyncItem(ctx, tx, p, sourceType, sourceID)
			if err != nil {
				return 0, err
			}
			itemID = id
		}
	} else if itemID != 0 {
		if _, err := tx.ExecContext(ctx, `
			UPDATE synced_items
			SET title = ?, media_type = ?, year = ?, imdb_id = ?, tmdb_id = ?,
			    overseerr_id = ?, status = ?, last_synced = CURRENT_TIMESTAMP,
			    source_list_type = ?, source_list_id = ?
			WHERE id = ?
		`, p.Title, p.MediaType, p.Year, p.IMDBID, p.TMDBID,
			p.OverseerrID, p.Status, sourceType, sourceID, itemID); err != nil {
			return 0, fmt.Errorf("update sync item %d: %w", itemID, err)
		}
	} else {
		id, err := insertSyncItem(ctx, tx, p, sourceType, sourceID)
		if err != nil {
			return 0, err
		}
		itemID = id
	}

	// itemID always exists here (inserted above or found), so the item_lists
	// FK cannot be violated by this loop.
	for _, source := range p.Sources {
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO item_lists (item_id, list_type, list_id, synced_at)
			VALUES (?, ?, ?, CURRENT_TIMESTAMP)
		`, itemID, source.ListType, source.ListID); err != nil {
			return 0, fmt.Errorf("link sync item %d to %s:%s: %w", itemID, source.ListType, source.ListID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit save sync result: %w", err)
	}
	return itemID, nil
}

// insertSyncItem writes a new synced_items row and returns its id.
func insertSyncItem(ctx context.Context, tx *sql.Tx, p SaveSyncResultParams, sourceType, sourceID *string) (int64, error) {
	res, err := tx.ExecContext(ctx, `
		INSERT INTO synced_items
			(title, media_type, year, imdb_id, tmdb_id, overseerr_id, status,
			 last_synced, source_list_type, source_list_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP, ?, ?)
	`, p.Title, p.MediaType, p.Year, p.IMDBID, p.TMDBID, p.OverseerrID,
		p.Status, sourceType, sourceID)
	if err != nil {
		return 0, fmt.Errorf("insert sync item: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("sync item last insert id: %w", err)
	}
	return id, nil
}

// findSyncItemID resolves an existing row via overseerr_id, then imdb_id, then
// tmdb_id. Steps with a nil key are skipped and the first hit wins.
//
// None of those columns is unique, so harder-than-expected matches are
// possible. LIMIT 1 pins the choice to one row (Python's fetchone behaves the
// same way, without an explicit order).
func findSyncItemID(ctx context.Context, tx *sql.Tx, p SaveSyncResultParams) (int64, error) {
	lookups := []struct {
		column  string
		value   any
		present bool
	}{
		{"overseerr_id", p.OverseerrID, p.OverseerrID != nil},
		{"imdb_id", p.IMDBID, p.IMDBID != nil},
		{"tmdb_id", p.TMDBID, p.TMDBID != nil},
	}
	for _, lookup := range lookups {
		if !lookup.present {
			continue
		}
		var id int64
		err := tx.QueryRowContext(ctx,
			"SELECT id FROM synced_items WHERE "+lookup.column+" = ? LIMIT 1",
			lookup.value,
		).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("lookup sync item by %s: %w", lookup.column, err)
		}
		return id, nil
	}
	return 0, nil
}

// GetListUserID returns the Seerr user assigned to a list, or "" when the list
// is absent or its user_id is NULL. Matching tolerates bare-id vs URL forms.
func (s *Store) GetListUserID(ctx context.Context, listType, listID string) (string, error) {
	matches, err := findListRows(ctx, s.db, listType, listID)
	if err != nil {
		return "", fmt.Errorf("find list %s:%s: %w", listType, listID, err)
	}
	if len(matches) == 0 {
		return "", nil
	}
	var userID string
	if err := s.db.QueryRowContext(ctx,
		"SELECT COALESCE(user_id, '') FROM lists WHERE rowid = ?", matches[0].rowID,
	).Scan(&userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", fmt.Errorf("query list user %s:%s: %w", listType, listID, err)
	}
	return userID, nil
}

// UpdateListSyncInfo sets item_count and last_synced for every list row that
// matches the type and id/URL form. Matching no rows is not an error.
func (s *Store) UpdateListSyncInfo(ctx context.Context, listType, listID string, itemCount int64) error {
	matches, err := findListRows(ctx, s.db, listType, listID)
	if err != nil {
		return fmt.Errorf("find list %s:%s: %w", listType, listID, err)
	}
	for _, match := range matches {
		if _, err := s.db.ExecContext(ctx, `
			UPDATE lists
			SET item_count = ?, last_synced = CURRENT_TIMESTAMP
			WHERE id = ?
		`, itemCount, match.rowID); err != nil {
			return fmt.Errorf("update list sync info %s:%s: %w", listType, listID, err)
		}
	}
	return nil
}

// UpdateItemPosterURL stores the (proxy) poster URL for an item.
func (s *Store) UpdateItemPosterURL(ctx context.Context, itemID int64, posterURL string) error {
	if _, err := s.db.ExecContext(ctx, `
		UPDATE synced_items
		SET poster_url = ?, poster_cached_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, posterURL, itemID); err != nil {
		return fmt.Errorf("update item poster url %d: %w", itemID, err)
	}
	return nil
}
