// Package settings ports the Python ConfigManager read path and the
// GET /api/settings/config response model.
//
// Resolution follows list_sync/config.py get_setting() exactly:
//
//  1. the in-memory cache built from app_settings (DB),
//  2. os.getenv(strings.ToUpper(key)) — an empty string counts as present,
//  3. the default literal.
//
// Values loaded from the DB are decrypted when is_encrypted is set and then
// coerced according to setting_type. Environment values and defaults stay
// untyped, like Python.
package settings

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/martynvdijke/listsync/backend/internal/secret"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

// Store is the slice of *store.Store the read model needs. It is declared here
// so the API's own Store interface does not have to grow.
type Store interface {
	AllSettings(ctx context.Context) ([]store.SettingRow, error)
	CountSettings(ctx context.Context) (int, error)
}

// Values is the GET /api/settings/config body. It is a struct, not a map, so
// encoding/json emits the keys in the same order as the Python dict.
type Values struct {
	// Seerr configuration.
	OverseerrURL    string `json:"overseerr_url"`
	OverseerrAPIKey string `json:"overseerr_api_key"`
	OverseerrUserID string `json:"overseerr_user_id"`
	Overseerr4K     bool   `json:"overseerr_4k"`

	// Sync settings.
	SyncInterval any    `json:"sync_interval"`
	AutoSync     bool   `json:"auto_sync"`
	Timezone     string `json:"timezone"`

	// Notifications.
	GotifyURL     string `json:"gotify_url"`
	GotifyToken   string `json:"gotify_token"`
	GotifyEnabled bool   `json:"gotify_enabled"`

	// Trakt API.
	TraktClientID string `json:"trakt_client_id"`

	// Service endpoints.
	FrontendDomain   string `json:"frontend_domain"`
	BackendDomain    string `json:"backend_domain"`
	NuxtPublicAPIURL string `json:"nuxt_public_api_url"`

	// Content sources.
	ImdbLists              string `json:"imdb_lists"`
	ImdbBrowserWS          string `json:"imdb_browser_ws"`
	TraktLists             string `json:"trakt_lists"`
	TraktSpecialLists      string `json:"trakt_special_lists"`
	TraktSpecialItemsLimit any    `json:"trakt_special_items_limit"`
	LetterboxdLists        string `json:"letterboxd_lists"`
	AnilistLists           string `json:"anilist_lists"`
	MdblistLists           string `json:"mdblist_lists"`
	StevenluLists          string `json:"stevenlu_lists"`
	TmdbKey                string `json:"tmdb_key"`
	TmdbLists              string `json:"tmdb_lists"`
	TvdbLists              string `json:"tvdb_lists"`
	SimklLists             string `json:"simkl_lists"`
}

// DefaultValues is the Python "except" branch: every default, no DB, no env.
func DefaultValues() Values {
	return Values{
		OverseerrURL:           "",
		OverseerrAPIKey:        "",
		OverseerrUserID:        "1",
		Overseerr4K:            false,
		SyncInterval:           24,
		AutoSync:               true,
		Timezone:               "UTC",
		GotifyURL:              "",
		GotifyToken:            "",
		GotifyEnabled:          false,
		TraktClientID:          "",
		FrontendDomain:         "http://localhost:3222",
		BackendDomain:          "http://localhost:4222",
		NuxtPublicAPIURL:       "http://localhost:4222",
		ImdbLists:              "",
		ImdbBrowserWS:          "",
		TraktLists:             "",
		TraktSpecialLists:      "",
		TraktSpecialItemsLimit: 20,
		LetterboxdLists:        "",
		AnilistLists:           "",
		MdblistLists:           "",
		StevenluLists:          "",
		TmdbKey:                "",
		TmdbLists:              "",
		TvdbLists:              "",
		SimklLists:             "",
	}
}

// Reader resolves settings for the API.
type Reader struct {
	store  Store
	cipher *secret.Cipher
	getenv func(string) string
}

// NewReader builds a Reader. getenv may be nil, in which case os.LookupEnv is
// used directly (so set-but-empty variables count as present, as in Python).
func NewReader(st Store, cipher *secret.Cipher, getenv func(string) string) *Reader {
	return &Reader{store: st, cipher: cipher, getenv: getenv}
}

// Cipher exposes the reader's configured cipher so the write path can encrypt
// sensitive settings. It never changes how reads resolve values.
func (r *Reader) Cipher() *secret.Cipher {
	return r.cipher
}

// Config returns the settings response model. It mirrors the Python handler's
// never-raise contract: any store failure degrades to an empty DB cache (env and
// defaults still apply) and the returned error is always nil.
//
// Sensitive fields are masked. Use Raw when the real secret is needed (the
// Seerr API key, for example).
func (r *Reader) Config(ctx context.Context) (Values, error) {
	return maskValues(r.resolveAll(ctx)), nil
}

// Raw returns the same values as Config with identical DB→env→default
// precedence and coercion, but without masking secrets. It has the same
// never-raise contract.
func (r *Reader) Raw(ctx context.Context) (Values, error) {
	return r.resolveAll(ctx), nil
}

// maskValues masks every sensitive field on a copy of values.
func maskValues(values Values) Values {
	values.OverseerrAPIKey = secret.Mask(values.OverseerrAPIKey)
	values.GotifyToken = secret.Mask(values.GotifyToken)
	values.TraktClientID = secret.Mask(values.TraktClientID)
	values.TmdbKey = secret.Mask(values.TmdbKey)
	return values
}

// resolveAll is the single resolver shared by Config and Raw. It emits the
// real, unmasked values.
func (r *Reader) resolveAll(ctx context.Context) Values {
	cache := r.loadCache(ctx)

	overseerrURL := r.text(r.resolve(cache, "overseerr_url", ""))
	overseerrAPIKey := r.text(r.resolve(cache, "overseerr_api_key", ""))
	overseerrUserID := r.text(r.resolve(cache, "overseerr_user_id", "1"))
	if overseerrUserID == "" {
		// Python: "overseerr_user_id": user_id or "1".
		overseerrUserID = "1"
	}

	gotifyURL := r.text(r.resolve(cache, "gotify_url", ""))
	gotifyToken := r.text(r.resolve(cache, "gotify_token", ""))

	values := Values{
		OverseerrURL:    overseerrURL,
		OverseerrAPIKey: overseerrAPIKey,
		OverseerrUserID: overseerrUserID,
		Overseerr4K:     boolValue(r.resolve(cache, "overseerr_4k", false)),
		SyncInterval:    normalizeNumber(r.resolve(cache, "sync_interval", 24)),
		AutoSync:        boolValue(r.resolve(cache, "auto_sync", true)),
		Timezone:        r.text(r.resolve(cache, "timezone", "UTC")),
		GotifyURL:       gotifyURL,
		GotifyToken:     gotifyToken,
		// Python stores gotify_enabled but the response derives it from the URL
		// (`"gotify_enabled": bool(gotify_url)`), so the stored flag is ignored.
		GotifyEnabled:          gotifyURL != "",
		TraktClientID:          r.text(r.resolve(cache, "trakt_client_id", "")),
		FrontendDomain:         r.text(r.resolve(cache, "frontend_domain", "http://localhost:3222")),
		BackendDomain:          r.text(r.resolve(cache, "backend_domain", "http://localhost:4222")),
		NuxtPublicAPIURL:       r.text(r.resolve(cache, "nuxt_public_api_url", "http://localhost:4222")),
		ImdbLists:              r.text(r.resolve(cache, "imdb_lists", "")),
		ImdbBrowserWS:          r.text(r.resolve(cache, "imdb_browser_ws", "")),
		TraktLists:             r.text(r.resolve(cache, "trakt_lists", "")),
		TraktSpecialLists:      r.text(r.resolve(cache, "trakt_special_lists", "")),
		TraktSpecialItemsLimit: normalizeNumber(r.resolve(cache, "trakt_special_items_limit", 20)),
		LetterboxdLists:        r.text(r.resolve(cache, "letterboxd_lists", "")),
		AnilistLists:           r.text(r.resolve(cache, "anilist_lists", "")),
		MdblistLists:           r.text(r.resolve(cache, "mdblist_lists", "")),
		StevenluLists:          r.text(r.resolve(cache, "stevenlu_lists", "")),
		TmdbKey:                r.text(r.resolve(cache, "tmdb_key", "")),
		TmdbLists:              r.text(r.resolve(cache, "tmdb_lists", "")),
		TvdbLists:              r.text(r.resolve(cache, "tvdb_lists", "")),
		SimklLists:             r.text(r.resolve(cache, "simkl_lists", "")),
	}
	return values
}

// loadCache reproduces _load_config: settings are only consulted when the table
// is non-empty, and every store error leaves the cache empty.
func (r *Reader) loadCache(ctx context.Context) map[string]store.SettingRow {
	cache := make(map[string]store.SettingRow)
	if r.store == nil {
		return cache
	}
	count, err := r.store.CountSettings(ctx)
	if err != nil || count <= 0 {
		return cache
	}
	rows, err := r.store.AllSettings(ctx)
	if err != nil {
		return cache
	}
	for _, row := range rows {
		cache[row.Key] = row
	}
	return cache
}

// resolve applies Python precedence: DB cache, then environment, then default.
// An empty stored secret (for example an empty encrypted tmdb_key row left by
// a settings save) is treated as unset so it does not shadow an environment
// credential.
func (r *Reader) resolve(cache map[string]store.SettingRow, key string, def any) any {
	if row, ok := cache[key]; ok {
		value := row.Value
		if row.IsEncrypted {
			// decrypt_value swallows every failure and returns "". A nil cipher
			// does the same, which is why this never panics.
			value = r.cipher.Decrypt(value)
		}
		resolved := coerce(row.SettingType, value)
		text, isString := resolved.(string)
		if !isString || text != "" || !secret.IsSensitive(key) {
			return resolved
		}
	}
	envKey := strings.ToUpper(key)
	if value, ok := r.lookupEnv(envKey); ok {
		return value
	}
	return def
}

// lookupEnv reports whether the variable is present. An injected getenv can
// only return a string, not presence, so a non-empty result counts as present;
// an empty result falls through to os.LookupEnv so a genuinely set-but-empty
// variable (t.Setenv(key, "")) still overrides the default, matching Python's
// `os.getenv(...) is not None`.
func (r *Reader) lookupEnv(key string) (string, bool) {
	if r.getenv != nil {
		if value := r.getenv(key); value != "" {
			return value, true
		}
	}
	return os.LookupEnv(key)
}

// coerce applies the Python DB read coercion. It is only reached for values that
// came from app_settings.
func coerce(settingType, value string) any {
	switch settingType {
	case "boolean":
		return truthy(value)
	case "integer":
		parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil {
			return 0
		}
		return int(parsed)
	case "float":
		parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil {
			return 0.0
		}
		return parsed
	default:
		return value
	}
}

// truthy is Python's `value.lower() in ("true", "1", "yes")`.
func truthy(value string) bool {
	switch strings.ToLower(value) {
	case "true", "1", "yes":
		return true
	default:
		return false
	}
}

// boolValue turns a resolved value into the JSON boolean the response requires.
// DB booleans are already bool; env strings use the same truthy test the Python
// handler applies to auto_sync; numbers are Python-truthy.
func boolValue(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return truthy(typed)
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	default:
		return false
	}
}

// text renders a resolved value as the string the response model declares.
// Values from app_settings normally arrive as strings; the conversion is a
// safety net for a row whose setting_type makes the coercion return a number or
// bool.
func (r *Reader) text(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return ""
	case bool:
		if typed {
			return "True"
		}
		return ""
	default:
		return fmt.Sprint(typed)
	}
}

// normalizeNumber implements the deterministic numeric rule for sync_interval
// and trakt_special_items_limit: a value that parses as a number is emitted as a
// JSON number (integer first, then float); anything else is emitted as the raw
// string so an unparseable env value is not silently rewritten.
//
// (Python's handler int()s these with a 24/20 fallback; this rule was chosen by
// the port spec and is documented here to keep the divergence explicit.)
func normalizeNumber(value any) any {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		// encoding/json writes whole floats without a decimal point, so this
		// still matches Python's `24`.
		return typed
	case bool:
		// Python's int(True) == 1, int(False) == 0.
		if typed {
			return 1
		}
		return 0
	case string:
		trimmed := strings.TrimSpace(typed)
		if parsed, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return int(parsed)
		}
		if parsed, err := strconv.ParseFloat(trimmed, 64); err == nil {
			return parsed
		}
		return typed
	default:
		return value
	}
}
