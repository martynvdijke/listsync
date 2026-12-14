package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/api"
	"github.com/martynvdijke/listsync/backend/internal/config"
	"github.com/martynvdijke/listsync/backend/internal/listsimport"
	"github.com/martynvdijke/listsync/backend/internal/logging"
	"github.com/martynvdijke/listsync/backend/internal/settings"
	"github.com/martynvdijke/listsync/backend/internal/store"
	"github.com/martynvdijke/listsync/backend/internal/webui"
)

func main() {
	// Bootstrap stdout-only so a configuration failure can still be reported,
	// then swap in the multi-writer once the data directory is known.
	bootstrap := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(bootstrap)

	cfg, err := config.Load()
	if err != nil {
		bootstrap.Error("load configuration", "error", err)
		os.Exit(1)
	}

	logger := newLogger(os.Stdout, cfg.DataDir)
	slog.SetDefault(logger)

	db, err := store.Open(cfg.DatabasePath, cfg.EnvFile)
	if err != nil {
		logger.Error("open database", "path", cfg.DatabasePath, "error", err)
		os.Exit(1)
	}
	defer db.Close()

	// Seed the lists table from the *_LISTS settings on a fresh database only.
	// A table that already has rows is left alone so a deleted list is not
	// resurrected on every restart.
	importSettingsLists(context.Background(), cfg, db, logger)

	staticFS, err := fs.Sub(webui.FS, "dist")
	if err != nil {
		logger.Error("open embedded frontend", "error", err)
		os.Exit(1)
	}

	// The sync engine is opt-in. It is built before the API so the API can hold
	// its scheduler as the sync controller. It shares the signal context, so
	// SIGINT/SIGTERM stops it and the HTTP server together; a fatal engine error
	// is logged but never takes the API down.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	engine, _ := maybeStartEngine(ctx, cfg, db, logger)
	var syncController api.SyncController
	if engine != nil {
		syncController = engine.SyncController()
	}

	handler, err := api.New(db, api.Options{
		APIToken:       cfg.APIToken,
		AllowedOrigins: cfg.AllowedOrigins,
		Logger:         logger,
		DataDir:        cfg.DataDir,
		StaticFS:       staticFS,
		AuthMode:       cfg.AuthMode,
		TrustedProxies: cfg.TrustedProxies,
		OIDC:           cfg.OIDC,
		TMDB:           metadataClient(context.Background(), cfg, db, logger),
		Sync:           syncController,
	})
	if err != nil {
		logger.Error("configure API", "error", err)
		os.Exit(1)
	}

	server := &http.Server{
		Addr:              cfg.Addr(),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	// The sync engine runs in a goroutine and shares the signal context, so
	// SIGINT/SIGTERM stops it and the HTTP server together.
	var engineDone chan struct{}
	if engine != nil {
		engineDone = make(chan struct{})
		go func() {
			defer close(engineDone)
			logger.Info("sync engine running",
				"interval", engine.Interval,
				"data_dir", cfg.DataDir,
			)
			if err := engine.Run(ctx); err != nil && ctx.Err() == nil {
				logger.Error("sync engine stopped unexpectedly; API continues without it", "error", err)
			}
		}()
	}

	go func() {
		logger.Info("ListSync Go API listening",
			"addr", cfg.Addr(),
			"database", cfg.DatabasePath,
		)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("HTTP server failed", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	shutdownErr := server.Shutdown(shutdownCtx)
	// Join the engine before returning: Run observes the cancelled context and
	// exits after its current item. This also runs before the failure exit so no
	// goroutine is left behind.
	if engineDone != nil {
		<-engineDone
	}
	if shutdownErr != nil {
		logger.Error("graceful shutdown failed", "error", shutdownErr)
		os.Exit(1)
	}
}

// newLogger builds the process logger: stdout in the unchanged human text
// format plus <dataDir>/list_sync.log for the log-viewer endpoints. If the
// file cannot be opened it logs a warning and falls back to stdout only, so a
// read-only or missing data directory never blocks startup.
func newLogger(stdout io.Writer, dataDir string) *slog.Logger {
	stdoutHandler := slog.NewTextHandler(stdout, &slog.HandlerOptions{Level: slog.LevelInfo})
	path := filepath.Join(dataDir, "list_sync.log")
	file, err := logging.OpenFile(path, logging.DefaultMaxBytes, logging.DefaultMaxBackups)
	if err != nil {
		slog.New(stdoutHandler).Warn("cannot open log file; logging to stdout only",
			"path", path, "error", err)
		return slog.New(stdoutHandler)
	}
	return slog.New(logging.NewHandler(stdoutHandler, file))
}

// importSettingsLists ports the list half of Python's load_env_lists: on a
// database whose lists table is empty, the *_LISTS settings seed the table.
// It is a no-op once any list exists.
func importSettingsLists(ctx context.Context, cfg config.Config, db *store.Store, logger *slog.Logger) {
	lists, err := db.Lists(ctx)
	if err != nil {
		logger.Error("check lists before settings import", "error", err)
		return
	}
	if len(lists) > 0 {
		return
	}

	values, err := newEngineSettingsReader(cfg, db).Raw(ctx)
	if err != nil {
		logger.Error("load settings for list import", "error", err)
		return
	}

	get := settingsGetter(values)
	imported, err := listsimport.Import(ctx, get, db)
	if err != nil {
		logger.Error("import lists from settings", "error", err)
		return
	}
	if imported > 0 {
		logger.Info("imported lists from settings", "count", imported)
	} else {
		logger.Info("no lists configured in settings to import")
	}
}

// settingsGetter adapts the resolved settings snapshot to the (key, default)
// getter listsimport expects. SIMKL credentials are environment-only in the Go
// port, matching internal/provider's engine wiring.
func settingsGetter(values settings.Values) listsimport.Settings {
	return func(key, def string) string {
		var value string
		switch key {
		case "overseerr_user_id":
			value = values.OverseerrUserID
		case "imdb_lists":
			value = values.ImdbLists
		case "trakt_lists":
			value = values.TraktLists
		case "trakt_special_lists":
			value = values.TraktSpecialLists
		case "letterboxd_lists":
			value = values.LetterboxdLists
		case "anilist_lists":
			value = values.AnilistLists
		case "mdblist_lists":
			value = values.MdblistLists
		case "stevenlu_lists":
			value = values.StevenluLists
		case "tmdb_lists":
			value = values.TmdbLists
		case "tvdb_lists":
			value = values.TvdbLists
		case "simkl_lists":
			value = values.SimklLists
		case "simkl_client_id":
			value = engineGetenv("SIMKL_CLIENT_ID")
		case "simkl_user_token":
			value = engineGetenv("SIMKL_USER_TOKEN")
		}
		if value == "" {
			return def
		}
		return value
	}
}
