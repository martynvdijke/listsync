package api

import (
	"net/http"

	"github.com/martynvdijke/listsync/backend/internal/settings"
)

// handleSettingsConfig mirrors the Python GET /api/settings/config, which never
// raises: a failure still answers 200 with the default body.
func (s *server) handleSettingsConfig(w http.ResponseWriter, r *http.Request) {
	if s.settings == nil {
		writeJSON(w, http.StatusOK, settings.DefaultValues())
		return
	}
	values, err := s.settings.Config(r.Context())
	if err != nil {
		s.logger.Error("load settings config", "path", r.URL.Path, "error", err)
		values = settings.DefaultValues()
	}
	writeJSON(w, http.StatusOK, values)
}
