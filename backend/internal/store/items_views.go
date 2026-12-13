package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// This file implements the data access the Python reporting routers use for
// the item views and recent activity. The shapes and query semantics mirror
// list_sync/database.py (query_sync_items, query_requested_items,
// get_deduplicated_items and their helpers).

// SyncItemsQuery carries the filters query_sync_items accepts. Limit and
// Offset are pointers so "no limit" (Python's limit=None) is distinct from
// limit=0, which returns rows but still reports the unfiltered total.
type SyncItemsQuery struct {
	Statuses  []string
	Search    string
	MediaType string
	ListType  string
	ListID    string
	Limit     *int
	Offset    *int
}

// SyncItemRow is one sync_items row joined with its synced_items and
// sync_history context, mirroring the SELECT in query_sync_items.
type SyncItemRow struct {
	ID             int64
	Title          *string
	MediaType      *string
	Year           *int64
	IMDbID         *string
	TMDbID         *string
	OverseerrID    *int64
	Status         *string
	ListType       *string
	ListID         *string
	ProcessedAt    *string
	SyncSession    *string
	ItemNumber     int64
	TotalItems     int64
	ItemID         *int64
	DBStatus       *string
	SourceListType *string
	SourceListID   *string
	ErrorDetails   *string
}

// SyncItemsPage is the query_sync_items return value.
type SyncItemsPage struct {
	Items            []SyncItemRow
	Total            int
	Sessions         []string
	MovieCount       int
	TVCount          int
	LastSyncComplete *string
}

// RequestedItemsQuery carries the filters query_requested_items accepts.
type RequestedItemsQuery struct {
	Search       string
	StatusFilter string
	MediaType    string
	Limit        int
	Offset       int
}

// RequestedItemRow is one synced_items row returned by query_requested_items.
type RequestedItemRow struct {
	ID          int64
	Title       string
	MediaType   string
	IMDbID      *string
	OverseerrID *int64
	Status      *string
	LastSynced  *string
}

// RequestedItemsPage is the query_requested_items return value.
type RequestedItemsPage struct {
	Items      []RequestedItemRow
	TotalItems int
	TotalCount int
}

// EnrichedItemsQuery is the filter get_enriched_items applies before
// pagination. ListType empty means no list filter. ListID is the raw id and
// NormalizedListID its canonical form; Python matches either.
type EnrichedItemsQuery struct {
	Page             int
	Limit            int
	ListType         string
	ListID           string
	NormalizedListID string
}

// EnrichedItemRow is a deduplicated synced_items row with the batch-fetched
// tmdb_id, poster_url and list memberships attached.
type EnrichedItemRow struct {
	ID             int64
	Title          *string
	MediaType      *string
	Year           *int64
	IMDbID         *string
	TMDbID         interface{}
	OverseerrID    *int64
	Status         *string
	LastSynced     *string
	PosterURL      *string
	SourceListType *string
	SourceListID   *string
	ListSources    []ItemListSource
}

// EnrichedItemsPage is the paginated get_enriched_items payload.
type EnrichedItemsPage struct {
	Items      []EnrichedItemRow
	Total      int
	Page       int
	Limit      int
	TotalPages int
}

// NormalizeListID exposes the canonical list identifier the Python
// normalize_list_id helper produces.
func NormalizeListID(listType, listID string) string {
	return normalizeListID(listType, listID)
}

// SyncItems runs the query_sync_items SELECT plus its aggregate counters.
func (s *Store) SyncItems(ctx context.Context, q SyncItemsQuery) (SyncItemsPage, error) {
	where := make([]string, 0, 6)
	params := make([]interface{}, 0, 6)
	if len(q.Statuses) > 0 {
		placeholders := make([]string, 0, len(q.Statuses))
		for _, status := range q.Statuses {
			placeholders = append(placeholders, "?")
			params = append(params, status)
		}
		where = append(where, "si.status IN ("+strings.Join(placeholders, ", ")+")")
	}
	if search := strings.TrimSpace(q.Search); search != "" {
		where = append(where, "LOWER(si.title) LIKE ?")
		params = append(params, "%"+strings.ToLower(search)+"%")
	}
	if q.MediaType != "" {
		where = append(where, "si.media_type = ?")
		params = append(params, q.MediaType)
	}
	if q.ListType != "" {
		where = append(where, "si.list_type = ?")
		params = append(params, q.ListType)
	}
	if q.ListID != "" {
		where = append(where, "si.list_id = ?")
		params = append(params, q.ListID)
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}

	const baseFrom = "FROM sync_items si " +
		"LEFT JOIN synced_items syn ON si.item_id = syn.id " +
		"LEFT JOIN sync_history sh ON si.sync_id = sh.id"

	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) AS total "+baseFrom+whereSQL, params...).Scan(&total); err != nil {
		return SyncItemsPage{}, fmt.Errorf("count sync items: %w", err)
	}

	selectSQL := `
		SELECT
			si.id AS row_id,
			si.title,
			si.media_type,
			si.year,
			si.imdb_id,
			si.tmdb_id,
			si.overseerr_id,
			si.status,
			si.list_type,
			si.list_id,
			CAST(si.processed_at AS TEXT) AS processed_at,
			sh.session_id AS sync_session,
			COALESCE(rn.rn, ROW_NUMBER() OVER (PARTITION BY si.sync_id ORDER BY si.processed_at, si.id)) AS item_number,
			COALESCE(st.total, COUNT(*) OVER (PARTITION BY si.sync_id)) AS total_items,
			si.item_id,
			syn.status AS db_status,
			syn.source_list_type AS source_list_type,
			syn.source_list_id AS source_list_id,
			si.error_details
		` + baseFrom + `
		LEFT JOIN (SELECT sync_id, COUNT(*) AS total FROM sync_items GROUP BY sync_id) st ON st.sync_id = si.sync_id
		LEFT JOIN (SELECT id, ROW_NUMBER() OVER (PARTITION BY sync_id ORDER BY processed_at, id) AS rn FROM sync_items) rn ON rn.id = si.id
		` + whereSQL + `
		ORDER BY si.processed_at DESC, si.id DESC`
	selectParams := append([]interface{}{}, params...)
	if q.Limit != nil {
		selectSQL += " LIMIT ?"
		selectParams = append(selectParams, *q.Limit)
		if q.Offset != nil {
			selectSQL += " OFFSET ?"
			selectParams = append(selectParams, *q.Offset)
		}
	} else if q.Offset != nil {
		selectSQL += " LIMIT -1 OFFSET ?"
		selectParams = append(selectParams, *q.Offset)
	}

	rows, err := s.db.QueryContext(ctx, selectSQL, selectParams...)
	if err != nil {
		return SyncItemsPage{}, fmt.Errorf("query sync items: %w", err)
	}
	defer rows.Close()

	items := make([]SyncItemRow, 0)
	for rows.Next() {
		var (
			item        SyncItemRow
			title       sql.NullString
			mediaType   sql.NullString
			year        sql.NullInt64
			imdbID      sql.NullString
			tmdbID      sql.NullString
			overseerrID sql.NullInt64
			status      sql.NullString
			listType    sql.NullString
			listID      sql.NullString
			processedAt sql.NullString
			session     sql.NullString
			itemID      sql.NullInt64
			dbStatus    sql.NullString
			sourceType  sql.NullString
			sourceID    sql.NullString
			errorDetail sql.NullString
		)
		if err := rows.Scan(
			&item.ID,
			&title,
			&mediaType,
			&year,
			&imdbID,
			&tmdbID,
			&overseerrID,
			&status,
			&listType,
			&listID,
			&processedAt,
			&session,
			&item.ItemNumber,
			&item.TotalItems,
			&itemID,
			&dbStatus,
			&sourceType,
			&sourceID,
			&errorDetail,
		); err != nil {
			return SyncItemsPage{}, fmt.Errorf("scan sync item: %w", err)
		}
		item.Title = nullStringPtr(title)
		item.MediaType = nullStringPtr(mediaType)
		if year.Valid {
			value := year.Int64
			item.Year = &value
		}
		item.IMDbID = nullStringPtr(imdbID)
		item.TMDbID = nullStringPtr(tmdbID)
		if overseerrID.Valid {
			value := overseerrID.Int64
			item.OverseerrID = &value
		}
		item.Status = nullStringPtr(status)
		item.ListType = nullStringPtr(listType)
		item.ListID = nullStringPtr(listID)
		item.ProcessedAt = toISOString(nullStringPtr(processedAt))
		item.SyncSession = nullStringPtr(session)
		if itemID.Valid {
			value := itemID.Int64
			item.ItemID = &value
		}
		item.DBStatus = nullStringPtr(dbStatus)
		item.SourceListType = nullStringPtr(sourceType)
		item.SourceListID = nullStringPtr(sourceID)
		item.ErrorDetails = nullStringPtr(errorDetail)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return SyncItemsPage{}, fmt.Errorf("iterate sync items: %w", err)
	}

	typeCounts := make(map[string]int)
	countRows, err := s.db.QueryContext(ctx,
		"SELECT si.media_type, COUNT(*) AS count "+baseFrom+whereSQL+" GROUP BY si.media_type", params...)
	if err != nil {
		return SyncItemsPage{}, fmt.Errorf("count sync item media types: %w", err)
	}
	for countRows.Next() {
		var mediaType sql.NullString
		var count int
		if err := countRows.Scan(&mediaType, &count); err != nil {
			countRows.Close()
			return SyncItemsPage{}, fmt.Errorf("scan sync item media type: %w", err)
		}
		if mediaType.Valid {
			typeCounts[mediaType.String] = count
		}
	}
	if err := countRows.Err(); err != nil {
		countRows.Close()
		return SyncItemsPage{}, fmt.Errorf("iterate sync item media types: %w", err)
	}
	countRows.Close()

	sessions := make([]string, 0)
	sessionRows, err := s.db.QueryContext(ctx, `
		SELECT sh.session_id AS session_id
		FROM sync_items si
		JOIN sync_history sh ON si.sync_id = sh.id
		GROUP BY sh.session_id
		ORDER BY MAX(sh.start_time) DESC`)
	if err != nil {
		return SyncItemsPage{}, fmt.Errorf("query sync item sessions: %w", err)
	}
	for sessionRows.Next() {
		var sessionID sql.NullString
		if err := sessionRows.Scan(&sessionID); err != nil {
			sessionRows.Close()
			return SyncItemsPage{}, fmt.Errorf("scan sync item session: %w", err)
		}
		if sessionID.Valid {
			sessions = append(sessions, sessionID.String)
		}
	}
	if err := sessionRows.Err(); err != nil {
		sessionRows.Close()
		return SyncItemsPage{}, fmt.Errorf("iterate sync item sessions: %w", err)
	}
	sessionRows.Close()

	lastSync, err := s.lastSyncComplete(ctx)
	if err != nil {
		return SyncItemsPage{}, err
	}

	return SyncItemsPage{
		Items:            items,
		Total:            total,
		Sessions:         sessions,
		MovieCount:       typeCounts["movie"],
		TVCount:          typeCounts["tv"],
		LastSyncComplete: toISOString(lastSync),
	}, nil
}

// RequestedItems runs query_requested_items: every synced_items row whose
// status is 'requested', with search/status/media filters and paging.
func (s *Store) RequestedItems(ctx context.Context, q RequestedItemsQuery) (RequestedItemsPage, error) {
	where := []string{"status = 'requested'"}
	params := make([]interface{}, 0, 3)
	if search := strings.TrimSpace(q.Search); search != "" {
		where = append(where, "LOWER(title) LIKE ?")
		params = append(params, "%"+strings.ToLower(search)+"%")
	}
	if strings.TrimSpace(q.StatusFilter) != "" {
		where = append(where, "status = ?")
		params = append(params, q.StatusFilter)
	}
	if strings.TrimSpace(q.MediaType) != "" {
		where = append(where, "media_type = ?")
		params = append(params, q.MediaType)
	}
	whereSQL := " WHERE " + strings.Join(where, " AND ")

	var totalItems int
	if err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM synced_items"+whereSQL, params...).Scan(&totalItems); err != nil {
		return RequestedItemsPage{}, fmt.Errorf("count requested items: %w", err)
	}

	var totalCount int
	if err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM synced_items WHERE status = 'requested'").Scan(&totalCount); err != nil {
		return RequestedItemsPage{}, fmt.Errorf("count all requested items: %w", err)
	}

	rows, err := s.db.QueryContext(ctx,
		"SELECT id, title, media_type, imdb_id, overseerr_id, status, CAST(last_synced AS TEXT) AS last_synced FROM synced_items"+
			whereSQL+" ORDER BY last_synced DESC LIMIT ? OFFSET ?",
		append(params, q.Limit, q.Offset)...)
	if err != nil {
		return RequestedItemsPage{}, fmt.Errorf("query requested items: %w", err)
	}
	defer rows.Close()

	items := make([]RequestedItemRow, 0)
	for rows.Next() {
		var (
			item        RequestedItemRow
			imdbID      sql.NullString
			overseerrID sql.NullInt64
			status      sql.NullString
			lastSynced  sql.NullString
		)
		if err := rows.Scan(
			&item.ID,
			&item.Title,
			&item.MediaType,
			&imdbID,
			&overseerrID,
			&status,
			&lastSynced,
		); err != nil {
			return RequestedItemsPage{}, fmt.Errorf("scan requested item: %w", err)
		}
		item.IMDbID = nullStringPtr(imdbID)
		if overseerrID.Valid {
			value := overseerrID.Int64
			item.OverseerrID = &value
		}
		item.Status = nullStringPtr(status)
		item.LastSynced = nullStringPtr(lastSynced)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return RequestedItemsPage{}, fmt.Errorf("iterate requested items: %w", err)
	}

	return RequestedItemsPage{Items: items, TotalItems: totalItems, TotalCount: totalCount}, nil
}

var enrichedStatusPriority = map[string]int{
	"requested":         100,
	"already_requested": 90,
	"already_available": 80,
	"available":         70,
	"not_found":         20,
	"error":             10,
	"skipped":           5,
}

// EnrichedItems reproduces get_deduplicated_items followed by the list filter,
// sort and pagination from get_enriched_items, and attaches the batch-fetched
// tmdb_id/poster_url/list_sources for the page.
func (s *Store) EnrichedItems(ctx context.Context, q EnrichedItemsQuery) (EnrichedItemsPage, error) {
	if q.Page < 1 {
		q.Page = 1
	}
	if q.Limit < 1 {
		q.Limit = 50
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, title, media_type, year, imdb_id, overseerr_id, status,
		       CAST(last_synced AS TEXT) AS last_synced, source_list_type, source_list_id
		FROM synced_items`)
	if err != nil {
		return EnrichedItemsPage{}, fmt.Errorf("query synced items: %w", err)
	}

	type rawItem struct {
		id             int64
		title          *string
		mediaType      *string
		year           *int64
		imdbID         *string
		overseerrID    *int64
		status         *string
		lastSynced     *string
		sourceListType *string
		sourceListID   *string
	}
	raw := make([]rawItem, 0)
	for rows.Next() {
		var (
			item        rawItem
			title       sql.NullString
			mediaType   sql.NullString
			year        sql.NullInt64
			imdbID      sql.NullString
			overseerrID sql.NullInt64
			status      sql.NullString
			lastSynced  sql.NullString
			sourceType  sql.NullString
			sourceID    sql.NullString
		)
		if err := rows.Scan(
			&item.id,
			&title,
			&mediaType,
			&year,
			&imdbID,
			&overseerrID,
			&status,
			&lastSynced,
			&sourceType,
			&sourceID,
		); err != nil {
			rows.Close()
			return EnrichedItemsPage{}, fmt.Errorf("scan synced item: %w", err)
		}
		item.title = nullStringPtr(title)
		item.mediaType = nullStringPtr(mediaType)
		if year.Valid {
			value := year.Int64
			item.year = &value
		}
		item.imdbID = nullStringPtr(imdbID)
		if overseerrID.Valid {
			value := overseerrID.Int64
			item.overseerrID = &value
		}
		item.status = nullStringPtr(status)
		item.lastSynced = nullStringPtr(lastSynced)
		item.sourceListType = nullStringPtr(sourceType)
		item.sourceListID = nullStringPtr(sourceID)
		raw = append(raw, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return EnrichedItemsPage{}, fmt.Errorf("iterate synced items: %w", err)
	}
	rows.Close()

	// get_deduplicated_items: key on lower(trim(title_media_type)), keeping the
	// higher-status row and breaking ties by overseerr_id then recency. The
	// map preserves first-seen order like Python's dict.
	order := make([]string, 0, len(raw))
	unique := make(map[string]rawItem, len(raw))
	for _, item := range raw {
		title := ""
		if item.title != nil {
			title = *item.title
		}
		mediaType := ""
		if item.mediaType != nil {
			mediaType = *item.mediaType
		}
		key := strings.ToLower(strings.TrimSpace(title + "_" + mediaType))
		existing, found := unique[key]
		if !found {
			unique[key] = item
			order = append(order, key)
			continue
		}

		status := ""
		if item.status != nil {
			status = *item.status
		}
		existingStatus := ""
		if existing.status != nil {
			existingStatus = *existing.status
		}
		currentPriority := enrichedStatusPriority[status]
		existingPriority := enrichedStatusPriority[existingStatus]

		replace := false
		switch {
		case currentPriority > existingPriority:
			replace = true
		case currentPriority == existingPriority:
			currentHasID := item.overseerrID != nil
			existingHasID := existing.overseerrID != nil
			if currentHasID && !existingHasID {
				replace = true
			} else if currentHasID == existingHasID {
				currentSynced := ""
				if item.lastSynced != nil {
					currentSynced = *item.lastSynced
				}
				existingSynced := ""
				if existing.lastSynced != nil {
					existingSynced = *existing.lastSynced
				}
				if currentSynced > existingSynced {
					replace = true
				}
			}
		}
		if replace {
			unique[key] = item
		}
	}

	filtered := make([]rawItem, 0, len(order))
	for _, key := range order {
		item := unique[key]
		if q.ListType != "" {
			if item.sourceListType == nil || *item.sourceListType != q.ListType {
				continue
			}
			if item.sourceListID == nil {
				continue
			}
			if *item.sourceListID != q.NormalizedListID && *item.sourceListID != q.ListID {
				continue
			}
		}
		filtered = append(filtered, item)
	}

	total := len(filtered)
	sort.SliceStable(filtered, func(i, j int) bool {
		left := ""
		if filtered[i].lastSynced != nil {
			left = *filtered[i].lastSynced
		}
		right := ""
		if filtered[j].lastSynced != nil {
			right = *filtered[j].lastSynced
		}
		return left > right
	})

	totalPages := 0
	if total > 0 {
		totalPages = (total + q.Limit - 1) / q.Limit
	}
	start := (q.Page - 1) * q.Limit
	end := start + q.Limit
	if start > total {
		start = total
	}
	if end > total {
		end = total
	}
	pageItems := filtered[start:end]

	itemIDs := make([]int64, 0, len(pageItems))
	for _, item := range pageItems {
		itemIDs = append(itemIDs, item.id)
	}
	tmdbIDs, posters, err := s.itemTMDbAndPosters(ctx, itemIDs)
	if err != nil {
		return EnrichedItemsPage{}, err
	}
	sources, err := s.itemListSources(ctx, itemIDs)
	if err != nil {
		return EnrichedItemsPage{}, err
	}

	items := make([]EnrichedItemRow, 0, len(pageItems))
	for _, item := range pageItems {
		enriched := EnrichedItemRow{
			ID:             item.id,
			Title:          item.title,
			MediaType:      item.mediaType,
			Year:           item.year,
			IMDbID:         item.imdbID,
			OverseerrID:    item.overseerrID,
			Status:         item.status,
			LastSynced:     item.lastSynced,
			SourceListType: item.sourceListType,
			SourceListID:   item.sourceListID,
		}
		if rawID, ok := tmdbIDs[item.id]; ok {
			enriched.TMDbID = coerceTMDbID(rawID)
		}
		if poster, ok := posters[item.id]; ok {
			enriched.PosterURL = poster
		}
		if fromJunction, ok := sources[item.id]; ok && len(fromJunction) > 0 {
			enriched.ListSources = fromJunction
		} else if item.sourceListType != nil && item.sourceListID != nil {
			enriched.ListSources = []ItemListSource{{
				ListType:    *item.sourceListType,
				ListID:      *item.sourceListID,
				DisplayName: nil,
			}}
		} else {
			enriched.ListSources = []ItemListSource{}
		}
		items = append(items, enriched)
	}

	return EnrichedItemsPage{
		Items:      items,
		Total:      total,
		Page:       q.Page,
		Limit:      q.Limit,
		TotalPages: totalPages,
	}, nil
}

// itemTMDbAndPosters is get_item_tmdb_and_posters: tmdb_id only when truthy,
// poster_url always (including NULL).
func (s *Store) itemTMDbAndPosters(ctx context.Context, itemIDs []int64) (map[int64]string, map[int64]*string, error) {
	tmdbIDs := make(map[int64]string)
	posters := make(map[int64]*string)
	if len(itemIDs) == 0 {
		return tmdbIDs, posters, nil
	}
	placeholders := make([]string, 0, len(itemIDs))
	params := make([]interface{}, 0, len(itemIDs))
	for _, id := range itemIDs {
		placeholders = append(placeholders, "?")
		params = append(params, id)
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT id, tmdb_id, poster_url FROM synced_items WHERE id IN ("+
			strings.Join(placeholders, ", ")+")", params...)
	if err != nil {
		return nil, nil, fmt.Errorf("query item metadata: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id        int64
			tmdbID    sql.NullString
			posterURL sql.NullString
		)
		if err := rows.Scan(&id, &tmdbID, &posterURL); err != nil {
			return nil, nil, fmt.Errorf("scan item metadata: %w", err)
		}
		if tmdbID.Valid && tmdbID.String != "" {
			tmdbIDs[id] = tmdbID.String
		}
		posters[id] = nullStringPtr(posterURL)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate item metadata: %w", err)
	}
	return tmdbIDs, posters, nil
}

// coerceTMDbID mirrors the Python endpoint: a numeric string becomes an int,
// anything else is passed through as-is.
func coerceTMDbID(value string) interface{} {
	if parsed, err := strconv.ParseInt(value, 10, 64); err == nil {
		return parsed
	}
	return value
}
