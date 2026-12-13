// Package seerr is a faithful Go port of list_sync/api/seerr.py plus the
// calculate_title_similarity helper from list_sync/utils/helpers.py.
//
// Python treats several flows as "no match" rather than an error; this package
// does the same where the pinned signatures allow it (MediaByTMDBID returns
// nil, nil for 404/403/other non-2xx and transport failures; SearchMedia
// returns nil, nil only for 403 or no match).
//
// Deviations from Python, all forced by the pinned API:
//   - Users returns ([]User, error) instead of None on failure.
//   - ValidateRequester returns only an error; the informational "requests will
//     be made as ..." message is dropped. A lookup failure is fail-open (nil).
//   - User carries typed fields; a JSON null/missing permissions value is
//     remembered internally so a user with no permissions key is not rejected
//     (Python skips the permission check unless permissions is an int).
//   - MediaMatch.Year is *int; a year that cannot be parsed from the first four
//     characters of the date is nil.
//   - RequestResult carries the classification and a message derived from the
//     log lines Python emits (Python returns only the status string).
package seerr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Seerr permission bits (server/lib/permissions.ts).
const (
	permissionAdmin        = 2
	permissionRequest      = 32
	permissionRequestMovie = 262144
	permissionRequestTV    = 524288
)

// RequestStatus is the outcome of submitting a request.
type RequestStatus string

const (
	StatusSuccess          RequestStatus = "success"
	StatusAlreadyRequested RequestStatus = "already_requested"
	StatusError            RequestStatus = "error"
)

// Per-call timeouts matching the Python requests(timeout=...) values.
const (
	mediaByIDTimeout  = 10 * time.Second
	searchTimeout     = 10 * time.Second
	mediaStateTimeout = 15 * time.Second
	submitTimeout     = 30 * time.Second
	usersTimeout      = 15 * time.Second
)

// searchRateLimitSleep is a variable so tests do not wait five seconds.
var searchRateLimitSleep = time.Sleep

// Config configures a Client. BaseURL is trimmed of trailing slashes.
type Config struct {
	BaseURL       string
	APIKey        string
	DefaultUserID string
	HTTPClient    *http.Client
}

// Client talks to one Seerr server.
type Client struct {
	baseURL       string
	apiKey        string
	defaultUserID string
	httpClient    *http.Client

	mu          sync.Mutex
	users       []User
	usersCached bool
}

// User is a Seerr user. Permissions is copied as Seerr reports it; the
// permissionsPresent flag keeps Python's "only check when it is an int" rule.
type User struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Username    string `json:"username"`
	Permissions int64  `json:"permissions"`

	permissionsPresent bool
}

// UnmarshalJSON accepts Seerr's numeric id and records permission presence.
func (u *User) UnmarshalJSON(data []byte) error {
	var wire struct {
		ID          json.RawMessage `json:"id"`
		DisplayName string          `json:"displayName"`
		Username    string          `json:"username"`
		Permissions json.RawMessage `json:"permissions"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	u.ID = rawIDString(wire.ID)
	u.DisplayName = wire.DisplayName
	u.Username = wire.Username
	u.Permissions = 0
	u.permissionsPresent = false
	if len(wire.Permissions) > 0 && string(wire.Permissions) != "null" {
		trimmed := strings.TrimSpace(string(wire.Permissions))
		if trimmed != "" && trimmed[0] != '"' {
			if parsed, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
				u.Permissions = parsed
				u.permissionsPresent = true
			}
		}
	}
	return nil
}

// MediaMatch is a title found by TMDB id lookup or search.
type MediaMatch struct {
	TMDBID    int
	MediaType string
	Title     string
	Year      *int
}

// MediaState is the library/request state of one title.
type MediaState struct {
	Available          bool
	Requested          bool
	NumberOfSeasons    int
	RequestedByUserIDs []string
}

// RequestResult is the outcome of a submit call.
type RequestResult struct {
	Status  RequestStatus
	Message string
}

// New builds a Client. It performs no network I/O.
func New(cfg Config) (*Client, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return nil, errors.New("seerr: base URL is required")
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("seerr: API key is required")
	}
	userID := cfg.DefaultUserID
	if userID == "" {
		userID = "1"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	return &Client{
		baseURL:       baseURL,
		apiKey:        cfg.APIKey,
		defaultUserID: userID,
		httpClient:    client,
	}, nil
}

// TestConnection probes GET /api/v1/status. Python sets no timeout here, so the
// configured client's own timeout (or none) applies.
func (c *Client) TestConnection(ctx context.Context) error {
	status, body, err := c.do(ctx, http.MethodGet, c.baseURL+"/api/v1/status", nil, 0, "")
	if err != nil {
		return fmt.Errorf("seerr: connection test: %w", err)
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("seerr: connection test: HTTP %d: %s", status, snippet(body))
	}
	return nil
}

// Users fetches and caches the Seerr user list (GET /api/v1/user?take=200).
func (c *Client) Users(ctx context.Context) ([]User, error) {
	c.mu.Lock()
	if c.usersCached {
		cached := append([]User(nil), c.users...)
		c.mu.Unlock()
		return cached, nil
	}
	c.mu.Unlock()

	status, body, err := c.do(ctx, http.MethodGet, c.baseURL+"/api/v1/user?take=200", nil, usersTimeout, "")
	if err != nil {
		return nil, fmt.Errorf("seerr: fetch users: %w", err)
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("seerr: fetch users: HTTP %d: %s", status, snippet(body))
	}
	var payload struct {
		Results []User `json:"results"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("seerr: decode users: %w", err)
	}
	if payload.Results == nil {
		payload.Results = []User{}
	}

	c.mu.Lock()
	c.users = append([]User(nil), payload.Results...)
	c.usersCached = true
	cached := append([]User(nil), c.users...)
	c.mu.Unlock()
	return cached, nil
}

// MediaByTMDBID looks a title up directly. 404, 403, every other non-2xx and
// transport failures are "no match" (nil, nil), as Python returns None.
func (c *Client) MediaByTMDBID(ctx context.Context, tmdbID int, mediaType string) (*MediaMatch, error) {
	target := fmt.Sprintf("%s/api/v1/%s/%d", c.baseURL, mediaType, tmdbID)
	status, body, err := c.do(ctx, http.MethodGet, target, nil, mediaByIDTimeout, "")
	if err != nil {
		return nil, nil
	}
	if status < 200 || status >= 300 {
		return nil, nil
	}
	data, err := decodeObject(body)
	if err != nil {
		return nil, fmt.Errorf("seerr: decode media: %w", err)
	}
	title := ""
	if mediaType == "movie" {
		title = stringValue(data["title"])
	} else {
		title = stringValue(data["name"])
	}
	dateKey := "releaseDate"
	if mediaType != "movie" {
		dateKey = "firstAirDate"
	}
	return &MediaMatch{
		TMDBID:    tmdbID,
		MediaType: mediaType,
		Title:     title,
		Year:      parseYear(data[dateKey]),
	}, nil
}

// SearchMedia pages through GET /api/v1/search and scores title similarity.
func (c *Client) SearchMedia(ctx context.Context, title, mediaType string, year *int) (*MediaMatch, error) {
	page := 1
	var best map[string]any
	bestScore := 0.0

	for {
		target := fmt.Sprintf("%s/api/v1/search?query=%s&page=%d&language=en",
			c.baseURL, strictQuote(title), page)
		status, body, err := c.do(ctx, http.MethodGet, target, nil, searchTimeout, "")
		if err != nil {
			return nil, fmt.Errorf("seerr: search: %w", err)
		}
		if status == http.StatusTooManyRequests {
			searchRateLimitSleep(5 * time.Second)
			continue
		}
		if status == http.StatusForbidden {
			return nil, nil
		}
		if status < 200 || status >= 300 {
			return nil, fmt.Errorf("seerr: search: HTTP %d: %s", status, snippet(body))
		}
		payload, err := decodeObject(body)
		if err != nil {
			return nil, fmt.Errorf("seerr: decode search: %w", err)
		}
		results, _ := payload["results"].([]any)
		if len(results) == 0 {
			break
		}

		for _, entry := range results {
			result, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			if stringValue(result["mediaType"]) != mediaType {
				continue
			}
			resultTitle := stringValue(result["title"])
			if mediaType != "movie" {
				resultTitle = stringValue(result["name"])
			}
			if resultTitle == "" {
				continue
			}
			var resultYear *int
			if mediaType == "movie" {
				resultYear = parseYear(result["releaseDate"])
			} else {
				resultYear = parseYear(result["firstAirDate"])
			}

			similarity := calculateTitleSimilarity(title, resultTitle)
			score := similarity
			exactYear := year != nil && resultYear != nil && *year == *resultYear
			if year != nil && resultYear != nil {
				if exactYear {
					score *= 2
				} else if absInt(*year-*resultYear) <= 1 {
					score *= 1.5
				}
			}
			minSimilarity := 0.7
			if exactYear {
				minSimilarity = 0.5
			}
			if score > bestScore && similarity >= minSimilarity {
				bestScore = score
				best = result
			}
		}

		totalPages := 1
		if parsed, ok := numberToInt(payload["totalPages"]); ok && parsed > 0 {
			totalPages = parsed
		}
		if bestScore > 1.5 || page >= totalPages {
			break
		}
		page++
	}

	if best == nil {
		return nil, nil
	}
	id, ok := numberToInt(best["id"])
	if !ok {
		return nil, fmt.Errorf("seerr: search result without an id")
	}
	matchTitle := stringValue(best["title"])
	if mediaType != "movie" {
		matchTitle = stringValue(best["name"])
	}
	var matchYear *int
	if mediaType == "movie" {
		matchYear = parseYear(best["releaseDate"])
	} else {
		matchYear = parseYear(best["firstAirDate"])
	}
	return &MediaMatch{
		TMDBID:    id,
		MediaType: mediaType,
		Title:     matchTitle,
		Year:      matchYear,
	}, nil
}

// MediaState reads mediaInfo.status and per-resolution requesters.
func (c *Client) MediaState(ctx context.Context, mediaID int, mediaType string, is4K bool) (MediaState, error) {
	target := fmt.Sprintf("%s/api/v1/%s/%d", c.baseURL, mediaType, mediaID)
	status, body, err := c.do(ctx, http.MethodGet, target, nil, mediaStateTimeout, "")
	if err != nil {
		return MediaState{}, fmt.Errorf("seerr: media state: %w", err)
	}
	if status < 200 || status >= 300 {
		return MediaState{}, fmt.Errorf("seerr: media state: HTTP %d: %s", status, snippet(body))
	}
	data, err := decodeObject(body)
	if err != nil {
		return MediaState{}, fmt.Errorf("seerr: decode media state: %w", err)
	}

	state := MediaState{NumberOfSeasons: 1}
	if parsed, ok := numberToInt(data["numberOfSeasons"]); ok {
		state.NumberOfSeasons = parsed
	}

	mediaInfo, _ := data["mediaInfo"].(map[string]any)
	code, hasStatus := numberToInt(mediaInfo["status"])
	if hasStatus && code != 0 {
		state.Available = code == 4 || code == 5
		state.Requested = code == 1 || code == 2 || code == 3
	}

	seen := make(map[string]struct{})
	requests, _ := mediaInfo["requests"].([]any)
	for _, entry := range requests {
		request, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if truthy(request["is4k"]) != is4K {
			continue
		}
		requestedBy, ok := request["requestedBy"].(map[string]any)
		if !ok {
			continue
		}
		id := requestedBy["id"]
		if id == nil {
			continue
		}
		text := stringValue(id)
		if _, exists := seen[text]; exists {
			continue
		}
		seen[text] = struct{}{}
		state.RequestedByUserIDs = append(state.RequestedByUserIDs, text)
	}
	if state.RequestedByUserIDs == nil {
		state.RequestedByUserIDs = []string{}
	}
	return state, nil
}

// RequestMovie submits {"mediaId","mediaType":"movie","is4k"}.
func (c *Client) RequestMovie(ctx context.Context, tmdbID int, userID string, is4K bool) (RequestResult, error) {
	return c.submit(ctx, map[string]any{
		"mediaId":   tmdbID,
		"mediaType": "movie",
		"is4k":      is4K,
	}, userID)
}

// RequestTV requests seasons 1..numberOfSeasons.
func (c *Client) RequestTV(ctx context.Context, tmdbID int, numberOfSeasons int, userID string, is4K bool) (RequestResult, error) {
	seasons := make([]int, 0, numberOfSeasons)
	for season := 1; season <= numberOfSeasons; season++ {
		seasons = append(seasons, season)
	}
	return c.submit(ctx, map[string]any{
		"mediaId":   tmdbID,
		"mediaType": "tv",
		"is4k":      is4K,
		"seasons":   seasons,
	}, userID)
}

// RequestSeason requests a single season.
func (c *Client) RequestSeason(ctx context.Context, tmdbID int, season int, userID string, is4K bool) (RequestResult, error) {
	return c.submit(ctx, map[string]any{
		"mediaId":   tmdbID,
		"mediaType": "tv",
		"is4k":      is4K,
		"seasons":   []int{season},
	}, userID)
}

// submit posts a request and classifies the response exactly like
// _submit_request.
func (c *Client) submit(ctx context.Context, payload map[string]any, userID string) (RequestResult, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return RequestResult{Status: StatusError, Message: err.Error()}, nil
	}
	resolvedUser := userID
	if resolvedUser == "" {
		resolvedUser = c.defaultUserID
	}

	status, body, err := c.do(ctx, http.MethodPost, c.baseURL+"/api/v1/request", encoded, submitTimeout, resolvedUser)
	if err != nil {
		return RequestResult{
			Status:  StatusError,
			Message: fmt.Sprintf("could not reach Seerr - %s", err),
		}, nil
	}

	if status >= 200 && status < 300 {
		return RequestResult{Status: StatusSuccess}, nil
	}
	serverMessage := seerrErrorMessage(body)
	quota := strings.Contains(strings.ToLower(serverMessage), "quota")

	switch status {
	case http.StatusConflict:
		return RequestResult{Status: StatusAlreadyRequested, Message: serverMessage}, nil
	case http.StatusUnauthorized:
		return RequestResult{
			Status: StatusError,
			Message: fmt.Sprintf(
				"Seerr rejected user_id %s (401). No user with that ID exists on %s. "+
					"Check the user assigned to this list against Settings → Users in Seerr.",
				resolvedUser, c.baseURL),
		}, nil
	case http.StatusForbidden:
		if quota {
			return RequestResult{
				Status: StatusError,
				Message: fmt.Sprintf(
					"user %s has hit their request quota (%s). Raise or clear the quota in Seerr under Users → %s → Permissions.",
					resolvedUser, serverMessage, resolvedUser),
			}, nil
		}
		return RequestResult{
			Status: StatusError,
			Message: fmt.Sprintf(
				"user %s is not allowed to make this request (%s). Grant that user the Request permission "+
					"in Seerr under Users → %s → Permissions (4K requests need the separate 4K permission).",
				resolvedUser, serverMessage, resolvedUser),
		}, nil
	case http.StatusBadRequest:
		lowered := strings.ToLower(serverMessage)
		if strings.Contains(lowered, "already") || strings.Contains(lowered, "duplicate") || strings.Contains(lowered, "exists") {
			return RequestResult{Status: StatusAlreadyRequested, Message: serverMessage}, nil
		}
		return RequestResult{
			Status:  StatusError,
			Message: fmt.Sprintf("bad request (400) - %s", serverMessage),
		}, nil
	default:
		return RequestResult{
			Status:  StatusError,
			Message: fmt.Sprintf("HTTP %d as user %s - %s", status, resolvedUser, serverMessage),
		}, nil
	}
}

// ValidateRequester fails open when the user list cannot be fetched or is
// empty (the pinned error-only signature has no "continue anyway" channel).
func (c *Client) ValidateRequester(ctx context.Context, userID string) error {
	users, err := c.Users(ctx)
	if err != nil {
		return nil
	}
	id := string(userID)
	var match *User
	for i := range users {
		if users[i].ID == id {
			match = &users[i]
			break
		}
	}
	if match == nil {
		if len(users) == 0 {
			return nil
		}
		known := make([]string, 0, len(users))
		for i, user := range users {
			if i >= 20 {
				break
			}
			known = append(known, fmt.Sprintf("%s (%s)", user.ID, user.DisplayName))
		}
		return fmt.Errorf("Seerr has no user with ID %s. Known users: %s", id, strings.Join(known, ", "))
	}

	displayName := match.DisplayName
	if displayName == "" {
		displayName = match.Username
	}
	if displayName == "" {
		displayName = "user " + id
	}
	if match.permissionsPresent {
		isAdmin := match.Permissions&permissionAdmin != 0
		canRequest := match.Permissions&permissionRequest != 0 ||
			match.Permissions&permissionRequestMovie != 0 ||
			match.Permissions&permissionRequestTV != 0
		if !isAdmin && !canRequest {
			return fmt.Errorf(
				"'%s' (ID %s) does not have the Request permission in Seerr. "+
					"Grant it under Users → %s → Permissions.",
				displayName, id, displayName)
		}
	}
	return nil
}

// SearchSimilarity exposes calculate_title_similarity for the sync engine and
// tests.
func (c *Client) SearchSimilarity(a, b string) float64 {
	return calculateTitleSimilarity(a, b)
}

// ---- HTTP -----------------------------------------------------------------

// do performs one request with the Python header set and optional timeout.
func (c *Client) do(ctx context.Context, method, target string, body []byte, timeout time.Duration, userID string) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = strings.NewReader(string(body))
	}
	request, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("X-Api-Key", c.apiKey)
	request.Header.Set("Content-Type", "application/json")
	if userID != "" {
		request.Header.Set("X-Api-User", userID)
	}

	client := c.httpClient
	if timeout > 0 {
		copied := *c.httpClient
		copied.Timeout = timeout
		client = &copied
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		return response.StatusCode, nil, err
	}
	return response.StatusCode, payload, nil
}

// ---- decoding helpers -----------------------------------------------------

func decodeObject(body []byte) (map[string]any, error) {
	var data map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.UseNumber()
	if err := decoder.Decode(&data); err != nil {
		return nil, err
	}
	return data, nil
}

// rawIDString converts a JSON id (number or string) into str() form.
func rawIDString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err == nil {
		return number.String()
	}
	return strings.Trim(string(raw), `"`)
}

// stringValue approximates Python's str() for the values reached here.
func stringValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case json.Number:
		return typed.String()
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case float64:
		return strconv.FormatFloat(typed, 'g', -1, 64)
	default:
		return fmt.Sprint(typed)
	}
}

// numberToInt reads a JSON number.
func numberToInt(value any) (int, bool) {
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed), true
		}
		if parsed, err := typed.Float64(); err == nil {
			return int(parsed), true
		}
	case float64:
		return int(typed), true
	case int:
		return typed, true
	}
	return 0, false
}

// truthy is Python's bool() for the JSON values Seerr returns.
func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case json.Number:
		parsed, err := typed.Float64()
		return err == nil && parsed != 0
	case float64:
		return typed != 0
	case int:
		return typed != 0
	default:
		return true
	}
}

// parseYear reads the first four characters of a Seerr date string.
func parseYear(value any) *int {
	text, ok := value.(string)
	if !ok || len(text) < 4 {
		return nil
	}
	parsed, err := strconv.Atoi(text[:4])
	if err != nil {
		return nil
	}
	return &parsed
}

// seerrErrorMessage mirrors _extract_error_message.
func seerrErrorMessage(body []byte) string {
	if data, err := decodeObject(body); err == nil {
		if message, ok := data["message"]; ok && truthy(message) {
			return stringValue(message)
		}
	}
	text := strings.TrimSpace(string(body))
	if len(text) > 200 {
		text = text[:200]
	}
	if text == "" {
		return "no detail returned"
	}
	return text
}

func snippet(body []byte) string {
	text := strings.TrimSpace(string(body))
	if len(text) > 200 {
		return text[:200]
	}
	return text
}

// strictQuote is urllib.parse.quote(value, safe=""): every byte outside
// A-Za-z0-9-._~ is percent-encoded with uppercase hex, including : and /.
func strictQuote(value string) string {
	const upperHex = "0123456789ABCDEF"
	var builder strings.Builder
	for i := 0; i < len(value); i++ {
		char := value[i]
		switch {
		case char >= 'A' && char <= 'Z',
			char >= 'a' && char <= 'z',
			char >= '0' && char <= '9',
			char == '-', char == '_', char == '.', char == '~':
			builder.WriteByte(char)
		default:
			builder.WriteByte('%')
			builder.WriteByte(upperHex[char>>4])
			builder.WriteByte(upperHex[char&0x0F])
		}
	}
	return builder.String()
}

// ---- similarity -----------------------------------------------------------

// calculateTitleSimilarity ports calculate_title_similarity: lower-case both,
// Levenshtein distance, 1 - distance/maxLen.
func calculateTitleSimilarity(title1, title2 string) float64 {
	t1 := strings.ToLower(title1)
	t2 := strings.ToLower(title2)
	distance := levenshtein(t1, t2)
	// Python's len() counts code points, so measure runes, not bytes.
	maxLength := len([]rune(t1))
	if other := len([]rune(t2)); other > maxLength {
		maxLength = other
	}
	if maxLength == 0 {
		return 0
	}
	return 1 - float64(distance)/float64(maxLength)
}

// levenshtein is the same two-row DP as the Python helper (byte-wise; Python
// iterates code points, which only differs for non-ASCII titles).
func levenshtein(s1, s2 string) int {
	// The production helper (Python) supports UTF-8 titles; decode runes so
	// non-ASCII titles are measured in code points, not bytes.
	r1 := []rune(s1)
	r2 := []rune(s2)
	if len(r1) < len(r2) {
		r1, r2 = r2, r1
	}
	if len(r2) == 0 {
		return len(r1)
	}
	previous := make([]int, len(r2)+1)
	for j := range previous {
		previous[j] = j
	}
	for i, c1 := range r1 {
		current := make([]int, len(r2)+1)
		current[0] = i + 1
		for j, c2 := range r2 {
			insertions := previous[j+1] + 1
			deletions := current[j] + 1
			substitutions := previous[j]
			if c1 != c2 {
				substitutions++
			}
			current[j+1] = min3(insertions, deletions, substitutions)
		}
		previous = current
	}
	return previous[len(r2)]
}

func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
