package api

import (
	"net/http"

	"github.com/martynvdijke/listsync/backend/internal/store"
)

// handleSyncStats serves GET /api/stats/sync.
func (s *server) handleSyncStats(w http.ResponseWriter, r *http.Request) {
	stats, err := s.store.SyncStats(r.Context())
	if err != nil {
		s.logger.Error("read sync stats", "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	writeJSON(w, http.StatusOK, stats)
}

// handleDataQuality serves GET /api/stats/data-quality.
func (s *server) handleDataQuality(w http.ResponseWriter, r *http.Request) {
	quality, err := s.store.DataQuality(r.Context())
	if err != nil {
		s.logger.Error("read data quality", "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	writeJSON(w, http.StatusOK, quality)
}

// handleStatusBreakdown serves GET /api/stats/status-breakdown.
func (s *server) handleStatusBreakdown(w http.ResponseWriter, r *http.Request) {
	breakdown, err := s.store.StatusBreakdown(r.Context())
	if err != nil {
		s.logger.Error("read status breakdown", "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	writeJSON(w, http.StatusOK, breakdown)
}

// handleItems serves GET /api/items.
func (s *server) handleItems(w http.ResponseWriter, r *http.Request) {
	page, ok := parseBoundedInt(r, "page", 1, 1, 1<<31-1)
	if !ok {
		writeError(w, http.StatusBadRequest, "page must be one or greater")
		return
	}
	limit, ok := parseBoundedInt(r, "limit", 50, 1, 200)
	if !ok {
		writeError(w, http.StatusBadRequest, "limit must be between 1 and 200")
		return
	}

	query := r.URL.Query()
	pageResult, err := s.store.Items(r.Context(), store.ItemsQuery{
		Page:      page,
		Limit:     limit,
		Search:    query.Get("search"),
		MediaType: query.Get("media_type"),
		Status:    query.Get("status"),
	})
	if err != nil {
		s.logger.Error("read items", "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	writeJSON(w, http.StatusOK, pageResult)
}
