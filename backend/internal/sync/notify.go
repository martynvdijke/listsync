package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/fcm"
)

// Notifier receives a finished sync's results.
type Notifier interface {
	SyncComplete(ctx context.Context, single bool, results *Results)
}

// NoopNotifier discards notifications. Use it for dry runs and tests.
type NoopNotifier struct{}

// SyncComplete does nothing.
func (NoopNotifier) SyncComplete(context.Context, bool, *Results) {}

// GotifyNotifier posts a sync summary to a Gotify server.
type GotifyNotifier struct {
	URL   string
	Token string
	// Client is optional; a client with a 10s timeout is used when nil.
	Client *http.Client
}

// SyncComplete sends the summary. Every failure is logged and swallowed:
// notifications must never affect a sync's outcome.
func (g *GotifyNotifier) SyncComplete(ctx context.Context, single bool, results *Results) {
	if g == nil || strings.TrimSpace(g.URL) == "" || strings.TrimSpace(g.Token) == "" {
		return
	}

	title := "🎬 ListSync Sync Complete"
	if single {
		title = "📋 ListSync Single List Complete"
	}
	payload, err := json.Marshal(map[string]any{
		"title":    title,
		"message":  resultsMessage(results),
		"priority": 0,
	})
	if err != nil {
		slog.Default().Error("encode gotify payload", "error", err)
		return
	}

	target := strings.TrimRight(g.URL, "/") + "/message?token=" + url.QueryEscape(g.Token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		slog.Default().Error("build gotify request", "error", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")

	client := g.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	// Bound the call even when the caller injected a client without a timeout.
	requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req = req.WithContext(requestCtx)
	resp, err := client.Do(req)
	if err != nil {
		slog.Default().Error("send gotify notification", "error", err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		slog.Default().Error("gotify notification rejected", "status", resp.StatusCode)
	}
}

// NewGotifyFromSettings builds a notifier from the dashboard settings exposed
// by get. It returns nil when Gotify is disabled or incomplete, mirroring
// Python's get_gotify_config (which also falls back to GOTIFY_URL/GOTIFY_TOKEN
// in the environment; a caller that wants that fallback supplies it through
// get).
func NewGotifyFromSettings(get func(key string) string) *GotifyNotifier {
	if get == nil {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(get("gotify_enabled"))) {
	case "true", "1", "yes":
	default:
		return nil
	}
	gotifyURL := strings.TrimSpace(get("gotify_url"))
	token := strings.TrimSpace(get("gotify_token"))
	if gotifyURL == "" || token == "" {
		return nil
	}
	return &GotifyNotifier{URL: gotifyURL, Token: token}
}

// FCMTokenStore is the store surface the FCM notifier needs: list all
// registered browser tokens for a run, and delete tokens FCM reports stale.
type FCMTokenStore interface {
	ListFCMTokens(ctx context.Context) ([]string, error)
	UnregisterFCMToken(ctx context.Context, token, userEmail string) (int, error)
}

// FCMNotifier sends a browser web-push notification to every registered FCM
// token when a sync completes. Every failure is logged and swallowed.
type FCMNotifier struct {
	store  FCMTokenStore
	sender *fcm.Sender
	logger *slog.Logger
}

// NewFCMNotifier builds an FCM notifier around an existing sender.
func NewFCMNotifier(store FCMTokenStore, sender *fcm.Sender, logger *slog.Logger) *FCMNotifier {
	if logger == nil {
		logger = slog.Default()
	}
	return &FCMNotifier{store: store, sender: sender, logger: logger}
}

// NewFCMNotifierFromEnv returns nil unless FCM_ENABLED is true and a readable
// service-account file is configured (FCM_SERVICE_ACCOUNT_FILE, falling back
// to GOOGLE_APPLICATION_CREDENTIALS). The getter mirrors engineGetenv in tests;
// nil falls back to os.Getenv.
func NewFCMNotifierFromEnv(store FCMTokenStore, getenv func(string) string, logger *slog.Logger) *FCMNotifier {
	if store == nil || !fcm.ConfiguredFrom(getenv) {
		return nil
	}
	if logger == nil {
		logger = slog.Default()
	}
	sender := &fcm.Sender{
		ServiceAccountFile: fcm.ServiceAccountFileFrom(getenv),
		ProjectID:          fcm.ProjectIDFrom(getenv),
		WebLink:            fcm.WebLinkFrom(getenv),
		Logger:             logger,
	}
	return NewFCMNotifier(store, sender, logger)
}

// SyncComplete fetches the registered tokens for this run and sends the
// summary to each. It never returns an error and never panics on failures.
func (n *FCMNotifier) SyncComplete(ctx context.Context, single bool, results *Results) {
	if n == nil || n.store == nil || n.sender == nil {
		return
	}
	logger := n.logger
	if logger == nil {
		logger = slog.Default()
	}

	tokens, err := n.store.ListFCMTokens(ctx)
	if err != nil {
		logger.Error("list FCM tokens for notification", "error", err)
		return
	}
	if len(tokens) == 0 {
		return
	}

	title := fcm.TitleFull
	if single {
		title = fcm.TitleSingle
	}
	message := fcm.Message{
		Title: title,
		Body:  resultsMessage(results),
		Data: map[string]string{
			"type":   "sync_complete",
			"single": strconv.FormatBool(single),
		},
	}
	result, err := n.sender.Send(ctx, tokens, message)
	if err != nil {
		logger.Error("send FCM sync notification", "error", err)
		return
	}
	for _, token := range result.StaleTokens {
		if _, removeErr := n.store.UnregisterFCMToken(ctx, token, ""); removeErr != nil {
			logger.Error("remove stale FCM token", "error", removeErr)
		}
	}
	if result.Failed > 0 {
		logger.Warn("FCM sync notification failures", "sent", result.Sent, "failed", result.Failed)
	}
}

// MultiNotifier fans notifications out to every configured notifier, so Gotify
// and FCM can both be active at once.
type MultiNotifier struct {
	notifiers []Notifier
}

// NewMultiNotifier composes notifiers, dropping nil entries.
func NewMultiNotifier(notifiers ...Notifier) *MultiNotifier {
	kept := make([]Notifier, 0, len(notifiers))
	for _, notifier := range notifiers {
		if notifier != nil {
			kept = append(kept, notifier)
		}
	}
	return &MultiNotifier{notifiers: kept}
}

// SyncComplete calls every child notifier in order.
func (m *MultiNotifier) SyncComplete(ctx context.Context, single bool, results *Results) {
	if m == nil {
		return
	}
	for _, notifier := range m.notifiers {
		if notifier != nil {
			notifier.SyncComplete(ctx, single, results)
		}
	}
}

// compile-time guard: FCM notifier satisfies Notifier.
var _ Notifier = (*FCMNotifier)(nil)

// resultsMessage renders the counters into the notification body.
func resultsMessage(results *Results) string {
	if results == nil {
		return "Sync finished"
	}
	return fmt.Sprintf(
		"Requested: %d\nAlready Requested: %d\nAlready Available: %d\nSkipped: %d\nNot Found: %d\nErrors: %d\nTotal: %d",
		results.Requested, results.AlreadyRequested, results.AlreadyAvailable,
		results.Skipped, results.NotFound, results.Errors, results.Total(),
	)
}
