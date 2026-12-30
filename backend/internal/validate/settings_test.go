package validate

import (
	"encoding/json"
	"strings"
	"testing"
)

func validSettings() map[string]any {
	return map[string]any{
		"overseerr_url":       "http://192.168.1.50:5055",
		"seerr_url":           "http://192.168.1.51:5055",
		"gotify_url":          "http://10.0.0.2:8080",
		"frontend_domain":     "https://listsync.example.com",
		"backend_domain":      "http://localhost:8000",
		"nuxt_public_api_url": "https://api.example.com",
		"imdb_browser_ws":     "ws://sockpuppetbrowser:3000/",
		"sync_interval":       float64(24),
		"timezone":            "Europe/Amsterdam",
		"list_id":             "some-list",
		"api_key":             "secret",
		"trakt_enabled":       true,
	}
}

func TestSettingsViolationsAcceptsValidMap(t *testing.T) {
	if got := SettingsViolations(validSettings()); len(got) != 0 {
		t.Fatalf("SettingsViolations(valid) = %v, want empty", got)
	}
}

func TestSettingsViolationsRejectsBadValues(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(map[string]any)
		key     string
		wantMsg string // exact match
	}{
		{
			name:    "overseerr_url pointing at cloud metadata",
			mutate:  func(m map[string]any) { m["overseerr_url"] = "http://169.254.169.254/" },
			key:     "overseerr_url",
			wantMsg: "Seerr URL rejected: '169.254.169.254' resolves to cloud metadata address 169.254.169.254",
		},
		{
			name:    "seerr_url pointing at cloud metadata",
			mutate:  func(m map[string]any) { m["seerr_url"] = "http://metadata.google.internal/" },
			key:     "seerr_url",
			wantMsg: "Seerr URL rejected: 'metadata.google.internal' is a cloud metadata endpoint",
		},
		{
			name:    "gotify_url with the wrong scheme",
			mutate:  func(m map[string]any) { m["gotify_url"] = "ftp://10.0.0.2/" },
			key:     "gotify_url",
			wantMsg: "Gotify URL rejected: URL scheme 'ftp' is not allowed - only http and https are",
		},
		{
			name:    "frontend_domain without a http scheme",
			mutate:  func(m map[string]any) { m["frontend_domain"] = "ftp://x" },
			key:     "frontend_domain",
			wantMsg: "Frontend domain must start with http:// or https://",
		},
		{
			name:    "backend_domain without a scheme",
			mutate:  func(m map[string]any) { m["backend_domain"] = "listsync.example.com" },
			key:     "backend_domain",
			wantMsg: "Backend domain must start with http:// or https://",
		},
		{
			name:    "api url with a javascript scheme",
			mutate:  func(m map[string]any) { m["nuxt_public_api_url"] = "javascript:alert(1)" },
			key:     "nuxt_public_api_url",
			wantMsg: "API URL must start with http:// or https://",
		},
		{
			name:    "sync interval of zero",
			mutate:  func(m map[string]any) { m["sync_interval"] = float64(0) },
			key:     "sync_interval",
			wantMsg: "Sync interval must be between 1 and 168 hours",
		},
		{
			name:    "sync interval above the maximum",
			mutate:  func(m map[string]any) { m["sync_interval"] = float64(169) },
			key:     "sync_interval",
			wantMsg: "Sync interval must be between 1 and 168 hours",
		},
		{
			name:    "sync interval that is not a number",
			mutate:  func(m map[string]any) { m["sync_interval"] = "abc" },
			key:     "sync_interval",
			wantMsg: "Sync interval must be a number",
		},
		{
			name:    "imdb browser ws with an http scheme",
			mutate:  func(m map[string]any) { m["imdb_browser_ws"] = "http://sockpuppetbrowser:3000/" },
			key:     "imdb_browser_ws",
			wantMsg: "IMDb browser WebSocket URL must be a valid ws:// or wss:// URL",
		},
		{
			name:    "imdb browser ws without a host",
			mutate:  func(m map[string]any) { m["imdb_browser_ws"] = "ws://" },
			key:     "imdb_browser_ws",
			wantMsg: "IMDb browser WebSocket URL must be a valid ws:// or wss:// URL",
		},
		{
			name:    "imdb browser ws malformed",
			mutate:  func(m map[string]any) { m["imdb_browser_ws"] = "ws://[::1" },
			key:     "imdb_browser_ws",
			wantMsg: "IMDb browser WebSocket URL must be a valid ws:// or wss:// URL",
		},
		{
			name:    "timezone that does not exist",
			mutate:  func(m map[string]any) { m["timezone"] = "Not/AZone" },
			key:     "timezone",
			wantMsg: "", // asserted by prefix below
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			settings := validSettings()
			test.mutate(settings)
			got := SettingsViolations(settings)
			if len(got) != 1 {
				t.Fatalf("SettingsViolations = %v, want exactly one entry", got)
			}
			message, ok := got[test.key]
			if !ok {
				t.Fatalf("SettingsViolations = %v, want an entry under %q", got, test.key)
			}
			if test.wantMsg != "" && message != test.wantMsg {
				t.Fatalf("message = %q, want %q", message, test.wantMsg)
			}
			if test.wantMsg == "" && !strings.HasPrefix(message, "Invalid timezone: Unknown timezone: 'Not/AZone'. ") {
				t.Fatalf("message = %q, want the Invalid timezone prefix", message)
			}
		})
	}
}

func TestSettingsViolationsSkipsBlankValues(t *testing.T) {
	settings := validSettings()
	settings["overseerr_url"] = "   "
	settings["seerr_url"] = ""
	settings["gotify_url"] = "\t\n"
	settings["frontend_domain"] = "  "
	settings["backend_domain"] = ""
	settings["nuxt_public_api_url"] = " "
	settings["imdb_browser_ws"] = "  \t"
	settings["timezone"] = "   "
	settings["sync_interval"] = ""

	if got := SettingsViolations(settings); len(got) != 0 {
		t.Fatalf("SettingsViolations(blank values) = %v, want empty", got)
	}
}

func TestSettingsViolationsUnknownKeysPass(t *testing.T) {
	settings := map[string]any{
		"future_setting": map[string]any{"nested": "value"},
		"another_one":    []any{1, 2, 3},
	}
	if got := SettingsViolations(settings); len(got) != 0 {
		t.Fatalf("SettingsViolations(unknown keys) = %v, want empty", got)
	}
	if got := SettingsViolations(nil); len(got) != 0 {
		t.Fatalf("SettingsViolations(nil) = %v, want empty", got)
	}
}

// The same value can arrive as a JSON number, as a float64, or as a string,
// depending on how the body was decoded.
func TestSettingsViolationsSyncIntervalJSONTyping(t *testing.T) {
	for name, value := range map[string]any{
		"json.Number": json.Number("24"),
		"float64":     float64(24),
		"string":      "24",
	} {
		t.Run(name, func(t *testing.T) {
			settings := validSettings()
			settings["sync_interval"] = value
			if got := SettingsViolations(settings); len(got) != 0 {
				t.Fatalf("SettingsViolations(sync_interval = %#v) = %v, want empty", value, got)
			}
		})
	}
}

func TestSettingsViolationsSyncIntervalBooleanIsNotANumber(t *testing.T) {
	settings := validSettings()
	settings["sync_interval"] = true
	got := SettingsViolations(settings)
	if len(got) != 1 || got["sync_interval"] != "Sync interval must be a number" {
		t.Fatalf("SettingsViolations(sync_interval = true) = %v, want a not-a-number violation", got)
	}
}

func TestSettingsViolationsSyncIntervalOutOfRangeAsJSONNumber(t *testing.T) {
	settings := validSettings()
	settings["sync_interval"] = json.Number("0")
	got := SettingsViolations(settings)
	if len(got) != 1 || got["sync_interval"] != "Sync interval must be between 1 and 168 hours" {
		t.Fatalf("SettingsViolations(sync_interval = json.Number(0)) = %v, want a range violation", got)
	}
}
