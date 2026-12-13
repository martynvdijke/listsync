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
	"strings"
	"time"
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
