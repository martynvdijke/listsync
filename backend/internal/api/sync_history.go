package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/martynvdijke/listsync/backend/internal/store"
)

// parseBoundedInt reads an optional integer query parameter, returning false
// when the value is not an integer or falls outside [min, max].
func parseBoundedInt(r *http.Request, key string, def, min, max int) (int, bool) {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return def, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < min || value > max {
		return 0, false
	}
	return value, true
}

// handleSyncHistory serves GET /api/sync-history.
func (s *server) handleSyncHistory(w http.ResponseWriter, r *http.Request) {
	limit, ok := parseBoundedInt(r, "limit", 50, 1, 100)
	if !ok {
		writeError(w, http.StatusBadRequest, "limit must be between 1 and 100")
		return
	}
	offset, ok := parseBoundedInt(r, "offset", 0, 0, 1<<31-1)
	if !ok {
		writeError(w, http.StatusBadRequest, "offset must be zero or greater")
		return
	}

	query := r.URL.Query()
	syncType := query.Get("type")
	if syncType != "full" && syncType != "single" {
		syncType = ""
	}

	page, err := s.store.SyncSessions(r.Context(), store.SyncSessionsQuery{
		Limit:     limit,
		Offset:    offset,
		SyncType:  syncType,
		StartDate: query.Get("start_date"),
		EndDate:   query.Get("end_date"),
	})
	if err != nil {
		s.logger.Error("read sync sessions", "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	writeJSON(w, http.StatusOK, page)
}

// handleSyncHistoryStats serves GET /api/sync-history/stats.
func (s *server) handleSyncHistoryStats(w http.ResponseWriter, r *http.Request) {
	stats, err := s.store.SyncHistoryStats(r.Context())
	if err != nil {
		s.logger.Error("read sync history stats", "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	writeJSON(w, http.StatusOK, stats)
}

// handleSyncHistorySession serves GET /api/sync-history/{session_id}.
func (s *server) handleSyncHistorySession(w http.ResponseWriter, r *http.Request) {
	session, err := s.store.SyncSessionByID(r.Context(), r.PathValue("session_id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "Sync session not found")
		return
	}
	if err != nil {
		s.logger.Error("read sync session", "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	writeJSON(w, http.StatusOK, session)
}
