// Package tmdb is the TMDB metadata client, ported from list_sync/api/tmdb.py.
//
// It resolves IMDb IDs and titles to TMDB IDs, reads the details the sync and
// web layers need, and builds the same-origin poster proxy URL. Failure
// behaviour mirrors Python: every transport, status or decode problem is
// treated as "no data", i.e. a nil result with a nil error. A 401 is logged
// distinctly, exactly like the Python module.
package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// APIBase is TMDB's v3 API root.
const APIBase = "https://api.themoviedb.org/3"

// imageBase is the TMDB CDN prefix at the width ListSync has always used.
const imageBase = "https://image.tmdb.org/t/p/w500"

// proxyPath is the same-origin image cache the UI talks to instead of the CDN.
const proxyPath = "/api/images/proxy?url="

// requestTimeout matches the Python requests calls' timeout=15.
const requestTimeout = 15 * time.Second

// errUnauthorized mirrors Python's distinct 401 branch.
var errUnauthorized = errors.New("tmdb rejected the API key (401)")

// Config is the client's construction input. HTTPClient may be nil.
type Config struct {
	APIKey     string
	HTTPClient *http.Client
}

// Client is a TMDB metadata client. It is safe for concurrent use.
type Client struct {
	apiKey  string
	http    *http.Client
	baseURL string
}

// New builds a Client. A nil HTTPClient gets one with a 15s timeout.
func New(cfg Config) *Client {
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: requestTimeout}
	}
	return &Client{apiKey: cfg.APIKey, http: hc, baseURL: APIBase}
}

// Available reports whether an API key is configured. Without one every
// lookup is a no-op returning no data.
func (c *Client) Available() bool { return c.apiKey != "" }

// Found is a resolved TMDB ID. MediaType is "movie" or "tv".
type Found struct {
	TMDBID    int
	MediaType string
}

// Details mirrors the normalized fields of Python's get_details.
type Details struct {
	TMDBID       int
	MediaType    string
	Title        string
	Year         *int
	Overview     string
	Rating       *float64
	Genres       []string
	PosterPath   string
	IMDBID       string
	Runtime      *int
	Status       string
	Network      string
	FirstAirDate string
}

// kind maps ListSync's media types to TMDB's path segment.
func kind(mediaType string) string {
	if mediaType == "tv" {
		return "tv"
	}
	return "movie"
}

// isV4Token reports whether key is a TMDB v4 JWT read access token rather than
// a v3 API key. Both are accepted from settings; v4 tokens authenticate with
// an Authorization header instead of the api_key query parameter.
func isV4Token(key string) bool {
	key = strings.TrimSpace(key)
	if !strings.HasPrefix(key, "eyJ") {
		return false
	}
	parts := strings.Split(key, ".")
	if len(parts) != 3 {
		return false
	}
	return parts[0] != "" && parts[1] != "" && parts[2] != ""
}

// getJSON performs one GET and one JSON decode. Any failure is an error here;
// callers turn that into a nil result to match Python's _get_json.
func (c *Client) getJSON(ctx context.Context, path string, params url.Values, out any) error {
	if params == nil {
		params = url.Values{}
	}
	v4 := isV4Token(c.apiKey)
	if !v4 {
		params.Set("api_key", c.apiKey)
	}

	u := c.baseURL + path
	if len(params) > 0 {
		u += "?" + params.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	if v4 {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.apiKey))
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return errUnauthorized
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	return json.NewDecoder(resp.Body).Decode(out)
}

// lookup is getJSON plus Python's logging of the failure.
func (c *Client) lookup(ctx context.Context, path string, params url.Values, out any) bool {
	err := c.getJSON(ctx, path, params, out)
	if err == nil {
		return true
	}
	if errors.Is(err, errUnauthorized) {
		log.Printf("tmdb: rejected the API key (401); check the configured TMDB key")
	} else {
		log.Printf("tmdb: request to %s failed: %v", path, err)
	}
	return false
}

// ResolveIMDBID resolves an IMDb ID with TMDB's /find endpoint. It returns nil
// when no key is configured, the ID is not an IMDb ID, or nothing matches.
func (c *Client) ResolveIMDBID(ctx context.Context, imdbID, mediaType string) (*Found, error) {
	if !c.Available() {
		return nil, nil
	}
	if !strings.HasPrefix(imdbID, "tt") {
		return nil, nil
	}

	var data struct {
		MovieResults []struct {
			ID    *int   `json:"id"`
			Title string `json:"title"`
		} `json:"movie_results"`
		TVResults []struct {
			ID   *int   `json:"id"`
			Name string `json:"name"`
		} `json:"tv_results"`
	}

	params := url.Values{}
	params.Set("external_source", "imdb_id")
	params.Set("language", "en-US")

	if !c.lookup(ctx, "/find/"+url.PathEscape(imdbID), params, &data) {
		return nil, nil
	}

	// Prefer the group matching the requested type, then the other one: IMDb
	// sometimes classifies a title differently from TMDB.
	groups := []string{"movie_results", "tv_results"}
	if kind(mediaType) == "tv" {
		groups = []string{"tv_results", "movie_results"}
	}

	for _, group := range groups {
		var id *int
		switch group {
		case "movie_results":
			if len(data.MovieResults) > 0 {
				id = data.MovieResults[0].ID
			}
		case "tv_results":
			if len(data.TVResults) > 0 {
				id = data.TVResults[0].ID
			}
		}
		if id == nil {
			continue
		}

		resolvedType := "movie"
		if group == "tv_results" {
			resolvedType = "tv"
		}
		return &Found{TMDBID: *id, MediaType: resolvedType}, nil
	}

	return nil, nil
}

// SearchByTitle resolves a title and optional year with TMDB's search API,
// taking the first result, preferring an exact year match when a year is given.
func (c *Client) SearchByTitle(ctx context.Context, title string, year *int, mediaType string) (*Found, error) {
	if !c.Available() || title == "" {
		return nil, nil
	}

	k := kind(mediaType)
	params := url.Values{}
	params.Set("query", title)
	params.Set("include_adult", "false")
	params.Set("language", "en-US")
	if year != nil && *year != 0 {
		if k == "movie" {
			params.Set("year", strconv.Itoa(*year))
		} else {
			params.Set("first_air_date_year", strconv.Itoa(*year))
		}
	}

	var data struct {
		Results []struct {
			ID           *int   `json:"id"`
			Title        string `json:"title"`
			Name         string `json:"name"`
			ReleaseDate  string `json:"release_date"`
			FirstAirDate string `json:"first_air_date"`
		} `json:"results"`
	}

	if !c.lookup(ctx, "/search/"+k, params, &data) || len(data.Results) == 0 {
		return nil, nil
	}

	chosen := -1
	if year != nil && *year != 0 {
		want := strconv.Itoa(*year)
		for i, r := range data.Results {
			date := r.ReleaseDate
			if date == "" {
				date = r.FirstAirDate
			}
			if len(date) >= 4 && date[:4] == want {
				chosen = i
				break
			}
		}
	}
	if chosen < 0 {
		chosen = 0
	}

	if data.Results[chosen].ID == nil {
		return nil, nil
	}

	return &Found{TMDBID: *data.Results[chosen].ID, MediaType: k}, nil
}

// GetYear resolves just the release year via TMDB, filling in a missing TMDB
// ID from an IMDb ID first. It returns nil when unavailable.
func (c *Client) GetYear(ctx context.Context, tmdbID int, imdbID, mediaType string) (*int, error) {
	if tmdbID == 0 && imdbID != "" {
		resolved, err := c.ResolveIMDBID(ctx, imdbID, mediaType)
		if err != nil {
			return nil, err
		}
		if resolved != nil {
			tmdbID, mediaType = resolved.TMDBID, resolved.MediaType
		}
	}
	if tmdbID == 0 {
		return nil, nil
	}

	details, err := c.GetDetails(ctx, tmdbID, mediaType)
	if err != nil || details == nil {
		return nil, err
	}
	return details.Year, nil
}

// GetDetails fetches normalized details for a TMDB ID. It returns nil when no
// key is configured, the ID is zero, or the request fails.
func (c *Client) GetDetails(ctx context.Context, tmdbID int, mediaType string) (*Details, error) {
	if !c.Available() || tmdbID == 0 {
		return nil, nil
	}

	k := kind(mediaType)

	var data struct {
		Title        string   `json:"title"`
		Name         string   `json:"name"`
		ReleaseDate  string   `json:"release_date"`
		FirstAirDate string   `json:"first_air_date"`
		Overview     string   `json:"overview"`
		VoteAverage  *float64 `json:"vote_average"`
		PosterPath   string   `json:"poster_path"`
		IMDBID       string   `json:"imdb_id"`
		Runtime      *int     `json:"runtime"`
		Status       string   `json:"status"`
		Networks     []struct {
			Name string `json:"name"`
		} `json:"networks"`
		Genres []struct {
			Name string `json:"name"`
		} `json:"genres"`
	}

	params := url.Values{}

	if !c.lookup(ctx, "/"+k+"/"+strconv.Itoa(tmdbID), params, &data) {
		return nil, nil
	}

	d := &Details{
		TMDBID:     tmdbID,
		MediaType:  k,
		Overview:   data.Overview,
		Rating:     data.VoteAverage,
		PosterPath: data.PosterPath,
		IMDBID:     data.IMDBID,
		Runtime:    data.Runtime,
		Status:     data.Status,
	}

	if k == "tv" {
		d.Title = data.Name
		d.FirstAirDate = data.FirstAirDate
		d.Year = yearFromDate(data.FirstAirDate)
		if len(data.Networks) > 0 {
			d.Network = data.Networks[0].Name
		}
	} else {
		d.Title = data.Title
		d.Year = yearFromDate(data.ReleaseDate)
	}

	for _, g := range data.Genres {
		if g.Name != "" {
			d.Genres = append(d.Genres, g.Name)
		}
	}

	return d, nil
}

// PosterURL returns the same-origin proxy URL for a title's TMDB poster, or ""
// when there is no poster or the lookup fails. It does not fetch the image.
func (c *Client) PosterURL(ctx context.Context, tmdbID int, mediaType string) (string, error) {
	details, err := c.GetDetails(ctx, tmdbID, mediaType)
	if err != nil || details == nil || details.PosterPath == "" {
		return "", err
	}
	return proxyPath + strictQuote(imageBase+details.PosterPath), nil
}

// yearFromDate pulls a 4-digit year off a TMDB date like "1994-10-14".
func yearFromDate(value string) *int {
	if len(value) < 4 {
		return nil
	}
	y, err := strconv.Atoi(value[:4])
	if err != nil {
		return nil
	}
	return &y
}

// strictQuote percent-encodes everything except RFC 3986 unreserved
// characters, matching Python's urllib.parse.quote(safe=""). In particular
// ":" and "/" are encoded, and spaces become "%20" rather than "+".
func strictQuote(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch >= 'A' && ch <= 'Z',
			ch >= 'a' && ch <= 'z',
			ch >= '0' && ch <= '9',
			ch == '-', ch == '.', ch == '_', ch == '~':
			b.WriteByte(ch)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[ch>>4])
			b.WriteByte(hex[ch&0x0f])
		}
	}
	return b.String()
}
