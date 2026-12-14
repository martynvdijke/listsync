package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	stdsync "sync"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/sync"
)

// IMDb's page is a JavaScript application, but the initial HTML response
// carries the whole list as embedded JSON. This provider reads that with one
// plain HTTP request: no browser, no CSS selectors and no pagination.
//
// Deliberate divergences from list_sync/providers/imdb.py:
//   - Only the direct-HTTP route is ported. Python falls back to a Selenium
//     browser when the request is blocked or unparseable; Go has no browser, so
//     those outcomes become ErrImdbBlocked / ordinary errors (see Fetch).
//   - The 30-minute cool-down that Python keeps in a module global is kept here
//     in package state, but the clock is a field on IMDb so tests can advance it.
//   - Python returns [] when a list is empty and None to request a browser
//     fallback. Here an empty list is []sync.Item{} and a browser fallback
//     becomes an error; callers see ErrImdbBlocked for bot checks.
type IMDb struct {
	http    *http.Client
	now     func() time.Time
	browser *imdbBrowser
}

// NewIMDb builds the imdb provider.
func NewIMDb(opts Options) *IMDb {
	provider := &IMDb{http: opts.client(imdbTimeout), now: time.Now}
	if endpoint := browserEndpoint(opts.BrowserWS); endpoint != "" {
		provider.browser = newIMDbBrowser(endpoint)
	}
	return provider
}

// Request constants, copied from the Python provider.
const (
	imdbTimeout        = 30 * time.Second
	imdbUserAgent      = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"
	imdbAccept         = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
	imdbAcceptLanguage = "en-US,en;q=0.9"
)

// imdbInterstitialMax is the size below which a page carrying no tt id is
// treated as the bot-check interstitial rather than a list. Python uses it only
// to recognise the interstitial, never to judge a page that does contain titles.
const imdbInterstitialMax = 20_000

// imdbBackoffDuration is how long a bot check suppresses further direct fetches.
const imdbBackoffDuration = 30 * time.Minute

// Walk limits, matching the Python recursion guards.
const (
	imdbWalkMaxDepth     = 30
	imdbListMetaMaxDepth = 12
)

// Page states returned by imdbPageState.
const (
	imdbStateContent  = "content"
	imdbStateEmpty    = "empty"
	imdbStateNotFound = "not_found"
	imdbStateUnknown  = "unknown"
)

// IMDb's embedded JSON uses several key names for the same value depending on
// the page rewrite; the walker checks all of them wherever they appear.
var (
	imdbIDKeys    = []string{"id", "const", "titleId", "tconst"}
	imdbTitleKeys = []string{"titleText", "originalTitleText", "primaryTitle", "title", "text", "name"}
	imdbYearKeys  = []string{"releaseYear", "year", "startYear"}
)

// imdbTVTitleTypes is IMDb's episodic title-type set, normalised (no spaces or
// underscores, lower case) before lookup.
var imdbTVTitleTypes = map[string]struct{}{
	"tvseries":     {},
	"tvminiseries": {},
	"tvepisode":    {},
	"tvspecial":    {},
	"tvshort":      {},
}

var (
	imdbIDPattern           = regexp.MustCompile(`^tt\d{7,9}$`)
	imdbIDAnywherePattern   = regexp.MustCompile(`tt\d{7,9}`)
	imdbNextDataPattern     = regexp.MustCompile(`(?s)<script id="__NEXT_DATA__"[^>]*>(.*?)</script>`)
	imdbJSONScriptPattern   = regexp.MustCompile(`(?s)<script[^>]+type="application/(?:ld\+)?json"[^>]*>(.*?)</script>`)
	imdbInitialStatePattern = regexp.MustCompile(`(?s)IMDbReactInitialState[^=]*=\s*(\{.*?\});\s*</script>`)
)

// Cool-down state is package-wide, mirroring the Python module global: one
// challenge suppresses direct fetches for every list for half an hour.
var (
	imdbBlockedMu    stdsync.Mutex
	imdbBlockedUntil time.Time
)

// imdbCoolingDown reports the remaining cool-down relative to now.
func imdbCoolingDown(now time.Time) (time.Duration, bool) {
	imdbBlockedMu.Lock()
	defer imdbBlockedMu.Unlock()
	if now.Before(imdbBlockedUntil) {
		return imdbBlockedUntil.Sub(now), true
	}
	return 0, false
}

// imdbBlock starts the cool-down from now.
func imdbBlock(now time.Time) {
	imdbBlockedMu.Lock()
	imdbBlockedUntil = now.Add(imdbBackoffDuration)
	imdbBlockedMu.Unlock()
}

// resetIMDbCooldown clears package cool-down state; tests use it to isolate.
func resetIMDbCooldown() {
	imdbBlockedMu.Lock()
	imdbBlockedUntil = time.Time{}
	imdbBlockedMu.Unlock()
}

// resolveIMDbURL turns a list ID, chart name or URL into a full IMDb URL.
// isChart is kept for parity with Python; the HTTP route does not need it.
func resolveIMDbURL(listID string) (url string, isChart bool, err error) {
	if strings.HasPrefix(listID, "http://") || strings.HasPrefix(listID, "https://") {
		url = strings.TrimRight(listID, "/")
		switch {
		case strings.Contains(url, "/chart/"):
			return url, true, nil
		case strings.Contains(url, "/list/") || strings.Contains(url, "/user/"):
			return url, false, nil
		default:
			return "", false, fmt.Errorf("%w: invalid IMDb URL format", ErrInvalidListID)
		}
	}

	switch listID {
	case "top", "boxoffice", "moviemeter", "tvmeter":
		return "https://www.imdb.com/chart/" + listID, true, nil
	}
	if strings.HasPrefix(listID, "ls") {
		return "https://www.imdb.com/list/" + listID, false, nil
	}
	if strings.HasPrefix(listID, "ur") {
		return "https://www.imdb.com/user/" + listID + "/watchlist", false, nil
	}
	return "", false, fmt.Errorf("%w: invalid IMDb list ID format", ErrInvalidListID)
}

// Fetch resolves listID, fetches the page once and parses its embedded JSON.
//
// Outcomes:
//   - a non-empty list yields its items in document order;
//   - an explicitly empty list yields an empty, non-nil slice;
//   - IMDb's not-found page wraps ErrNotFound;
//   - an AWS WAF challenge (status 202, x-amzn-waf-action: challenge, or a
//     challenge body) and the short-body bot check wrap ErrImdbBlocked and
//     start the cool-down;
//   - any other failed request is an HTTP/network error and also backs off.
//
// There is no browser fallback: a caller that sees ErrImdbBlocked should treat
// IMDb as temporarily unavailable rather than retry immediately.
func (i *IMDb) Fetch(ctx context.Context, listID string) ([]sync.Item, error) {
	url, _, err := resolveIMDbURL(listID)
	if err != nil {
		return nil, err
	}

	now := i.now()
	if remaining, cooling := imdbCoolingDown(now); cooling {
		coolingErr := fmt.Errorf(
			"%w: IMDb direct fetch is cooling down for %s after a bot challenge",
			ErrImdbBlocked, remaining.Round(time.Second),
		)
		if i.browser != nil {
			return i.fetchViaBrowser(ctx, url, coolingErr)
		}
		return nil, coolingErr
	}

	body, err := i.get(ctx, url)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		// Python backs off after every failed direct fetch, successful
		// requests aside; preserve that so a blocked IP is not hammered.
		imdbBlock(now)
		if i.browser != nil && errors.Is(err, ErrImdbBlocked) {
			return i.fetchViaBrowser(ctx, url, err)
		}
		return nil, err
	}

	state := imdbPageState(body)
	if state == imdbStateNotFound {
		return nil, fmt.Errorf("%w: IMDb list not found: %s", ErrNotFound, url)
	}

	entries := imdbTitlesFromHTML(body)
	if state == imdbStateEmpty {
		return []sync.Item{}, nil
	}
	if len(entries) == 0 {
		// Python falls back to the browser here; without one this is a
		// parse failure worth backing off from.
		imdbBlock(now)
		return nil, fmt.Errorf("IMDb direct fetch recovered no titles from %s", url)
	}

	return imdbItems(entries), nil
}

// imdbItems converts parsed entries to the sync pipeline's item shape.
func imdbItems(entries []*imdbEntry) []sync.Item {
	items := make([]sync.Item, 0, len(entries))
	for _, entry := range entries {
		items = append(items, sync.Item{
			Title:     entry.title,
			MediaType: entry.mediaType,
			Year:      entry.year,
			IMDBID:    stringPtr(entry.imdbID),
		})
	}
	return items
}

// get performs the one GET, applying the WAF and interstitial checks in the
// same order as Python: WAF first, then the short-body/no-ID sanity rule.
func (i *IMDb) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("IMDb direct fetch failed for %s: %w", url, err)
	}
	req.Header.Set("User-Agent", imdbUserAgent)
	req.Header.Set("Accept", imdbAccept)
	req.Header.Set("Accept-Language", imdbAcceptLanguage)

	// No explicit Accept-Encoding: net/http asks for gzip and decodes it
	// transparently, so body is always the decoded page.
	resp, err := i.http.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("IMDb direct fetch failed for %s: %w", url, err)
	}
	body, err := responseBody(resp)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("IMDb direct fetch failed for %s: %w", url, err)
	}

	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusAccepted {
			return nil, imdbWAFError(url, resp, body)
		}
		return nil, newHTTPError("imdb", resp.StatusCode, ErrUnexpectedStatus,
			"IMDb direct fetch returned HTTP %d for %s", resp.StatusCode, url)
	}
	if imdbIsChallenge(resp, body) {
		return nil, imdbWAFError(url, resp, body)
	}
	if len(body) < imdbInterstitialMax && !imdbIDAnywherePattern.Match(body) {
		return nil, fmt.Errorf(
			"%w: IMDb answered %s with HTTP 200, %d bytes and no title IDs (bot-check interstitial)",
			ErrImdbBlocked, url, len(body),
		)
	}
	return body, nil
}

// imdbIsChallenge reports whether a 200 response is an AWS WAF challenge.
func imdbIsChallenge(resp *http.Response, body []byte) bool {
	if strings.EqualFold(strings.TrimSpace(resp.Header.Get("X-Amzn-Waf-Action")), "challenge") {
		return true
	}
	lower := bytes.ToLower(body)
	return bytes.Contains(lower, []byte("awswaf")) ||
		bytes.Contains(lower, []byte("awswafintegration")) ||
		bytes.Contains(lower, []byte("gokuprops"))
}

// imdbWAFError builds the sentinel error for a WAF response.
func imdbWAFError(url string, resp *http.Response, body []byte) error {
	return fmt.Errorf(
		"%w: IMDb served an AWS WAF challenge (HTTP %d, x-amzn-waf-action=%q, %d bytes) for %s",
		ErrImdbBlocked, resp.StatusCode, resp.Header.Get("X-Amzn-Waf-Action"), len(body), url,
	)
}

// imdbPageState classifies a page as content, empty, missing or unknown.
//
// The embedded list metadata is authoritative: IMDb renders an empty list
// without a list container, so only list.items.total distinguishes empty from a
// genuine rendering failure. The not-found phrase is the fallback Python uses.
func imdbPageState(html []byte) string {
	if len(html) == 0 {
		return imdbStateUnknown
	}
	for _, block := range imdbEmbeddedJSON(html) {
		if total, ok := imdbListTotal(block, 0); ok {
			if total == 0 {
				return imdbStateEmpty
			}
			return imdbStateContent
		}
	}

	text := strings.ToLower(string(html))
	if strings.Contains(text, "the requested url was not found on our server") ||
		strings.Contains(text, "requested url was not found") {
		return imdbStateNotFound
	}
	return imdbStateUnknown
}

// imdbListTotal finds the first list.items.total in a JSON tree.
func imdbListTotal(node *imdbJSONValue, depth int) (int, bool) {
	if node == nil || depth > imdbListMetaMaxDepth {
		return 0, false
	}
	switch node.kind {
	case imdbJSONObject:
		if list, ok := node.member("list"); ok && list.kind == imdbJSONObject {
			if items, ok := list.member("items"); ok && items.kind == imdbJSONObject {
				if total, ok := items.member("total"); ok && total.kind == imdbJSONNumber {
					if value, err := total.number.Int64(); err == nil {
						return int(value), true
					}
				}
			}
		}
		for _, member := range node.object {
			if total, ok := imdbListTotal(member.value, depth+1); ok {
				return total, true
			}
		}
	case imdbJSONArray:
		for _, child := range node.array {
			if total, ok := imdbListTotal(child, depth+1); ok {
				return total, true
			}
		}
	}
	return 0, false
}

// imdbTitlesFromHTML pulls every title out of the JSON IMDb embeds in a page.
// Entries keep first-seen document order.
func imdbTitlesFromHTML(html []byte) []*imdbEntry {
	if len(html) == 0 {
		return nil
	}
	found := newIMDBFound()
	for _, block := range imdbEmbeddedJSON(html) {
		found.walk(block, 0)
	}
	entries := make([]*imdbEntry, 0, len(found.order))
	for _, id := range found.order {
		entries = append(entries, found.entries[id])
	}
	return entries
}

// imdbEmbeddedJSON returns every parseable JSON document embedded in the page:
// __NEXT_DATA__, application/json and application/ld+json scripts, and the
// legacy IMDbReactInitialState assignment.
func imdbEmbeddedJSON(html []byte) []*imdbJSONValue {
	if len(html) == 0 {
		return nil
	}
	var rawBlocks [][]byte
	if match := imdbNextDataPattern.FindSubmatch(html); match != nil {
		rawBlocks = append(rawBlocks, match[1])
	}
	for _, match := range imdbJSONScriptPattern.FindAllSubmatch(html, -1) {
		rawBlocks = append(rawBlocks, match[1])
	}
	if match := imdbInitialStatePattern.FindSubmatch(html); match != nil {
		rawBlocks = append(rawBlocks, match[1])
	}

	blocks := make([]*imdbJSONValue, 0, len(rawBlocks))
	for _, raw := range rawBlocks {
		if value, ok := decodeIMDbJSON(raw); ok {
			blocks = append(blocks, value)
		}
	}
	return blocks
}

// imdbFound collects title entries in first-seen order with a map for merging.
type imdbFound struct {
	order   []string
	entries map[string]*imdbEntry
}

func newIMDBFound() *imdbFound {
	return &imdbFound{entries: make(map[string]*imdbEntry)}
}

// imdbEntry is one collected title.
type imdbEntry struct {
	title     string
	imdbID    string
	mediaType string
	year      *int
}

// walk collects every object that carries an IMDb ID, wherever it sits.
func (f *imdbFound) walk(node *imdbJSONValue, depth int) {
	if node == nil || depth > imdbWalkMaxDepth {
		return
	}

	switch node.kind {
	case imdbJSONArray:
		for _, child := range node.array {
			f.walk(child, depth+1)
		}
		return
	case imdbJSONObject:
		// Handled below.
	default:
		return
	}

	imdbID := ""
	for _, key := range imdbIDKeys {
		if value, ok := node.member(key); ok {
			if text, ok := value.asString(); ok && imdbIDPattern.MatchString(text) {
				imdbID = text
				break
			}
		}
	}

	if imdbID != "" {
		title := imdbFirstString(node, imdbTitleKeys)
		year := imdbFirstYear(node)
		mediaType := imdbMediaTypeFromNode(node)

		existing, seen := f.entries[imdbID]
		// Keep the richest record for an ID: a bare reference seen first is
		// replaced by a later full node; otherwise only a missing year is
		// filled in, exactly as the Python merge does.
		if !seen || (title != "" && existing.title == "") {
			if !seen {
				f.order = append(f.order, imdbID)
			}
			f.entries[imdbID] = &imdbEntry{
				title:     title,
				imdbID:    imdbID,
				mediaType: mediaType,
				year:      year,
			}
		} else if year != nil && existing.year == nil {
			existing.year = year
		}
	}

	for _, member := range node.object {
		f.walk(member.value, depth+1)
	}
}

// imdbFirstString reads the first usable display string, unwrapping IMDb's
// habit of nesting it one level down ({"titleText": {"text": "..."}}).
func imdbFirstString(node *imdbJSONValue, keys []string) string {
	if node == nil || node.kind != imdbJSONObject {
		return ""
	}
	for _, key := range keys {
		value, ok := node.member(key)
		if !ok {
			continue
		}
		if text, ok := value.asString(); ok {
			if trimmed := strings.TrimSpace(text); trimmed != "" {
				return trimmed
			}
		}
		if value.kind == imdbJSONObject {
			for _, inner := range []string{"text", "value", "title"} {
				nested, ok := value.member(inner)
				if !ok {
					continue
				}
				if text, ok := nested.asString(); ok {
					if trimmed := strings.TrimSpace(text); trimmed != "" {
						return trimmed
					}
				}
			}
		}
	}
	return ""
}

// imdbFirstYear reads a release year, accepting numbers, "1994–2004" strings
// and IMDb's nested year objects.
func imdbFirstYear(node *imdbJSONValue) *int {
	if node == nil || node.kind != imdbJSONObject {
		return nil
	}
	for _, key := range imdbYearKeys {
		value, ok := node.member(key)
		if !ok {
			continue
		}
		if year, ok := imdbYearFromValue(value); ok {
			return intPtr(year)
		}
	}
	return nil
}

func imdbYearFromValue(value *imdbJSONValue) (int, bool) {
	if value == nil {
		return 0, false
	}
	switch value.kind {
	case imdbJSONNumber:
		// Python requires an int in 1800..2200; a fractional JSON number is
		// a float there and is rejected, which Int64 reproduces.
		if year, err := value.number.Int64(); err == nil && year > 1800 && year < 2200 {
			return int(year), true
		}
	case imdbJSONString:
		if year, ok := imdbYearPrefix(value.text); ok {
			return year, true
		}
	case imdbJSONObject:
		for _, inner := range []string{"year", "text", "value"} {
			nested, ok := value.member(inner)
			if !ok {
				continue
			}
			if year, ok := imdbYearFromValue(nested); ok {
				return year, true
			}
		}
	}
	return 0, false
}

// imdbYearPrefix mirrors Python's value[:4].isdigit() then int(): the first
// four characters, all digits. No 1800..2200 bound applies on this path.
func imdbYearPrefix(text string) (int, bool) {
	prefix := text
	if len(prefix) > 4 {
		prefix = prefix[:4]
	}
	if prefix == "" {
		return 0, false
	}
	for _, char := range prefix {
		if char < '0' || char > '9' {
			return 0, false
		}
	}
	year, err := strconv.Atoi(prefix)
	if err != nil {
		return 0, false
	}
	return year, true
}

// imdbMediaTypeFromNode classifies a node as tv or movie, defaulting to movie.
func imdbMediaTypeFromNode(node *imdbJSONValue) string {
	if node == nil || node.kind != imdbJSONObject {
		return "movie"
	}
	titleType, ok := node.member("titleType")
	if !ok {
		return "movie"
	}

	raw := ""
	switch titleType.kind {
	case imdbJSONString:
		raw = titleType.text
	case imdbJSONObject:
		if isSeries, ok := titleType.member("isSeries"); ok &&
			isSeries.kind == imdbJSONBool && isSeries.truth {
			return "tv"
		}
		if id, ok := titleType.member("id"); ok {
			if text, ok := id.asString(); ok {
				raw = text
			}
		}
		if raw == "" {
			if text, ok := titleType.member("text"); ok {
				if value, ok := text.asString(); ok {
					raw = value
				}
			}
		}
	}

	normalized := strings.ToLower(strings.NewReplacer(" ", "", "_", "").Replace(raw))
	if _, ok := imdbTVTitleTypes[normalized]; ok {
		return "tv"
	}
	return "movie"
}

// imdbJSONKind is the kind of an ordered JSON value.
type imdbJSONKind uint8

const (
	imdbJSONNull imdbJSONKind = iota
	imdbJSONObject
	imdbJSONArray
	imdbJSONString
	imdbJSONNumber
	imdbJSONBool
)

// imdbJSONValue is an order-preserving JSON value. encoding/json decodes
// objects into maps, which lose key order; the walker promises document order,
// so objects keep their members as a slice.
type imdbJSONValue struct {
	kind   imdbJSONKind
	object []imdbJSONMember
	array  []*imdbJSONValue
	text   string
	number json.Number
	truth  bool
}

type imdbJSONMember struct {
	key   string
	value *imdbJSONValue
}

// member returns the first value for key.
func (v *imdbJSONValue) member(key string) (*imdbJSONValue, bool) {
	if v == nil || v.kind != imdbJSONObject {
		return nil, false
	}
	for _, member := range v.object {
		if member.key == key {
			return member.value, true
		}
	}
	return nil, false
}

// asString returns the value when it is a JSON string.
func (v *imdbJSONValue) asString() (string, bool) {
	if v == nil || v.kind != imdbJSONString {
		return "", false
	}
	return v.text, true
}

// decodeIMDbJSON parses one embedded document, preserving object order.
func decodeIMDbJSON(data []byte) (*imdbJSONValue, bool) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := decodeIMDbJSONValue(decoder)
	if err != nil {
		return nil, false
	}
	// Reject trailing content, as Python's json.loads does.
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return value, true
}

func decodeIMDbJSONValue(decoder *json.Decoder) (*imdbJSONValue, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	return imdbJSONValueFromToken(decoder, token)
}

func imdbJSONValueFromToken(decoder *json.Decoder, token json.Token) (*imdbJSONValue, error) {
	switch typed := token.(type) {
	case json.Delim:
		switch typed {
		case '{':
			node := &imdbJSONValue{kind: imdbJSONObject}
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyToken.(string)
				if !ok {
					return nil, fmt.Errorf("JSON object key is not a string")
				}
				value, err := decodeIMDbJSONValue(decoder)
				if err != nil {
					return nil, err
				}
				node.object = append(node.object, imdbJSONMember{key: key, value: value})
			}
			if _, err := decoder.Token(); err != nil {
				return nil, err
			}
			return node, nil
		case '[':
			node := &imdbJSONValue{kind: imdbJSONArray}
			for decoder.More() {
				value, err := decodeIMDbJSONValue(decoder)
				if err != nil {
					return nil, err
				}
				node.array = append(node.array, value)
			}
			if _, err := decoder.Token(); err != nil {
				return nil, err
			}
			return node, nil
		}
		return nil, fmt.Errorf("unexpected JSON delimiter %q", typed)
	case string:
		return &imdbJSONValue{kind: imdbJSONString, text: typed}, nil
	case json.Number:
		return &imdbJSONValue{kind: imdbJSONNumber, number: typed}, nil
	case bool:
		return &imdbJSONValue{kind: imdbJSONBool, truth: typed}, nil
	case nil:
		return &imdbJSONValue{kind: imdbJSONNull}, nil
	default:
		return nil, fmt.Errorf("unexpected JSON token %T", token)
	}
}
