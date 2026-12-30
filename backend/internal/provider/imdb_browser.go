package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	stdsync "sync"
	"time"

	"github.com/coder/websocket"

	"github.com/martynvdijke/listsync/backend/internal/sync"
)

// Optional browser fallback for IMDb.
//
// IMDb answers plain HTTP clients with an AWS WAF challenge (HTTP 202,
// x-amzn-waf-action: challenge), which a browser can solve because it executes
// the challenge JavaScript. When IMDB_BROWSER_WS points at a Chrome DevTools
// Protocol proxy — e.g. dgtlmoon/sockpuppetbrowser, which spawns one Chrome per
// WebSocket connection and relays raw CDP — Fetch retries a blocked direct
// fetch there and feeds the rendered HTML back through the same embedded-JSON
// parser.
//
// The fallback is off unless a WebSocket endpoint is configured.

const (
	imdbBrowserTimeout       = 60 * time.Second
	imdbBrowserChallengeWait = 15 * time.Second
	imdbBrowserPollInterval  = 500 * time.Millisecond
)

// imdbBrowser drives at most one CDP session at a time. The proxy bills every
// WebSocket connection as a browser process, so the sync loop must not open
// several in parallel.
type imdbBrowser struct {
	endpoint string
	mu       stdsync.Mutex
}

func newIMDbBrowser(endpoint string) *imdbBrowser {
	return &imdbBrowser{endpoint: endpoint}
}

// cdpConn is a tiny request/response layer over a CDP WebSocket. Events are
// discarded: the fallback only needs command replies and evaluates readiness by
// polling the DOM.
type cdpConn struct {
	conn *websocket.Conn
	id   int
}

func (c *cdpConn) call(ctx context.Context, session, method string, params any) (json.RawMessage, error) {
	c.id++
	message := map[string]any{"id": c.id, "method": method}
	if params != nil {
		message["params"] = params
	}
	if session != "" {
		message["sessionId"] = session
	}
	payload, err := json.Marshal(message)
	if err != nil {
		return nil, fmt.Errorf("encode CDP %s: %w", method, err)
	}
	if err := c.conn.Write(ctx, websocket.MessageText, payload); err != nil {
		return nil, fmt.Errorf("write CDP %s: %w", method, err)
	}
	for {
		kind, raw, err := c.conn.Read(ctx)
		if err != nil {
			return nil, fmt.Errorf("read CDP %s reply: %w", method, err)
		}
		if kind != websocket.MessageText {
			continue
		}
		var envelope struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			continue // an event or unrelated frame
		}
		if envelope.ID != c.id {
			continue
		}
		if envelope.Error != nil {
			return nil, fmt.Errorf("CDP %s: %s (code %d)", method, envelope.Error.Message, envelope.Error.Code)
		}
		return envelope.Result, nil
	}
}

// browserReadiness is the cheap DOM probe used while the WAF challenge clears.
type browserReadiness struct {
	Items    int    `json:"items"`
	TT       int    `json:"tt"`
	Title    string `json:"title"`
	Ready    string `json:"ready"`
	NextData bool   `json:"nextData"`
}

const browserReadinessExpression = `(() => {
  const html = document.documentElement ? document.documentElement.outerHTML : '';
  return JSON.stringify({
    items: document.querySelectorAll('li.ipc-metadata-list-summary-item, .ipc-metadata-list-summary-item, .cli-parent').length,
    tt: (html.match(/tt\d{7,9}/g) || []).length,
    title: document.title,
    ready: document.readyState,
    nextData: html.includes('__NEXT_DATA__')
  });
})()`

// fetch loads pageURL in the browser and returns the rendered outerHTML after
// the challenge clears or the bounded wait expires. directErr is the blocked
// direct-HTTP error, included for context if the browser path also fails.
func (b *imdbBrowser) fetch(ctx context.Context, pageURL string, directErr error) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.endpoint == "" {
		return nil, fmt.Errorf("%w: no IMDb browser endpoint configured", ErrImdbBlocked)
	}

	ctx, cancel := context.WithTimeout(ctx, imdbBrowserTimeout)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, b.endpoint, nil)
	if err != nil {
		return nil, browserBlocked(pageURL, directErr, err)
	}
	// outerHTML for a chart page is several megabytes; the default 32 KiB read
	// limit would abort the session.
	conn.SetReadLimit(-1)
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	cdp := &cdpConn{conn: conn}
	var created struct {
		TargetID string `json:"targetId"`
	}
	createResult, err := cdp.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"})
	if err != nil {
		return nil, browserBlocked(pageURL, directErr, err)
	}
	if err := json.Unmarshal(createResult, &created); err != nil || created.TargetID == "" {
		return nil, browserBlocked(pageURL, directErr, fmt.Errorf("createTarget returned no target id: %v", err))
	}

	// The Chrome instance belongs to this WebSocket, so closing the connection
	// already tears it down; deleting the target is belt-and-braces and keeps
	// the browser from holding the page while the socket winds down.
	defer func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_, _ = cdp.call(closeCtx, "", "Target.closeTarget", map[string]any{"targetId": created.TargetID})
	}()

	var attached struct {
		SessionID string `json:"sessionId"`
	}
	result, err := cdp.call(ctx, "", "Target.attachToTarget", map[string]any{
		"targetId": created.TargetID,
		"flatten":  true,
	})
	if err != nil {
		return nil, browserBlocked(pageURL, directErr, err)
	}
	if err := json.Unmarshal(result, &attached); err != nil || attached.SessionID == "" {
		return nil, browserBlocked(pageURL, directErr, fmt.Errorf("attach returned no session id: %v", err))
	}
	session := attached.SessionID

	if _, err := cdp.call(ctx, session, "Page.enable", nil); err != nil {
		return nil, browserBlocked(pageURL, directErr, err)
	}
	if _, err := cdp.call(ctx, session, "Runtime.enable", nil); err != nil {
		return nil, browserBlocked(pageURL, directErr, err)
	}
	// Without this the dictionary "HeadlessChrome" token makes IMDb answer 403;
	// with a desktop UA the WAF challenge runs and clears.
	if _, err := cdp.call(ctx, session, "Network.setUserAgentOverride", map[string]any{
		"userAgent":      imdbUserAgent,
		"acceptLanguage": imdbAcceptLanguage,
		"platform":       "Linux x86_64",
	}); err != nil {
		return nil, browserBlocked(pageURL, directErr, err)
	}
	if _, err := cdp.call(ctx, session, "Page.navigate", map[string]any{"url": pageURL}); err != nil {
		return nil, browserBlocked(pageURL, directErr, err)
	}

	deadline := time.Now().Add(imdbBrowserChallengeWait)
	for {
		readiness, err := b.readiness(ctx, cdp, session)
		if err != nil {
			return nil, browserBlocked(pageURL, directErr, err)
		}
		// List markup and title ids can appear while the streamed HTML (and
		// its embedded __NEXT_DATA__ JSON) is still incomplete. Only capture
		// the page once parsing has finished, otherwise the JSON is truncated
		// and the parser recovers no titles.
		parsed := readiness.Ready == "interactive" || readiness.Ready == "complete"
		if parsed && readiness.Items > 0 && readiness.TT > 0 {
			break
		}
		if time.Now().After(deadline) {
			break // fall through: the parser decides empty vs blocked
		}
		select {
		case <-ctx.Done():
			return nil, browserBlocked(pageURL, directErr, ctx.Err())
		case <-time.After(imdbBrowserPollInterval):
		}
	}

	result, err = cdp.call(ctx, session, "Runtime.evaluate", map[string]any{
		"expression":    "document.documentElement ? document.documentElement.outerHTML : ''",
		"returnByValue": true,
	})
	if err != nil {
		return nil, browserBlocked(pageURL, directErr, err)
	}
	var evaluated struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(result, &evaluated); err != nil {
		return nil, browserBlocked(pageURL, directErr, err)
	}
	html := []byte(evaluated.Result.Value)
	if len(html) == 0 {
		return nil, browserBlocked(pageURL, directErr, errors.New("browser returned empty HTML"))
	}
	return html, nil
}

// readiness asks the page how much list markup it has.
func (b *imdbBrowser) readiness(ctx context.Context, cdp *cdpConn, session string) (browserReadiness, error) {
	result, err := cdp.call(ctx, session, "Runtime.evaluate", map[string]any{
		"expression":    browserReadinessExpression,
		"returnByValue": true,
	})
	if err != nil {
		return browserReadiness{}, err
	}
	var evaluated struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(result, &evaluated); err != nil {
		return browserReadiness{}, err
	}
	var readiness browserReadiness
	if err := json.Unmarshal([]byte(evaluated.Result.Value), &readiness); err != nil {
		return browserReadiness{}, err
	}
	return readiness, nil
}

// browserBlocked keeps the sentinel and the direct errors visible to callers and
// logs.
func browserBlocked(pageURL string, directErr, browserErr error) error {
	if directErr == nil {
		return fmt.Errorf("%w: IMDb browser fetch failed for %s: %v", ErrImdbBlocked, pageURL, browserErr)
	}
	return fmt.Errorf("%w: IMDb browser fetch failed for %s (direct fetch: %v): %v",
		ErrImdbBlocked, pageURL, directErr, browserErr)
}

// fetchViaBrowser renders pageURL in the browser and converts the page with the
// same classifier/parser as the direct route, so item shapes are identical.
func (i *IMDb) fetchViaBrowser(ctx context.Context, pageURL string, directErr error) ([]sync.Item, error) {
	html, err := i.browser.fetch(ctx, pageURL, directErr)
	if err != nil {
		return nil, err
	}
	// Rendered pages can mention IMDb's not-found phrase inside scripts, so
	// titles win: only classify as missing/empty when no title was parsed.
	entries := imdbTitlesFromHTML(html)
	if len(entries) > 0 {
		return imdbItems(entries), nil
	}
	switch imdbPageState(html) {
	case imdbStateNotFound:
		return nil, fmt.Errorf("%w: IMDb list not found: %s", ErrNotFound, pageURL)
	case imdbStateEmpty:
		return []sync.Item{}, nil
	}
	return nil, fmt.Errorf("%w: IMDb browser fetch recovered no titles from %s", ErrImdbBlocked, pageURL)
}

// browserEndpoint resolves the optional endpoint: explicit provider option
// first, then IMDB_BROWSER_WS.
func browserEndpoint(explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	return strings.TrimSpace(os.Getenv("IMDB_BROWSER_WS"))
}
