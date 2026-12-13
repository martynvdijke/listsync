package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/sync"
)

// Trakt API v2 endpoint and the version header Python sends.
const (
	traktBaseURL    = "https://api.trakt.tv"
	traktAPIVersion = "2"
)

var (
	traktWatchlistPattern = regexp.MustCompile(`trakt\.tv/users/([^/]+)/watchlist`)
	traktUserListPattern  = regexp.MustCompile(`trakt\.tv/users/([^/]+)/lists/([^/?]+)`)
	traktNumericPattern   = regexp.MustCompile(`trakt\.tv/lists/(\d+)`)
)

// traktBase holds the dependencies shared by the two Trakt providers.
type traktBase struct {
	http     *http.Client
	baseURL  string
	settings func(string) string
}

// newTraktBase wires the shared dependencies.
func newTraktBase(opts Options, timeout time.Duration) traktBase {
	return traktBase{
		http:     opts.client(timeout),
		baseURL:  traktBaseURL,
		settings: opts.Settings,
	}
}

// setting reads a key, tolerating a nil getter.
func (t *traktBase) setting(key string) string {
	if t.settings == nil {
		return ""
	}
	return t.settings(key)
}

// headers builds the Trakt request headers. Python raises ValueError when no
// client ID is configured, which becomes ErrInvalidListID here.
func (t *traktBase) headers() (http.Header, error) {
	clientID := t.setting("trakt_client_id")
	if clientID == "" {
		return nil, fmt.Errorf(
			"TRAKT_CLIENT_ID is not configured. Please set it in the web interface Settings page or in your .env file. Get your Client ID from: https://trakt.tv/oauth/applications: %w",
			ErrInvalidListID)
	}
	header := make(http.Header)
	header.Set("Content-Type", "application/json")
	header.Set("trakt-api-version", traktAPIVersion)
	header.Set("trakt-api-key", clientID)
	return header, nil
}

// get performs one GET with the Trakt headers and returns the body and status.
// A non-2xx status is not an error here; callers map it like Python's
// raise_for_status branches.
func (t *traktBase) get(ctx context.Context, rawURL string, params url.Values) ([]byte, int, error) {
	header, err := t.headers()
	if err != nil {
		return nil, 0, err
	}
	if len(params) > 0 {
		rawURL += "?" + params.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	for key, values := range header {
		for _, value := range values {
			req.Header.Set(key, value)
		}
	}

	resp, err := t.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	body, err := responseBody(resp)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

// Trakt serves regular Trakt lists and watchlists.
//
// Deliberate divergences from list_sync/providers/trakt.py:
//   - Python raises ValueError / requests.HTTPError; here the same outcomes are
//     an errors.Is match on ErrInvalidListID, ErrNotFound, ErrAuth or
//     ErrUnexpectedStatus (via *HTTPError), with Python-shaped messages.
//   - Cancellation returns ctx.Err() instead of SyncCancelledException.
//   - Python's per-item error logging (status names, masked headers, response
//     body) is reduced to a warning line; the returned outcome is unchanged.
//   - isdigit() and the \d URL group are ASCII-only, matching RE2; Python
//     accepts Unicode digits there.
//   - A non-array response reports "got non-list JSON" because Go cannot name
//     the decoded Python type.
//   - IDs become *string on sync.Item, as everywhere in this package.
type Trakt struct {
	traktBase
}

// NewTrakt builds the trakt provider.
func NewTrakt(opts Options) *Trakt {
	return &Trakt{traktBase: newTraktBase(opts, traktTimeout)}
}

// traktIDs is the shared ID block on Trakt media objects.
type traktIDs struct {
	TMDB *int    `json:"tmdb"`
	IMDB *string `json:"imdb"`
}

// traktMedia is a movie or show object.
type traktMedia struct {
	Title string   `json:"title"`
	Year  *int     `json:"year"`
	IDs   traktIDs `json:"ids"`
}

// traktListItem is one entry of a list response. Only one of movie/show/season
// is populated, keyed by Type.
type traktListItem struct {
	Type   string      `json:"type"`
	Movie  *traktMedia `json:"movie"`
	Show   *traktMedia `json:"show"`
	Season *struct {
		Number *int `json:"number"`
	} `json:"season"`
}

// parseTraktListURL maps a list identifier to an API path, reproducing the
// Python regex order and its ValueError cases.
func parseTraktListURL(listID string) (string, error) {
	if strings.HasPrefix(listID, "http://") || strings.HasPrefix(listID, "https://") {
		// Drop the query string and trailing slashes, as Python does.
		rawURL := strings.TrimRight(strings.SplitN(listID, "?", 2)[0], "/")

		// Pattern 1: /users/{username}/watchlist
		if match := traktWatchlistPattern.FindStringSubmatch(rawURL); match != nil {
			return "/users/" + match[1] + "/watchlist", nil
		}
		// Pattern 2: /users/{username}/lists/{list-slug}
		if match := traktUserListPattern.FindStringSubmatch(rawURL); match != nil {
			return "/users/" + match[1] + "/lists/" + match[2] + "/items", nil
		}
		// Pattern 3: /lists/{numeric-id}
		if match := traktNumericPattern.FindStringSubmatch(rawURL); match != nil {
			return "/lists/" + match[1] + "/items", nil
		}
		return "", invalidListID("Invalid Trakt URL format: %s", listID)
	}

	if isAllDigits(listID) {
		return "/lists/" + listID + "/items", nil
	}

	return "", invalidListID(
		"Invalid Trakt list ID format: %s. Expected a numeric ID, list URL, or full Trakt URL.", listID)
}

// isAllDigits is Python's str.isdigit() for ASCII input.
func isAllDigits(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

// invalidListID keeps the Python message while wrapping the sentinel.
func invalidListID(format string, args ...any) error {
	return fmt.Errorf("%s: %w", fmt.Sprintf(format, args...), ErrInvalidListID)
}

// extractListItem normalises one list entry. It returns ok=false where Python
// logs a warning and returns None.
func extractListItem(raw json.RawMessage) (sync.Item, bool) {
	var entry traktListItem
	if err := json.Unmarshal(raw, &entry); err != nil {
		log.Printf("provider/trakt: failed to parse list item: %v", err)
		return sync.Item{}, false
	}

	switch entry.Type {
	case "season":
		if entry.Show == nil || entry.Season == nil || entry.Season.Number == nil {
			log.Printf("provider/trakt: season item missing show or season number: %s", raw)
			return sync.Item{}, false
		}
		if entry.Show.Title == "" {
			log.Printf("provider/trakt: season item has no show title: %s", raw)
			return sync.Item{}, false
		}
		return sync.Item{
			Title:        entry.Show.Title,
			MediaType:    "tv",
			Year:         entry.Show.Year,
			IMDBID:       stringPtr(deref(entry.Show.IDs.IMDB)),
			TMDBID:       optionalID(entry.Show.IDs.TMDB),
			SeasonNumber: entry.Season.Number,
		}, true

	case "movie":
		if entry.Movie == nil || entry.Movie.Title == "" {
			log.Printf("provider/trakt: movie item has no media or title: %s", raw)
			return sync.Item{}, false
		}
		return sync.Item{
			Title:     entry.Movie.Title,
			MediaType: "movie",
			Year:      entry.Movie.Year,
			IMDBID:    stringPtr(deref(entry.Movie.IDs.IMDB)),
			TMDBID:    optionalID(entry.Movie.IDs.TMDB),
		}, true

	case "show":
		if entry.Show == nil || entry.Show.Title == "" {
			log.Printf("provider/trakt: show item has no media or title: %s", raw)
			return sync.Item{}, false
		}
		return sync.Item{
			Title:     entry.Show.Title,
			MediaType: "tv",
			Year:      entry.Show.Year,
			IMDBID:    stringPtr(deref(entry.Show.IDs.IMDB)),
			TMDBID:    optionalID(entry.Show.IDs.TMDB),
		}, true

	default:
		log.Printf("provider/trakt: unknown item type: %q", entry.Type)
		return sync.Item{}, false
	}
}

// deref returns the pointed-to string, or "".
func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// traktStatusError maps a non-2xx status to Python's error branches. Only trakt
// (not trakt_special) treats 404 as "list not found"; both treat 401 as auth.
func traktStatusError(listID, rawURL string, status int) error {
	switch status {
	case http.StatusNotFound:
		return newHTTPError("trakt", status, ErrNotFound,
			"Trakt list not found: %s. Please check the list URL or ID.", listID)
	case http.StatusUnauthorized:
		return newHTTPError("trakt", status, ErrAuth,
			"Trakt API authentication failed. Please check your TRAKT_CLIENT_ID.")
	default:
		return newHTTPError("trakt", status, ErrUnexpectedStatus,
			"Trakt API error: %d for %s", status, rawURL)
	}
}

// Fetch reads a Trakt list in one request. Python ignores X-Pagination, so only
// the API's first page is returned; that truncation is preserved deliberately.
func (t *Trakt) Fetch(ctx context.Context, listID string) ([]sync.Item, error) {
	endpoint, err := parseTraktListURL(listID)
	if err != nil {
		return nil, err
	}
	rawURL := t.baseURL + endpoint

	body, status, err := t.get(ctx, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("Error fetching Trakt list %s: %w", listID, err)
	}
	if status < 200 || status > 299 {
		return nil, traktStatusError(listID, rawURL, status)
	}

	var items []json.RawMessage
	if err := json.Unmarshal(body, &items); err != nil {
		// Python: isinstance(items, list) else ValueError with the actual type.
		return nil, invalidListID("Unexpected API response format: expected list, got non-list JSON")
	}

	out := make([]sync.Item, 0, len(items))
	for index, raw := range items {
		// Python checks cancellation every 20 items and before the loop.
		if index%20 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if item, ok := extractListItem(raw); ok {
			out = append(out, item)
		}
	}
	return out, nil
}
