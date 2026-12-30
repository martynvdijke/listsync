package validate

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
)

// Settings that name a service this server will request. Each says whether a
// private address is a legitimate target for that particular sink, and the
// label Python prefixes a rejection with.
var fetchedURLSettings = []struct {
	key          string
	allowPrivate bool
	label        string
}{
	// A self-hosted Seerr normally lives on a private address, so those are
	// allowed here. Cloud metadata never is, whatever the sink.
	{"overseerr_url", true, "Seerr URL"},
	{"seerr_url", true, "Seerr URL"},
	{"gotify_url", true, "Gotify URL"},
}

// Settings that are only ever displayed or linked to, never fetched. They still
// need a scheme check, because a 'javascript:' value reaching the dashboard as
// a link would run in the browser of whoever clicks it.
var displayURLSettings = []struct {
	key   string
	label string
}{
	{"frontend_domain", "Frontend domain"},
	{"backend_domain", "Backend domain"},
	{"nuxt_public_api_url", "API URL"},
}

const (
	minSyncIntervalHours = 1
	maxSyncIntervalHours = 168 // a week
)

// SettingsViolations mirrors Python's validate_settings: it returns a map of
// offending key to message, empty when everything passes. Values come from a
// JSON body, so string, bool, json.Number, float64, nil and other json-decoded
// types are handled. Only keys present are checked; unknown keys pass.
func SettingsViolations(values map[string]any) map[string]string {
	violations := make(map[string]string)

	for _, setting := range fetchedURLSettings {
		raw, ok := values[setting.key]
		if !ok {
			continue
		}
		text := valueAsString(raw)
		if raw == nil || strings.TrimSpace(text) == "" {
			continue
		}
		trimmed := strings.TrimSpace(text)
		if err := CheckOutboundURL(trimmed, setting.allowPrivate); err != nil {
			violations[setting.key] = fmt.Sprintf("%s rejected: %s", setting.label, err)
		}
	}

	for _, setting := range displayURLSettings {
		raw, ok := values[setting.key]
		if !ok {
			continue
		}
		text := valueAsString(raw)
		if raw == nil || strings.TrimSpace(text) == "" {
			continue
		}
		lowered := strings.ToLower(strings.TrimSpace(text))
		if !strings.HasPrefix(lowered, "http://") && !strings.HasPrefix(lowered, "https://") {
			violations[setting.key] = fmt.Sprintf("%s must start with http:// or https://", setting.label)
		}
	}

	if raw, ok := values["sync_interval"]; ok && !isAbsentInterval(raw) {
		interval, err := valueAsFloat(raw)
		switch {
		case err != nil:
			violations["sync_interval"] = "Sync interval must be a number"
		case math.IsNaN(interval) || interval < minSyncIntervalHours || interval > maxSyncIntervalHours:
			violations["sync_interval"] = fmt.Sprintf(
				"Sync interval must be between %d and %d hours",
				minSyncIntervalHours,
				maxSyncIntervalHours,
			)
		}
	}

	if raw, ok := values["imdb_browser_ws"]; ok {
		text := valueAsString(raw)
		if raw != nil && strings.TrimSpace(text) != "" {
			if !validWebSocketURL(strings.TrimSpace(text)) {
				violations["imdb_browser_ws"] = "IMDb browser WebSocket URL must be a valid ws:// or wss:// URL"
			}
		}
	}

	if raw, ok := values["timezone"]; ok {
		text := valueAsString(raw)
		if raw != nil && strings.TrimSpace(text) != "" {
			trimmed := strings.TrimSpace(text)
			zone, err := NormalizeTimezone(trimmed)
			switch {
			case err != nil:
				violations["timezone"] = fmt.Sprintf("Invalid timezone: %s", err)
			case zone == "":
				violations["timezone"] = "Invalid timezone"
			}
		}
	}

	return violations
}

// validWebSocketURL reports whether raw is a ws:// or wss:// URL with a host.
func validWebSocketURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if parsed.Scheme != "ws" && parsed.Scheme != "wss" {
		return false
	}
	return parsed.Hostname() != ""
}

// isAbsentInterval mirrors Python's `not in (None, "")`: those two values mean
// "not supplied" and are skipped rather than parsed.
func isAbsentInterval(raw any) bool {
	if raw == nil {
		return true
	}
	text, ok := raw.(string)
	return ok && text == ""
}

// valueAsString approximates Python's str() for the types a JSON body decodes
// to, which is what the Python validator applies to URL settings.
func valueAsString(raw any) string {
	switch value := raw.(type) {
	case nil:
		return ""
	case string:
		return value
	case json.Number:
		return value.String()
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(value), 'f', -1, 32)
	default:
		return fmt.Sprint(value)
	}
}

// valueAsFloat mirrors Python's float() for the values a JSON body can carry.
// A bool is deliberately rejected: JSON `true` is not a number here, where
// Python's float(True) would quietly become 1.
func valueAsFloat(raw any) (float64, error) {
	switch value := raw.(type) {
	case json.Number:
		return value.Float64()
	case float64:
		return value, nil
	case float32:
		return float64(value), nil
	case int:
		return float64(value), nil
	case int64:
		return float64(value), nil
	case string:
		return strconv.ParseFloat(strings.TrimSpace(value), 64)
	default:
		return 0, fmt.Errorf("not a number: %T", raw)
	}
}
