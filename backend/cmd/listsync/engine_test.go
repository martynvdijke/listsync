package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/config"
	"github.com/martynvdijke/listsync/backend/internal/provider"
	"github.com/martynvdijke/listsync/backend/internal/settings"
	"github.com/martynvdijke/listsync/backend/internal/store"
	"github.com/martynvdijke/listsync/backend/internal/sync"
)

// fakeEngineStore implements engineStore. Only the methods a test needs do
// anything; the rest satisfy the interfaces.
type fakeEngineStore struct {
	rows        []store.SettingRow
	lists       []store.List
	interval    float64
	intervalErr error
	fcmTokens   []string

	allSettingsCalls int
}

func (f *fakeEngineStore) StartSync(context.Context, store.StartSyncParams) (int64, error) {
	return 0, nil
}
func (f *fakeEngineStore) HeartbeatSync(context.Context, string) error { return nil }
func (f *fakeEngineStore) EndSync(context.Context, string, *string) error {
	return nil
}
func (f *fakeEngineStore) CancelSync(context.Context, string) error          { return nil }
func (f *fakeEngineStore) ClearStaleSyncs(context.Context, int) (int, error) { return 0, nil }
func (f *fakeEngineStore) UpdateSyncLists(context.Context, string, string, string) error {
	return nil
}
func (f *fakeEngineStore) UpdateListSyncInfo(context.Context, string, string, int64) error {
	return nil
}
func (f *fakeEngineStore) GetListUserID(context.Context, string, string) (string, error) {
	return "", nil
}
func (f *fakeEngineStore) CurrentSync(context.Context, bool) (*store.CurrentSync, error) {
	return nil, nil
}
func (f *fakeEngineStore) ShouldSyncItem(context.Context, int64) (bool, error) { return true, nil }
func (f *fakeEngineStore) SaveSyncResult(context.Context, store.SaveSyncResultParams) (int64, error) {
	return 0, nil
}
func (f *fakeEngineStore) AddSyncItem(context.Context, store.AddSyncItemParams) (int64, error) {
	return 0, nil
}
func (f *fakeEngineStore) AllSettings(context.Context) ([]store.SettingRow, error) {
	f.allSettingsCalls++
	return f.rows, nil
}
func (f *fakeEngineStore) CountSettings(context.Context) (int, error) { return len(f.rows), nil }
func (f *fakeEngineStore) Lists(context.Context) ([]store.List, error) {
	return f.lists, nil
}
func (f *fakeEngineStore) SyncInterval(context.Context) (float64, error) {
	return f.interval, f.intervalErr
}
func (f *fakeEngineStore) ListFCMTokens(context.Context) ([]string, error) {
	return f.fcmTokens, nil
}
func (f *fakeEngineStore) UnregisterFCMToken(context.Context, string, string) (int, error) {
	return 0, nil
}

// withEngineEnv replaces the engine's environment access for one test.
func withEngineEnv(t *testing.T, get func(string) string) {
	t.Helper()
	previous := engineGetenv
	engineGetenv = get
	t.Cleanup(func() { engineGetenv = previous })
}

func testLogger(buffer *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewTextHandler(buffer, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func engineConfig(t *testing.T) config.Config {
	t.Helper()
	dir := t.TempDir()
	return config.Config{
		DatabasePath:  filepath.Join(dir, "list_sync.db"),
		DataDir:       dir,
		EngineEnabled: true,
	}
}

func setting(key, value string) store.SettingRow {
	return store.SettingRow{Key: key, Value: value, SettingType: "string"}
}

func TestMaybeStartEngineDisabled(t *testing.T) {
	var buffer bytes.Buffer
	logger := testLogger(&buffer)

	parts, err := maybeStartEngine(context.Background(), config.Config{EngineEnabled: false}, nil, logger)
	if err != nil {
		t.Fatalf("maybeStartEngine error = %v, want nil", err)
	}
	if parts != nil {
		t.Fatalf("parts = %+v, want nil when disabled", parts)
	}
	if !strings.Contains(buffer.String(), engineDisabledMessage) {
		t.Errorf("log = %q, want the disabled message", buffer.String())
	}
	if !strings.Contains(engineDisabledMessage, "LISTS_SYNC_ENGINE_ENABLED") {
		t.Errorf("disabled message should name the env var: %q", engineDisabledMessage)
	}
}

func TestMaybeStartEngineMissingSeerrCredentials(t *testing.T) {
	var buffer bytes.Buffer
	logger := testLogger(&buffer)
	st := &fakeEngineStore{rows: []store.SettingRow{setting("tmdb_key", "tmdb")}}
	withEngineEnv(t, func(string) string { return "" })

	parts, err := maybeStartEngine(context.Background(), engineConfig(t), st, logger)
	if err == nil {
		t.Fatal("maybeStartEngine error = nil, want a missing-credentials error")
	}
	if parts != nil {
		t.Fatalf("parts = %+v, want nil when credentials are missing", parts)
	}
	if !strings.Contains(err.Error(), "overseerr_url") || !strings.Contains(err.Error(), "overseerr_api_key") {
		t.Errorf("error = %q, want both missing Seerr fields named", err)
	}
	if !strings.Contains(buffer.String(), "sync engine not started") {
		t.Errorf("log = %q, want the skip warning", buffer.String())
	}
}

func TestBuildEngineWiring(t *testing.T) {
	var buffer bytes.Buffer
	logger := testLogger(&buffer)
	st := &fakeEngineStore{
		interval: 6,
		rows: []store.SettingRow{
			setting("overseerr_url", "http://seerr.local"),
			setting("overseerr_api_key", "secret-key"),
			setting("overseerr_user_id", "7"),
			setting("imdb_browser_ws", "ws://db-sockpuppet:3000/"),
			setting("tmdb_key", "tmdb-key"),
			setting("trakt_client_id", "trakt-client"),
			setting("trakt_special_items_limit", "5"),
		},
	}
	withEngineEnv(t, func(string) string { return "" })

	cfg := engineConfig(t)
	parts, err := buildEngine(context.Background(), cfg, st, logger)
	if err != nil {
		t.Fatalf("buildEngine error = %v", err)
	}
	if parts == nil || parts.Scheduler == nil {
		t.Fatal("buildEngine returned no scheduler")
	}
	if parts.Interval != 6*time.Hour {
		t.Errorf("Interval = %v, want 6h from the store", parts.Interval)
	}
	if st.allSettingsCalls == 0 {
		t.Error("AllSettings was never read, so settings did not come from the store")
	}
	// RegisterAll ran as part of the wiring.
	for _, name := range []string{"trakt", "trakt_special", "anilist", "collections", "stevenlu", "simkl"} {
		if _, ok := provider.Get(name); !ok {
			t.Errorf("provider %q not registered by buildEngine", name)
		}
	}
	if !strings.Contains(buffer.String(), "tmdb_available=true") {
		t.Errorf("log = %q, want the configured line with TMDB availability", buffer.String())
	}
	if !strings.Contains(buffer.String(), "overseerr_user_id=7") {
		t.Errorf("log = %q, want the configured default requester", buffer.String())
	}
}

func TestEngineProviderSettingsExposesImdbBrowserWS(t *testing.T) {
	values := settings.DefaultValues()
	values.ImdbBrowserWS = "ws://db-sockpuppet:3000/"
	get := engineProviderSettings(values)
	if got := get("imdb_browser_ws"); got != "ws://db-sockpuppet:3000/" {
		t.Fatalf("engineProviderSettings(imdb_browser_ws) = %q, want resolved setting", got)
	}
}

func TestBuildEngineResolvesRunDefaults(t *testing.T) {
	var buffer bytes.Buffer
	logger := testLogger(&buffer)
	st := &fakeEngineStore{
		rows: []store.SettingRow{
			setting("overseerr_url", "http://seerr.local"),
			setting("overseerr_api_key", "secret-key"),
			setting("overseerr_4k", "true"),
		},
	}
	withEngineEnv(t, func(string) string { return "" })

	parts, err := buildEngine(context.Background(), engineConfig(t), st, logger)
	if err != nil {
		t.Fatalf("buildEngine error = %v", err)
	}
	if parts == nil || parts.Scheduler == nil {
		t.Fatal("buildEngine returned no scheduler")
	}
	// 4K comes from the setting and an empty overseerr_user_id falls back to 1,
	// matching the Python default. Both are logged after being applied.
	if !strings.Contains(buffer.String(), "overseerr_4k=true") {
		t.Errorf("log = %q, want overseerr_4k=true applied", buffer.String())
	}
	if !strings.Contains(buffer.String(), "overseerr_user_id=1") {
		t.Errorf("log = %q, want the empty requester to default to 1", buffer.String())
	}
}

func TestBuildEngineRequiresSeerr(t *testing.T) {
	var buffer bytes.Buffer
	withEngineEnv(t, func(string) string { return "" })
	st := &fakeEngineStore{rows: []store.SettingRow{setting("overseerr_url", "http://seerr.local")}}

	_, err := buildEngine(context.Background(), engineConfig(t), st, testLogger(&buffer))
	if err == nil || !strings.Contains(err.Error(), "overseerr_api_key") {
		t.Fatalf("error = %v, want a missing API key error", err)
	}
}

func TestEngineFetchUnknownProviderListsNames(t *testing.T) {
	provider.RegisterAll(provider.Options{Settings: func(string) string { return "" }})

	_, err := engineFetch(context.Background(), sync.ListRef{ListType: "letterboxd", ListID: "x"})
	if err == nil {
		t.Fatal("engineFetch = nil error for an unknown provider")
	}
	if !strings.Contains(err.Error(), `unknown provider "letterboxd"`) {
		t.Errorf("error = %q, want the unknown-provider message", err.Error())
	}
	for _, name := range provider.Names() {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error = %q, want it to list %q", err.Error(), name)
		}
	}
}

func TestEngineFetchDelegatesToRegisteredProvider(t *testing.T) {
	dir := t.TempDir()
	catalogue := `{"collections":[{"franchise":"Test Collection","movieIds":[5],
		"movieRatings":[{"id":5,"title":"Five","releaseDate":"2005-05-05"}]}]}`
	if err := os.WriteFile(filepath.Join(dir, provider.CollectionsFileName), []byte(catalogue), 0o644); err != nil {
		t.Fatalf("write catalogue: %v", err)
	}
	provider.RegisterAll(provider.Options{DataDir: dir, Settings: func(string) string { return "" }})

	items, err := engineFetch(context.Background(), sync.ListRef{ListType: "collections", ListID: "Test Collection"})
	if err != nil {
		t.Fatalf("engineFetch error = %v", err)
	}
	if len(items) != 1 || items[0].Title != "Five" || items[0].MediaType != "movie" {
		t.Fatalf("items = %+v, want the catalogue item from the registered provider", items)
	}
}

func TestEngineFetchRegisteredProviderErrorPassesThrough(t *testing.T) {
	provider.RegisterAll(provider.Options{Settings: func(string) string { return "" }})

	// trakt fails its client-ID check before any request, proving the call was
	// delegated rather than short-circuited.
	_, err := engineFetch(context.Background(), sync.ListRef{ListType: "trakt", ListID: "1234"})
	if err == nil || !strings.Contains(err.Error(), "TRAKT_CLIENT_ID") {
		t.Fatalf("error = %v, want the provider's missing client ID error", err)
	}
}

func TestListRefsOrder(t *testing.T) {
	rows := []store.List{
		{ID: 1, ListType: "trakt", ListID: "a"},
		{ID: 2, ListType: "anilist", ListID: "b"},
		{ID: 3, ListType: "collections", ListID: "c"},
	}
	refs := listRefs(rows)
	if len(refs) != 3 {
		t.Fatalf("got %d refs, want 3", len(refs))
	}
	for i, want := range []sync.ListRef{
		{ListType: "trakt", ListID: "a"},
		{ListType: "anilist", ListID: "b"},
		{ListType: "collections", ListID: "c"},
	} {
		if refs[i] != want {
			t.Errorf("refs[%d] = %+v, want %+v", i, refs[i], want)
		}
	}

	source := engineListSource{lists: &fakeEngineStore{lists: rows}}
	fromSource, err := source.Lists(context.Background())
	if err != nil {
		t.Fatalf("Lists error = %v", err)
	}
	if len(fromSource) != 3 || fromSource[2] != refs[2] {
		t.Errorf("source refs = %+v, want the same ordered refs", fromSource)
	}
}

func TestEngineIntervalDefaults(t *testing.T) {
	var buffer bytes.Buffer
	logger := testLogger(&buffer)

	tests := []struct {
		name     string
		interval float64
		err      error
		want     time.Duration
	}{
		{"zero defaults to 12h", 0, nil, defaultEngineInterval},
		{"negative defaults to 12h", -1, nil, defaultEngineInterval},
		{"read error defaults to 12h", 4, os.ErrPermission, defaultEngineInterval},
		{"configured value is used", 6, nil, 6 * time.Hour},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			st := &fakeEngineStore{interval: test.interval, intervalErr: test.err}
			if got := engineInterval(context.Background(), st, logger); got != test.want {
				t.Errorf("engineInterval = %v, want %v", got, test.want)
			}
		})
	}
	if !strings.Contains(buffer.String(), "using default") {
		t.Errorf("log = %q, want the interval fallback warning", buffer.String())
	}
}

func TestDurationFromHours(t *testing.T) {
	if got := durationFromHours(0); got != defaultEngineInterval {
		t.Errorf("durationFromHours(0) = %v, want %v", got, defaultEngineInterval)
	}
	if got := durationFromHours(1.5); got != 90*time.Minute {
		t.Errorf("durationFromHours(1.5) = %v, want 1h30m", got)
	}
}

// --- Log sink and metadata client wiring (appended) ---

func TestNewLoggerWritesStdoutAndPythonFormatFile(t *testing.T) {
	dir := t.TempDir()
	var stdout bytes.Buffer

	logger := newLogger(&stdout, dir)
	logger.Info("hello from the service", "component", "test")

	if !strings.Contains(stdout.String(), "hello from the service") {
		t.Errorf("stdout = %q, want the human text line", stdout.String())
	}
	raw, err := os.ReadFile(filepath.Join(dir, "list_sync.log"))
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	line := string(raw)
	if !regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2},\d{3} - INFO - hello from the service`).MatchString(line) {
		t.Errorf("log line = %q, want the Python-compatible shape", line)
	}
}

func TestNewLoggerFallsBackToStdoutWhenDataDirIsUnusable(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	var stdout bytes.Buffer

	logger := newLogger(&stdout, blocker)
	logger.Info("still serving")

	if !strings.Contains(stdout.String(), "logging to stdout only") {
		t.Errorf("stdout = %q, want the open-failure warning", stdout.String())
	}
	if !strings.Contains(stdout.String(), "still serving") {
		t.Errorf("stdout = %q, want logging to continue", stdout.String())
	}
}

func TestMetadataClientUsesResolvedTMDbKey(t *testing.T) {
	withEngineEnv(t, func(string) string { return "" })
	st := &fakeEngineStore{rows: []store.SettingRow{setting("tmdb_key", "tmdb-key")}}

	client := metadataClient(context.Background(), engineConfig(t), st, testLogger(&bytes.Buffer{}))
	if client == nil || !client.Available() {
		t.Fatalf("metadataClient = %v, want an available client from tmdb_key", client)
	}
}

func TestEngineRunOptionsDefaultsUser(t *testing.T) {
	if got := engineRunOptions(settings.Values{Overseerr4K: true}); got.Is4K != true || got.DefaultUserID != "1" {
		t.Errorf("engineRunOptions = %+v, want Is4K true and user 1", got)
	}
	if got := engineRunOptions(settings.Values{OverseerrUserID: "7"}); got.DefaultUserID != "7" {
		t.Errorf("engineRunOptions user = %q, want 7", got.DefaultUserID)
	}
}

// TestEnginePartsSyncController proves the engine exposes its scheduler to the
// API, and that an absent engine yields nil (no typed-nil interface).
func TestEnginePartsSyncController(t *testing.T) {
	var absent *engineParts
	if controller := absent.SyncController(); controller != nil {
		t.Fatalf("nil engine controller = %v, want nil", controller)
	}

	scheduler := &sync.Scheduler{}
	parts := &engineParts{Scheduler: scheduler}
	if controller := parts.SyncController(); controller != scheduler {
		t.Fatalf("SyncController = %v, want the scheduler", controller)
	}
}
