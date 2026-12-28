package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/fcm"

	_ "modernc.org/sqlite"
)

// POST /api/notifications/push/test.
//
// Mirrors list_sync/web/routers/push.py:test_push_notification and
// list_sync/notifications/fcm.py:send_push, but sends through the FCM HTTP v1
// REST API with the standard library only (no firebase-admin dependency).
//
// Everything external is a package-level variable so tests can point the flow
// at local httptest servers without contacting Google.

var (
	pushTokenEndpoint  = fcm.DefaultTokenEndpoint
	pushFCMSendURL     = fcm.DefaultSendURL
	pushHTTPClient     = &http.Client{Timeout: 15 * time.Second}
	pushNow            = time.Now
	pushDatabasePath   = defaultPushDatabasePath
	pushListTokens     = listFCMTokensFromDB
	pushMessagingScope = fcm.MessagingScope
)

const (
	pushTestTitle = "🧪 ListSync Push Test"
	pushTestBody  = "If you can see this, browser push notifications are working."
	pushIcon      = "/list-sync-logo.webp"
)

// defaultPushDatabasePath mirrors the config precedence for the SQLite DB.
func defaultPushDatabasePath() string {
	if path := strings.TrimSpace(os.Getenv("LISTS_SYNC_DB")); path != "" {
		return path
	}
	return filepath.Join("data", "list_sync.db")
}

// listFCMTokensFromDB is database.list_fcm_tokens: newest first, scoped to one
// user when an email is supplied. The API package reads the shared SQLite file
// directly because the store exposes only registration counts.
func listFCMTokensFromDB(ctx context.Context, dbPath, email string) ([]string, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("database path is empty")
	}
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro")
	if err != nil {
		return nil, fmt.Errorf("open push token database: %w", err)
	}
	defer db.Close()

	query := "SELECT token FROM fcm_tokens ORDER BY last_seen DESC"
	args := make([]any, 0, 1)
	if email != "" {
		query = "SELECT token FROM fcm_tokens WHERE user_email = ? ORDER BY last_seen DESC"
		args = append(args, email)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query push tokens: %w", err)
	}
	defer rows.Close()

	tokens := make([]string, 0)
	for rows.Next() {
		var token string
		if err := rows.Scan(&token); err != nil {
			return nil, fmt.Errorf("scan push token: %w", err)
		}
		tokens = append(tokens, token)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate push tokens: %w", err)
	}
	return tokens, nil
}

// sendFCMPush authenticates and sends one message per token, returning counts
// that match fcm.send_push. An authentication or service-account failure is an
// error so the handler can answer 502.
func (s *server) sendFCMPush(ctx context.Context, email string, tokens []string) (fcm.SendResult, error) {
	sender := &fcm.Sender{
		ServiceAccountFile: pushServiceAccountFile(),
		TokenEndpoint:      pushTokenEndpoint,
		SendURL:            pushFCMSendURL,
		ProjectID:          environment("FCM_PROJECT_ID", fcm.DefaultProjectID),
		WebLink:            fcm.WebLink(),
		HTTPClient:         pushHTTPClient,
		Now:                pushNow,
		Logger:             s.logger,
	}
	result, err := sender.Send(ctx, tokens, fcm.Message{
		Title: pushTestTitle,
		Body:  pushTestBody,
		Data:  map[string]string{"type": "test"},
	})
	if err != nil {
		return result, err
	}
	// Unregistered / invalid tokens are dropped, as firebase_admin does.
	for _, token := range result.StaleTokens {
		if _, removeErr := s.store.UnregisterFCMToken(ctx, token, ""); removeErr != nil {
			s.logger.Error("remove stale FCM token", "error", removeErr)
		}
	}
	return result, nil
}

// handlePushTest serves POST /api/notifications/push/test.
func (s *server) handlePushTest(w http.ResponseWriter, r *http.Request) {
	recordTest := func(outcome string, status int, result string, sent, failed, targets int) {
		s.recordAudit(r, auditEvent{
			Action:     "push.test",
			EntityType: "push_device",
			EntityID:   pushCaller(r).Email,
			Summary:    fmt.Sprintf("%s sent a push test notification (%s)", s.actorLabel(r), result),
			Metadata: map[string]any{
				"result":  result,
				"sent":    sent,
				"failed":  failed,
				"targets": targets,
			},
			HTTPStatus: status,
			Outcome:    outcome,
		})
	}
	if !pushConfigured() {
		detail := "Push notifications are not configured"
		if configErr := pushConfigurationError(); configErr != nil && *configErr != "" {
			detail = *configErr
		}
		recordTest("failure", http.StatusBadRequest, "not_configured", 0, 0, 0)
		writeError(w, http.StatusBadRequest, detail)
		return
	}

	// Scope the test to the caller resolved by the auth gate. listFCMTokensFromDB
	// already treats an empty email as "every registered token", which is the
	// only sensible target when the identity is unknown (auth mode off, or a
	// forward request from an untrusted peer).
	email := pushCaller(r).Email
	tokens, err := pushListTokens(r.Context(), pushDatabasePath(), email)
	if err != nil {
		s.logger.Error("list push tokens", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if len(tokens) == 0 {
		recordTest("failure", http.StatusBadRequest, "no_targets", 0, 0, 0)
		writeError(w, http.StatusBadRequest, "No browser is registered for push notifications yet")
		return
	}

	result, err := s.sendFCMPush(r.Context(), email, tokens)
	if err != nil {
		s.logger.Error("send FCM test notification", "path", r.URL.Path, "error", err)
		recordTest("failure", http.StatusBadGateway, "firebase_error", result.Sent, result.Failed, len(tokens))
		writeError(w, http.StatusBadGateway, "Firebase rejected the test notification")
		return
	}
	if result.Failed > 0 && result.Sent == 0 {
		recordTest("failure", http.StatusBadGateway, "firebase_rejected", result.Sent, result.Failed, len(tokens))
		writeError(w, http.StatusBadGateway, "Firebase rejected the test notification")
		return
	}

	recordTest("success", http.StatusOK, "sent", result.Sent, result.Failed, len(tokens))
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"sent":    result.Sent,
		"failed":  result.Failed,
		"skipped": false,
	})
}
