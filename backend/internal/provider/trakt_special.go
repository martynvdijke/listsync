package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/martynvdijke/listsync/backend/internal/sync"
)

// traktSpecialItemsLimitDefault matches TRAKT_SPECIAL_ITEMS_LIMIT's default.
const traktSpecialItemsLimitDefault = 20

var (
	traktSpecialMoviePattern = regexp.MustCompile(
		`trakt\.tv/movies/(trending|streaming|anticipated|popular|favorited|watched|boxoffice)`)
	traktSpecialShowPattern = regexp.MustCompile(
		`trakt\.tv/shows/(trending|streaming|anticipated|popular|favorited|watched)`)
)

// TraktSpecial serves Trakt's curated lists (trending, popular, ...).
//
// Deliberate divergences from list_sync/providers/trakt.py's special-list path:
//   - The same sentinel-based error taxonomy as Trakt replaces ValueError and
//     requests.HTTPError.
//   - Cancellation returns ctx.Err() instead of SyncCancelledException.
//   - IDs become *string on sync.Item.
type TraktSpecial struct {
	traktBase
}

// NewTraktSpecial builds the trakt_special provider.
func NewTraktSpecial(opts Options) *TraktSpecial {
	return &TraktSpecial{traktBase: newTraktBase(opts, traktSpecialTimeout)}
}

// parseSpecialListURL maps a shortcut ("trending:movies") or a trakt.tv URL to
// an API path, reproducing Python's validation (including that the list type
// itself is not checked).
func parseSpecialListURL(spec string) (string, error) {
	if strings.Contains(spec, ":") &&
		!strings.HasPrefix(spec, "http://") && !strings.HasPrefix(spec, "https://") {
		parts := strings.Split(spec, ":")
		if len(parts) != 2 {
			return "", invalidListID("Invalid shortcut format: %s", spec)
		}
		listType := strings.ToLower(parts[0])
		switch strings.ToLower(parts[1]) {
		case "movies", "movie":
			return "/movies/" + listType, nil
		case "shows", "show", "tv":
			return "/shows/" + listType, nil
		default:
			return "", invalidListID("Invalid media type in shortcut: %s", parts[1])
		}
	}

	if strings.HasPrefix(spec, "http://") || strings.HasPrefix(spec, "https://") {
		rawURL := strings.TrimRight(spec, "/")
		if match := traktSpecialMoviePattern.FindStringSubmatch(rawURL); match != nil {
			return "/movies/" + match[1], nil
		}
		if match := traktSpecialShowPattern.FindStringSubmatch(rawURL); match != nil {
			return "/shows/" + match[1], nil
		}
		return "", invalidListID("Invalid Trakt special list URL: %s", spec)
	}

	return "", invalidListID("Invalid format: %s", spec)
}

// specialItemsLimit reads trakt_special_items_limit, defaulting on absence or a
// non-numeric value exactly as Python's int() fallback does.
func (t *traktBase) specialItemsLimit() int {
	value := t.setting("trakt_special_items_limit")
	if value == "" {
		return traktSpecialItemsLimitDefault
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return traktSpecialItemsLimitDefault
	}
	return parsed
}

// extractSpecialItem normalises one special-list entry. Trending responses wrap
// the media under "movie"/"show"; popular returns the media object directly.
func extractSpecialItem(raw json.RawMessage, endpoint string) (sync.Item, bool) {
	isMovie := strings.Contains(endpoint, "/movies/")
	mediaKey := "show"
	mediaType := "tv"
	if isMovie {
		mediaKey = "movie"
		mediaType = "movie"
	}

	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		log.Printf("provider/trakt_special: failed to parse item: %v", err)
		return sync.Item{}, false
	}

	var media *traktMedia
	if nested, ok := wrapper[mediaKey]; ok {
		if err := json.Unmarshal(nested, &media); err != nil {
			return sync.Item{}, false
		}
	} else if err := json.Unmarshal(raw, &media); err != nil {
		return sync.Item{}, false
	}

	if media == nil || media.Title == "" {
		log.Printf("provider/trakt_special: no title found in media: %s", raw)
		return sync.Item{}, false
	}

	return sync.Item{
		Title:     media.Title,
		MediaType: mediaType,
		Year:      media.Year,
		IMDBID:    stringPtr(deref(media.IDs.IMDB)),
		TMDBID:    optionalID(media.IDs.TMDB),
	}, true
}

// Fetch pages through a special list until the configured limit is reached, a
// page is empty, or a page comes back short. Cancellation is honoured per page.
func (t *TraktSpecial) Fetch(ctx context.Context, spec string) ([]sync.Item, error) {
	endpoint, err := parseSpecialListURL(spec)
	if err != nil {
		return nil, err
	}

	itemsLimit := t.specialItemsLimit()
	out := make([]sync.Item, 0)
	total := 0
	page := 1

	for total < itemsLimit {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		pageLimit := itemsLimit - total
		if pageLimit > 100 {
			pageLimit = 100
		}
		params := url.Values{}
		params.Set("page", strconv.Itoa(page))
		params.Set("limit", strconv.Itoa(pageLimit))

		rawURL := t.baseURL + endpoint
		body, status, err := t.get(ctx, rawURL, params)
		if err != nil {
			return nil, fmt.Errorf("Error fetching special Trakt list %s: %w", spec, err)
		}
		switch status {
		case http.StatusUnauthorized:
			return nil, newHTTPError("trakt_special", status, ErrAuth,
				"Trakt API authentication failed. Please check your TRAKT_CLIENT_ID.")
		}
		if status < 200 || status > 299 {
			return nil, newHTTPError("trakt_special", status, ErrUnexpectedStatus,
				"Trakt API error: %d for %s", status, rawURL)
		}

		var pageItems []json.RawMessage
		// Python treats a non-list payload the same as an empty page: break.
		if err := json.Unmarshal(body, &pageItems); err != nil || len(pageItems) == 0 {
			break
		}

		for _, raw := range pageItems {
			if total >= itemsLimit {
				break
			}
			if item, ok := extractSpecialItem(raw, endpoint); ok {
				out = append(out, item)
				total++
			}
		}

		if len(pageItems) < pageLimit {
			break
		}
		page++
	}

	return out, nil
}
