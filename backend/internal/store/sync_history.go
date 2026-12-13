package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// SyncSessionsQuery selects sync sessions for the history list endpoints.
type SyncSessionsQuery struct {
	Limit     int // 0 => caller default already applied
	Offset    int
	SyncType  string // "" = all, or "full" / "single"
	StartDate string // "" or "YYYY-MM-DD"
	EndDate   string // "" or "YYYY-MM-DD"
}

// SyncSessionList is the per-session summary of a list that was synced.
type SyncSessionList struct {
	Type      string  `json:"type"`
	ID        string  `json:"id"`
	URL       *string `json:"url"`
	ItemCount int     `json:"item_count"`
}

// SyncSessionResults buckets the item outcomes of one session.
type SyncSessionResults struct {
	Requested        int `json:"requested"`
	AlreadyAvailable int `json:"already_available"`
	AlreadyRequested int `json:"already_requested"`
	Skipped          int `json:"skipped"`
	NotFound         int `json:"not_found"`
	Error            int `json:"error"`
}

// SyncSessionItem is one processed item in a session.
type SyncSessionItem struct {
	Title          string  `json:"title"`
	Status         string  `json:"status"`
	ProgressNumber int     `json:"progress_number"`
	ProgressTotal  int     `json:"progress_total"`
	Timestamp      *string `json:"timestamp"`
	Year           *int    `json:"year"`
	MediaType      string  `json:"media_type"`
	ErrorDetails   *string `json:"error_details"`
}

// SyncSessionError is one failed item in a session.
type SyncSessionError struct {
	Title     string  `json:"title"`
	Error     string  `json:"error"`
	Timestamp *string `json:"timestamp"`
}

// SyncSession is the full report shape for one sync_history row. It mirrors
// the Python SyncSession.to_dict output exactly.
type SyncSession struct {
	ID               string             `json:"id"`
	Type             string             `json:"type"`
	StartTimestamp   *string            `json:"start_timestamp"`
	EndTimestamp     *string            `json:"end_timestamp"`
	Duration         *float64           `json:"duration"`
	Version          *string            `json:"version"`
	TotalItems       int                `json:"total_items"`
	ProcessedItems   int                `json:"processed_items"`
	Lists            []SyncSessionList  `json:"lists"`
	Results          SyncSessionResults `json:"results"`
	Items            []SyncSessionItem  `json:"items"`
	Errors           []SyncSessionError `json:"errors"`
	NotFoundItems    []string           `json:"not_found_items"`
	AverageTimeMs    *float64           `json:"average_time_ms"`
	TotalTimeSeconds *float64           `json:"total_time_seconds"`
	Status           string             `json:"status"`
}

// SyncSessionsPage is one page of sync sessions.
type SyncSessionsPage struct {
	Sessions []SyncSession `json:"sessions"`
	Total    int           `json:"total"`
	Limit    int           `json:"limit"`
	Offset   int           `json:"offset"`
}

// SyncHistoryRecentStats counts sessions inside recent time windows.
type SyncHistoryRecentStats struct {
	Last24H int `json:"last_24h"`
	Last7D  int `json:"last_7d"`
	Last30D int `json:"last_30d"`
}

// SyncHistoryListCount is one entry of the most-synced lists ranking.
type SyncHistoryListCount struct {
	List  string `json:"list"`
	Count int    `json:"count"`
}

// SyncHistoryStats is the aggregate history statistics payload.
type SyncHistoryStats struct {
	TotalSessions       int                    `json:"total_sessions"`
	FullSyncs           int                    `json:"full_syncs"`
	SingleSyncs         int                    `json:"single_syncs"`
	TotalItemsProcessed int                    `json:"total_items_processed"`
	TotalRequested      int                    `json:"total_requested"`
	TotalErrors         int                    `json:"total_errors"`
	SuccessRate         float64                `json:"success_rate"`
	AvgItemsPerSync     float64                `json:"avg_items_per_sync"`
	AvgDurationSeconds  *float64               `json:"avg_duration_seconds"`
	RecentStats         SyncHistoryRecentStats `json:"recent_stats"`
	MostSyncedLists     []SyncHistoryListCount `json:"most_synced_lists"`
}

// syncHistoryColumns names the sync_history columns explicitly; SELECT * is
// avoided because ALTER TABLE has added columns over time.
// Timestamps are CAST to TEXT so the driver hands back the raw
// "YYYY-MM-DD HH:MM:SS" text Python sees, instead of RFC3339 time.Time values.
const syncHistoryColumns = `id, session_id, sync_type, COALESCE(in_progress, 0),
	CAST(start_time AS TEXT), CAST(end_time AS TEXT), status, list_type, list_id,
	COALESCE(total_items, 0)`

type syncHistorySessionRow struct {
	id         int64
	sessionID  string
	syncType   string
	inProgress bool
	startTime  *string
	endTime    *string
	listType   *string
	listID     *string
	totalItems int
}

type syncItemRow struct {
	title        string
	status       string
	mediaType    *string
	year         *int
	errorDetails *string
	processedAt  *string
	listType     *string
	listID       *string
}

type rowScanner interface {
	Scan(dest ...any) error
}

func nullStringPtr(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	out := value.String
	return &out
}

func scanSyncHistorySession(scanner rowScanner) (syncHistorySessionRow, error) {
	var row syncHistorySessionRow
	var inProgress int
	var startTime, endTime, status, listType, listID sql.NullString
	if err := scanner.Scan(
		&row.id,
		&row.sessionID,
		&row.syncType,
		&inProgress,
		&startTime,
		&endTime,
		&status,
		&listType,
		&listID,
		&row.totalItems,
	); err != nil {
		return row, err
	}
	row.inProgress = inProgress != 0
	row.startTime = nullStringPtr(startTime)
	row.endTime = nullStringPtr(endTime)
	row.listType = nullStringPtr(listType)
	row.listID = nullStringPtr(listID)
	return row, nil
}

func scanSyncItem(scanner rowScanner) (syncItemRow, error) {
	var row syncItemRow
	var mediaType, errorDetails, processedAt, listType, listID sql.NullString
	var year sql.NullInt64
	if err := scanner.Scan(
		&row.title,
		&row.status,
		&mediaType,
		&year,
		&errorDetails,
		&processedAt,
		&listType,
		&listID,
	); err != nil {
		return row, err
	}
	if year.Valid {
		value := int(year.Int64)
		row.year = &value
	}
	row.mediaType = nullStringPtr(mediaType)
	row.errorDetails = nullStringPtr(errorDetails)
	row.processedAt = nullStringPtr(processedAt)
	row.listType = nullStringPtr(listType)
	row.listID = nullStringPtr(listID)
	return row, nil
}

// SyncSessions returns one page of sync sessions, newest first.
func (s *Store) SyncSessions(ctx context.Context, q SyncSessionsQuery) (SyncSessionsPage, error) {
	where := make([]string, 0, 3)
	params := make([]any, 0, 3)
	if q.SyncType != "" {
		where = append(where, "sync_type = ?")
		params = append(params, q.SyncType)
	}
	if q.StartDate != "" {
		where = append(where, "date(start_time) >= ?")
		params = append(params, q.StartDate)
	}
	if q.EndDate != "" {
		where = append(where, "date(start_time) <= ?")
		params = append(params, q.EndDate)
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = "WHERE " + strings.Join(where, " AND ")
	}

	var total int
	if err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sync_history "+whereSQL, params...,
	).Scan(&total); err != nil {
		return SyncSessionsPage{}, fmt.Errorf("count sync sessions: %w", err)
	}

	query := "SELECT " + syncHistoryColumns + " FROM sync_history " + whereSQL +
		" ORDER BY start_time DESC, id DESC"
	queryParams := append([]any{}, params...)
	if q.Limit > 0 {
		query += " LIMIT ?"
		queryParams = append(queryParams, q.Limit)
		if q.Offset > 0 {
			query += " OFFSET ?"
			queryParams = append(queryParams, q.Offset)
		}
	}

	rows, err := s.db.QueryContext(ctx, query, queryParams...)
	if err != nil {
		return SyncSessionsPage{}, fmt.Errorf("query sync sessions: %w", err)
	}

	sessionRows := make([]syncHistorySessionRow, 0)
	for rows.Next() {
		row, scanErr := scanSyncHistorySession(rows)
		if scanErr != nil {
			rows.Close()
			return SyncSessionsPage{}, fmt.Errorf("scan sync session: %w", scanErr)
		}
		sessionRows = append(sessionRows, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return SyncSessionsPage{}, fmt.Errorf("iterate sync sessions: %w", err)
	}
	rows.Close()

	sessions := make([]SyncSession, 0, len(sessionRows))
	for _, row := range sessionRows {
		session, buildErr := s.buildSyncSession(ctx, row)
		if buildErr != nil {
			return SyncSessionsPage{}, buildErr
		}
		sessions = append(sessions, session)
	}

	return SyncSessionsPage{
		Sessions: sessions,
		Total:    total,
		Limit:    q.Limit,
		Offset:   q.Offset,
	}, nil
}

// SyncSessionByID returns one session in report shape, or ErrNotFound.
func (s *Store) SyncSessionByID(ctx context.Context, sessionID string) (SyncSession, error) {
	row, err := scanSyncHistorySession(s.db.QueryRowContext(ctx,
		"SELECT "+syncHistoryColumns+" FROM sync_history WHERE session_id = ?",
		sessionID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return SyncSession{}, ErrNotFound
	}
	if err != nil {
		return SyncSession{}, fmt.Errorf("query sync session: %w", err)
	}
	return s.buildSyncSession(ctx, row)
}

func (s *Store) buildSyncSession(ctx context.Context, row syncHistorySessionRow) (SyncSession, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT COALESCE(title, ''), COALESCE(status, ''), media_type, year,
		       error_details, CAST(processed_at AS TEXT), list_type, list_id
		FROM sync_items
		WHERE sync_id = ?
		ORDER BY processed_at, id
	`, row.id)
	if err != nil {
		return SyncSession{}, fmt.Errorf("query sync items: %w", err)
	}

	itemRows := make([]syncItemRow, 0)
	for rows.Next() {
		item, scanErr := scanSyncItem(rows)
		if scanErr != nil {
			rows.Close()
			return SyncSession{}, fmt.Errorf("scan sync item: %w", scanErr)
		}
		itemRows = append(itemRows, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return SyncSession{}, fmt.Errorf("iterate sync items: %w", err)
	}
	rows.Close()

	results := SyncSessionResults{}
	items := make([]SyncSessionItem, 0, len(itemRows))
	errorsList := make([]SyncSessionError, 0)
	notFoundItems := make([]string, 0)
	lists := make([]SyncSessionList, 0)
	seenLists := make(map[string]bool)

	for index, item := range itemRows {
		switch item.status {
		case "request_failed":
			results.Error++
		case "available", "synced":
			results.AlreadyAvailable++
		case "would_be_synced":
			results.Skipped++
		case "requested":
			results.Requested++
		case "already_available":
			results.AlreadyAvailable++
		case "already_requested":
			results.AlreadyRequested++
		case "skipped":
			results.Skipped++
		case "not_found":
			results.NotFound++
		case "error":
			results.Error++
		default:
			// Unknown statuses are not dropped; they count as errors so the
			// buckets always sum to the number of items (Python behaviour).
			results.Error++
		}

		mediaType := "movie"
		if item.mediaType != nil && *item.mediaType != "" {
			mediaType = *item.mediaType
		}

		items = append(items, SyncSessionItem{
			Title:          item.title,
			Status:         item.status,
			ProgressNumber: index + 1,
			ProgressTotal:  len(itemRows),
			Timestamp:      toISOString(item.processedAt),
			Year:           item.year,
			MediaType:      mediaType,
			ErrorDetails:   item.errorDetails,
		})

		if item.status == "error" || item.status == "request_failed" {
			errorText := "Unknown error"
			if item.errorDetails != nil && *item.errorDetails != "" {
				errorText = *item.errorDetails
			}
			errorsList = append(errorsList, SyncSessionError{
				Title:     item.title,
				Error:     errorText,
				Timestamp: toISOString(item.processedAt),
			})
		}
		if item.status == "not_found" {
			notFoundItems = append(notFoundItems, item.title)
		}

		if item.listType != nil && *item.listType != "" && item.listID != nil && *item.listID != "" {
			key := *item.listType + "\x00" + *item.listID
			if !seenLists[key] {
				seenLists[key] = true
				lists = append(lists, SyncSessionList{
					Type:      *item.listType,
					ID:        *item.listID,
					URL:       nil,
					ItemCount: 0,
				})
			}
		}
	}

	if len(lists) == 0 {
		lists = sessionListsFromHistory(row)
	}

	var duration *float64
	if row.startTime != nil && row.endTime != nil {
		if start, ok := parseSQLiteTimestamp(*row.startTime); ok {
			if end, ok := parseSQLiteTimestamp(*row.endTime); ok {
				seconds := end.Sub(start).Seconds()
				duration = &seconds
			}
		}
	}

	totalItems := row.totalItems
	if totalItems == 0 {
		totalItems = len(itemRows)
	}

	syncType := row.syncType
	if syncType == "" {
		syncType = "full"
	}

	status := "completed"
	if row.inProgress {
		status = "in_progress"
	}

	return SyncSession{
		ID:               row.sessionID,
		Type:             syncType,
		StartTimestamp:   toISOString(row.startTime),
		EndTimestamp:     toISOString(row.endTime),
		Duration:         duration,
		Version:          nil,
		TotalItems:       totalItems,
		ProcessedItems:   len(itemRows),
		Lists:            lists,
		Results:          results,
		Items:            items,
		Errors:           errorsList,
		NotFoundItems:    notFoundItems,
		AverageTimeMs:    nil,
		TotalTimeSeconds: duration,
		Status:           status,
	}, nil
}

// sessionListsFromHistory rebuilds a session's list summary from sync_history
// when the session has no items, splitting a comma-separated list_id.
func sessionListsFromHistory(row syncHistorySessionRow) []SyncSessionList {
	lists := make([]SyncSessionList, 0)
	if row.listID == nil || *row.listID == "" {
		return lists
	}
	for _, part := range strings.Split(*row.listID, ",") {
		listType := ""
		listID := ""
		if before, after, found := strings.Cut(part, ":"); found {
			listType = before
			listID = after
		}
		if listType == "" {
			if row.listType != nil && *row.listType != "" {
				listType = *row.listType
			} else {
				listType = "unknown"
			}
		}
		if listID == "" {
			listID = part
		}
		lists = append(lists, SyncSessionList{
			Type:      listType,
			ID:        listID,
			URL:       nil,
			ItemCount: 0,
		})
	}
	return lists
}

// SyncHistoryStats aggregates the sync-history statistics payload.
func (s *Store) SyncHistoryStats(ctx context.Context) (SyncHistoryStats, error) {
	type historyRow struct {
		id         int64
		syncType   string
		startTime  *string
		endTime    *string
		totalItems int
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, COALESCE(sync_type, ''), CAST(start_time AS TEXT),
		       CAST(end_time AS TEXT), COALESCE(total_items, 0)
		FROM sync_history
	`)
	if err != nil {
		return SyncHistoryStats{}, fmt.Errorf("query sync history: %w", err)
	}
	sessions := make([]historyRow, 0)
	for rows.Next() {
		var row historyRow
		var startTime, endTime sql.NullString
		if err := rows.Scan(&row.id, &row.syncType, &startTime, &endTime, &row.totalItems); err != nil {
			rows.Close()
			return SyncHistoryStats{}, fmt.Errorf("scan sync history row: %w", err)
		}
		row.startTime = nullStringPtr(startTime)
		row.endTime = nullStringPtr(endTime)
		sessions = append(sessions, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return SyncHistoryStats{}, fmt.Errorf("iterate sync history: %w", err)
	}
	rows.Close()

	processed := make(map[int64]int)
	rows, err = s.db.QueryContext(ctx,
		"SELECT sync_id, COUNT(*) FROM sync_items GROUP BY sync_id",
	)
	if err != nil {
		return SyncHistoryStats{}, fmt.Errorf("count sync items: %w", err)
	}
	for rows.Next() {
		var syncID int64
		var count int
		if err := rows.Scan(&syncID, &count); err != nil {
			rows.Close()
			return SyncHistoryStats{}, fmt.Errorf("scan sync item count: %w", err)
		}
		processed[syncID] = count
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return SyncHistoryStats{}, fmt.Errorf("iterate sync item counts: %w", err)
	}
	rows.Close()

	statusCounts := make(map[int64]map[string]int)
	rows, err = s.db.QueryContext(ctx, `
		SELECT sync_id, COALESCE(status, ''), COUNT(*)
		FROM sync_items
		GROUP BY sync_id, status
	`)
	if err != nil {
		return SyncHistoryStats{}, fmt.Errorf("count sync item statuses: %w", err)
	}
	for rows.Next() {
		var syncID int64
		var status string
		var count int
		if err := rows.Scan(&syncID, &status, &count); err != nil {
			rows.Close()
			return SyncHistoryStats{}, fmt.Errorf("scan sync item status: %w", err)
		}
		if statusCounts[syncID] == nil {
			statusCounts[syncID] = make(map[string]int)
		}
		statusCounts[syncID][status] = count
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return SyncHistoryStats{}, fmt.Errorf("iterate sync item statuses: %w", err)
	}
	rows.Close()

	mostSynced := make([]SyncHistoryListCount, 0)
	rows, err = s.db.QueryContext(ctx, `
		SELECT si.list_type, si.list_id, COUNT(DISTINCT si.sync_id) AS count
		FROM sync_items si
		WHERE si.list_type IS NOT NULL AND si.list_id IS NOT NULL
		GROUP BY si.list_type, si.list_id
		ORDER BY count DESC
		LIMIT 10
	`)
	if err != nil {
		return SyncHistoryStats{}, fmt.Errorf("query most synced lists: %w", err)
	}
	for rows.Next() {
		var listType, listID string
		var count int
		if err := rows.Scan(&listType, &listID, &count); err != nil {
			rows.Close()
			return SyncHistoryStats{}, fmt.Errorf("scan most synced list: %w", err)
		}
		mostSynced = append(mostSynced, SyncHistoryListCount{
			List:  listType + ":" + listID,
			Count: count,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return SyncHistoryStats{}, fmt.Errorf("iterate most synced lists: %w", err)
	}
	rows.Close()

	valid := make([]historyRow, 0, len(sessions))
	for _, session := range sessions {
		if processed[session.id] > 0 || session.totalItems > 0 {
			valid = append(valid, session)
		}
	}
	if len(valid) == 0 {
		return SyncHistoryStats{MostSyncedLists: mostSynced}, nil
	}

	now := time.Now().UTC()
	var last24h, last7d, last30d int
	var totalItems, totalRequested, totalErrors int
	durations := make([]float64, 0, len(valid))

	for _, session := range valid {
		totalItems += processed[session.id]
		counts := statusCounts[session.id]
		totalRequested += counts["requested"]
		totalErrors += counts["not_found"] + counts["error"] + counts["request_failed"]

		if session.startTime != nil {
			if started, ok := parseSQLiteTimestamp(*session.startTime); ok {
				age := now.Sub(started)
				if age < 24*time.Hour {
					last24h++
				}
				if age < 7*24*time.Hour {
					last7d++
				}
				if age < 30*24*time.Hour {
					last30d++
				}
			}
		}

		if session.startTime != nil && session.endTime != nil {
			start, startOK := parseSQLiteTimestamp(*session.startTime)
			end, endOK := parseSQLiteTimestamp(*session.endTime)
			if startOK && endOK {
				duration := end.Sub(start).Seconds()
				if duration > 0 {
					durations = append(durations, duration)
				}
			}
		}
	}

	totalSessions := len(valid)
	var fullSyncs, singleSyncs int
	for _, session := range valid {
		switch session.syncType {
		case "full":
			fullSyncs++
		case "single":
			singleSyncs++
		}
	}

	successRate := 0.0
	if totalItems > 0 {
		successRate = float64(totalItems-totalErrors) / float64(totalItems) * 100
	}
	avgItems := float64(totalItems) / float64(totalSessions)

	var avgDuration *float64
	if len(durations) > 0 {
		sum := 0.0
		for _, duration := range durations {
			sum += duration
		}
		value := round2(sum / float64(len(durations)))
		avgDuration = &value
	}

	return SyncHistoryStats{
		TotalSessions:       totalSessions,
		FullSyncs:           fullSyncs,
		SingleSyncs:         singleSyncs,
		TotalItemsProcessed: totalItems,
		TotalRequested:      totalRequested,
		TotalErrors:         totalErrors,
		SuccessRate:         round2(successRate),
		AvgItemsPerSync:     round2(avgItems),
		AvgDurationSeconds:  avgDuration,
		RecentStats: SyncHistoryRecentStats{
			Last24H: last24h,
			Last7D:  last7d,
			Last30D: last30d,
		},
		MostSyncedLists: mostSynced,
	}, nil
}

func round2(value float64) float64 {
	return math.Round(value*100) / 100
}

// sqliteTimestampLayouts covers the timestamp shapes SQLite and the Python
// service write. Trailing "Z" is normalised to an explicit offset first.
var sqliteTimestampLayouts = []string{
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02T15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02",
}

func parseSQLiteTimestamp(text string) (time.Time, bool) {
	candidate := strings.TrimSpace(text)
	if candidate == "" {
		return time.Time{}, false
	}
	if strings.HasSuffix(candidate, "Z") {
		candidate = candidate[:len(candidate)-1] + "+00:00"
	}
	for _, layout := range sqliteTimestampLayouts {
		if parsed, err := time.Parse(layout, candidate); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

// toISOString normalises a SQLite timestamp to the ISO-8601 form the Python
// _to_iso helper returns. Unparseable values are passed through unchanged.
func toISOString(value *string) *string {
	if value == nil || *value == "" {
		return nil
	}
	text := strings.TrimSpace(*value)
	if text == "" {
		return nil
	}
	parsed, ok := parseSQLiteTimestamp(text)
	if !ok {
		out := text
		return &out
	}
	formatted := parsed.Format("2006-01-02T15:04:05")
	if micro := parsed.Nanosecond() / 1000; micro != 0 {
		formatted += fmt.Sprintf(".%06d", micro)
	}
	if hasExplicitZone(text) {
		formatted += parsed.Format("-07:00")
	}
	return &formatted
}

func hasExplicitZone(text string) bool {
	if strings.HasSuffix(text, "Z") {
		return true
	}
	if len(text) < 6 {
		return false
	}
	tail := text[len(text)-6:]
	return (tail[0] == '+' || tail[0] == '-') && tail[3] == ':'
}
