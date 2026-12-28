package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/auth"
	"github.com/martynvdijke/listsync/backend/internal/secret"
	"github.com/martynvdijke/listsync/backend/internal/settings"
	"github.com/martynvdijke/listsync/backend/internal/store"
	"github.com/martynvdijke/listsync/backend/internal/tmdb"
)

// Store is the read surface the API needs. Keeping it small makes the Go API
// testable without a database and makes the next migration slice explicit.
type Store interface {
	Ping(ctx context.Context) error
	Lists(ctx context.Context) ([]store.List, error)
	ListItems(ctx context.Context, listType, listID string) ([]store.Item, error)
	LatestSync(ctx context.Context) (*store.SyncSummary, error)
	SetupStatus(ctx context.Context) (store.SetupStatus, error)
	SyncSessions(ctx context.Context, q store.SyncSessionsQuery) (store.SyncSessionsPage, error)
	SyncSessionByID(ctx context.Context, sessionID string) (store.SyncSession, error)
	SyncHistoryStats(ctx context.Context) (store.SyncHistoryStats, error)
	SyncStats(ctx context.Context) (store.SyncStats, error)
	DataQuality(ctx context.Context) (store.DataQuality, error)
	StatusBreakdown(ctx context.Context) (store.StatusBreakdown, error)
	Items(ctx context.Context, q store.ItemsQuery) (store.ItemsPage, error)
	SaveList(ctx context.Context, p store.SaveListParams) error
	UpdateListUser(ctx context.Context, listType, listID, userID string) (bool, error)
	DeleteList(ctx context.Context, listType, listID string) (bool, error)
	SeerrUsers(ctx context.Context) ([]store.SeerrUser, error)
	SaveSeerrUsers(ctx context.Context, users []store.SeerrUser) error
	SyncInterval(ctx context.Context) (float64, error)
	SetSyncInterval(ctx context.Context, hours float64) error

	// Settings writes and setup wizard.
	SaveSetting(ctx context.Context, p store.SaveSettingParams) error
	MarkSetupComplete(ctx context.Context) error

	// Sync control (implemented by later lanes; the API stubs for now).
	StartSync(ctx context.Context, p store.StartSyncParams) (int64, error)
	HeartbeatSync(ctx context.Context, sessionID string) error
	CancelSync(ctx context.Context, sessionID string) error
	ClearStaleSyncs(ctx context.Context, staleMinutes int) (int, error)
	EndSync(ctx context.Context, sessionID string, status *string) error
	UpdateSyncLists(ctx context.Context, sessionID, listType, listID string) error
	AddSyncItem(ctx context.Context, p store.AddSyncItemParams) (int64, error)
	CurrentSync(ctx context.Context, clearStale bool) (*store.CurrentSync, error)

	// Browser push (FCM) registrations.
	RegisterFCMToken(ctx context.Context, registration store.FCMTokenRegistration) error
	UnregisterFCMToken(ctx context.Context, token, userEmail string) (int, error)
	FCMTokenCounts(ctx context.Context, userEmail string) (store.FCMTokenCounts, error)

	// Image cache administration.
	ImageCacheStats(ctx context.Context) (store.ImageCacheStats, error)
	CleanupExpiredImages(ctx context.Context, hours int) (int, error)
	ImageCacheList(ctx context.Context, limit int) ([]store.CachedImage, error)

	// Image proxy cache (phase 5). The proxy serves and refreshes one row at a
	// time; the administration methods above stay the only listing surface.
	CachedImageByURL(ctx context.Context, imageURL string) (*store.CachedImageRecord, error)
	SaveCachedImage(ctx context.Context, p store.SaveCachedImageParams) error
	TouchCachedImage(ctx context.Context, imageURL string) error

	// Structured reporting views (items_views.go). These expose the
	// sync_items/synced_items queries the Python reporting routers use; no
	// existing Store method returns them.
	SyncItems(ctx context.Context, q store.SyncItemsQuery) (store.SyncItemsPage, error)
	RequestedItems(ctx context.Context, q store.RequestedItemsQuery) (store.RequestedItemsPage, error)
	EnrichedItems(ctx context.Context, q store.EnrichedItemsQuery) (store.EnrichedItemsPage, error)

	// UpdateItemPosterURL persists a live-enriched poster so later enriched
	// requests do not repeat the TMDB lookup.
	UpdateItemPosterURL(ctx context.Context, itemID int64, posterURL string) error

	// Append-only account/operation audit trail.
	RecordAudit(ctx context.Context, entry store.AuditEntry) (int64, error)
	ListAudit(ctx context.Context, q store.AuditQuery) (store.AuditPage, error)
}

// Options configures the HTTP API.
type Options struct {
	APIToken string
	// MCPToken is the dedicated bearer token for POST /api/mcp. APIToken is
	// accepted there as well; both are compared in constant time. A browser
	// session, OIDC cookie or forward-auth identity never authenticates MCP.
	MCPToken       string
	AllowedOrigins []string
	Logger         *slog.Logger
	Settings       *settings.Reader
	DataDir        string
	StaticFS       fs.FS
	AuthMode       string
	TrustedProxies []string
	// OIDC carries the validated native OpenID Connect configuration. When
	// OIDC.Enabled the API performs discovery during New.
	OIDC auth.Config
	// TMDB is the optional live metadata client used by /api/items/enriched.
	// nil is valid: enrichment is then skipped and responses keep their
	// database-cached shape.
	TMDB *tmdb.Client
	// Sync is the in-process sync engine. nil means the engine is disabled or
	// failed to start; sync-control handlers then report no engine.
	Sync SyncController
}

// New builds the Go API handler.
func New(st Store, opts Options) (http.Handler, error) {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		dataDir = resolveSyncControlDataDir()
	}
	authMode, trustedProxies, err := parseAuthOptions(opts.AuthMode, opts.TrustedProxies)
	if err != nil {
		return nil, err
	}
	oidcAuthenticator, err := auth.NewAuthenticator(opts.OIDC)
	if err != nil {
		return nil, err
	}
	allowedEmails := parseAllowedEmails()
	if opts.OIDC.Enabled {
		allowedEmails = opts.OIDC.AllowedEmails
	}
	server := &server{
		store:          st,
		token:          strings.TrimSpace(opts.APIToken),
		mcpToken:       strings.TrimSpace(opts.MCPToken),
		allowedOrigins: make(map[string]struct{}, len(opts.AllowedOrigins)),
		logger:         logger,
		settings:       opts.Settings,
		dataDir:        dataDir,
		staticFS:       opts.StaticFS,
		authMode:       authMode,
		trustedProxies: trustedProxies,
		allowedEmails:  allowedEmails,
		oidc:           oidcAuthenticator,
		syncController: opts.Sync,
	}
	if opts.TMDB != nil {
		server.tmdb = opts.TMDB
	}
	oidcAuthenticator.SetAuditHook(server.handleAuthAuditEvent)
	if server.settings == nil {
		server.settings = defaultSettingsReader(st)
	}
	for _, origin := range opts.AllowedOrigins {
		server.allowedOrigins[strings.TrimRight(origin, "/")] = struct{}{}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", server.handleLiveness)
	mux.HandleFunc("GET /api/system/health", server.handleHealth)
	mux.HandleFunc("GET /api/system/database/test", server.handleDatabaseTest)
	mux.HandleFunc("GET /api/setup/status", server.handleSetupStatus)
	// Model Context Protocol server (JSON-RPC 2.0 over POST; read and safe write
	// tools). It is token-only machine traffic, handled outside the cookie/OIDC
	// session gate.
	mux.HandleFunc("POST /api/mcp", server.handleMCP)
	mux.HandleFunc("GET /api/lists", server.handleLists)
	mux.HandleFunc("GET /api/lists/debug", server.handleListsDebug)
	mux.HandleFunc("GET /api/lists/", server.handleListSubresource)
	mux.HandleFunc("GET /api/sync-history", server.handleSyncHistory)
	mux.HandleFunc("GET /api/sync-history/stats", server.handleSyncHistoryStats)
	mux.HandleFunc("GET /api/sync-history/{session_id}", server.handleSyncHistorySession)
	mux.HandleFunc("GET /api/stats/sync", server.handleSyncStats)
	mux.HandleFunc("GET /api/stats/data-quality", server.handleDataQuality)
	mux.HandleFunc("GET /api/stats/status-breakdown", server.handleStatusBreakdown)
	mux.HandleFunc("GET /api/items", server.handleItems)
	mux.HandleFunc("POST /api/lists", server.handleAddList)
	mux.HandleFunc("PATCH /api/lists/", server.handleUpdateListUser)
	mux.HandleFunc("DELETE /api/lists/", server.handleDeleteList)

	// Browser push (FCM) registration and image-cache administration (phase 3).
	mux.HandleFunc("GET /api/notifications/push/status", server.handlePushStatus)
	mux.HandleFunc("POST /api/notifications/push/register", server.handlePushRegister)
	mux.HandleFunc("POST /api/notifications/push/unregister", server.handlePushUnregister)
	mux.HandleFunc("GET /api/images/cache/stats", server.handleImageCacheStats)
	mux.HandleFunc("POST /api/images/cache/cleanup", server.handleImageCacheCleanupPost)
	mux.HandleFunc("DELETE /api/images/cache/cleanup", server.handleImageCacheCleanupDelete)
	mux.HandleFunc("GET /api/images/cache/list", server.handleImageCacheList)

	// Settings read model (GET /api/settings/config).
	mux.HandleFunc("GET /api/settings/config", server.handleSettingsConfig)

	// Seerr users, sync, status and frontend config.
	mux.HandleFunc("GET /api/overseerr/users", server.handleSeerrUsers)
	mux.HandleFunc("POST /api/overseerr/users/sync", server.handleSeerrUsersSync)
	mux.HandleFunc("GET /api/overseerr/status", server.handleSeerrStatus)
	mux.HandleFunc("GET /api/overseerr/config", server.handleSeerrConfig)

	// Single media request and sync interval management.
	mux.HandleFunc("POST /api/media/request", server.handleMediaRequest)
	mux.HandleFunc("GET /api/sync-interval", server.handleGetSyncInterval)
	mux.HandleFunc("PUT /api/sync-interval", server.handleUpdateSyncInterval)
	mux.HandleFunc("POST /api/sync-interval/sync-from-env", server.handleSyncIntervalFromEnv)

	// Settings write and setup wizard.
	mux.HandleFunc("POST /api/settings/config", server.handleSettingsConfigUpdate)
	mux.HandleFunc("POST /api/setup/migrate-from-env", server.handleSetupMigrateFromEnv)
	mux.HandleFunc("POST /api/setup/test/overseerr", server.handleSetupTestOverseerr)
	mux.HandleFunc("POST /api/setup/test/trakt", server.handleSetupTestTrakt)
	mux.HandleFunc("POST /api/setup/step1/essential", server.handleSetupStep1)
	mux.HandleFunc("POST /api/setup/step2/configuration", server.handleSetupStep2)
	mux.HandleFunc("POST /api/setup/step3/content-sources", server.handleSetupStep3)
	mux.HandleFunc("POST /api/setup/complete", server.handleSetupComplete)

	// Sync control (temporary stubs until sync_control.go lands).
	mux.HandleFunc("POST /api/sync/trigger", server.handleSyncTrigger)
	mux.HandleFunc("POST /api/sync/single", server.handleSyncSingle)
	mux.HandleFunc("GET /api/sync/status", server.handleSyncStatus)
	mux.HandleFunc("GET /api/sync/status/live", server.handleSyncStatusLive)
	mux.HandleFunc("POST /api/sync/{job_id}/cancel", server.handleSyncCancel)

	// Phase 5 cutover blockers: image proxy, timezone metadata and the Gotify
	// test endpoint. These four routes stay Python-only no longer.
	mux.HandleFunc("GET /api/images/proxy", server.handleImageProxy)
	mux.HandleFunc("GET /api/timezone/supported", server.handleTimezoneSupported)
	mux.HandleFunc("GET /api/timezone/current", server.handleTimezoneCurrent)
	mux.HandleFunc("POST /api/notifications/test", server.handleNotificationTest)

	// Frontend-cutover reporting, log, push-test and collection routes.
	// Literal patterns (/api/collections/popular, /random, /synced) beat the
	// {franchise} wildcard by Go 1.22 ServeMux precedence, and the push/test
	// literal does not shadow the register/unregister literals.
	mux.HandleFunc("GET /api/activity/recent", server.handleRecentActivity)
	mux.HandleFunc("GET /api/items/enriched", server.handleItemsEnriched)
	mux.HandleFunc("GET /api/processed", server.handleProcessedItems)
	mux.HandleFunc("GET /api/successful", server.handleSuccessfulItems)
	mux.HandleFunc("GET /api/requested", server.handleRequestedItems)
	mux.HandleFunc("GET /api/failures", server.handleFailedItems)
	mux.HandleFunc("GET /api/logs/live", server.handleLogsLive)
	mux.HandleFunc("GET /api/logs/backend", server.handleLogsBackend)
	mux.HandleFunc("GET /api/logs/entries", server.handleLogsEntries)
	mux.HandleFunc("GET /api/sync-history/{session_id}/raw-logs", server.handleSyncHistoryRawLogs)
	mux.HandleFunc("GET /api/collections", server.handleCollections)
	mux.HandleFunc("GET /api/collections/popular", server.handleCollectionsPopular)
	mux.HandleFunc("GET /api/collections/random", server.handleCollectionsRandom)
	mux.HandleFunc("GET /api/collections/synced", server.handleCollectionsSynced)
	mux.HandleFunc("GET /api/collections/{franchise}", server.handleCollectionDetail)
	mux.HandleFunc("GET /api/collections/{franchise}/movies", server.handleCollectionMovies)
	mux.HandleFunc("GET /api/collections/{franchise}/poster", server.handleCollectionPoster)
	mux.HandleFunc("POST /api/collections/posters/batch", server.handleCollectionsPostersBatch)
	mux.HandleFunc("POST /api/notifications/push/test", server.handlePushTest)

	// Public runtime config, session state and the generated FCM service worker.
	mux.HandleFunc("GET /api/config/public", server.handlePublicConfig)
	mux.HandleFunc("GET /api/auth/session", server.handleAuthSession)
	mux.HandleFunc("GET /api/audit", server.handleAuditList)
	// OIDC login/callback and logout are public by design (the /auth/ prefix is
	// exempt from the gate). Logout expires the sealed OIDC session cookie.
	mux.HandleFunc("GET /auth/oidc/login", server.handleOIDCLogin)
	mux.HandleFunc("GET /auth/oidc/callback", server.handleOIDCCallback)
	mux.HandleFunc("POST /auth/logout", server.handleAuthLogout)
	mux.HandleFunc("GET /firebase-messaging-sw.js", server.handleServiceWorker)

	// No /api/ catch-all: unknown /api paths match the static "/" route, and
	// wrap answers their JSON 404 before the auth gate. The legacy Python proxy
	// is gone.
	mux.HandleFunc("/", server.handleStatic)

	return server.wrap(mux), nil
}

type server struct {
	store          Store
	token          string
	mcpToken       string
	allowedOrigins map[string]struct{}
	logger         *slog.Logger
	settings       *settings.Reader
	dataDir        string
	staticFS       fs.FS
	authMode       string
	trustedProxies []netip.Prefix
	allowedEmails  []string
	oidc           *auth.Authenticator
	tmdb           tmdbClient
	syncController SyncController
}

// defaultSettingsReader builds the reader over the store when Options does not
// supply one. The store is used through the narrow settings.Store interface, so
// a fake store in tests simply yields an empty DB cache (env + defaults).
func defaultSettingsReader(st Store) *settings.Reader {
	settingsStore, ok := st.(settings.Store)
	if !ok {
		return settings.NewReader(nil, nil, os.Getenv)
	}

	cipher := (*secret.Cipher)(nil)
	keyFile := os.Getenv("LISTS_SYNC_ENCRYPTION_KEY_FILE")
	if keyFile == "" {
		// Same relative layout as Python's /usr/src/app/data/.encryption_key.
		keyFile = filepath.Join(filepath.Dir(envOr("LISTS_SYNC_DB", "data/list_sync.db")), ".encryption_key")
	}
	if key, _, keyErr := secret.EnsureKey(keyFile); keyErr == nil {
		if parsed, cipherErr := secret.NewCipher(key); cipherErr == nil {
			cipher = parsed
		}
	}
	return settings.NewReader(settingsStore, cipher, os.Getenv)
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func (s *server) wrap(next http.Handler) http.Handler {
	mux, isMux := next.(*http.ServeMux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.setCORS(w, r)
		// The MCP endpoint is POST-only. Answer other methods with 405 and an
		// Allow header before CORS preflight or the static catch-all can claim
		// the path.
		if r.URL.Path == "/api/mcp" && r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeJSON(w, http.StatusMethodNotAllowed, rpcResponse{
				JSONRPC: "2.0",
				ID:      rpcNullID,
				Error:   &rpcError{Code: -32600, Message: "method not allowed; use POST"},
			})
			return
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		pattern := ""
		if isMux {
			_, pattern = mux.Handler(r)
		}
		// A path under /api that no real route claims is a 404, not an auth
		// failure. Asking the mux first keeps a known route's auth behaviour
		// intact while an unauthenticated typo does not look like a 401.
		if isMux && isAPIPath(r.URL.Path) && (pattern == "" || pattern == "/") {
			writeError(w, http.StatusNotFound, "not found")
			return
		}

		identity := s.resolveIdentity(r)
		// Strip browser-settable identity headers before any handler sees them;
		// the trusted identity lives in the context.
		stripIdentityHeaders(r)
		state := &auditState{}
		ctx := context.WithValue(r.Context(), authContextKey{}, identity)
		ctx = context.WithValue(ctx, auditContextKey{}, state)
		r = r.WithContext(ctx)

		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		if !s.authGate(recorder, r, identity) {
			if isMutatingRequest(r) && !state.audited {
				s.recordFallbackAudit(r, pattern, recorder.status)
			}
			return
		}

		start := time.Now()
		next.ServeHTTP(recorder, r)
		if isMutatingRequest(r) && !state.audited {
			s.recordFallbackAudit(r, pattern, recorder.status)
		}
		s.logger.Debug("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", recorder.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

// recordFallbackAudit writes the generic safety-net row for a mutating request
// whose handler did not record a rich audit event. It never records bodies or
// query strings (OIDC callbacks carry codes/state there).
func (s *server) recordFallbackAudit(r *http.Request, pattern string, status int) {
	event := auditEvent{
		Action:     fallbackAuditAction(r.Method, pattern),
		HTTPStatus: status,
		Summary:    r.Method + " " + r.URL.Path + " -> " + strconv.Itoa(status),
		Metadata: map[string]any{
			"method":      r.Method,
			"route":       pattern,
			"path":        r.URL.Path,
			"http_status": status,
			"fallback":    true,
		},
	}
	s.recordAudit(r, event)
}

// isAPIPath reports whether a request belongs to the /api surface.
func isAPIPath(path string) bool {
	return path == "/api" || strings.HasPrefix(path, "/api/")
}

func (s *server) setCORS(w http.ResponseWriter, r *http.Request) {
	origin := strings.TrimRight(r.Header.Get("Origin"), "/")
	if origin == "" {
		return
	}
	if _, ok := s.allowedOrigins[origin]; !ok {
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Access-Control-Allow-Credentials", "true")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	w.Header().Add("Vary", "Origin")
}

func (s *server) handleLiveness(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *server) handleRoot(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"service": "listsync-go",
		"status":  "ok",
	})
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	dbConnected := s.store.Ping(r.Context()) == nil

	latest, err := s.store.LatestSync(r.Context())
	if err != nil {
		s.logger.Error("load latest sync for health", "error", err)
	}

	status := "unknown"
	var lastSync any
	var nextSync any
	if latest != nil {
		if latest.InProgress {
			status = "in_progress"
		} else {
			status = "idle"
		}
		if latest.EndTime != nil {
			lastSync = *latest.EndTime
		} else if latest.StartTime != nil {
			lastSync = *latest.StartTime
		}

		// Python's get_sync_info suppresses next_sync while a sync is running
		// and otherwise computes last completion + sync interval.
		if !latest.InProgress && latest.EndTime != nil {
			interval, intervalErr := s.store.SyncInterval(r.Context())
			if intervalErr != nil {
				s.logger.Error("load sync interval for health", "error", intervalErr)
			} else if next := nextSyncTime(*latest.EndTime, interval); next != nil {
				nextSync = *next
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"database":    dbConnected,
		"process":     true,
		"sync_status": status,
		"last_sync":   lastSync,
		"next_sync":   nextSync,
	})
}

// nextSyncTime mirrors Python's get_sync_info: the next sync is the last
// completed sync time plus the configured interval, rendered as an ISO-8601
// string (Python emits datetime.isoformat()). Python leaves it null while a
// sync is running or when either the completion time or the interval is
// missing; the caller enforces the running/end-time half of that.
func nextSyncTime(lastSync string, intervalHours float64) *string {
	if intervalHours == 0 {
		return nil
	}
	parsed, aware, ok := parseSyncTimestamp(lastSync)
	if !ok {
		return nil
	}
	next := parsed.Add(time.Duration(intervalHours * float64(time.Hour)))
	formatted := formatISOTimestamp(next, aware)
	return &formatted
}

// parseSyncTimestamp accepts the timestamp forms Python's datetime.fromisoformat
// accepts for sync_history values: space or "T" separator, optional fractional
// seconds, and an optional "Z" or numeric UTC offset. The bool reports whether
// the input carried an explicit zone.
func parseSyncTimestamp(value string) (time.Time, bool, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false, false
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05Z07:00"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, true, true
		}
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, false, true
		}
	}
	return time.Time{}, false, false
}

// formatISOTimestamp renders a time the way Python's datetime.isoformat() does:
// "T" separator, fractional seconds only when present, and a numeric offset
// only when the source timestamp was zone-aware.
func formatISOTimestamp(value time.Time, aware bool) string {
	rendered := value.Format("2006-01-02T15:04:05")
	if nanos := value.Nanosecond(); nanos != 0 {
		rendered += "." + strings.TrimRight(fmt.Sprintf("%09d", nanos), "0")
	}
	if aware {
		_, offset := value.Zone()
		sign := "+"
		if offset < 0 {
			sign = "-"
			offset = -offset
		}
		rendered += fmt.Sprintf("%s%02d:%02d", sign, offset/3600, (offset%3600)/60)
	}
	return rendered
}

func (s *server) handleDatabaseTest(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(r.Context()); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"connected": false,
			"error":     err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"connected": true})
}

func (s *server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.store.SetupStatus(r.Context())
	if err != nil {
		s.internalError(w, r, "load setup status", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"is_complete":     status.IsComplete,
		"has_env":         status.HasEnv,
		"needs_migration": status.NeedsMigration,
		"settings_count":  status.SettingsCount,
	})
}

func (s *server) handleLists(w http.ResponseWriter, r *http.Request) {
	rows, err := s.store.Lists(r.Context())
	if err != nil {
		s.internalError(w, r, "load lists", err)
		return
	}

	lists := make([]map[string]any, 0, len(rows))
	for index, list := range rows {
		listURL := list.ListURL
		if listURL == "" {
			listURL = store.ConstructListURL(list.ListType, list.ListID)
		}
		lists = append(lists, map[string]any{
			"id":                index + 1,
			"list_type":         list.ListType,
			"list_id":           list.ListID,
			"list_url":          listURL,
			"display_name":      store.DisplayName(list),
			"item_count":        list.ItemCount,
			"last_synced":       list.LastSynced,
			"user_id":           list.UserID,
			"user_display_name": list.UserDisplayName,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"lists": lists})
}

func (s *server) handleListsDebug(w http.ResponseWriter, r *http.Request) {
	rows, err := s.store.Lists(r.Context())
	if err != nil {
		s.internalError(w, r, "load debug lists", err)
		return
	}

	lists := make([]map[string]any, 0, len(rows))
	raw := make([]map[string]any, 0, len(rows))
	for _, list := range rows {
		listURL := list.ListURL
		if listURL == "" {
			listURL = store.ConstructListURL(list.ListType, list.ListID)
		}
		lists = append(lists, map[string]any{
			"type":        list.ListType,
			"id":          list.ListID,
			"url":         listURL,
			"item_count":  list.ItemCount,
			"last_synced": list.LastSynced,
			"user_id":     list.UserID,
		})
		raw = append(raw, map[string]any{
			"list_type":   list.ListType,
			"list_id":     list.ListID,
			"list_url":    listURL,
			"item_count":  list.ItemCount,
			"last_synced": list.LastSynced,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"lists":             lists,
		"total_count":       len(lists),
		"raw_database_data": raw,
	})
}

func (s *server) handleListSubresource(w http.ResponseWriter, r *http.Request) {
	listType, listID, ok := parseListItemsPath(r)
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	limit := 20
	if rawLimit := r.URL.Query().Get("limit"); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > 100 {
			writeError(w, http.StatusBadRequest, "limit must be between 1 and 100")
			return
		}
		limit = parsed
	}

	items, err := s.store.ListItems(r.Context(), listType, listID)
	if err != nil {
		s.internalError(w, r, "load list items", err)
		return
	}

	total := len(items)
	if len(items) > limit {
		items = items[:limit]
	}
	if items == nil {
		items = []store.Item{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":    items,
		"total":    total,
		"limit":    limit,
		"has_more": total > limit,
	})
}

// parseListItemsPath reads the raw escaped path because full list URLs are
// encoded as one segment by the Nuxt client (`%2F`). Go's URL.Path decodes
// those slashes, so using it here would split a single list ID into many path
// segments.
func parseListItemsPath(r *http.Request) (string, string, bool) {
	escaped := r.URL.EscapedPath()
	const prefix = "/api/lists/"
	if !strings.HasPrefix(escaped, prefix) || !strings.HasSuffix(escaped, "/items") {
		return "", "", false
	}

	rest := strings.TrimSuffix(strings.TrimPrefix(escaped, prefix), "/items")
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 || slash == len(rest)-1 {
		return "", "", false
	}

	listType, err := url.PathUnescape(rest[:slash])
	if err != nil {
		return "", "", false
	}
	listID, err := url.PathUnescape(rest[slash+1:])
	if err != nil || listID == "" {
		return "", "", false
	}
	return listType, listID, true
}

func (s *server) internalError(w http.ResponseWriter, r *http.Request, operation string, err error) {
	s.logger.Error(operation, "path", r.URL.Path, "error", err)
	writeError(w, http.StatusInternalServerError, "internal server error")
}

func writeError(w http.ResponseWriter, status int, detail string) {
	writeJSON(w, status, map[string]any{"detail": detail})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil && !errors.Is(err, context.Canceled) {
		slog.Default().Warn("write JSON response", "error", err)
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}
