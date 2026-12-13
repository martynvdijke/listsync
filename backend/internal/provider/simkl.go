package provider

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/sync"
)

// SIMKLAPIBase is SIMKL's API root.
const SIMKLAPIBase = "https://api.simkl.com"

// simklRetryAfterDefault mirrors Python's Retry-After fallback.
const simklRetryAfterDefault = 10 * time.Second

// simklStatuses are the statuses Python keeps.
var simklStatuses = map[string]struct{}{
	"watching":    {},
	"plantowatch": {},
	"completed":   {},
	"hold":        {},
	"dropped":     {},
}

// SIMKL serves SIMKL's authenticated watchlists.
//
// Deliberate divergences from list_sync/providers/simkl.py:
//   - Credentials come from the injected settings getter (keys
//     simkl_client_id / simkl_user_token) instead of module-level environment
//     reads, because this package never touches the environment.
//   - tvdb_id and status have no field on sync.Item and are dropped.
//   - An unparseable Retry-After falls back to the 10s default; Python's int()
//     would raise and return an empty slice.
//   - The rate-limit wait is context-aware; a cancelled context returns the
//     empty slice instead of sleeping uninterruptibly.
type SIMKL struct {
	http     *http.Client
	baseURL  string
	settings func(string) string
	// sleep waits out a 429; it is injectable so tests need not wait.
	sleep func(ctx context.Context, d time.Duration) error
}

// NewSIMKL builds the simkl provider.
func NewSIMKL(opts Options) *SIMKL {
	return &SIMKL{
		http:     opts.client(simklTimeout),
		baseURL:  SIMKLAPIBase,
		settings: opts.Settings,
		sleep:    contextSleep,
	}
}

// contextSleep waits for d or until ctx is done.
func contextSleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// setting reads a key, tolerating a nil getter.
func (s *SIMKL) setting(key string) string {
	if s.settings == nil {
		return ""
	}
	return s.settings(key)
}

// credentials returns the API key and user token.
//
// Python reads these from the module-level SIMKL_CLIENT_ID / SIMKL_USER_TOKEN
// environment variables only. Taking them from the injected settings getter
// (DB → environment → default) is a deliberate divergence: the Go backend is
// not allowed to read the environment inside this package, and the getter is
// how every other credential reaches a provider.
func (s *SIMKL) credentials() (string, string) {
	return s.setting("simkl_client_id"), s.setting("simkl_user_token")
}

// simklIDs is the ID block on a SIMKL item.
type simklIDs struct {
	TMDB *int    `json:"tmdb"`
	IMDB *string `json:"imdb"`
	TVDB *int    `json:"tvdb"`
}

type simklItem struct {
	Title  string   `json:"title"`
	Year   *int     `json:"year"`
	IDs    simklIDs `json:"ids"`
	Status string   `json:"status"`
}

// Fetch is the disabled list provider. Python registers simkl but its
// fetch_simkl_list only logs and returns [], because the SIMKL API supports
// authenticated watchlists only; the same empty slice is returned here.
func (s *SIMKL) Fetch(ctx context.Context, listID string) ([]sync.Item, error) {
	log.Printf("provider/simkl: the simkl list provider is disabled; only authenticated watchlists are supported")
	return []sync.Item{}, nil
}

// FetchWatchlist fetches an authenticated watchlist ("movies", "shows" or
// "anime"). Every failure, including 401 and cancellation, degrades to an empty
// slice with a nil error, exactly like Python's swallowing except blocks.
func (s *SIMKL) FetchWatchlist(ctx context.Context, mediaType string) ([]sync.Item, error) {
	items := make([]sync.Item, 0)

	clientID, token := s.credentials()
	if clientID == "" || token == "" {
		log.Printf("provider/simkl: SIMKL_CLIENT_ID and SIMKL_USER_TOKEN required")
		return items, nil
	}

	// Python interpolates media_type into the path unencoded; keep that.
	rawURL := s.baseURL + "/sync/all-items/" + mediaType
	params := url.Values{}
	params.Set("extended", "full")

	body, status, header, err := s.get(ctx, rawURL, params, clientID, token)
	if err != nil {
		log.Printf("provider/simkl: fetching %s failed: %v", mediaType, err)
		return items, nil
	}

	if status == http.StatusTooManyRequests {
		retryAfter := simklRetryAfterDefault
		if value := header.Get("Retry-After"); value != "" {
			if seconds, parseErr := strconv.Atoi(strings.TrimSpace(value)); parseErr == nil {
				retryAfter = time.Duration(seconds) * time.Second
			} else {
				// Python's int() would raise and the outer handler would
				// return []; falling back to the documented default is a
				// deliberate, gentler divergence.
				log.Printf("provider/simkl: unparseable Retry-After %q; using %s", value, retryAfter)
			}
		}
		log.Printf("provider/simkl: rate limited; waiting %s before retrying once", retryAfter)
		if err := s.sleep(ctx, retryAfter); err != nil {
			log.Printf("provider/simkl: wait cancelled: %v", err)
			return items, nil
		}
		body, status, _, err = s.get(ctx, rawURL, params, clientID, token)
		if err != nil {
			log.Printf("provider/simkl: retrying %s failed: %v", mediaType, err)
			return items, nil
		}
	}

	if status < 200 || status > 299 {
		log.Printf("provider/simkl: fetching %s returned status %d", mediaType, status)
		return items, nil
	}

	var fetched []simklItem
	if err := json.Unmarshal(body, &fetched); err != nil {
		log.Printf("provider/simkl: decoding %s failed: %v", mediaType, err)
		return items, nil
	}

	// Python emits "show" (not "tv") for every non-movie type; sync.Item keeps
	// the value verbatim.
	itemType := "show"
	if mediaType == "movies" {
		itemType = "movie"
	}

	for _, entry := range fetched {
		if _, ok := simklStatuses[entry.Status]; !ok {
			continue
		}
		// tvdb_id and status have no field on sync.Item and are dropped.
		items = append(items, sync.Item{
			Title:     entry.Title,
			MediaType: itemType,
			Year:      entry.Year,
			IMDBID:    stringPtr(deref(entry.IDs.IMDB)),
			TMDBID:    optionalID(entry.IDs.TMDB),
		})
	}
	return items, nil
}

// get performs one SIMKL GET with its credentials.
func (s *SIMKL) get(
	ctx context.Context,
	rawURL string,
	params url.Values,
	clientID, token string,
) ([]byte, int, http.Header, error) {
	if len(params) > 0 {
		rawURL += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("simkl-api-key", clientID)
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := s.http.Do(req)
	if err != nil {
		return nil, 0, nil, err
	}
	body, err := responseBody(resp)
	if err != nil {
		return nil, resp.StatusCode, resp.Header, err
	}
	return body, resp.StatusCode, resp.Header, nil
}
