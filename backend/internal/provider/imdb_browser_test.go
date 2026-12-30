package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	stdsync "sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeCDP is a minimal Chrome DevTools Protocol proxy: one WebSocket per
// browser, one flattened session, and canned Runtime.evaluate replies.
type fakeCDP struct {
	t    *testing.T
	html string
	// mode: "content" reports list markup immediately, "challenge" never does,
	// "error" drops the connection during the first evaluate.
	mode string

	mu             stdsync.Mutex
	active         int
	maxActive      int
	connections    int
	closeTargets   int
	lastUserAgent  string
	readinessCalls int
}

func (f *fakeCDP) snapshot() (active, maxActive, connections, closeTargets int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active, f.maxActive, f.connections, f.closeTargets
}

func (f *fakeCDP) handler(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	f.mu.Lock()
	f.active++
	f.connections++
	if f.active > f.maxActive {
		f.maxActive = f.active
	}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}()

	for {
		kind, data, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		if kind != websocket.MessageText {
			continue
		}
		var message struct {
			ID      int            `json:"id"`
			Method  string         `json:"method"`
			Params  map[string]any `json:"params"`
			Session string         `json:"sessionId"`
		}
		if err := json.Unmarshal(data, &message); err != nil {
			continue
		}
		reply := func(result any) {
			payload, _ := json.Marshal(map[string]any{"id": message.ID, "result": result})
			_ = conn.Write(r.Context(), websocket.MessageText, payload)
		}
		switch message.Method {
		case "Target.createTarget":
			reply(map[string]any{"targetId": "target-1"})
		case "Target.attachToTarget":
			reply(map[string]any{"sessionId": "session-1"})
		case "Target.closeTarget":
			f.mu.Lock()
			f.closeTargets++
			f.mu.Unlock()
			reply(map[string]any{})
		case "Network.setUserAgentOverride":
			if ua, ok := message.Params["userAgent"].(string); ok {
				f.mu.Lock()
				f.lastUserAgent = ua
				f.mu.Unlock()
			}
			reply(map[string]any{})
		case "Runtime.evaluate":
			time.Sleep(50 * time.Millisecond)
			if f.mode == "error" {
				_ = conn.Close(websocket.StatusInternalError, "evaluate exploded")
				return
			}
			expression, _ := message.Params["expression"].(string)
			value := f.html
			if expression != "document.documentElement ? document.documentElement.outerHTML : ''" {
				readiness := browserReadiness{Ready: "complete", Title: "fixture", NextData: true}
				if f.mode == "content" || f.mode == "streaming" {
					readiness.Items = 3
					readiness.TT = 3
				}
				if f.mode == "streaming" {
					f.mu.Lock()
					f.readinessCalls++
					polls := f.readinessCalls
					f.mu.Unlock()
					if polls <= 2 {
						// A streaming page can already carry list markup and
						// some title ids before its embedded JSON is complete.
						readiness.Ready = "loading"
					}
				}
				encoded, _ := json.Marshal(readiness)
				value = string(encoded)
			} else if f.mode == "streaming" {
				f.mu.Lock()
				polls := f.readinessCalls
				f.mu.Unlock()
				if polls <= 2 {
					// Truncated mid-stream __NEXT_DATA__: no titles parse.
					value = `<html><head><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"list":{"items":{"edges":[`
				}
			}
			reply(map[string]any{"result": map[string]any{"type": "string", "value": value}})
		default:
			reply(map[string]any{})
		}
	}
}

func newFakeCDP(t *testing.T, mode, html string) (*fakeCDP, *httptest.Server) {
	t.Helper()
	fake := &fakeCDP{t: t, mode: mode, html: html}
	server := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(server.Close)
	return fake, server
}

func wsURL(t *testing.T, serverURL string) string {
	t.Helper()
	return "ws" + strings.TrimPrefix(serverURL, "http")
}

func blockedDirectServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Amzn-Waf-Action", "challenge")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("<html>awswaf challenge</html>"))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestIMDbBrowserDirectSuccessSkipsBrowser(t *testing.T) {
	resetCooldown(t)
	fake, browser := newFakeCDP(t, "content", contentPage)
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(contentPage))
	}))
	defer direct.Close()

	items, err := NewIMDb(Options{
		HTTPClient: direct.Client(),
		BrowserWS:  wsURL(t, browser.URL),
	}).Fetch(context.Background(), direct.URL+"/chart/top")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
	if _, _, connections, _ := fake.snapshot(); connections != 0 {
		t.Fatalf("browser connections = %d, want 0", connections)
	}
}

func TestIMDbBrowserFallbackReturnsItems(t *testing.T) {
	resetCooldown(t)
	direct := blockedDirectServer(t)
	fake, browser := newFakeCDP(t, "content", contentPage)

	items, err := NewIMDb(Options{
		HTTPClient: direct.Client(),
		BrowserWS:  wsURL(t, browser.URL),
	}).Fetch(context.Background(), direct.URL+"/chart/top")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 2 || items[0].Title == "" || items[0].IMDBID == nil {
		t.Fatalf("items = %#v, want two parsed titles", items)
	}
	_, maxActive, connections, closeTargets := fake.snapshot()
	if connections != 1 || maxActive != 1 {
		t.Fatalf("connections/maxActive = %d/%d, want 1/1", connections, maxActive)
	}
	if closeTargets != 1 {
		t.Fatalf("Target.closeTarget calls = %d, want 1", closeTargets)
	}
	if fake.lastUserAgent != imdbUserAgent {
		t.Fatalf("browser user agent = %q, want %q", fake.lastUserAgent, imdbUserAgent)
	}
}

func TestIMDbBrowserWaitsForStreamingPageToFinish(t *testing.T) {
	resetCooldown(t)
	direct := blockedDirectServer(t)
	fake, browser := newFakeCDP(t, "streaming", contentPage)

	items, err := NewIMDb(Options{
		HTTPClient: direct.Client(),
		BrowserWS:  wsURL(t, browser.URL),
	}).Fetch(context.Background(), direct.URL+"/list/ls123")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
	fake.mu.Lock()
	polls := fake.readinessCalls
	fake.mu.Unlock()
	if polls < 3 {
		t.Fatalf("readiness polls = %d, want at least 3", polls)
	}
}

func TestIMDbBrowserChallengeNeverClears(t *testing.T) {
	resetCooldown(t)
	direct := blockedDirectServer(t)
	fake, browser := newFakeCDP(t, "challenge", contentPage)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	_, err := NewIMDb(Options{
		HTTPClient: direct.Client(),
		BrowserWS:  wsURL(t, browser.URL),
	}).Fetch(ctx, direct.URL+"/chart/top")
	if !errors.Is(err, ErrImdbBlocked) {
		t.Fatalf("error = %v, want ErrImdbBlocked", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("challenge wait did not respect the context (%s)", time.Since(start))
	}
	if _, _, _, closeTargets := fake.snapshot(); closeTargets != 1 {
		t.Fatalf("Target.closeTarget calls = %d, want 1", closeTargets)
	}
}

func TestIMDbBrowserConnectErrorKeepsHTTPContext(t *testing.T) {
	resetCooldown(t)
	direct := blockedDirectServer(t)

	_, err := NewIMDb(Options{
		HTTPClient: direct.Client(),
		BrowserWS:  "ws://127.0.0.1:1",
	}).Fetch(context.Background(), direct.URL+"/chart/top")
	if !errors.Is(err, ErrImdbBlocked) {
		t.Fatalf("error = %v, want ErrImdbBlocked", err)
	}
	if !strings.Contains(err.Error(), "HTTP 202") {
		t.Fatalf("error lost the direct HTTP context: %v", err)
	}
}

func TestIMDbBrowserDisabledUnchanged(t *testing.T) {
	resetCooldown(t)
	t.Setenv("IMDB_BROWSER_WS", "")
	direct := blockedDirectServer(t)

	_, err := NewIMDb(Options{HTTPClient: direct.Client()}).
		Fetch(context.Background(), direct.URL+"/chart/top")
	if !errors.Is(err, ErrImdbBlocked) {
		t.Fatalf("error = %v, want ErrImdbBlocked", err)
	}
}

func TestIMDbBrowserEnvEndpoint(t *testing.T) {
	resetCooldown(t)
	direct := blockedDirectServer(t)
	_, browser := newFakeCDP(t, "content", contentPage)
	t.Setenv("IMDB_BROWSER_WS", wsURL(t, browser.URL))

	items, err := NewIMDb(Options{HTTPClient: direct.Client()}).
		Fetch(context.Background(), direct.URL+"/chart/top")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
}

func TestIMDbBrowserExplicitEndpointOverridesEnv(t *testing.T) {
	resetCooldown(t)
	direct := blockedDirectServer(t)
	_, browser := newFakeCDP(t, "content", contentPage)
	t.Setenv("IMDB_BROWSER_WS", "ws://127.0.0.1:1")

	items, err := NewIMDb(Options{
		HTTPClient: direct.Client(),
		BrowserWS:  wsURL(t, browser.URL),
	}).Fetch(context.Background(), direct.URL+"/chart/top")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
}

func TestIMDbBrowserSerialisesFetches(t *testing.T) {
	resetCooldown(t)
	direct := blockedDirectServer(t)
	fake, browser := newFakeCDP(t, "content", contentPage)
	provider := NewIMDb(Options{
		HTTPClient: direct.Client(),
		BrowserWS:  wsURL(t, browser.URL),
	})

	var wg stdsync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if _, err := provider.Fetch(ctx, direct.URL+"/chart/top"); err != nil {
				t.Errorf("Fetch: %v", err)
			}
		}()
	}
	wg.Wait()

	_, maxActive, connections, _ := fake.snapshot()
	if connections != 2 {
		t.Fatalf("connections = %d, want 2 serialised sessions", connections)
	}
	if maxActive != 1 {
		t.Fatalf("maxActive = %d, want 1 (browser fetches must not overlap)", maxActive)
	}
}

func TestIMDbBrowserErrorClosesConnection(t *testing.T) {
	resetCooldown(t)
	direct := blockedDirectServer(t)
	fake, browser := newFakeCDP(t, "error", contentPage)

	_, err := NewIMDb(Options{
		HTTPClient: direct.Client(),
		BrowserWS:  wsURL(t, browser.URL),
	}).Fetch(context.Background(), direct.URL+"/chart/top")
	if !errors.Is(err, ErrImdbBlocked) {
		t.Fatalf("error = %v, want ErrImdbBlocked", err)
	}
	active, _, connections, _ := fake.snapshot()
	if connections != 1 {
		t.Fatalf("connections = %d, want 1", connections)
	}
	deadline := time.Now().Add(2 * time.Second)
	for active != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		active, _, _, _ = fake.snapshot()
	}
	if active != 0 {
		t.Fatalf("browser connection still active after error")
	}
}
