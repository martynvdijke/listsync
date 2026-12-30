package settings_test

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/secret"
	"github.com/martynvdijke/listsync/backend/internal/settings"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

// settingKeys are the response keys; their uppercase forms are the environment
// variables Python's get_setting() falls back to.
var settingKeys = []string{
	"overseerr_url", "overseerr_api_key", "overseerr_user_id", "overseerr_4k",
	"sync_interval", "auto_sync", "timezone",
	"gotify_url", "gotify_token", "gotify_enabled",
	"trakt_client_id",
	"frontend_domain", "backend_domain", "nuxt_public_api_url",
	"imdb_lists", "imdb_browser_ws", "trakt_lists", "trakt_special_lists", "trakt_special_items_limit",
	"letterboxd_lists", "anilist_lists", "mdblist_lists", "stevenlu_lists",
	"tmdb_key", "tmdb_lists", "tvdb_lists", "simkl_lists",
}

// clearSettingsEnv makes a test hermetic: all 27 variables are unset, then
// restored afterwards. os.LookupEnv is honoured by the reader, so ambient
// values would otherwise leak into the defaults.
func clearSettingsEnv(t *testing.T) {
	t.Helper()
	for _, key := range settingKeys {
		envKey := uppercase(key)
		if old, ok := os.LookupEnv(envKey); ok {
			t.Cleanup(func() { _ = os.Setenv(envKey, old) })
		} else {
			t.Cleanup(func() { _ = os.Unsetenv(envKey) })
		}
		if err := os.Unsetenv(envKey); err != nil {
			t.Fatalf("unset %s: %v", envKey, err)
		}
	}
}

func uppercase(value string) string {
	out := []rune(value)
	for i, r := range out {
		if r >= 'a' && r <= 'z' {
			out[i] = r - ('a' - 'A')
		}
	}
	return string(out)
}

type fakeStore struct {
	rows     []store.SettingRow
	count    int
	countErr error
	allErr   error
}

func (f *fakeStore) CountSettings(context.Context) (int, error) {
	return f.count, f.countErr
}

func (f *fakeStore) AllSettings(context.Context) ([]store.SettingRow, error) {
	return f.rows, f.allErr
}

func row(key, value, settingType string) store.SettingRow {
	return store.SettingRow{Key: key, Value: value, SettingType: settingType}
}

func encryptedRow(key, value, settingType string) store.SettingRow {
	return store.SettingRow{Key: key, Value: value, IsEncrypted: true, SettingType: settingType}
}

func noEnv(string) string { return "" }

func configFor(t *testing.T, st *fakeStore, getenv func(string) string) settings.Values {
	t.Helper()
	values, err := settings.NewReader(st, nil, getenv).Config(context.Background())
	if err != nil {
		t.Fatalf("Config() error = %v", err)
	}
	return values
}

func TestDefaultsWithEmptyDBAndNoEnv(t *testing.T) {
	clearSettingsEnv(t)
	values := configFor(t, &fakeStore{count: 0}, noEnv)

	want := settings.DefaultValues()
	if !reflect.DeepEqual(values, want) {
		t.Fatalf("Config() = %#v, want %#v", values, want)
	}
}

func TestDBOverridesEnv(t *testing.T) {
	clearSettingsEnv(t)
	st := &fakeStore{count: 1, rows: []store.SettingRow{row("timezone", "DB/Zone", "string")}}
	getenv := func(key string) string {
		if key == "TIMEZONE" {
			return "Env/Zone"
		}
		return ""
	}

	values := configFor(t, st, getenv)
	if values.Timezone != "DB/Zone" {
		t.Fatalf("timezone = %q, want DB/Zone", values.Timezone)
	}
}

func TestEnvOverridesDefault(t *testing.T) {
	clearSettingsEnv(t)
	getenv := func(key string) string {
		if key == "TIMEZONE" {
			return "Env/Zone"
		}
		return ""
	}

	values := configFor(t, &fakeStore{count: 0}, getenv)
	if values.Timezone != "Env/Zone" {
		t.Fatalf("timezone = %q, want Env/Zone", values.Timezone)
	}
}

func TestEmptyEnvCountsAsPresent(t *testing.T) {
	clearSettingsEnv(t)
	t.Setenv("TIMEZONE", "")

	values := configFor(t, &fakeStore{count: 0}, noEnv)
	if values.Timezone != "" {
		t.Fatalf("timezone = %q, want the empty env value", values.Timezone)
	}
}

func TestBooleanCoercion(t *testing.T) {
	clearSettingsEnv(t)
	cases := []struct {
		stored string
		want   bool
	}{
		{"true", true},
		{"1", true},
		{"yes", true},
		{"TRUE", true},
		{" yes ", false},
		{"on", false},
		{"false", false},
	}
	for _, tc := range cases {
		t.Run(tc.stored, func(t *testing.T) {
			st := &fakeStore{count: 1, rows: []store.SettingRow{row("auto_sync", tc.stored, "boolean")}}
			if got := configFor(t, st, noEnv).AutoSync; got != tc.want {
				t.Fatalf("auto_sync(%q) = %v, want %v", tc.stored, got, tc.want)
			}
		})
	}

	// The same coercion feeds overseerr_4k.
	st := &fakeStore{count: 1, rows: []store.SettingRow{row("overseerr_4k", "yes", "boolean")}}
	if got := configFor(t, st, noEnv).Overseerr4K; !got {
		t.Fatalf("overseerr_4k = %v, want true", got)
	}
}

func TestNumberCoercionFailureIsZero(t *testing.T) {
	clearSettingsEnv(t)
	st := &fakeStore{count: 2, rows: []store.SettingRow{
		row("sync_interval", "not-a-number", "integer"),
		row("trakt_special_items_limit", "nope", "float"),
	}}

	values := configFor(t, st, noEnv)
	if values.SyncInterval != 0 {
		t.Fatalf("sync_interval = %#v, want 0", values.SyncInterval)
	}
	if zero, ok := values.TraktSpecialItemsLimit.(float64); !ok || zero != 0.0 {
		t.Fatalf("trakt_special_items_limit = %#v, want 0.0", values.TraktSpecialItemsLimit)
	}
}

func TestNumberTyping(t *testing.T) {
	clearSettingsEnv(t)

	// DB integer setting coerces to int.
	st := &fakeStore{count: 1, rows: []store.SettingRow{row("sync_interval", "6", "integer")}}
	if got := configFor(t, st, noEnv).SyncInterval; got != 6 {
		t.Fatalf("DB sync_interval = %#v, want int 6", got)
	}

	// Env string that parses as a number becomes a JSON number.
	env := func(key string) string {
		if key == "SYNC_INTERVAL" {
			return "12.5"
		}
		return ""
	}
	values := configFor(t, &fakeStore{count: 0}, env)
	if got, ok := values.SyncInterval.(float64); !ok || got != 12.5 {
		t.Fatalf("env sync_interval = %#v, want float64 12.5", values.SyncInterval)
	}

	// An unparseable env string is passed through untouched.
	env = func(key string) string {
		if key == "SYNC_INTERVAL" {
			return "soon"
		}
		return ""
	}
	values = configFor(t, &fakeStore{count: 0}, env)
	if got, ok := values.SyncInterval.(string); !ok || got != "soon" {
		t.Fatalf("unparseable sync_interval = %#v, want string %q", values.SyncInterval, "soon")
	}
}

func TestPlainValuesAreNotMasked(t *testing.T) {
	clearSettingsEnv(t)
	st := &fakeStore{count: 1, rows: []store.SettingRow{row("imdb_lists", "ls0123456789", "string")}}

	values := configFor(t, st, noEnv)
	if values.ImdbLists != "ls0123456789" {
		t.Fatalf("imdb_lists = %q, want it untouched", values.ImdbLists)
	}
}

func TestMaskedKeys(t *testing.T) {
	clearSettingsEnv(t)
	st := &fakeStore{count: 4, rows: []store.SettingRow{
		row("overseerr_api_key", "abcd", "string"), // 4 code points
		row("trakt_client_id", "abc", "string"),    // 3 code points
		row("gotify_token", "abcdefgh", "string"),  // 8 code points
		row("tmdb_key", "秘密の鍵です", "string"),        // 6 code points
	}}

	values := configFor(t, st, noEnv)
	cases := map[string]string{
		"overseerr_api_key": values.OverseerrAPIKey,
		"trakt_client_id":   values.TraktClientID,
		"gotify_token":      values.GotifyToken,
		"tmdb_key":          values.TmdbKey,
	}
	want := map[string]string{
		"overseerr_api_key": "****",
		"trakt_client_id":   "***",
		"gotify_token":      "****efgh",
		"tmdb_key":          "**の鍵です",
	}
	for key, got := range cases {
		if got != want[key] {
			t.Fatalf("%s = %q, want %q", key, got, want[key])
		}
	}

	// Env-supplied secrets are masked too (Python masks after get_setting).
	env := func(key string) string {
		if key == "TMDB_KEY" {
			return "12345678"
		}
		return ""
	}
	values = configFor(t, &fakeStore{count: 0}, env)
	if values.TmdbKey != "****5678" {
		t.Fatalf("env tmdb_key = %q, want ****5678", values.TmdbKey)
	}
}

func TestImdbBrowserWSResolution(t *testing.T) {
	clearSettingsEnv(t)

	// Default is empty.
	if got := configFor(t, &fakeStore{count: 0}, noEnv).ImdbBrowserWS; got != "" {
		t.Fatalf("default imdb_browser_ws = %q, want empty", got)
	}

	// Environment seeds the value when no DB setting exists.
	env := func(key string) string {
		if key == "IMDB_BROWSER_WS" {
			return "ws://env-sockpuppet:3000/"
		}
		return ""
	}
	if got := configFor(t, &fakeStore{count: 0}, env).ImdbBrowserWS; got != "ws://env-sockpuppet:3000/" {
		t.Fatalf("env imdb_browser_ws = %q, want env value", got)
	}

	// A DB setting wins over the environment, and it is not masked.
	st := &fakeStore{count: 1, rows: []store.SettingRow{
		row("imdb_browser_ws", "wss://db-sockpuppet:3000/", "string"),
	}}
	if got := configFor(t, st, env).ImdbBrowserWS; got != "wss://db-sockpuppet:3000/" {
		t.Fatalf("DB imdb_browser_ws = %q, want DB value", got)
	}
}

func TestEncryptedValueWithoutCipherBecomesEmpty(t *testing.T) {
	clearSettingsEnv(t)
	st := &fakeStore{count: 1, rows: []store.SettingRow{
		encryptedRow("tmdb_key", "gAAAAA-not-decryptable", "string"),
	}}

	if got := configFor(t, st, noEnv).TmdbKey; got != "" {
		t.Fatalf("tmdb_key = %q, want empty (nil cipher)", got)
	}
}

func TestEmptyStoredSecretFallsBackToEnv(t *testing.T) {
	clearSettingsEnv(t)
	token := "eyJhbGciOiJIUzI1NiJ9.eyJzY29wZXMiOlsiYXBpX3JlYWQiXX0.c2lnbmF0dXJl"
	st := &fakeStore{count: 1, rows: []store.SettingRow{
		encryptedRow("tmdb_key", "", "string"),
	}}
	env := func(key string) string {
		if key == "TMDB_KEY" {
			return token
		}
		return ""
	}

	raw, err := settings.NewReader(st, nil, env).Raw(context.Background())
	if err != nil {
		t.Fatalf("Raw() error = %v", err)
	}
	if raw.TmdbKey != token {
		t.Fatalf("tmdb_key = %q, want env fallback", raw.TmdbKey)
	}
}

func TestEncryptedValueIsMaskedAfterDecryption(t *testing.T) {
	clearSettingsEnv(t)
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	cipher, err := secret.NewCipher(key)
	if err != nil {
		t.Fatalf("NewCipher() error = %v", err)
	}
	token, err := cipher.Encrypt("supersecret-value")
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}
	st := &fakeStore{count: 1, rows: []store.SettingRow{
		encryptedRow("tmdb_key", token, "string"),
	}}

	values, err := settings.NewReader(st, cipher, noEnv).Config(context.Background())
	if err != nil {
		t.Fatalf("Config() error = %v", err)
	}
	if values.TmdbKey != "*************alue" {
		t.Fatalf("tmdb_key = %q, want *************alue", values.TmdbKey)
	}
}

func TestGotifyEnabledFollowsURL(t *testing.T) {
	clearSettingsEnv(t)

	// Stored flag says false, URL says otherwise: the URL wins.
	st := &fakeStore{count: 2, rows: []store.SettingRow{
		row("gotify_url", "https://gotify.example", "string"),
		row("gotify_enabled", "false", "boolean"),
	}}
	values := configFor(t, st, noEnv)
	if !values.GotifyEnabled {
		t.Fatalf("gotify_enabled = false, want true from URL")
	}
	if values.GotifyURL != "https://gotify.example" {
		t.Fatalf("gotify_url = %q", values.GotifyURL)
	}

	// Stored flag says true, URL is empty: disabled.
	st = &fakeStore{count: 2, rows: []store.SettingRow{
		row("gotify_url", "", "string"),
		row("gotify_enabled", "true", "boolean"),
	}}
	if got := configFor(t, st, noEnv).GotifyEnabled; got {
		t.Fatalf("gotify_enabled = true, want false without a URL")
	}
}

func TestStoreErrorFallsBackToDefaults(t *testing.T) {
	clearSettingsEnv(t)

	for name, st := range map[string]*fakeStore{
		"count error": {countErr: errors.New("db down")},
		"all error":   {count: 2, allErr: errors.New("db down")},
	} {
		t.Run(name, func(t *testing.T) {
			values, err := settings.NewReader(st, nil, noEnv).Config(context.Background())
			if err != nil {
				t.Fatalf("Config() error = %v, want nil", err)
			}
			if want := settings.DefaultValues(); !reflect.DeepEqual(values, want) {
				t.Fatalf("Config() = %#v, want defaults %#v", values, want)
			}
		})
	}
}

func TestZeroCountLeavesCacheEmpty(t *testing.T) {
	clearSettingsEnv(t)
	// A non-empty row list with count 0 must be ignored, as in _load_config.
	st := &fakeStore{count: 0, rows: []store.SettingRow{row("timezone", "DB/Zone", "string")}}

	if got := configFor(t, st, noEnv).Timezone; got != "UTC" {
		t.Fatalf("timezone = %q, want UTC", got)
	}
}

func TestRawReturnsUnmaskedSecrets(t *testing.T) {
	clearSettingsEnv(t)
	st := &fakeStore{count: 4, rows: []store.SettingRow{
		row("overseerr_api_key", "real-seerr-key", "string"),
		row("trakt_client_id", "real-trakt-id", "string"),
		row("gotify_token", "real-gotify-token", "string"),
		row("tmdb_key", "real-tmdb-key", "string"),
		row("gotify_url", "https://gotify.example", "string"),
	}}

	raw, err := settings.NewReader(st, nil, noEnv).Raw(context.Background())
	if err != nil {
		t.Fatalf("Raw() error = %v", err)
	}
	if raw.OverseerrAPIKey != "real-seerr-key" {
		t.Fatalf("raw overseerr_api_key = %q", raw.OverseerrAPIKey)
	}
	if raw.TraktClientID != "real-trakt-id" {
		t.Fatalf("raw trakt_client_id = %q", raw.TraktClientID)
	}
	if raw.GotifyToken != "real-gotify-token" {
		t.Fatalf("raw gotify_token = %q", raw.GotifyToken)
	}
	if raw.TmdbKey != "real-tmdb-key" {
		t.Fatalf("raw tmdb_key = %q", raw.TmdbKey)
	}
	// gotify_enabled is still derived from the URL, not the stored flag.
	if !raw.GotifyEnabled {
		t.Fatalf("raw gotify_enabled = false, want true")
	}

	// Config over the same reader masks the same secrets.
	masked := configFor(t, st, noEnv)
	if masked.OverseerrAPIKey == "real-seerr-key" || masked.OverseerrAPIKey != "**********-key" {
		t.Fatalf("config overseerr_api_key = %q, want masked", masked.OverseerrAPIKey)
	}
	if masked.TraktClientID != "*********t-id" {
		t.Fatalf("config trakt_client_id = %q, want masked", masked.TraktClientID)
	}
	if masked.OverseerrURL != raw.OverseerrURL {
		t.Fatalf("non-secret fields differ: %q vs %q", masked.OverseerrURL, raw.OverseerrURL)
	}
}

func TestRawUsesEnvAndDefaultsLikeConfig(t *testing.T) {
	clearSettingsEnv(t)
	env := func(key string) string {
		switch key {
		case "OVERSEERR_API_KEY":
			return "env-seerr-key"
		case "OVERSEERR_USER_ID":
			return ""
		default:
			return ""
		}
	}
	reader := settings.NewReader(&fakeStore{count: 0}, nil, env)

	raw, err := reader.Raw(context.Background())
	if err != nil {
		t.Fatalf("Raw() error = %v", err)
	}
	if raw.OverseerrAPIKey != "env-seerr-key" {
		t.Fatalf("raw env api key = %q", raw.OverseerrAPIKey)
	}
	// The empty env value still overrides the default, then the handler's
	// "or 1" rule applies, exactly as in Config.
	if raw.OverseerrUserID != "1" {
		t.Fatalf("raw user id = %q, want 1", raw.OverseerrUserID)
	}

	masked, err := reader.Config(context.Background())
	if err != nil {
		t.Fatalf("Config() error = %v", err)
	}
	if masked.OverseerrAPIKey == raw.OverseerrAPIKey {
		t.Fatalf("Config() did not mask the env secret")
	}
}
