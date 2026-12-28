package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
)

// jsonFloat marshals a float64 the way Python's json.dumps/float repr does:
// a whole number keeps its ".0" suffix (24.0, not 24).
type jsonFloat float64

func (f jsonFloat) MarshalJSON() ([]byte, error) {
	text := strconv.FormatFloat(float64(f), 'f', -1, 64)
	if !strings.ContainsAny(text, ".eE") {
		text += ".0"
	}
	return []byte(text), nil
}

// formatSyncHours renders the value Python's f-string would produce, e.g.
// "24.0".
func formatSyncHours(value float64) string {
	text := strconv.FormatFloat(value, 'f', -1, 64)
	if !strings.ContainsAny(text, ".eE") {
		text += ".0"
	}
	return text
}

// handleGetSyncInterval serves GET /api/sync-interval.
func (s *server) handleGetSyncInterval(w http.ResponseWriter, r *http.Request) {
	hours, err := s.store.SyncInterval(r.Context())
	if err != nil {
		s.internalError(w, r, "load sync interval", err)
		return
	}
	if hours > 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"interval_hours": jsonFloat(hours),
			"source":         "database",
			"last_updated":   nil,
		})
		return
	}

	// No database interval: initialise from SYNC_INTERVAL when it is usable.
	if parsed, ok := syncIntervalEnv(); ok && parsed > 0 {
		if err := s.store.SetSyncInterval(r.Context(), parsed); err != nil {
			s.internalError(w, r, "persist environment sync interval", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"interval_hours": jsonFloat(parsed),
			"source":         "environment_initialized",
			"last_updated":   nil,
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"interval_hours": jsonFloat(12.0),
		"source":         "default",
		"last_updated":   nil,
	})
}

// handleUpdateSyncInterval serves PUT /api/sync-interval. Python performs no
// bounds validation here; neither does this handler.
func (s *server) handleUpdateSyncInterval(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "Request body must be a JSON object")
		return
	}

	raw, ok := body["interval_hours"]
	if !ok || raw == nil {
		writeError(w, http.StatusBadRequest, "interval_hours is required")
		return
	}
	hours, ok := syncIntervalNumber(raw)
	if !ok {
		writeError(w, http.StatusBadRequest, "interval_hours must be a number")
		return
	}

	if err := s.store.SetSyncInterval(r.Context(), hours); err != nil {
		s.internalError(w, r, "save sync interval", err)
		return
	}

	s.recordAudit(r, auditEvent{
		Action:     "sync.interval.update",
		EntityType: "settings",
		EntityID:   "sync_interval",
		Summary:    fmt.Sprintf("%s set sync interval to %s hours", s.actorLabel(r), formatSyncHours(hours)),
		Metadata: map[string]any{
			"interval_hours": hours,
			"source":         "database",
		},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"success":        true,
		"message":        "Sync interval updated to " + formatSyncHours(hours) + " hours",
		"interval_hours": jsonFloat(hours),
		"source":         "database",
	})
}

// handleSyncIntervalFromEnv serves POST /api/sync-interval/sync-from-env.
func (s *server) handleSyncIntervalFromEnv(w http.ResponseWriter, r *http.Request) {
	hours, ok := syncIntervalEnv()
	if !ok || hours <= 0 {
		s.recordAudit(r, auditEvent{
			Action:     "sync.interval.sync_from_env",
			EntityType: "settings",
			EntityID:   "sync_interval",
			Summary:    fmt.Sprintf("%s attempted to sync interval from environment but none was configured", s.actorLabel(r)),
			Metadata:   map[string]any{"success": false, "reason": "no_env_interval"},
			HTTPStatus: http.StatusOK,
			Outcome:    "failure",
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"success":        false,
			"message":        "No sync interval found in environment",
			"interval_hours": 0,
			"source":         "none",
		})
		return
	}

	if err := s.store.SetSyncInterval(r.Context(), hours); err != nil {
		s.internalError(w, r, "populate sync interval from environment", err)
		return
	}

	s.recordAudit(r, auditEvent{
		Action:     "sync.interval.sync_from_env",
		EntityType: "settings",
		EntityID:   "sync_interval",
		Summary:    fmt.Sprintf("%s set sync interval from environment to %s hours", s.actorLabel(r), formatSyncHours(hours)),
		Metadata: map[string]any{
			"interval_hours": hours,
			"source":         "environment",
		},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"success":        true,
		"message":        "Sync interval populated from environment: " + formatSyncHours(hours) + " hours",
		"interval_hours": jsonFloat(hours),
		"source":         "environment",
	})
}

// syncIntervalEnv reads SYNC_INTERVAL and parses it as a float. The second
// result reports whether the variable was present and usable; an unparseable
// value falls back to 12.0, matching Python's float() fallback.
func syncIntervalEnv() (float64, bool) {
	raw, ok := os.LookupEnv("SYNC_INTERVAL")
	if !ok || raw == "" {
		return 0, false
	}
	parsed, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return 12.0, true
	}
	return parsed, true
}

// syncIntervalNumber reads a JSON number-like value as float64.
func syncIntervalNumber(value any) (float64, bool) {
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Float64(); err == nil {
			return parsed, true
		}
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case string:
		if parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64); err == nil {
			return parsed, true
		}
	}
	return 0, false
}
