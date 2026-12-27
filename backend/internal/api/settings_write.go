package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/martynvdijke/listsync/backend/internal/listsimport"
	"github.com/martynvdijke/listsync/backend/internal/secret"
	"github.com/martynvdijke/listsync/backend/internal/store"
	"github.com/martynvdijke/listsync/backend/internal/validate"
)

// handleSettingsConfigUpdate ports POST /api/settings/config: validate the
// submitted settings, skip masked sensitive placeholders, save each key and
// mirror sync_interval into its own table.
//
// Python's 500 body is str(e); this uses the house internal-error body instead
// (see internalError).
func (s *server) handleSettingsConfigUpdate(w http.ResponseWriter, r *http.Request) {
	var settings map[string]any
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&settings); err != nil {
		writeError(w, http.StatusBadRequest, "Request body must be a JSON object")
		return
	}

	// A masked placeholder means "leave this one alone". Filter those before
	// validation so the mask itself is never rejected.
	changing := make(map[string]any, len(settings))
	for key, value := range settings {
		if secret.IsSensitive(key) && secret.IsMasked(settingValueString(value)) {
			continue
		}
		changing[key] = value
	}

	if errors := validate.SettingsViolations(changing); len(errors) > 0 {
		s.logger.Warn("rejected settings update", "path", r.URL.Path, "errors", errors)
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"detail": map[string]any{
				"message": "Some settings were rejected",
				"errors":  errors,
			},
		})
		return
	}

	// Deterministic save order (Python uses body order; the side effects are
	// independent of it, but a stable order keeps logs and tests readable).
	keys := make([]string, 0, len(settings))
	for key := range settings {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := s.saveSetting(r.Context(), key, settings[key]); err != nil {
			s.internalError(w, r, "save setting "+key, err)
			return
		}
	}

	// Keep the compatibility sync_interval table in step, like the Python
	// handler. int() failures are swallowed (debug-level in Python).
	if raw, ok := settings["sync_interval"]; ok {
		if interval, ok := seerrIntValue(raw); ok {
			if err := s.store.SetSyncInterval(r.Context(), float64(interval)); err != nil {
				s.logger.Debug("failed to configure sync interval", "error", err)
			}
		}
	}

	// A newly configured list should appear immediately, without a restart.
	// The import is additive and idempotent, so only run it when the body
	// mentions a *_lists setting.
	for key := range settings {
		if strings.HasSuffix(key, "_lists") {
			s.importConfiguredLists(r.Context())
			break
		}
	}

	auditKeys := make([]string, 0, len(settings))
	sensitiveKeys := make([]string, 0)
	for key := range settings {
		auditKeys = append(auditKeys, key)
		if secret.IsSensitive(key) {
			sensitiveKeys = append(sensitiveKeys, key)
		}
	}
	sort.Strings(auditKeys)
	sort.Strings(sensitiveKeys)
	_, syncIntervalMirrored := settings["sync_interval"]
	s.recordAudit(r, auditEvent{
		Action:     "settings.update",
		EntityType: "settings",
		EntityID:   "config",
		Summary:    fmt.Sprintf("%s updated %d setting(s): %s", s.actorLabel(r), len(settings), strings.Join(auditKeys, ", ")),
		Metadata: map[string]any{
			"keys":                   auditKeys,
			"sensitive_keys":         sensitiveKeys,
			"settings_updated":       len(settings),
			"sync_interval_mirrored": syncIntervalMirrored,
		},
		HTTPStatus: http.StatusOK,
		Outcome:    "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"success":          true,
		"message":          "Settings saved successfully to database. Changes are active immediately!",
		"settings_updated": len(settings),
	})
}

// importConfiguredLists reconciles the *_LISTS settings with the lists table
// using the same shared importer startup uses. It is intentionally forgiving:
// a failure is logged and never fails the settings save or setup request.
func (s *server) importConfiguredLists(ctx context.Context) {
	values, err := s.settings.Raw(ctx)
	if err != nil {
		s.logger.Warn("load settings for list import", "error", err)
		return
	}
	result, err := listsimport.Import(ctx, listsimport.SettingsFromValues(values, os.Getenv), s.store)
	if err != nil {
		s.logger.Warn("import configured lists", "error", err)
		return
	}
	for _, warning := range result.Warnings {
		s.logger.Warn("skipped configured list entry", "reason", warning)
	}
	s.logger.Info("imported configured lists",
		"configured", result.Configured,
		"inserted", result.Inserted,
		"updated", result.Updated,
		"unchanged", result.Unchanged,
		"skipped", result.Skipped,
	)
}

// saveSetting is config.save_setting: infer the SQLite type, skip masked
// sensitive placeholders, encrypt sensitive values, then persist.
func (s *server) saveSetting(ctx context.Context, key string, value any) error {
	encrypt := secret.IsSensitive(key)
	strValue, settingType := settingStringValue(value)

	if encrypt && secret.IsMasked(strValue) {
		return nil
	}
	if encrypt && strValue != "" {
		encrypted, err := s.settings.Cipher().Encrypt(strValue)
		if err != nil {
			return fmt.Errorf("encrypt setting %s: %w", key, err)
		}
		strValue = encrypted
	}

	return s.store.SaveSetting(ctx, store.SaveSettingParams{
		Key:         key,
		Value:       strValue,
		Encrypted:   encrypt,
		SettingType: settingType,
	})
}

// settingStringValue mirrors Python's bool/int/float/str conversion in
// save_setting. JSON null becomes "None" because Python's str(None) is used.
func settingStringValue(value any) (string, string) {
	switch typed := value.(type) {
	case bool:
		if typed {
			return "true", "boolean"
		}
		return "false", "boolean"
	case json.Number:
		if !strings.ContainsAny(typed.String(), ".eE") {
			return typed.String(), "integer"
		}
		parsed, err := typed.Float64()
		if err != nil {
			return typed.String(), "string"
		}
		return pythonFloatString(parsed), "float"
	case int:
		return strconv.Itoa(typed), "integer"
	case int64:
		return strconv.FormatInt(typed, 10), "integer"
	case float64:
		return pythonFloatString(typed), "float"
	case float32:
		return pythonFloatString(float64(typed)), "float"
	case string:
		return typed, "string"
	case nil:
		return "None", "string"
	default:
		return fmt.Sprint(value), "string"
	}
}

// settingValueString is Python's str() for the masked-placeholder test.
func settingValueString(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		return pythonFloatString(typed)
	default:
		return fmt.Sprint(value)
	}
}

// pythonFloatString is Python's str(float): always keeps a decimal point (or
// exponent), so 24.0 does not become "24".
func pythonFloatString(value float64) string {
	text := strconv.FormatFloat(value, 'g', -1, 64)
	if !strings.ContainsAny(text, ".eE") {
		text += ".0"
	}
	return text
}
