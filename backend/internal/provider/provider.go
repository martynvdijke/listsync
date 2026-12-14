// Package provider ports ListSync's HTTP/JSON content providers from
// list_sync/providers to Go.
//
// Every provider returns []sync.Item, the type the sync pipeline consumes.
// Providers are constructed with their dependencies injected (HTTP client,
// settings getter, TMDB client, data directory); the package never reads the
// environment or opens the database itself. RegisterAll fills the registry that
// Get and Names expose.
//
// Error handling mirrors Python per provider rather than being normalised:
// trakt, trakt_special, anilist and stevenlu return errors, simkl swallows them
// into an empty slice, and collections returns an empty slice for anything it
// cannot resolve.
package provider

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	stdsync "sync"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/sync"
	"github.com/martynvdijke/listsync/backend/internal/tmdb"
)

// Request timeouts, matching the Python requests calls' timeout= arguments.
const (
	traktTimeout        = 30 * time.Second
	traktSpecialTimeout = 30 * time.Second
	stevenLuTimeout     = 10 * time.Second
	aniListTimeout      = 30 * time.Second
	simklTimeout        = 30 * time.Second
)

// Fetcher returns items for one configured list identifier.
type Fetcher func(ctx context.Context, listID string) ([]sync.Item, error)

// Metadata is the TMDB surface the providers enrich with. It is an interface
// rather than *tmdb.Client so a test can inject a fake without a real API; the
// concrete *tmdb.Client satisfies it exactly.
//
// (Deliberate API-shape divergence from the port spec's "*tmdb.Client": the
// exported constructors still accept a configured *tmdb.Client through
// Options, but tests need a fake because the client's base URL is unexported.)
type Metadata interface {
	Available() bool
	GetYear(ctx context.Context, tmdbID int, imdbID, mediaType string) (*int, error)
	SearchByTitle(ctx context.Context, title string, year *int, mediaType string) (*tmdb.Found, error)
}

// Options is the dependency set every provider constructor takes.
//
// HTTPClient is shared by every provider when set; each provider falls back to
// its own client with the Python timeout when it is nil. Settings resolves a
// setting key (DB → environment → default, as internal/settings does) and may
// be nil, in which case every setting reads as the empty string. TMDB may be
// nil, in which case no enrichment happens. DataDir is the directory holding
// the bundled popular-collections JSON catalogue.
type Options struct {
	HTTPClient *http.Client
	Settings   func(key string) string
	TMDB       Metadata
	DataDir    string
	// BrowserWS is an optional Chrome DevTools Protocol WebSocket endpoint used
	// as an IMDb fallback when the direct fetch is blocked by the WAF. Empty
	// falls back to the IMDB_BROWSER_WS environment variable; both empty keep
	// IMDb on the direct-HTTP-only path.
	BrowserWS string
}

// setting reads a key through the injected getter, tolerating nil.
func (o Options) setting(key string) string {
	if o.Settings == nil {
		return ""
	}
	return o.Settings(key)
}

// client returns the shared client or a fresh client with timeout.
func (o Options) client(timeout time.Duration) *http.Client {
	if o.HTTPClient != nil {
		return o.HTTPClient
	}
	return &http.Client{Timeout: timeout}
}

// registry is the package-level provider map, mirroring Python's PROVIDERS.
var (
	registryMu stdsync.RWMutex
	registry   = make(map[string]Fetcher)
)

// register stores one fetcher under a list type. Later registrations replace
// earlier ones, as the Python decorator does.
func register(listType string, fetcher Fetcher) {
	registryMu.Lock()
	registry[listType] = fetcher
	registryMu.Unlock()
}

// RegisterAll constructs every HTTP/JSON provider from opts and fills the
// registry. It is the Go equivalent of list_sync.providers._import_all_providers
// plus the decorators, and must be called before Get.
func RegisterAll(opts Options) {
	register("anilist", NewAniList(opts).Fetch)
	register("collections", NewCollections(opts).Fetch)
	register("imdb", NewIMDb(opts).Fetch)
	register("simkl", NewSIMKL(opts).Fetch)
	register("stevenlu", NewStevenLu(opts).Fetch)
	register("trakt", NewTrakt(opts).Fetch)
	register("trakt_special", NewTraktSpecial(opts).Fetch)
}

// Get returns the fetcher registered for listType.
func Get(listType string) (Fetcher, bool) {
	registryMu.RLock()
	fetcher, ok := registry[listType]
	registryMu.RUnlock()
	return fetcher, ok
}

// Names returns the registered list types, sorted so repeated calls are stable.
func Names() []string {
	registryMu.RLock()
	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, name)
	}
	registryMu.RUnlock()
	sort.Strings(names)
	return names
}

// responseBody reads and closes a response body.
func responseBody(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading response body: %w", err)
	}
	return body, nil
}

// stringPtr returns nil for the empty string, matching Python's None.
func stringPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// intPtr is a convenience for optional years and season numbers.
func intPtr(value int) *int {
	return &value
}

// yearFromDate extracts a 4-digit year from a YYYY-MM-DD date, best effort.
// Python: int(release_date.split("-")[0]) with ValueError → None.
func yearFromDate(date string) *int {
	if date == "" {
		return nil
	}
	end := 0
	for end < len(date) && date[end] != '-' {
		end++
	}
	year, err := parseInt(date[:end])
	if err != nil {
		return nil
	}
	return intPtr(year)
}
