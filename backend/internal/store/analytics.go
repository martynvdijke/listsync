package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// SyncStatsBreakdown is the per-bucket count the dashboard shows next to the
// headline sync numbers.
type SyncStatsBreakdown struct {
	NewlyRequested   int `json:"newly_requested"`
	AlreadyRequested int `json:"already_requested"`
	Available        int `json:"available"`
	Skipped          int `json:"skipped"`
	Errors           int `json:"errors"`
}

// SyncStats mirrors GET /api/stats/sync.
type SyncStats struct {
	TotalProcessed          int                `json:"total_processed"`
	SuccessfulItems         int                `json:"successful_items"`
	TotalRequested          int                `json:"total_requested"`
	TotalErrors             int                `json:"total_errors"`
	SuccessRate             float64            `json:"success_rate"`
	DuplicatesInCurrentSync int                `json:"duplicates_in_current_sync"`
	LastUpdated             *string            `json:"last_updated"`
	Breakdown               SyncStatsBreakdown `json:"breakdown"`
}

// DataQuality mirrors GET /api/stats/data-quality.
type DataQuality struct {
	TotalRawItems      int              `json:"total_raw_items"`
	TotalUniqueItems   int              `json:"total_unique_items"`
	DuplicatesFound    int              `json:"duplicates_found"`
	StatusBreakdown    map[string]int   `json:"status_breakdown"`
	UniqueSuccessCount int              `json:"unique_success_count"`
	UniqueFailureCount int              `json:"unique_failure_count"`
	SuccessRate        float64          `json:"success_rate"`
	MostDuplicated     [][2]interface{} `json:"most_duplicated"`
}

// StatusGroup is one bucket of GET /api/stats/status-breakdown.
type StatusGroup struct {
	Count    int      `json:"count"`
	Statuses []string `json:"statuses"`
}

// StatusBreakdown mirrors GET /api/stats/status-breakdown.
type StatusBreakdown struct {
	Successful StatusGroup `json:"successful"`
	Failed     StatusGroup `json:"failed"`
	Other      StatusGroup `json:"other"`
}

// ItemsQuery carries the /api/items filters. Page is 1-based.
type ItemsQuery struct {
	Page      int
	Limit     int
	Search    string
	MediaType string
	Status    string
}

// ItemListSource is one list an item was synced from.
type ItemListSource struct {
	ListType    string  `json:"list_type"`
	ListID      string  `json:"list_id"`
	DisplayName *string `json:"display_name"`
}

// ItemRow is one row of GET /api/items.
type ItemRow struct {
	ID          int64            `json:"id"`
	Title       string           `json:"title"`
	MediaType   string           `json:"media_type"`
	Year        *int             `json:"year"`
	ImdbID      *string          `json:"imdb_id"`
	OverseerrID *int64           `json:"overseerr_id"`
	Status      *string          `json:"status"`
	LastSynced  *string          `json:"last_synced"`
	ListSources []ItemListSource `json:"list_sources"`
}

// ItemsPage is the paginated GET /api/items response.
type ItemsPage struct {
	Items      []ItemRow `json:"items"`
	Total      int       `json:"total"`
	Page       int       `json:"page"`
	Limit      int       `json:"limit"`
	TotalPages int       `json:"total_pages"`
}

// Status buckets used by the Python reporting layer. Kept verbatim so the Go
// API classifies items exactly as the Python one does.
var (
	newlyRequestedStatuses   = []string{"requested"}
	alreadyRequestedStatuses = []string{"already_requested"}
	availableStatuses        = []string{"already_available", "available"}
	skippedStatuses          = []string{"skipped"}
	dataQualitySuccess       = []string{"already_available", "already_requested", "available", "requested"}
	dataQualityFailure       = []string{"not_found", "error"}
	statusBreakdownSuccess   = []string{"already_available", "already_requested", "available", "requested"}
	statusBreakdownFailure   = []string{"not_found", "error"}
	syncFailureStatuses      = []string{"not_found", "error", "request_failed"}
)

// statusPriority mirrors get_deduplicated_items' preference order; a higher
// number wins when the same title appears with different statuses.
var statusPriority = map[string]int{
	"requested":         100,
	"already_requested": 90,
	"already_available": 80,
	"available":         70,
	"not_found":         20,
	"error":             10,
	"skipped":           5,
}

// analyticsItem is the subset of synced_items the reporting queries dedupe on.
type analyticsItem struct {
	ID             int64
	Title          string
	MediaType      string
	OverseerrID    *int64
	Status         *string
	LastSynced     *string
	SourceListType *string
	SourceListID   *string
}

func (s *Store) syncedItems(ctx context.Context) ([]analyticsItem, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, title, media_type, overseerr_id, status, CAST(last_synced AS TEXT),
		       source_list_type, source_list_id
		FROM synced_items
	`)
	if err != nil {
		return nil, fmt.Errorf("query synced items: %w", err)
	}
	defer rows.Close()

	items := make([]analyticsItem, 0)
	for rows.Next() {
		var item analyticsItem
		if err := rows.Scan(
			&item.ID,
			&item.Title,
			&item.MediaType,
			&item.OverseerrID,
			&item.Status,
			&item.LastSynced,
			&item.SourceListType,
			&item.SourceListID,
		); err != nil {
			return nil, fmt.Errorf("scan synced item: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate synced items: %w", err)
	}
	return items, nil
}

func itemStatus(item analyticsItem) string {
	if item.Status == nil {
		return ""
	}
	return *item.Status
}

// dedupeByStatusPriority reproduces get_deduplicated_items: same title+media
// type, higher status priority wins, then an item with an overseerr id, then
// the more recently synced one.
func dedupeByStatusPriority(items []analyticsItem) []analyticsItem {
	unique := make(map[string]analyticsItem, len(items))
	order := make([]string, 0, len(items))

	for _, item := range items {
		key := strings.ToLower(strings.TrimSpace(item.Title + "_" + item.MediaType))
		existing, ok := unique[key]
		if !ok {
			unique[key] = item
			order = append(order, key)
			continue
		}

		currentPriority := statusPriority[itemStatus(item)]
		existingPriority := statusPriority[itemStatus(existing)]

		replace := false
		switch {
		case currentPriority > existingPriority:
			replace = true
		case currentPriority == existingPriority:
			switch {
			case item.OverseerrID != nil && existing.OverseerrID == nil:
				replace = true
			case item.OverseerrID != nil && existing.OverseerrID != nil,
				item.OverseerrID == nil && existing.OverseerrID == nil:
				if newerTimestamp(item.LastSynced, existing.LastSynced) {
					replace = true
				}
			}
		}

		if replace {
			unique[key] = item
		}
	}

	result := make([]analyticsItem, 0, len(unique))
	for _, key := range order {
		result = append(result, unique[key])
	}
	return result
}

// dedupeByRecency reproduces analyze_data_quality's dedupe rule, which is not
// the status-priority one: an item with an overseerr id replaces one without,
// and otherwise the newest last_synced wins.
func dedupeByRecency(items []analyticsItem) []analyticsItem {
	unique := make(map[string]analyticsItem, len(items))
	order := make([]string, 0, len(items))

	for _, item := range items {
		key := strings.ToLower(item.Title + "_" + item.MediaType)
		existing, ok := unique[key]
		if !ok {
			unique[key] = item
			order = append(order, key)
			continue
		}
		if (item.OverseerrID != nil && existing.OverseerrID == nil) ||
			newerTimestamp(item.LastSynced, existing.LastSynced) {
			unique[key] = item
		}
	}

	result := make([]analyticsItem, 0, len(unique))
	for _, key := range order {
		result = append(result, unique[key])
	}
	return result
}

// newerTimestamp compares SQLite TEXT timestamps lexicographically, treating a
// missing value as the empty string (so NULL never wins).
func newerTimestamp(candidate, current *string) bool {
	var candidateValue, currentValue string
	if candidate != nil {
		candidateValue = *candidate
	}
	if current != nil {
		currentValue = *current
	}
	return candidateValue > currentValue
}

func countStatuses(items []analyticsItem, statuses []string) int {
	wanted := make(map[string]struct{}, len(statuses))
	for _, status := range statuses {
		wanted[status] = struct{}{}
	}
	count := 0
	for _, item := range items {
		if _, ok := wanted[itemStatus(item)]; ok {
			count++
		}
	}
	return count
}

// SyncStats returns GET /api/stats/sync: deduplicated item counts plus the
// failure and duplicate counts read from the structured sync records.
func (s *Store) SyncStats(ctx context.Context) (SyncStats, error) {
	rows, err := s.syncedItems(ctx)
	if err != nil {
		return SyncStats{}, err
	}
	unique := dedupeByStatusPriority(rows)

	newlyRequested := countStatuses(unique, newlyRequestedStatuses)
	alreadyRequested := countStatuses(unique, alreadyRequestedStatuses)
	available := countStatuses(unique, availableStatuses)
	skipped := countStatuses(unique, skippedStatuses)

	// Python reports errors from sync_items (the same source as /api/failures),
	// not from the deduplicated synced_items statuses.
	logBasedErrors, err := s.failureCount(ctx)
	if err != nil {
		return SyncStats{}, err
	}
	duplicates, err := s.duplicateCount(ctx)
	if err != nil {
		return SyncStats{}, err
	}
	lastUpdated, err := s.lastSyncComplete(ctx)
	if err != nil {
		return SyncStats{}, err
	}

	totalProcessed := len(unique)
	successful := newlyRequested + alreadyRequested + available + skipped

	stats := SyncStats{
		TotalProcessed:          totalProcessed,
		SuccessfulItems:         successful,
		TotalRequested:          newlyRequested,
		TotalErrors:             logBasedErrors,
		DuplicatesInCurrentSync: duplicates,
		LastUpdated:             lastUpdated,
		Breakdown: SyncStatsBreakdown{
			NewlyRequested:   newlyRequested,
			AlreadyRequested: alreadyRequested,
			Available:        available,
			Skipped:          skipped,
			Errors:           logBasedErrors,
		},
	}
	if totalProcessed > 0 {
		stats.SuccessRate = float64(successful) / float64(totalProcessed) * 100
	}
	return stats, nil
}

// failureCount is query_sync_items(statuses=["not_found","error","request_failed"], limit=0)["total"].
func (s *Store) failureCount(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM sync_items
		WHERE status IN ('not_found', 'error', 'request_failed')
	`).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count sync failures: %w", err)
	}
	return count, nil
}

// duplicateCount counts repeat occurrences of a title within the most recent
// sync session, as get_duplicate_count does.
func (s *Store) duplicateCount(ctx context.Context) (int, error) {
	var syncID int64
	err := s.db.QueryRowContext(ctx, `
		SELECT id FROM sync_history ORDER BY start_time DESC LIMIT 1
	`).Scan(&syncID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("query latest sync session: %w", err)
	}

	var duplicates int
	err = s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(c - 1), 0) FROM (
			SELECT COUNT(*) AS c
			FROM sync_items
			WHERE sync_id = ?
			GROUP BY LOWER(TRIM(title))
			HAVING COUNT(*) > 1
		)
	`, syncID).Scan(&duplicates)
	if err != nil {
		return 0, fmt.Errorf("count duplicate items: %w", err)
	}
	return duplicates, nil
}

// lastSyncComplete is the end_time of the newest finished sync session, falling
// back to MAX(last_synced) like get_sync_info does. The Python endpoint also
// considers the log file's mtime; the Go service is DB-only.
func (s *Store) lastSyncComplete(ctx context.Context) (*string, error) {
	var endTime *string
	err := s.db.QueryRowContext(ctx, `
		SELECT CAST(end_time AS TEXT)
		FROM sync_history
		WHERE COALESCE(in_progress, 0) = 0
		  AND end_time IS NOT NULL
		  AND TRIM(end_time) <> ''
		ORDER BY start_time DESC
		LIMIT 1
	`).Scan(&endTime)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("query last completed sync: %w", err)
	}
	if endTime != nil {
		return endTime, nil
	}

	var lastSynced *string
	err = s.db.QueryRowContext(ctx, `SELECT CAST(MAX(last_synced) AS TEXT) FROM synced_items`).Scan(&lastSynced)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("query last synced time: %w", err)
	}
	return lastSynced, nil
}

// DataQuality returns GET /api/stats/data-quality: raw vs unique rows, the raw
// status histogram and the most duplicated titles.
func (s *Store) DataQuality(ctx context.Context) (DataQuality, error) {
	rows, err := s.syncedItems(ctx)
	if err != nil {
		return DataQuality{}, err
	}
	unique := dedupeByRecency(rows)

	statusCounts := make(map[string]int)
	titleCounts := make(map[string]int)
	for _, item := range rows {
		statusCounts[itemStatus(item)]++
		titleCounts[item.Title]++
	}

	uniqueSuccess := countStatuses(unique, dataQualitySuccess)
	uniqueFailure := countStatuses(unique, dataQualityFailure)

	analysis := DataQuality{
		TotalRawItems:      len(rows),
		TotalUniqueItems:   len(unique),
		DuplicatesFound:    len(rows) - len(unique),
		StatusBreakdown:    statusCounts,
		UniqueSuccessCount: uniqueSuccess,
		UniqueFailureCount: uniqueFailure,
		MostDuplicated:     mostDuplicated(titleCounts, 5),
	}
	if len(unique) > 0 {
		analysis.SuccessRate = float64(uniqueSuccess) / float64(len(unique)) * 100
	}
	return analysis, nil
}

// mostDuplicated is Counter.most_common(limit) with a deterministic tie-break:
// count descending, then title ascending.
func mostDuplicated(titleCounts map[string]int, limit int) [][2]interface{} {
	type pair struct {
		title string
		count int
	}
	pairs := make([]pair, 0, len(titleCounts))
	for title, count := range titleCounts {
		pairs = append(pairs, pair{title: title, count: count})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].count != pairs[j].count {
			return pairs[i].count > pairs[j].count
		}
		return pairs[i].title < pairs[j].title
	})
	if len(pairs) > limit {
		pairs = pairs[:limit]
	}

	result := make([][2]interface{}, 0, len(pairs))
	for _, item := range pairs {
		result = append(result, [2]interface{}{item.title, item.count})
	}
	return result
}

// StatusBreakdown returns GET /api/stats/status-breakdown.
func (s *Store) StatusBreakdown(ctx context.Context) (StatusBreakdown, error) {
	rows, err := s.syncedItems(ctx)
	if err != nil {
		return StatusBreakdown{}, err
	}
	unique := dedupeByStatusPriority(rows)

	successCount := countStatuses(unique, statusBreakdownSuccess)
	failureCount := countStatuses(unique, statusBreakdownFailure)

	otherStatuses := make(map[string]struct{})
	for _, item := range unique {
		status := itemStatus(item)
		if containsString(statusBreakdownSuccess, status) || containsString(statusBreakdownFailure, status) {
			continue
		}
		otherStatuses[status] = struct{}{}
	}
	otherList := make([]string, 0, len(otherStatuses))
	for status := range otherStatuses {
		otherList = append(otherList, status)
	}
	sort.Strings(otherList)

	return StatusBreakdown{
		Successful: StatusGroup{
			Count:    successCount,
			Statuses: append([]string(nil), statusBreakdownSuccess...),
		},
		Failed: StatusGroup{
			Count:    failureCount,
			Statuses: append([]string(nil), statusBreakdownFailure...),
		},
		Other: StatusGroup{
			Count:    len(unique) - successCount - failureCount,
			Statuses: otherList,
		},
	}, nil
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// Items returns GET /api/items: filtered, paginated synced items with the lists
// each came from.
func (s *Store) Items(ctx context.Context, q ItemsQuery) (ItemsPage, error) {
	page := q.Page
	if page < 1 {
		page = 1
	}
	limit := q.Limit
	if limit < 1 {
		limit = 50
	}

	where := make([]string, 0, 3)
	params := make([]interface{}, 0, 3)
	if search := strings.TrimSpace(q.Search); search != "" {
		where = append(where, "LOWER(title) LIKE ?")
		params = append(params, "%"+strings.ToLower(search)+"%")
	}
	if mediaType := strings.TrimSpace(q.MediaType); mediaType != "" {
		where = append(where, "media_type = ?")
		params = append(params, mediaType)
	}
	if status := strings.TrimSpace(q.Status); status != "" {
		where = append(where, "status = ?")
		params = append(params, status)
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}

	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synced_items"+whereSQL, params...).Scan(&total); err != nil {
		return ItemsPage{}, fmt.Errorf("count items: %w", err)
	}

	listSQL := `
		SELECT id, title, media_type, year, imdb_id, overseerr_id, status,
		       CAST(last_synced AS TEXT), source_list_type, source_list_id
		FROM synced_items` + whereSQL + `
		ORDER BY last_synced DESC, id ASC
		LIMIT ? OFFSET ?`
	pageParams := append(append([]interface{}{}, params...), limit, (page-1)*limit)

	rows, err := s.db.QueryContext(ctx, listSQL, pageParams...)
	if err != nil {
		return ItemsPage{}, fmt.Errorf("query items: %w", err)
	}
	defer rows.Close()

	items := make([]ItemRow, 0)
	itemIDs := make([]int64, 0)
	for rows.Next() {
		var (
			item           ItemRow
			year           sql.NullInt64
			sourceListType sql.NullString
			sourceListID   sql.NullString
		)
		if err := rows.Scan(
			&item.ID,
			&item.Title,
			&item.MediaType,
			&year,
			&item.ImdbID,
			&item.OverseerrID,
			&item.Status,
			&item.LastSynced,
			&sourceListType,
			&sourceListID,
		); err != nil {
			return ItemsPage{}, fmt.Errorf("scan item: %w", err)
		}
		if year.Valid {
			value := int(year.Int64)
			item.Year = &value
		}
		item.ListSources = []ItemListSource{}
		if sourceListType.Valid && sourceListID.Valid {
			// Kept for the per-item fallback below when item_lists has no row.
			typeValue := sourceListType.String
			idValue := sourceListID.String
			item.ListSources = append(item.ListSources, ItemListSource{
				ListType:    typeValue,
				ListID:      idValue,
				DisplayName: nil,
			})
		}
		items = append(items, item)
		itemIDs = append(itemIDs, item.ID)
	}
	if err := rows.Err(); err != nil {
		return ItemsPage{}, fmt.Errorf("iterate items: %w", err)
	}

	sources, err := s.itemListSources(ctx, itemIDs)
	if err != nil {
		return ItemsPage{}, err
	}
	for i := range items {
		// Python prefers the item_lists join rows; the source_list columns are
		// only a fallback when the junction table has nothing for the item.
		if fromJunction, ok := sources[items[i].ID]; ok && len(fromJunction) > 0 {
			items[i].ListSources = fromJunction
		}
	}

	totalPages := 0
	if total > 0 {
		totalPages = (total + limit - 1) / limit
	}

	return ItemsPage{
		Items:      items,
		Total:      total,
		Page:       page,
		Limit:      limit,
		TotalPages: totalPages,
	}, nil
}

// hasDisplayName reports whether the given table has a display_name column.
// The table name is always a package constant, never user input.
func (s *Store) hasDisplayName(ctx context.Context, table string) (bool, error) {
	rows, err := s.db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return false, fmt.Errorf("inspect %s columns: %w", table, err)
	}
	defer rows.Close()

	found := false
	for rows.Next() {
		var (
			columnID     int
			name         string
			columnType   string
			notNull      int
			defaultValue interface{}
			primaryKey   int
		)
		if err := rows.Scan(&columnID, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			return false, fmt.Errorf("scan %s column: %w", table, err)
		}
		if name == "display_name" {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate %s columns: %w", table, err)
	}
	return found, nil
}

// itemListSources is get_item_lists_for_items: one row per list per item,
// newest membership first, with the list's display name when the lists row
// still exists.
func (s *Store) itemListSources(ctx context.Context, itemIDs []int64) (map[int64][]ItemListSource, error) {
	result := make(map[int64][]ItemListSource)
	if len(itemIDs) == 0 {
		return result, nil
	}

	placeholders := make([]string, 0, len(itemIDs))
	params := make([]interface{}, 0, len(itemIDs))
	for _, id := range itemIDs {
		placeholders = append(placeholders, "?")
		params = append(params, id)
	}

	// The lists table may predate the display_name column (Python guards this
	// with PRAGMA table_info before choosing its query), so mirror that check
	// instead of assuming the column exists.
	hasDisplayName, err := s.hasDisplayName(ctx, "lists")
	if err != nil {
		return nil, err
	}

	var query string
	if hasDisplayName {
		query = `
		SELECT il.item_id, il.list_type, il.list_id, l.display_name
		FROM item_lists il
		LEFT JOIN lists l ON il.list_type = l.list_type AND il.list_id = l.list_id
		WHERE il.item_id IN (` + strings.Join(placeholders, ", ") + `)
		ORDER BY il.synced_at DESC, il.id DESC`
	} else {
		query = `
		SELECT il.item_id, il.list_type, il.list_id, NULL
		FROM item_lists il
		WHERE il.item_id IN (` + strings.Join(placeholders, ", ") + `)
		ORDER BY il.synced_at DESC, il.id DESC`
	}

	rows, err := s.db.QueryContext(ctx, query, params...)
	if err != nil {
		return nil, fmt.Errorf("query item lists: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			itemID      int64
			listType    string
			listID      string
			displayName *string
		)
		if err := rows.Scan(&itemID, &listType, &listID, &displayName); err != nil {
			return nil, fmt.Errorf("scan item list: %w", err)
		}
		result[itemID] = append(result[itemID], ItemListSource{
			ListType:    listType,
			ListID:      listID,
			DisplayName: displayName,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate item lists: %w", err)
	}
	return result, nil
}
