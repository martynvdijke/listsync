// Engine wiring: build and run the in-process sync engine.
//
// This file is deliberately thin. It resolves the same settings the service
// exposes, constructs the injectable pieces internal/sync expects, and hands
// back a scheduler. The engine is on by default
// (LISTS_SYNC_ENGINE_ENABLED); set it to false to run the API read-only.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/config"
	"github.com/martynvdijke/listsync/backend/internal/provider"
	"github.com/martynvdijke/listsync/backend/internal/secret"
	"github.com/martynvdijke/listsync/backend/internal/seerr"
	"github.com/martynvdijke/listsync/backend/internal/settings"
	"github.com/martynvdijke/listsync/backend/internal/store"
	"github.com/martynvdijke/listsync/backend/internal/sync"
	"github.com/martynvdijke/listsync/backend/internal/tmdb"
)

// defaultEngineInterval is used when store.SyncInterval reports zero (or an
// error), so the engine always has a timer. internal/sync documents 0 as
// "no timed loop", which is not what an operator enabling the engine expects.
const defaultEngineInterval = 12 * time.Hour

// engineDisabledMessage is the one Info line main logs when the engine is off.
const engineDisabledMessage = "sync engine disabled (LISTS_SYNC_ENGINE_ENABLED=false); no syncs will run"

// engineGetenv is the engine's only environment access. Tests replace it so
// buildEngine never depends on the real environment.
var engineGetenv = os.Getenv

// engineStore is the store surface the engine needs: the two interfaces
// internal/sync consumes, the settings read model, and the list/interval reads.
// *store.Store satisfies all of it.
type engineStore interface {
	sync.SessionStore
	sync.ItemStore
	settings.Store
	Lists(ctx context.Context) ([]store.List, error)
	SyncInterval(ctx context.Context) (float64, error)
	ListFCMTokens(ctx context.Context) ([]string, error)
	UnregisterFCMToken(ctx context.Context, token, userEmail string) (int, error)
}

// intervalStore is the narrow dependency for interval resolution.
type intervalStore interface {
	SyncInterval(ctx context.Context) (float64, error)
}

// listStore is the narrow dependency for the list source.
type listStore interface {
	Lists(ctx context.Context) ([]store.List, error)
}

// engineParts is a constructed engine. Run blocks until ctx is cancelled, just
// like Scheduler.Run; main starts it in a goroutine and joins it on shutdown.
type engineParts struct {
	Scheduler *sync.Scheduler
	Interval  time.Duration
}

// Run runs the scheduler's loop until ctx is cancelled.
func (p *engineParts) Run(ctx context.Context) error { return p.Scheduler.Run(ctx) }

// SyncController returns the scheduler as the API's sync controller. It is nil
// when the engine is disabled or failed to start, which makes the API report no
// in-process engine instead of a typed-nil controller.
func (p *engineParts) SyncController() *sync.Scheduler {
	if p == nil {
		return nil
	}
	return p.Scheduler
}

// maybeStartEngine is the single decision point main calls. It returns nil
// parts when the engine is disabled, and also when construction fails (the
// failure is logged and the API keeps serving). It never panics or exits.
func maybeStartEngine(ctx context.Context, cfg config.Config, st engineStore, logger *slog.Logger) (*engineParts, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if !cfg.EngineEnabled {
		logger.Info(engineDisabledMessage)
		return nil, nil
	}

	parts, err := buildEngine(ctx, cfg, st, logger)
	if err != nil {
		// Chosen behaviour for missing credentials: skip the engine and keep
		// the API running. Syncs simply do not start until it is configured.
		logger.Warn("sync engine not started", "error", err)
		return nil, err
	}
	return parts, nil
}

// buildEngine constructs the engine without starting it and without touching
// the real environment beyond engineGetenv.
func buildEngine(ctx context.Context, cfg config.Config, st engineStore, logger *slog.Logger) (*engineParts, error) {
	if logger == nil {
		logger = slog.Default()
	}

	reader := newEngineSettingsReader(cfg, st)
	values, err := reader.Raw(ctx)
	if err != nil {
		return nil, fmt.Errorf("read settings: %w", err)
	}

	overseerrURL := strings.TrimSpace(values.OverseerrURL)
	overseerrAPIKey := strings.TrimSpace(values.OverseerrAPIKey)
	if overseerrURL == "" || overseerrAPIKey == "" {
		// Documented choice: an engine with nowhere to request media would only
		// produce failures, so it is not started. The API still runs.
		return nil, errors.New("overseerr_url and overseerr_api_key must be configured before the sync engine can run")
	}

	// The scheduler applies these to every run it starts, so engine-driven
	// full and queued single-list syncs both request as this user and, when
	// overseerr_4k is set, request the 4K release. FreshRunOptions re-reads
	// them before each run so a settings change takes effect without a restart.
	runOptions := engineRunOptions(values)
	userID := runOptions.DefaultUserID

	media, err := seerr.New(seerr.Config{
		BaseURL:       overseerrURL,
		APIKey:        overseerrAPIKey,
		DefaultUserID: userID,
	})
	if err != nil {
		return nil, fmt.Errorf("configure seerr: %w", err)
	}

	tmdbKey := strings.TrimSpace(values.TmdbKey)
	if tmdbKey == "" {
		logger.Warn("tmdb_key is not set; TMDB lookups degrade to Seerr title search")
	}
	// tmdb.New with an empty key yields an unavailable client (Available is
	// false), which is the supported "no key" path; never a nil interface.
	metadata := tmdb.New(tmdb.Config{APIKey: tmdbKey})

	// Python's provider layer read SIMKL credentials from the environment only;
	// the other provider settings come from the resolved settings snapshot.
	provider.RegisterAll(provider.Options{
		Settings:  engineProviderSettings(values),
		TMDB:      metadata,
		DataDir:   cfg.DataDir,
		BrowserWS: values.ImdbBrowserWS,
	})

	notifier := sync.Notifier(sync.NoopNotifier{})
	notifiers := make([]sync.Notifier, 0, 2)
	if gotify := sync.NewGotifyFromSettings(engineGotifySettings(values)); gotify != nil {
		notifiers = append(notifiers, gotify)
	}
	if fcmNotifier := sync.NewFCMNotifierFromEnv(st, engineGetenv, logger); fcmNotifier != nil {
		notifiers = append(notifiers, fcmNotifier)
	}
	switch len(notifiers) {
	case 0:
	case 1:
		notifier = notifiers[0]
	default:
		notifier = sync.NewMultiNotifier(notifiers...)
	}

	processor := sync.NewProcessor(media, metadata, st, logger)
	sessions := sync.NewSessions(st, processor, engineFetch, notifier, logger)
	sessions.SetListSource(engineListSource{lists: st})

	interval := engineInterval(ctx, st, logger)
	scheduler := sync.NewScheduler(sessions, st, sync.SchedulerOptions{
		Interval: interval,
		DataDir:  cfg.DataDir,
		FreshInterval: func(ctx context.Context) (time.Duration, error) {
			hours, err := st.SyncInterval(ctx)
			if err != nil {
				return 0, err
			}
			return durationFromHours(hours), nil
		},
		// A cancellation pause uses the raw configured interval; the scheduler
		// floors it at one hour (0 means "use that floor").
		PauseInterval: func(ctx context.Context) (time.Duration, error) {
			hours, err := st.SyncInterval(ctx)
			if err != nil {
				return 0, err
			}
			return time.Duration(hours * float64(time.Hour)), nil
		},
		Logger: logger,
		// Every scheduler-started run uses the resolved 4K/user defaults, and
		// re-reads them before each run so a settings change needs no restart.
		RunOptions: runOptions,
		FreshRunOptions: func(ctx context.Context) (sync.RunOptions, error) {
			fresh, err := reader.Raw(ctx)
			if err != nil {
				return sync.RunOptions{}, err
			}
			return engineRunOptions(fresh), nil
		},
	})

	logger.Info("sync engine configured",
		"interval", interval,
		"data_dir", cfg.DataDir,
		"overseerr_4k", runOptions.Is4K,
		"overseerr_user_id", runOptions.DefaultUserID,
		"tmdb_available", metadata.Available(),
	)

	return &engineParts{Scheduler: scheduler, Interval: interval}, nil
}

// engineRunOptions resolves the per-run requester defaults from a settings
// snapshot. An empty overseerr_user_id falls back to "1", matching Python.
// buildEngine and the scheduler's FreshRunOptions share it so the two paths
// cannot drift.
func engineRunOptions(values settings.Values) sync.RunOptions {
	userID := strings.TrimSpace(values.OverseerrUserID)
	if userID == "" {
		userID = "1"
	}
	return sync.RunOptions{Is4K: values.Overseerr4K, DefaultUserID: userID}
}

// metadataClient builds the API's live TMDB client the same way buildEngine
// builds the engine's: from the resolved tmdb_key. A read failure or an empty
// key yields an unavailable client, which the enrichment code treats as
// "return today's shape".
func metadataClient(ctx context.Context, cfg config.Config, st engineStore, logger *slog.Logger) *tmdb.Client {
	if logger == nil {
		logger = slog.Default()
	}
	values, err := newEngineSettingsReader(cfg, st).Raw(ctx)
	if err != nil {
		logger.Warn("read settings for TMDB; item enrichment disabled", "error", err)
		return tmdb.New(tmdb.Config{})
	}
	return tmdb.New(tmdb.Config{APIKey: strings.TrimSpace(values.TmdbKey)})
}

// newEngineSettingsReader builds the same reader api.New's unexported
// defaultSettingsReader builds, so the API and the engine resolve settings
// identically. The key-file rule is replicated minimally here because the API
// helper is unexported.
func newEngineSettingsReader(cfg config.Config, st engineStore) *settings.Reader {
	cipher := (*secret.Cipher)(nil)
	keyFile := strings.TrimSpace(engineGetenv("LISTS_SYNC_ENCRYPTION_KEY_FILE"))
	if keyFile == "" {
		// Same relative layout as Python's /usr/src/app/data/.encryption_key.
		keyFile = filepath.Join(filepath.Dir(cfg.DatabasePath), ".encryption_key")
	}
	if key, _, err := secret.EnsureKey(keyFile); err == nil {
		if parsed, err := secret.NewCipher(key); err == nil {
			cipher = parsed
		}
	}
	return settings.NewReader(st, cipher, engineGetenv)
}

// engineProviderSettings exposes the resolved values plus the environment-only
// SIMKL credentials the providers ask for. The providers' getter is a plain
// func(string) string, so a snapshot is the only shape available.
func engineProviderSettings(values settings.Values) func(string) string {
	return func(key string) string {
		switch key {
		case "trakt_client_id":
			return values.TraktClientID
		case "trakt_special_items_limit":
			return fmt.Sprint(values.TraktSpecialItemsLimit)
		case "imdb_browser_ws":
			return values.ImdbBrowserWS
		case "simkl_client_id":
			return engineGetenv("SIMKL_CLIENT_ID")
		case "simkl_user_token":
			return engineGetenv("SIMKL_USER_TOKEN")
		case "tmdb_key":
			return values.TmdbKey
		default:
			return ""
		}
	}
}

// engineGotifySettings adapts the resolved values to NewGotifyFromSettings.
// settings.Values derives GotifyEnabled from the URL, matching the Python API.
func engineGotifySettings(values settings.Values) func(string) string {
	return func(key string) string {
		switch key {
		case "gotify_enabled":
			if values.GotifyEnabled {
				return "true"
			}
			return "false"
		case "gotify_url":
			return values.GotifyURL
		case "gotify_token":
			return values.GotifyToken
		default:
			return ""
		}
	}
}

// engineFetch resolves a provider by list type. An unknown type names every
// registered provider so the failure is actionable.
func engineFetch(ctx context.Context, list sync.ListRef) ([]sync.Item, error) {
	fetcher, ok := provider.Get(list.ListType)
	if !ok {
		return nil, fmt.Errorf("unknown provider %q (available: %s)",
			list.ListType, strings.Join(provider.Names(), ", "))
	}
	return fetcher(ctx, list.ListID)
}

// engineListSource adapts store.Lists to the sync list source.
type engineListSource struct {
	lists listStore
}

// Lists returns the configured lists in store order.
func (s engineListSource) Lists(ctx context.Context) ([]sync.ListRef, error) {
	rows, err := s.lists.Lists(ctx)
	if err != nil {
		return nil, err
	}
	return listRefs(rows), nil
}

// listRefs maps store rows to sync refs, preserving order.
func listRefs(rows []store.List) []sync.ListRef {
	refs := make([]sync.ListRef, 0, len(rows))
	for _, row := range rows {
		refs = append(refs, sync.ListRef{ListType: row.ListType, ListID: row.ListID})
	}
	return refs
}

// engineInterval reads the configured interval, defaulting on zero or error.
func engineInterval(ctx context.Context, st intervalStore, logger *slog.Logger) time.Duration {
	hours, err := st.SyncInterval(ctx)
	if err != nil {
		logger.Warn("read sync interval; using default", "interval", defaultEngineInterval, "error", err)
		return defaultEngineInterval
	}
	return durationFromHours(hours)
}

// durationFromHours converts the store's hours to a duration, defaulting when
// the stored value is zero (or negative, which no sane configuration means).
func durationFromHours(hours float64) time.Duration {
	if hours <= 0 {
		return defaultEngineInterval
	}
	return time.Duration(hours * float64(time.Hour))
}
