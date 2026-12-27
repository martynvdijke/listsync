package api

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/martynvdijke/listsync/backend/internal/store"
)

// parseHours reads the optional `hours` query parameter. Unlike parseBoundedInt
// it has no bounds: the POST check and the DELETE endpoint each apply their own
// rules, matching the two Python routes.
func parseHours(r *http.Request, def int) (int, bool) {
	raw := r.URL.Query().Get("hours")
	if raw == "" {
		return def, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return value, true
}

// handleImageCacheStats serves GET /api/images/cache/stats.
func (s *server) handleImageCacheStats(w http.ResponseWriter, r *http.Request) {
	stats, err := s.store.ImageCacheStats(r.Context())
	if err != nil {
		s.internalError(w, r, "load image cache stats", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"total_images":     stats.TotalImages,
		"valid_images":     stats.ValidImages,
		"total_size_bytes": stats.TotalSizeBytes,
		"total_size_mb":    stats.TotalSizeMB,
		"source_breakdown": stats.SourceBreakdown,
		"oldest_image":     stats.OldestImage,
		"newest_image":     stats.NewestImage,
		// Aliases for the key names the phase-3 API mapping documented; the
		// Python router itself emits oldest_image/newest_image above.
		"oldest_cached_at": stats.OldestImage,
		"newest_cached_at": stats.NewestImage,
	})
}

// handleImageCacheCleanupPost serves POST /api/images/cache/cleanup: images not
// accessed in `hours` (default 720, minimum 24).
func (s *server) handleImageCacheCleanupPost(w http.ResponseWriter, r *http.Request) {
	hours, ok := parseHours(r, 720)
	if !ok {
		writeError(w, http.StatusBadRequest, "hours must be an integer")
		return
	}
	if hours < 24 {
		writeError(w, http.StatusBadRequest, "Hours must be at least 24")
		return
	}

	deleted, err := s.store.CleanupExpiredImages(r.Context(), hours)
	if err != nil {
		s.internalError(w, r, "clean up image cache", err)
		return
	}

	s.recordAudit(r, auditEvent{
		Action:     "images.cache.cleanup",
		EntityType: "image_cache",
		Summary:    fmt.Sprintf("%s cleaned %d expired image(s) older than %d hours", s.actorLabel(r), deleted, hours),
		Metadata: map[string]any{
			"hours":         hours,
			"deleted_count": deleted,
		},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"success":       true,
		"deleted_count": deleted,
		"hours":         hours,
		"message":       "Removed " + strconv.Itoa(deleted) + " expired images",
	})
}

// handleImageCacheCleanupDelete serves DELETE /api/images/cache/cleanup: images
// older than `hours` (default 24, no minimum).
func (s *server) handleImageCacheCleanupDelete(w http.ResponseWriter, r *http.Request) {
	hours, ok := parseHours(r, 24)
	if !ok {
		writeError(w, http.StatusBadRequest, "hours must be an integer")
		return
	}

	deleted, err := s.store.CleanupExpiredImages(r.Context(), hours)
	if err != nil {
		s.internalError(w, r, "clean up image cache", err)
		return
	}

	s.recordAudit(r, auditEvent{
		Action:     "images.cache.cleanup",
		EntityType: "image_cache",
		Summary:    fmt.Sprintf("%s cleaned %d expired image(s) older than %d hours", s.actorLabel(r), deleted, hours),
		Metadata: map[string]any{
			"hours":         hours,
			"deleted_count": deleted,
			"method":        "DELETE",
		},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"message":       "Cleaned up " + strconv.Itoa(deleted) + " expired images",
		"deleted_count": deleted,
	})
}

// handleImageCacheList serves GET /api/images/cache/list.
func (s *server) handleImageCacheList(w http.ResponseWriter, r *http.Request) {
	limit, ok := parseBoundedInt(r, "limit", 50, 1, 1000)
	if !ok {
		writeError(w, http.StatusBadRequest, "limit must be between 1 and 1000")
		return
	}

	images, err := s.store.ImageCacheList(r.Context(), limit)
	if err != nil {
		s.internalError(w, r, "list cached images", err)
		return
	}
	if images == nil {
		images = []store.CachedImage{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"images": images,
		"total":  len(images),
	})
}
