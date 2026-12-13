package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/martynvdijke/listsync/backend/internal/store"
	"github.com/martynvdijke/listsync/backend/internal/tmdb"
)

// tmdbClient is the metadata lookup surface handleItemsEnriched needs. The
// concrete *tmdb.Client satisfies it; nil disables enrichment.
type tmdbClient interface {
	Available() bool
	GetDetails(ctx context.Context, tmdbID int, mediaType string) (*tmdb.Details, error)
	ResolveIMDBID(ctx context.Context, imdbID, mediaType string) (*tmdb.Found, error)
	SearchByTitle(ctx context.Context, title string, year *int, mediaType string) (*tmdb.Found, error)
	PosterURL(ctx context.Context, tmdbID int, mediaType string) (string, error)
}

const (
	// enrichmentBudget bounds one request's total enrichment work.
	enrichmentBudget = 5 * time.Second
	// enrichmentLookupTimeout bounds a single TMDB lookup.
	enrichmentLookupTimeout = 2 * time.Second
	// enrichmentConcurrency caps simultaneous TMDB lookups.
	enrichmentConcurrency = 5
)

// Python's reporting status groups, kept verbatim.
var (
	reportingSuccessStatuses = []string{"requested", "already_available", "already_requested", "skipped", "available", "synced"}
	reportingFailureStatuses = []string{"not_found", "error", "request_failed"}
)

// reportingPagination is the pagination object every reporting endpoint returns.
type reportingPagination struct {
	Page       int  `json:"page"`
	Limit      int  `json:"limit"`
	TotalItems int  `json:"total_items"`
	TotalPages int  `json:"total_pages"`
	HasNext    bool `json:"has_next"`
	HasPrev    bool `json:"has_prev"`
}

func newReportingPagination(page, limit, totalItems int) reportingPagination {
	totalPages := 0
	if totalItems > 0 {
		totalPages = (totalItems + limit - 1) / limit
	}
	return reportingPagination{
		Page:       page,
		Limit:      limit,
		TotalItems: totalItems,
		TotalPages: totalPages,
		HasNext:    page < totalPages,
		HasPrev:    page > 1,
	}
}

// seerrBaseURL returns the configured Seerr URL without a trailing slash, or
// "" when it is unset or unreadable (Python falls back to None and skips links).
func (s *server) seerrBaseURL(ctx context.Context) string {
	values, err := s.settings.Raw(ctx)
	if err != nil {
		s.logger.Debug("load seerr settings", "error", err)
		return ""
	}
	return strings.TrimRight(values.OverseerrURL, "/")
}

// pythonTitle reproduces str.title() for the underscore-separated statuses the
// reporting layer turns into labels.
func pythonTitle(value string) string {
	words := strings.Split(strings.ReplaceAll(value, "_", " "), " ")
	for i, word := range words {
		if word == "" {
			continue
		}
		runes := []rune(strings.ToLower(word))
		runes[0] = unicode.ToUpper(runes[0])
		words[i] = string(runes)
	}
	return strings.Join(words, " ")
}

func statusPtrValue(status *string) string {
	if status == nil {
		return ""
	}
	return *status
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func reportingOverseerrURL(base string, mediaType *string, overseerrID *int64) *string {
	if base == "" || overseerrID == nil || *overseerrID == 0 {
		return nil
	}
	url := fmt.Sprintf("%s/%s/%d", base, stringValue(mediaType), *overseerrID)
	return &url
}

func isSuccessStatus(status *string) bool {
	if status == nil {
		return false
	}
	for _, candidate := range reportingSuccessStatuses {
		if *status == candidate {
			return true
		}
	}
	return false
}

func itemListSources(row store.SyncItemRow) []store.ItemListSource {
	sources := make([]store.ItemListSource, 0, 1)
	if row.SourceListType != nil && *row.SourceListType != "" && row.SourceListID != nil && *row.SourceListID != "" {
		sources = append(sources, store.ItemListSource{
			ListType:    *row.SourceListType,
			ListID:      *row.SourceListID,
			DisplayName: nil,
		})
		return sources
	}
	if row.ListType != nil && *row.ListType != "" && row.ListID != nil && *row.ListID != "" {
		sources = append(sources, store.ItemListSource{
			ListType:    *row.ListType,
			ListID:      *row.ListID,
			DisplayName: nil,
		})
	}
	return sources
}

// enrichedItem mirrors one item in GET /api/items/enriched.
type enrichedItem struct {
	ID           int64                  `json:"id"`
	Title        *string                `json:"title"`
	MediaType    *string                `json:"media_type"`
	Year         *int64                 `json:"year"`
	IMDbID       *string                `json:"imdb_id"`
	TMDbID       interface{}            `json:"tmdb_id"`
	OverseerrID  *int64                 `json:"overseerr_id"`
	Status       *string                `json:"status"`
	LastSynced   *string                `json:"last_synced"`
	PosterURL    *string                `json:"poster_url"`
	Rating       interface{}            `json:"rating"`
	Overview     interface{}            `json:"overview"`
	Genres       []string               `json:"genres"`
	OverseerrURL *string                `json:"overseerr_url"`
	ListSources  []store.ItemListSource `json:"list_sources"`
}

type enrichedResponse struct {
	Items      []enrichedItem `json:"items"`
	Total      int            `json:"total"`
	Page       int            `json:"page"`
	Limit      int            `json:"limit"`
	TotalPages int            `json:"total_pages"`
}

// handleItemsEnriched serves GET /api/items/enriched.
func (s *server) handleItemsEnriched(w http.ResponseWriter, r *http.Request) {
	page, ok := parseBoundedInt(r, "page", 1, 1, 1<<31-1)
	if !ok {
		writeError(w, http.StatusBadRequest, "page must be one or greater")
		return
	}
	limit, ok := parseBoundedInt(r, "limit", 50, 1, 100)
	if !ok {
		writeError(w, http.StatusBadRequest, "limit must be between 1 and 100")
		return
	}

	query := r.URL.Query()
	listSource := query.Get("list_source")
	enrichedQuery := store.EnrichedItemsQuery{Page: page, Limit: limit}
	if strings.TrimSpace(listSource) != "" {
		if before, after, found := strings.Cut(listSource, ":"); found {
			enrichedQuery.ListType = before
			enrichedQuery.ListID = after
			enrichedQuery.NormalizedListID = store.NormalizeListID(before, after)
		} else {
			s.logger.Warn("invalid list_source", "list_source", listSource)
		}
	}

	result, err := s.store.EnrichedItems(r.Context(), enrichedQuery)
	if err != nil {
		s.logger.Error("read enriched items", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	base := s.seerrBaseURL(r.Context())
	items := make([]enrichedItem, 0, len(result.Items))
	for _, row := range result.Items {
		mediaType := stringValue(row.MediaType)
		var overseerrURL *string
		if row.OverseerrID != nil && *row.OverseerrID != 0 && base != "" {
			path := "movie"
			if mediaType == "tv" {
				path = "tv"
			}
			url := fmt.Sprintf("%s/%s/%d", base, path, *row.OverseerrID)
			overseerrURL = &url
		}
		sources := row.ListSources
		if sources == nil {
			sources = []store.ItemListSource{}
		}
		items = append(items, enrichedItem{
			ID:           row.ID,
			Title:        row.Title,
			MediaType:    row.MediaType,
			Year:         row.Year,
			IMDbID:       row.IMDbID,
			TMDbID:       row.TMDbID,
			OverseerrID:  row.OverseerrID,
			Status:       row.Status,
			LastSynced:   row.LastSynced,
			PosterURL:    row.PosterURL,
			Rating:       nil,
			Overview:     nil,
			Genres:       []string{},
			OverseerrURL: overseerrURL,
			ListSources:  sources,
		})
	}

	s.enrichItems(r.Context(), items)

	writeJSON(w, http.StatusOK, enrichedResponse{
		Items:      items,
		Total:      result.Total,
		Page:       page,
		Limit:      limit,
		TotalPages: result.TotalPages,
	})
}

// enrichItems fills missing poster/metadata on the current page only. It is
// best-effort: nil/unavailable TMDB leaves every item exactly as read from the
// database, and an individual lookup failure only affects that item. Work is
// bounded by a small worker pool, a per-lookup timeout and an overall budget.
func (s *server) enrichItems(ctx context.Context, items []enrichedItem) {
	if s.tmdb == nil || !s.tmdb.Available() {
		return
	}

	budgetCtx, cancel := context.WithTimeout(ctx, enrichmentBudget)
	defer cancel()

	sem := make(chan struct{}, enrichmentConcurrency)
	var wg sync.WaitGroup
	for i := range items {
		item := &items[i]
		if !needsEnrichment(item) {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-budgetCtx.Done():
				return
			}
			s.enrichItem(budgetCtx, item)
		}()
	}
	wg.Wait()
}

// needsEnrichment reports whether an item is missing a poster or any metadata
// field the endpoint exposes.
func needsEnrichment(item *enrichedItem) bool {
	return item.PosterURL == nil || item.Rating == nil || item.Overview == nil || len(item.Genres) == 0
}

// enrichItem performs one item's lookups. Any failure returns without touching
// the item, so the response degrades to the database-cached shape.
func (s *server) enrichItem(ctx context.Context, item *enrichedItem) {
	lookupCtx, cancel := context.WithTimeout(ctx, enrichmentLookupTimeout)
	defer cancel()

	mediaType := stringValue(item.MediaType)
	tmdbID, hasID := numericTMDbID(item.TMDbID)
	if !hasID || tmdbID == 0 {
		resolved, err := s.resolveTMDbID(lookupCtx, item, mediaType)
		if err != nil || resolved == nil {
			return
		}
		tmdbID, mediaType = resolved.TMDBID, resolved.MediaType
	}

	details, err := s.tmdb.GetDetails(lookupCtx, tmdbID, mediaType)
	if err != nil || details == nil {
		return
	}

	if details.Rating != nil {
		item.Rating = details.Rating
	}
	if strings.TrimSpace(details.Overview) != "" {
		item.Overview = details.Overview
	}
	if len(details.Genres) > 0 {
		item.Genres = details.Genres
	}
	if item.PosterURL == nil && details.PosterPath != "" {
		// PosterURL applies the same /api/images/proxy?url= wrapping the app
		// already uses; persist it so later requests skip the lookup.
		poster, posterErr := s.tmdb.PosterURL(lookupCtx, tmdbID, mediaType)
		if posterErr == nil && poster != "" {
			item.PosterURL = &poster
			if updateErr := s.store.UpdateItemPosterURL(ctx, item.ID, poster); updateErr != nil {
				s.logger.Debug("persist enriched poster", "item_id", item.ID, "error", updateErr)
			}
		}
	}
}

// resolveTMDbID finds a TMDB id from the IMDb id, else from title+year.
func (s *server) resolveTMDbID(ctx context.Context, item *enrichedItem, mediaType string) (*tmdb.Found, error) {
	if imdbID := stringValue(item.IMDbID); strings.TrimSpace(imdbID) != "" {
		found, err := s.tmdb.ResolveIMDBID(ctx, imdbID, mediaType)
		if err != nil || found != nil {
			return found, err
		}
	}
	var year *int
	if item.Year != nil {
		value := int(*item.Year)
		year = &value
	}
	return s.tmdb.SearchByTitle(ctx, stringValue(item.Title), year, mediaType)
}

// numericTMDbID accepts the int64/int/float64/string shapes the store and JSON
// layers produce for tmdb_id.
func numericTMDbID(value interface{}) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// logFileExists reports whether the log file the endpoints read is present,
// using exactly the path the logger writes.
func (s *server) logFileExists() bool {
	_, err := os.Stat(s.logFilePath())
	return err == nil
}

// processedItem mirrors one item in GET /api/processed.
type processedItem struct {
	ID             int64                  `json:"id"`
	Title          *string                `json:"title"`
	Year           *int64                 `json:"year"`
	MediaType      *string                `json:"media_type"`
	Status         *string                `json:"status"`
	Category       string                 `json:"category"`
	Timestamp      *string                `json:"timestamp"`
	ItemNumber     int64                  `json:"item_number"`
	TotalItems     int64                  `json:"total_items"`
	SyncSession    *string                `json:"sync_session"`
	Action         string                 `json:"action"`
	IMDbID         *string                `json:"imdb_id"`
	OverseerrID    *int64                 `json:"overseerr_id"`
	DBStatus       *string                `json:"db_status"`
	SourceListType *string                `json:"source_list_type"`
	SourceListID   *string                `json:"source_list_id"`
	OverseerrURL   *string                `json:"overseerr_url"`
	ListSources    []store.ItemListSource `json:"list_sources"`
}

type processedFilters struct {
	Search          string `json:"search"`
	StatusFilter    string `json:"status_filter"`
	MediaTypeFilter string `json:"media_type_filter"`
	ListSource      string `json:"list_source"`
}

type processedResponse struct {
	Items         []processedItem     `json:"items"`
	TotalCount    int                 `json:"total_count"`
	FilteredCount int                 `json:"filtered_count"`
	SyncSessions  []string            `json:"sync_sessions"`
	LogFileExists bool                `json:"log_file_exists"`
	Filters       processedFilters    `json:"filters"`
	Pagination    reportingPagination `json:"pagination"`
}

// handleProcessedItems serves GET /api/processed.
func (s *server) handleProcessedItems(w http.ResponseWriter, r *http.Request) {
	page, ok := parseBoundedInt(r, "page", 1, 1, 1<<31-1)
	if !ok {
		writeError(w, http.StatusBadRequest, "page must be one or greater")
		return
	}
	limit, ok := parseBoundedInt(r, "limit", 50, 1, 100)
	if !ok {
		writeError(w, http.StatusBadRequest, "limit must be between 1 and 100")
		return
	}

	query := r.URL.Query()
	search := query.Get("search")
	statusFilter := query.Get("status_filter")
	mediaTypeFilter := query.Get("media_type_filter")
	listSource := query.Get("list_source")

	listType, listID := "", ""
	if strings.TrimSpace(listSource) != "" {
		if before, after, found := strings.Cut(listSource, ":"); found {
			listType = before
			listID = store.NormalizeListID(before, after)
		} else {
			s.logger.Warn("invalid list_source", "list_source", listSource)
		}
	}

	var statuses []string
	if strings.TrimSpace(statusFilter) != "" {
		statuses = []string{statusFilter}
	}
	offset := (page - 1) * limit
	result, err := s.store.SyncItems(r.Context(), store.SyncItemsQuery{
		Statuses:  statuses,
		Search:    search,
		MediaType: mediaTypeFilter,
		ListType:  listType,
		ListID:    listID,
		Limit:     &limit,
		Offset:    &offset,
	})
	if err != nil {
		s.logger.Error("read processed items", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	noLimit := 0
	all, err := s.store.SyncItems(r.Context(), store.SyncItemsQuery{Limit: &noLimit})
	if err != nil {
		s.logger.Error("count processed items", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	base := s.seerrBaseURL(r.Context())
	items := make([]processedItem, 0, len(result.Items))
	for _, row := range result.Items {
		category := "failed"
		if isSuccessStatus(row.Status) {
			category = "successful"
		}
		items = append(items, processedItem{
			ID:             row.ID,
			Title:          row.Title,
			Year:           row.Year,
			MediaType:      row.MediaType,
			Status:         row.Status,
			Category:       category,
			Timestamp:      row.ProcessedAt,
			ItemNumber:     row.ItemNumber,
			TotalItems:     row.TotalItems,
			SyncSession:    row.SyncSession,
			Action:         pythonTitle(statusPtrValue(row.Status)),
			IMDbID:         row.IMDbID,
			OverseerrID:    row.OverseerrID,
			DBStatus:       row.DBStatus,
			SourceListType: row.SourceListType,
			SourceListID:   row.SourceListID,
			OverseerrURL:   reportingOverseerrURL(base, row.MediaType, row.OverseerrID),
			ListSources:    itemListSources(row),
		})
	}

	writeJSON(w, http.StatusOK, processedResponse{
		Items:         items,
		TotalCount:    all.Total,
		FilteredCount: result.Total,
		SyncSessions:  result.Sessions,
		LogFileExists: s.logFileExists(),
		Filters: processedFilters{
			Search:          search,
			StatusFilter:    statusFilter,
			MediaTypeFilter: mediaTypeFilter,
			ListSource:      listSource,
		},
		Pagination: newReportingPagination(page, limit, result.Total),
	})
}

// successfulItem mirrors one item in GET /api/successful.
type successfulItem struct {
	ID             int64   `json:"id"`
	Title          *string `json:"title"`
	Year           *int64  `json:"year"`
	MediaType      *string `json:"media_type"`
	Status         *string `json:"status"`
	Category       string  `json:"category"`
	Timestamp      *string `json:"timestamp"`
	ItemNumber     int64   `json:"item_number"`
	TotalItems     int64   `json:"total_items"`
	SyncSession    *string `json:"sync_session"`
	Action         string  `json:"action"`
	IMDbID         *string `json:"imdb_id"`
	OverseerrID    *int64  `json:"overseerr_id"`
	DBStatus       *string `json:"db_status"`
	SourceListType *string `json:"source_list_type"`
	SourceListID   *string `json:"source_list_id"`
	OverseerrURL   *string `json:"overseerr_url"`
}

type successfulFilters struct {
	Search          string `json:"search"`
	StatusFilter    string `json:"status_filter"`
	MediaTypeFilter string `json:"media_type_filter"`
}

type successfulResponse struct {
	Items         []successfulItem    `json:"items"`
	TotalCount    int                 `json:"total_count"`
	FilteredCount int                 `json:"filtered_count"`
	MovieCount    int                 `json:"movie_count"`
	TVCount       int                 `json:"tv_count"`
	SyncSessions  []string            `json:"sync_sessions"`
	LogFileExists bool                `json:"log_file_exists"`
	Filters       successfulFilters   `json:"filters"`
	Pagination    reportingPagination `json:"pagination"`
}

// handleSuccessfulItems serves GET /api/successful.
func (s *server) handleSuccessfulItems(w http.ResponseWriter, r *http.Request) {
	page, ok := parseBoundedInt(r, "page", 1, 1, 1<<31-1)
	if !ok {
		writeError(w, http.StatusBadRequest, "page must be one or greater")
		return
	}
	limit, ok := parseBoundedInt(r, "limit", 50, 1, 100)
	if !ok {
		writeError(w, http.StatusBadRequest, "limit must be between 1 and 100")
		return
	}

	query := r.URL.Query()
	search := query.Get("search")
	statusFilter := query.Get("status_filter")
	mediaTypeFilter := query.Get("media_type_filter")

	offset := (page - 1) * limit
	result, err := s.store.SyncItems(r.Context(), store.SyncItemsQuery{
		Statuses:  reportingSuccessStatuses,
		Search:    search,
		MediaType: mediaTypeFilter,
		Limit:     &limit,
		Offset:    &offset,
	})
	if err != nil {
		s.logger.Error("read successful items", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	noLimit := 0
	all, err := s.store.SyncItems(r.Context(), store.SyncItemsQuery{
		Statuses: reportingSuccessStatuses,
		Limit:    &noLimit,
	})
	if err != nil {
		s.logger.Error("count successful items", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	base := s.seerrBaseURL(r.Context())
	items := make([]successfulItem, 0, len(result.Items))
	for _, row := range result.Items {
		items = append(items, successfulItem{
			ID:             row.ID,
			Title:          row.Title,
			Year:           row.Year,
			MediaType:      row.MediaType,
			Status:         row.Status,
			Category:       "successful",
			Timestamp:      row.ProcessedAt,
			ItemNumber:     row.ItemNumber,
			TotalItems:     row.TotalItems,
			SyncSession:    row.SyncSession,
			Action:         pythonTitle(statusPtrValue(row.Status)),
			IMDbID:         row.IMDbID,
			OverseerrID:    row.OverseerrID,
			DBStatus:       row.DBStatus,
			SourceListType: row.SourceListType,
			SourceListID:   row.SourceListID,
			OverseerrURL:   reportingOverseerrURL(base, row.MediaType, row.OverseerrID),
		})
	}

	writeJSON(w, http.StatusOK, successfulResponse{
		Items:         items,
		TotalCount:    all.Total,
		FilteredCount: result.Total,
		MovieCount:    result.MovieCount,
		TVCount:       result.TVCount,
		SyncSessions:  result.Sessions,
		LogFileExists: s.logFileExists(),
		Filters: successfulFilters{
			Search:          search,
			StatusFilter:    statusFilter,
			MediaTypeFilter: mediaTypeFilter,
		},
		Pagination: newReportingPagination(page, limit, result.Total),
	})
}

// requestedItem mirrors one item in GET /api/requested.
type requestedItem struct {
	ID           int64   `json:"id"`
	Title        string  `json:"title"`
	MediaType    string  `json:"media_type"`
	IMDbID       *string `json:"imdb_id"`
	OverseerrID  *int64  `json:"overseerr_id"`
	Status       *string `json:"status"`
	Timestamp    *string `json:"timestamp"`
	Action       string  `json:"action"`
	OverseerrURL *string `json:"overseerr_url"`
}

type requestedFilters struct {
	Search          string `json:"search"`
	StatusFilter    string `json:"status_filter"`
	MediaTypeFilter string `json:"media_type_filter"`
}

type requestedResponse struct {
	Items          []requestedItem     `json:"items"`
	TotalCount     int                 `json:"total_count"`
	FilteredCount  int                 `json:"filtered_count"`
	DatabaseExists bool                `json:"database_exists"`
	Filters        requestedFilters    `json:"filters"`
	Pagination     reportingPagination `json:"pagination"`
}

// handleRequestedItems serves GET /api/requested.
func (s *server) handleRequestedItems(w http.ResponseWriter, r *http.Request) {
	page, ok := parseBoundedInt(r, "page", 1, 1, 1<<31-1)
	if !ok {
		writeError(w, http.StatusBadRequest, "page must be one or greater")
		return
	}
	limit, ok := parseBoundedInt(r, "limit", 50, 1, 100)
	if !ok {
		writeError(w, http.StatusBadRequest, "limit must be between 1 and 100")
		return
	}

	query := r.URL.Query()
	search := query.Get("search")
	statusFilter := query.Get("status_filter")
	mediaTypeFilter := query.Get("media_type_filter")

	result, err := s.store.RequestedItems(r.Context(), store.RequestedItemsQuery{
		Search:       search,
		StatusFilter: statusFilter,
		MediaType:    mediaTypeFilter,
		Limit:        limit,
		Offset:       (page - 1) * limit,
	})
	if err != nil {
		s.logger.Error("read requested items", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	base := s.seerrBaseURL(r.Context())
	items := make([]requestedItem, 0, len(result.Items))
	for _, row := range result.Items {
		mediaType := row.MediaType
		var overseerrURL *string
		if base != "" && row.OverseerrID != nil && *row.OverseerrID != 0 {
			url := fmt.Sprintf("%s/%s/%d", base, mediaType, *row.OverseerrID)
			overseerrURL = &url
		}
		items = append(items, requestedItem{
			ID:           row.ID,
			Title:        row.Title,
			MediaType:    mediaType,
			IMDbID:       row.IMDbID,
			OverseerrID:  row.OverseerrID,
			Status:       row.Status,
			Timestamp:    row.LastSynced,
			Action:       "Requested",
			OverseerrURL: overseerrURL,
		})
	}

	writeJSON(w, http.StatusOK, requestedResponse{
		Items:          items,
		TotalCount:     result.TotalCount,
		FilteredCount:  result.TotalItems,
		DatabaseExists: true,
		Filters: requestedFilters{
			Search:          search,
			StatusFilter:    statusFilter,
			MediaTypeFilter: mediaTypeFilter,
		},
		Pagination: newReportingPagination(page, limit, result.TotalItems),
	})
}

// failureItem mirrors one entry in GET /api/failures. failureType is internal;
// Python removes it before writing the response.
type failureItem struct {
	failureType  string
	Name         string  `json:"name"`
	Title        *string `json:"title"`
	MediaType    string  `json:"media_type"`
	Year         *int64  `json:"year"`
	Timestamp    *string `json:"timestamp"`
	ItemNumber   int64   `json:"item_number"`
	TotalItems   int64   `json:"total_items"`
	SyncSession  *string `json:"sync_session"`
	ErrorType    string  `json:"error_type"`
	ErrorDetails string  `json:"error_details"`
	ErrorMessage string  `json:"error_message"`
	Retryable    bool    `json:"retryable"`
	FailedAt     string  `json:"failed_at"`
}

type failureFilters struct {
	Search            string `json:"search"`
	FailureTypeFilter string `json:"failure_type_filter"`
	MediaTypeFilter   string `json:"media_type_filter"`
}

type failureResponse struct {
	NotFound      []failureItem       `json:"not_found"`
	Errors        []failureItem       `json:"errors"`
	TotalFailures int                 `json:"total_failures"`
	FilteredCount int                 `json:"filtered_count"`
	LastSyncTime  string              `json:"last_sync_time"`
	LogFileExists bool                `json:"log_file_exists"`
	Filters       failureFilters      `json:"filters"`
	Pagination    reportingPagination `json:"pagination"`
}

// handleFailedItems serves GET /api/failures.
func (s *server) handleFailedItems(w http.ResponseWriter, r *http.Request) {
	page, ok := parseBoundedInt(r, "page", 1, 1, 1<<31-1)
	if !ok {
		writeError(w, http.StatusBadRequest, "page must be one or greater")
		return
	}
	limit, ok := parseBoundedInt(r, "limit", 50, 1, 100)
	if !ok {
		writeError(w, http.StatusBadRequest, "limit must be between 1 and 100")
		return
	}

	query := r.URL.Query()
	search := query.Get("search")
	failureTypeFilter := query.Get("failure_type_filter")
	mediaTypeFilter := query.Get("media_type_filter")

	offset := (page - 1) * limit
	result, err := s.store.SyncItems(r.Context(), store.SyncItemsQuery{
		Statuses:  reportingFailureStatuses,
		Search:    search,
		MediaType: mediaTypeFilter,
		Limit:     &limit,
		Offset:    &offset,
	})
	if err != nil {
		s.logger.Error("read failed items", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	noLimit := 0
	allFailures, err := s.store.SyncItems(r.Context(), store.SyncItemsQuery{
		Statuses: reportingFailureStatuses,
		Limit:    &noLimit,
	})
	if err != nil {
		s.logger.Error("count failed items", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	failures := make([]failureItem, 0, len(result.Items))
	for _, row := range result.Items {
		failureType := "error"
		if row.Status != nil && *row.Status == "not_found" {
			failureType = "not_found"
		}
		if strings.TrimSpace(failureTypeFilter) != "" && failureType != failureTypeFilter {
			continue
		}

		errorDetails := stringValue(row.ErrorDetails)
		if errorDetails == "" {
			if failureType == "not_found" {
				errorDetails = "Item not found in Seerr database"
			} else {
				errorDetails = "Processing error"
			}
		}

		mediaType := stringValue(row.MediaType)
		if mediaType == "" {
			mediaType = "movie"
		}

		failures = append(failures, failureItem{
			failureType:  failureType,
			Name:         stringValue(row.Title),
			Title:        row.Title,
			MediaType:    mediaType,
			Year:         row.Year,
			Timestamp:    row.ProcessedAt,
			ItemNumber:   row.ItemNumber,
			TotalItems:   row.TotalItems,
			SyncSession:  row.SyncSession,
			ErrorType:    failureType,
			ErrorDetails: errorDetails,
			ErrorMessage: errorDetails,
			Retryable:    failureType == "error",
			FailedAt:     stringValue(row.ProcessedAt),
		})
	}

	totalItems := len(failures)
	start := (page - 1) * limit
	if start > totalItems {
		start = totalItems
	}
	end := start + limit
	if end > totalItems {
		end = totalItems
	}
	paginated := failures[start:end]

	notFound := make([]failureItem, 0)
	errorsList := make([]failureItem, 0)
	for _, item := range paginated {
		if item.failureType == "not_found" {
			notFound = append(notFound, item)
		} else {
			errorsList = append(errorsList, item)
		}
	}

	lastSyncTime := ""
	if result.LastSyncComplete != nil {
		lastSyncTime = *result.LastSyncComplete
	}

	writeJSON(w, http.StatusOK, failureResponse{
		NotFound:      notFound,
		Errors:        errorsList,
		TotalFailures: allFailures.Total,
		FilteredCount: totalItems,
		LastSyncTime:  lastSyncTime,
		LogFileExists: s.logFileExists(),
		Filters: failureFilters{
			Search:            search,
			FailureTypeFilter: failureTypeFilter,
			MediaTypeFilter:   mediaTypeFilter,
		},
		Pagination: newReportingPagination(page, limit, totalItems),
	})
}

// recentActivityItem mirrors one entry in GET /api/activity/recent.
type recentActivityItem struct {
	Title      *string `json:"title"`
	Status     string  `json:"status"`
	StatusText string  `json:"status_text"`
	Timestamp  *string `json:"timestamp"`
	Position   int64   `json:"position"`
	Total      int64   `json:"total"`
}

type recentActivityResponse struct {
	Items       []recentActivityItem `json:"items"`
	TotalItems  int                  `json:"total_items"`
	Page        int                  `json:"page"`
	Limit       int                  `json:"limit"`
	TotalPages  int                  `json:"total_pages"`
	HasNext     bool                 `json:"has_next"`
	HasPrev     bool                 `json:"has_prev"`
	LogFileUsed string               `json:"log_file_used"`
}

var recentStatusMap = map[string][2]string{
	"already_available": {"available", "Already Available"},
	"available":         {"available", "Already Available"},
	"already_requested": {"requested", "Already Requested"},
	"requested":         {"requested", "Requested"},
	"skipped":           {"skipped", "Skipped"},
	"not_found":         {"not_found", "Not Found"},
	"error":             {"not_found", "Not Found"},
	"request_failed":    {"not_found", "Not Found"},
	"cancelled":         {"not_found", "Cancelled"},
	"would_be_synced":   {"requested", "Would Be Synced"},
}

// handleRecentActivity serves GET /api/activity/recent.
func (s *server) handleRecentActivity(w http.ResponseWriter, r *http.Request) {
	page, ok := parseBoundedInt(r, "page", 1, 1, 1<<31-1)
	if !ok {
		writeError(w, http.StatusBadRequest, "page must be one or greater")
		return
	}
	limit, ok := parseBoundedInt(r, "limit", 5, 1, 20)
	if !ok {
		writeError(w, http.StatusBadRequest, "limit must be between 1 and 20")
		return
	}

	const recentFetchLimit = 500
	fetchLimit := recentFetchLimit
	result, err := s.store.SyncItems(r.Context(), store.SyncItemsQuery{Limit: &fetchLimit})
	if err != nil {
		s.logger.Error("read recent activity", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	totalItems := len(result.Items)
	start := (page - 1) * limit
	if start > totalItems {
		start = totalItems
	}
	end := start + limit
	if end > totalItems {
		end = totalItems
	}
	paginated := result.Items[start:end]

	items := make([]recentActivityItem, 0, len(paginated))
	for _, row := range paginated {
		status := statusPtrValue(row.Status)
		mapped, found := recentStatusMap[status]
		if !found {
			mapped = [2]string{status, pythonTitle(status)}
		}
		items = append(items, recentActivityItem{
			Title:      row.Title,
			Status:     mapped[0],
			StatusText: mapped[1],
			Timestamp:  row.ProcessedAt,
			Position:   row.ItemNumber,
			Total:      row.TotalItems,
		})
	}

	pagination := newReportingPagination(page, limit, totalItems)
	writeJSON(w, http.StatusOK, recentActivityResponse{
		Items:       items,
		TotalItems:  totalItems,
		Page:        page,
		Limit:       limit,
		TotalPages:  pagination.TotalPages,
		HasNext:     pagination.HasNext,
		HasPrev:     pagination.HasPrev,
		LogFileUsed: "database",
	})
}
