package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/martynvdijke/listsync/backend/internal/sync"
)

// Steven Lu's default list and the host serving its presets.
const (
	stevenLuDefaultURL = "https://s3.amazonaws.com/popular-movies/movies.json"
	stevenLuHost       = "https://movies.stevenlu.com"
)

// StevenLu fetches one of Steven Lu's popular-movie JSON lists.
//
// Deliberate divergences from list_sync/providers/stevenlu.py:
//   - TMDB and IMDb ids are emitted as *string (the sync.Item shape), where
//     Python emits tmdb_id as an int and imdb_id as a str.
//   - TMDB enrichment goes through the injected Metadata interface rather than
//     importing an API module; *tmdb.Client satisfies it.
//   - Failure messages are kept Python-shaped; a scalar JSON payload reports
//     "expected a JSON array" where Python would re-raise a TypeError.
type StevenLu struct {
	http *http.Client
	tmdb Metadata
}

// NewStevenLu builds the stevenlu provider.
func NewStevenLu(opts Options) *StevenLu {
	return &StevenLu{http: opts.client(stevenLuTimeout), tmdb: opts.TMDB}
}

// stevenLuURL resolves a list identifier to the JSON URL, following Python's
// branches in order. The final branch's redundant ".json" test is kept because
// it is unreachable there anyway.
func stevenLuURL(listID string) string {
	switch {
	case listID == "" || listID == "stevenlu":
		return stevenLuDefaultURL
	case strings.HasPrefix(listID, "http://") || strings.HasPrefix(listID, "https://"):
		return listID
	case strings.HasSuffix(listID, ".json"):
		return stevenLuHost + "/" + listID
	default:
		if strings.HasSuffix(listID, ".json") {
			return stevenLuHost + "/" + listID
		}
		return stevenLuHost + "/" + listID + ".json"
	}
}

// Fetch downloads the list and enriches each item's year through TMDB.
//
// A non-array JSON object yields an empty slice without error: Python's
// response.json() would return a dict and the per-item loop would skip every
// key. Any other payload or a non-2xx status is an error, as Python's outer
// try/except re-raises.
func (s *StevenLu) Fetch(ctx context.Context, listID string) ([]sync.Item, error) {
	jsonURL := stevenLuURL(listID)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jsonURL, nil)
	if err != nil {
		return nil, fmt.Errorf("Error fetching Steven Lu list from %s: %w", jsonURL, err)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Error fetching Steven Lu list from %s: %w", jsonURL, err)
	}
	body, err := responseBody(resp)
	if err != nil {
		return nil, fmt.Errorf("Error fetching Steven Lu list from %s: %w", jsonURL, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, newHTTPError("stevenlu", resp.StatusCode, ErrUnexpectedStatus,
			"Error fetching Steven Lu list from %s: unexpected status %d", jsonURL, resp.StatusCode)
	}

	var probe any
	if err := json.Unmarshal(body, &probe); err != nil {
		return nil, fmt.Errorf("Error fetching Steven Lu list from %s: invalid JSON: %w", jsonURL, err)
	}

	items := make([]sync.Item, 0)
	if _, ok := probe.([]any); !ok {
		if _, isObject := probe.(map[string]any); isObject {
			// Python iterates the dict's keys, skips each one, returns [].
			return items, nil
		}
		return nil, fmt.Errorf("Error fetching Steven Lu list from %s: expected a JSON array", jsonURL)
	}

	var movies []json.RawMessage
	if err := json.Unmarshal(body, &movies); err != nil {
		return nil, fmt.Errorf("Error fetching Steven Lu list from %s: invalid JSON: %w", jsonURL, err)
	}

	for _, raw := range movies {
		item, ok := s.extractMovie(ctx, raw)
		if !ok {
			continue
		}
		items = append(items, item)
	}
	return items, nil
}

// stevenLuMovie is the subset of one list entry the provider reads. The IDs are
// kept raw because the payload mixes numbers, strings and nulls.
type stevenLuMovie struct {
	Title  string          `json:"title"`
	IMDBID json.RawMessage `json:"imdb_id"`
	TMDBID json.RawMessage `json:"tmdb_id"`
}

// extractMovie parses and enriches one entry; ok is false when Python would
// skip it (empty title, or an unparseable entry).
func (s *StevenLu) extractMovie(ctx context.Context, raw json.RawMessage) (sync.Item, bool) {
	var movie stevenLuMovie
	if err := json.Unmarshal(raw, &movie); err != nil {
		log.Printf("provider/stevenlu: failed to parse movie data: %v", err)
		return sync.Item{}, false
	}

	title := strings.TrimSpace(movie.Title)
	if title == "" {
		log.Printf("provider/stevenlu: skipping movie with empty title: %s", raw)
		return sync.Item{}, false
	}

	imdbID := rawString(movie.IMDBID)
	tmdbID, hasTMDBID := rawInt(movie.TMDBID)

	// Enrich the missing year through TMDB when any ID is available. A failure
	// is logged only; Python swallows it and keeps year None.
	var year *int
	if s.tmdb != nil && s.tmdb.Available() && (hasTMDBID || imdbID != "") {
		enriched, err := s.tmdb.GetYear(ctx, tmdbID, imdbID, "movie")
		if err != nil {
			log.Printf("provider/stevenlu: could not enrich %q with year: %v", title, err)
		} else {
			year = enriched
		}
	}

	var tmdbValue *string
	if hasTMDBID {
		tmdbValue = stringPtr(strconv.Itoa(tmdbID))
	} else {
		tmdbValue = stringPtr(rawString(movie.TMDBID))
	}

	return sync.Item{
		Title:     title,
		MediaType: "movie",
		Year:      year,
		IMDBID:    stringPtr(imdbID),
		TMDBID:    tmdbValue,
	}, true
}
