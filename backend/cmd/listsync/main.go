package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/api"
	"github.com/martynvdijke/listsync/backend/internal/config"
	"github.com/martynvdijke/listsync/backend/internal/store"
	"github.com/martynvdijke/listsync/backend/internal/webui"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("load configuration", "error", err)
		os.Exit(1)
	}

	db, err := store.Open(cfg.DatabasePath, cfg.EnvFile)
	if err != nil {
		logger.Error("open database", "path", cfg.DatabasePath, "error", err)
		os.Exit(1)
	}
	defer db.Close()

	staticFS, err := fs.Sub(webui.FS, "dist")
	if err != nil {
		logger.Error("open embedded frontend", "error", err)
		os.Exit(1)
	}

	handler, err := api.New(db, api.Options{
		APIToken:       cfg.APIToken,
		AllowedOrigins: cfg.AllowedOrigins,
		LegacyAPIURL:   cfg.LegacyAPIURL,
		Logger:         logger,
		DataDir:        cfg.DataDir,
		StaticFS:       staticFS,
		AuthMode:       cfg.AuthMode,
		TrustedProxies: cfg.TrustedProxies,
		OIDC:           cfg.OIDC,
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The sync engine is opt-in. It shares the signal context, so SIGINT/SIGTERM
	// stops it and the HTTP server together; a fatal engine error is logged but
	// never takes the API down.
	engine, _ := maybeStartEngine(ctx, cfg, db, logger)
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
			"legacy_api", cfg.LegacyAPIURL,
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
