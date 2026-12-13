package provider

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// resetCooldown isolates tests from the package-wide IMDb back-off.
func resetCooldown(t *testing.T) {
	t.Helper()
	resetIMDbCooldown()
	t.Cleanup(resetIMDbCooldown)
}

// nextDataHTML wraps payload in a __NEXT_DATA__ script.
func nextDataHTML(payload string) []byte {
	return []byte(`<html><head><script id="__NEXT_DATA__" type="application/json">` + payload + `</script></head></html>`)
}

// jsonScriptHTML wraps payload in a script of the given application type.
func jsonScriptHTML(scriptType, payload string) []byte {
	return []byte(`<html><head><script type="` + scriptType + `">` + payload + `</script></head></html>`)
}

// initialStateHTML wraps payload in the legacy IMDbReactInitialState assignment.
func initialStateHTML(payload string) []byte {
	return []byte(`<html><head><script>IMDbReactInitialState = ` + payload + `;</script></head></html>`)
}

// imdbPad is filler that pushes a page past the 20 000-byte sanity threshold
// without introducing a title id.
func imdbPad() string {
	return strings.Repeat("<!--imdb-test-padding--> ", 1000)
}

func paddedHTML(inner string) []byte {
	return []byte(inner + imdbPad())
}

func intPointer(value int) *int { return &value }

func TestResolveIMDbURL(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		wantURL string
		wantCh  bool
		wantErr bool
	}{
		{"chart url", "https://www.imdb.com/chart/top", "https://www.imdb.com/chart/top", true, false},
		{"chart url trailing slash", "https://www.imdb.com/chart/boxoffice/", "https://www.imdb.com/chart/boxoffice", true, false},
		{"list url", "https://www.imdb.com/list/ls123456789", "https://www.imdb.com/list/ls123456789", false, false},
		{"list url trailing slash", "http://www.imdb.com/list/ls123456789/", "http://www.imdb.com/list/ls123456789", false, false},
		{"user watchlist url", "https://www.imdb.com/user/ur123456789/watchlist", "https://www.imdb.com/user/ur123456789/watchlist", false, false},
		{"top shortcut", "top", "https://www.imdb.com/chart/top", true, false},
		{"boxoffice shortcut", "boxoffice", "https://www.imdb.com/chart/boxoffice", true, false},
		{"moviemeter shortcut", "moviemeter", "https://www.imdb.com/chart/moviemeter", true, false},
		{"tvmeter shortcut", "tvmeter", "https://www.imdb.com/chart/tvmeter", true, false},
		{"ls id", "ls123456789", "https://www.imdb.com/list/ls123456789", false, false},
		{"ur id", "ur123456789", "https://www.imdb.com/user/ur123456789/watchlist", false, false},
		{"unknown word", "best-of-2024", "", false, true},
		{"unknown url", "https://example.com/foo", "", false, true},
		{"empty", "", "", false, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotURL, gotChart, err := resolveIMDbURL(test.in)
			if test.wantErr {
				if err == nil {
					t.Fatalf("resolveIMDbURL(%q) = %q, %v, want error", test.in, gotURL, gotChart)
				}
				if !errors.Is(err, ErrInvalidListID) {
					t.Fatalf("resolveIMDbURL(%q) error = %v, want ErrInvalidListID", test.in, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveIMDbURL(%q) error: %v", test.in, err)
			}
			if gotURL != test.wantURL || gotChart != test.wantCh {
				t.Errorf("resolveIMDbURL(%q) = (%q, %v), want (%q, %v)",
					test.in, gotURL, gotChart, test.wantURL, test.wantCh)
			}
		})
	}
}

func TestIMDbPageState(t *testing.T) {
	tests := []struct {
		name string
		html []byte
		want string
	}{
		{
			name: "content from __NEXT_DATA__",
			html: nextDataHTML(`{"props":{"pageProps":{"list":{"items":{"total":12}}}}}`),
			want: imdbStateContent,
		},
		{
			name: "empty from __NEXT_DATA__",
			html: nextDataHTML(`{"props":{"pageProps":{"list":{"items":{"total":0,"edges":[]}}}}}`),
			want: imdbStateEmpty,
		},
		{
			name: "content nested in array",
			html: nextDataHTML(`{"a":[{"b":[{"list":{"items":{"total":2}}}]}]}`),
			want: imdbStateContent,
		},
		{
			name: "content from ld+json",
			html: jsonScriptHTML("application/ld+json", `{"@graph":[{"list":{"items":{"total":5}}}]}`),
			want: imdbStateContent,
		},
		{
			name: "content from initial state",
			html: initialStateHTML(`{"meta":{"list":{"items":{"total":3}}}}`),
			want: imdbStateContent,
		},
		{
			name: "not found phrase",
			html: []byte(`<html><body>The requested URL was not found on our server.</body></html>`),
			want: imdbStateNotFound,
		},
		{
			name: "not found short phrase",
			html: []byte(`<html>requested url was not found</html>`),
			want: imdbStateNotFound,
		},
		{
			name: "unknown",
			html: []byte(`<html><body>nothing to see</body></html>`),
			want: imdbStateUnknown,
		},
		{
			name: "empty body",
			html: nil,
			want: imdbStateUnknown,
		},
		{
			name: "metadata wins over not-found text",
			html: nextDataHTML(`{"list":{"items":{"total":4}},"text":"requested url was not found"}`),
			want: imdbStateContent,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := imdbPageState(test.html); got != test.want {
				t.Errorf("imdbPageState() = %q, want %q", got, test.want)
			}
		})
	}
}

func assertIMDbEntries(t *testing.T, got, want []*imdbEntry) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d entries, want %d", len(got), len(want))
	}
	for index := range want {
		if got[index].imdbID != want[index].imdbID {
			t.Errorf("entry %d imdbID = %q, want %q", index, got[index].imdbID, want[index].imdbID)
		}
		if got[index].title != want[index].title {
			t.Errorf("entry %d title = %q, want %q", index, got[index].title, want[index].title)
		}
		if got[index].mediaType != want[index].mediaType {
			t.Errorf("entry %d mediaType = %q, want %q", index, got[index].mediaType, want[index].mediaType)
		}
		switch {
		case want[index].year == nil && got[index].year != nil:
			t.Errorf("entry %d year = %d, want nil", index, *got[index].year)
		case want[index].year != nil && got[index].year == nil:
			t.Errorf("entry %d year = nil, want %d", index, *want[index].year)
		case want[index].year != nil && *got[index].year != *want[index].year:
			t.Errorf("entry %d year = %d, want %d", index, *got[index].year, *want[index].year)
		}
	}
}

func TestIMDbTitlesFromHTML(t *testing.T) {
	tests := []struct {
		name string
		html []byte
		want []*imdbEntry
	}{
		{
			name: "next data chart shape",
			html: nextDataHTML(`{"props":{"pageProps":{"chartTitles":{"edges":[
				{"node":{"id":"tt0111161","titleText":{"text":"The Shawshank Redemption"},"releaseYear":{"year":1994},"titleType":{"id":"movie"}}},
				{"node":{"id":"tt0068646","titleText":{"text":"The Godfather"},"releaseYear":{"year":1972},"titleType":{"id":"movie"}}}
			]}}}}`),
			want: []*imdbEntry{
				{title: "The Shawshank Redemption", imdbID: "tt0111161", mediaType: "movie", year: intPointer(1994)},
				{title: "The Godfather", imdbID: "tt0068646", mediaType: "movie", year: intPointer(1972)},
			},
		},
		{
			name: "next data list shape with const",
			html: nextDataHTML(`{"props":{"pageProps":{"list":{"items":{"total":2,"edges":[
				{"node":{"const":"tt0133093","titleText":{"text":"The Matrix"},"releaseYear":{"year":1999},"titleType":{"id":"movie"}}},
				{"node":{"const":"tt0234215","titleText":{"text":"The Matrix Reloaded"},"releaseYear":{"year":2003},"titleType":{"id":"movie"}}}
			]}}}}}`),
			want: []*imdbEntry{
				{title: "The Matrix", imdbID: "tt0133093", mediaType: "movie", year: intPointer(1999)},
				{title: "The Matrix Reloaded", imdbID: "tt0234215", mediaType: "movie", year: intPointer(2003)},
			},
		},
		{
			name: "ld json with name and startYear string",
			html: jsonScriptHTML("application/ld+json", `{"@type":"ItemList","itemListElement":[
				{"item":{"id":"tt0306414","name":"The Wire","startYear":"2002–2008"}},
				{"item":{"id":"tt0903747","name":"Breaking Bad","startYear":2008}}
			]}`),
			want: []*imdbEntry{
				{title: "The Wire", imdbID: "tt0306414", mediaType: "movie", year: intPointer(2002)},
				{title: "Breaking Bad", imdbID: "tt0903747", mediaType: "movie", year: intPointer(2008)},
			},
		},
		{
			name: "initial state with tv variants and numeric strings",
			html: initialStateHTML(`{"titles":{
				"a":{"id":"tt0133093","title":"The Matrix","year":1999,"titleType":"tvSeries"},
				"b":{"id":"tt0234215","title":"Reloaded","year":"2003","titleType":{"id":"tv Mini Series"}}
			}}`),
			want: []*imdbEntry{
				{title: "The Matrix", imdbID: "tt0133093", mediaType: "tv", year: intPointer(1999)},
				{title: "Reloaded", imdbID: "tt0234215", mediaType: "tv", year: intPointer(2003)},
			},
		},
		{
			name: "nested title object is unwrapped and trimmed",
			html: nextDataHTML(`{"id":"tt0111161","originalTitleText":{"text":"  Original Title  "},"releaseYear":{"year":1994}}`),
			want: []*imdbEntry{
				{title: "Original Title", imdbID: "tt0111161", mediaType: "movie", year: intPointer(1994)},
			},
		},
		{
			name: "year nested inside text",
			html: nextDataHTML(`{"id":"tt0111161","title":"X","year":{"text":"1994–2004"}}`),
			want: []*imdbEntry{
				{title: "X", imdbID: "tt0111161", mediaType: "movie", year: intPointer(1994)},
			},
		},
		{
			name: "dedupe keeps first order and richest record",
			html: nextDataHTML(`{"list":{"items":{"total":3,"edges":[
				{"node":{"id":"tt0111161"}},
				{"node":{"id":"tt0111161","titleText":{"text":"The Shawshank Redemption"},"releaseYear":{"year":1994}}},
				{"node":{"id":"tt0111161","titleText":{"text":"Different"},"releaseYear":{"year":2000}}}
			]}}}`),
			want: []*imdbEntry{
				{title: "The Shawshank Redemption", imdbID: "tt0111161", mediaType: "movie", year: intPointer(1994)},
			},
		},
		{
			name: "dedupe merges a missing year into an existing title",
			html: nextDataHTML(`{"list":{"items":{"total":2,"edges":[
				{"node":{"id":"tt0111161","titleText":{"text":"The Shawshank Redemption"}}},
				{"node":{"id":"tt0111161","releaseYear":{"year":1994}}}
			]}}}`),
			want: []*imdbEntry{
				{title: "The Shawshank Redemption", imdbID: "tt0111161", mediaType: "movie", year: intPointer(1994)},
			},
		},
		{
			name: "rejects ids that are not tt plus 7 to 9 digits",
			html: nextDataHTML(`{"a":{"id":"tt123"},"b":{"id":"nm1234567"},"c":{"id":"tt1234567890"},"d":{"id":"tt12345678"}}`),
			want: []*imdbEntry{
				{title: "", imdbID: "tt12345678", mediaType: "movie", year: nil},
			},
		},
		{
			name: "parses every id key",
			html: nextDataHTML(`{"rows":[
				{"titleId":"tt0000001","title":"A"},
				{"tconst":"tt0000002","title":"B"},
				{"const":"tt0000003","title":"C"},
				{"id":"tt0000004","title":"D"}
			]}`),
			want: []*imdbEntry{
				{title: "A", imdbID: "tt0000001", mediaType: "movie", year: nil},
				{title: "B", imdbID: "tt0000002", mediaType: "movie", year: nil},
				{title: "C", imdbID: "tt0000003", mediaType: "movie", year: nil},
				{title: "D", imdbID: "tt0000004", mediaType: "movie", year: nil},
			},
		},
		{
			name: "titles are preserved in document order across blocks",
			html: []byte(`<html><script id="__NEXT_DATA__">{"id":"tt0000001","name":"First"}</script>` +
				`<script type="application/ld+json">{"id":"tt0000002","title":"Second"}</script></html>`),
			want: []*imdbEntry{
				{title: "First", imdbID: "tt0000001", mediaType: "movie", year: nil},
				{title: "Second", imdbID: "tt0000002", mediaType: "movie", year: nil},
			},
		},
		{
			name: "no json yields no entries",
			html: []byte(`<html><body>plain page</body></html>`),
			want: nil,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertIMDbEntries(t, imdbTitlesFromHTML(test.html), test.want)
		})
	}
}

func TestIMDbMediaTypeVariants(t *testing.T) {
	tests := []struct {
		name      string
		titleType string
		want      string
	}{
		{"tvseries", `"tvSeries"`, "tv"},
		{"tvminiseries", `"tvMiniSeries"`, "tv"},
		{"tvepisode", `"tvEpisode"`, "tv"},
		{"tvspecial", `"tvSpecial"`, "tv"},
		{"tvshort", `"tvShort"`, "tv"},
		{"spaces and underscores", `"TV_Mini Series"`, "tv"},
		{"dict id", `{"id":"tvSeries"}`, "tv"},
		{"dict isSeries", `{"id":"movie","isSeries":true}`, "tv"},
		{"movie", `"movie"`, "movie"},
		{"video", `"video"`, "movie"},
		{"missing", `null`, "movie"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			html := nextDataHTML(`{"id":"tt0111161","title":"X","titleType":` + test.titleType + `}`)
			entries := imdbTitlesFromHTML(html)
			if len(entries) != 1 {
				t.Fatalf("got %d entries, want 1", len(entries))
			}
			if entries[0].mediaType != test.want {
				t.Errorf("mediaType = %q, want %q", entries[0].mediaType, test.want)
			}
		})
	}
}

// contentPage is a representative list page with two titles.
const contentPage = `<html><head><script id="__NEXT_DATA__" type="application/json">` +
	`{"props":{"pageProps":{"list":{"items":{"total":2,"edges":[` +
	`{"node":{"id":"tt0111161","titleText":{"text":"The Shawshank Redemption"},"releaseYear":{"year":1994},"titleType":{"id":"movie"}}},` +
	`{"node":{"id":"tt0944947","titleText":{"text":"Game of Thrones"},"releaseYear":{"year":2011},"titleType":{"id":"tvSeries"}}}` +
	`]}}}}}` +
	`</script></head></html>`

func TestIMDbFetchContent(t *testing.T) {
	resetCooldown(t)

	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if got := r.Header.Get("User-Agent"); got != imdbUserAgent {
			t.Errorf("User-Agent = %q, want %q", got, imdbUserAgent)
		}
		if got := r.Header.Get("Accept"); got != imdbAccept {
			t.Errorf("Accept = %q, want %q", got, imdbAccept)
		}
		if got := r.Header.Get("Accept-Language"); got != imdbAcceptLanguage {
			t.Errorf("Accept-Language = %q, want %q", got, imdbAcceptLanguage)
		}
		if r.Method != http.MethodGet {
			t.Errorf("method = %q, want GET", r.Method)
		}
		_, _ = w.Write([]byte(contentPage))
	}))
	defer server.Close()

	items, err := NewIMDb(Options{HTTPClient: server.Client()}).Fetch(
		context.Background(), server.URL+"/list/ls123456789")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if requests != 1 {
		t.Errorf("requests = %d, want 1", requests)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	if items[0].Title != "The Shawshank Redemption" || items[0].MediaType != "movie" {
		t.Errorf("items[0] = %+v, want title/movie", items[0])
	}
	if items[0].Year == nil || *items[0].Year != 1994 {
		t.Errorf("items[0].Year = %v, want 1994", items[0].Year)
	}
	if items[0].IMDBID == nil || *items[0].IMDBID != "tt0111161" {
		t.Errorf("items[0].IMDBID = %v, want tt0111161", items[0].IMDBID)
	}
	if items[1].Title != "Game of Thrones" || items[1].MediaType != "tv" {
		t.Errorf("items[1] = %+v, want Game of Thrones/tv", items[1])
	}
}

func TestIMDbFetchEmptyList(t *testing.T) {
	resetCooldown(t)

	payload := nextDataHTML(`{"props":{"pageProps":{"list":{"items":{"total":0,"edges":[]}}}}}`)
	body := append(payload, []byte(imdbPad())...)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer server.Close()

	items, err := NewIMDb(Options{HTTPClient: server.Client()}).Fetch(
		context.Background(), server.URL+"/list/ls123456789")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if items == nil {
		t.Fatal("items = nil, want an empty, non-nil slice")
	}
	if len(items) != 0 {
		t.Errorf("got %d items, want 0", len(items))
	}
}

func TestIMDbFetchNotFound(t *testing.T) {
	resetCooldown(t)

	body := paddedHTML(`<html><body>The requested URL was not found on our server.</body></html>`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer server.Close()

	_, err := NewIMDb(Options{HTTPClient: server.Client()}).Fetch(
		context.Background(), server.URL+"/list/ls123456789")
	if err == nil {
		t.Fatal("Fetch error = nil, want ErrNotFound")
	}
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Fetch error = %v, want errors.Is ErrNotFound", err)
	}
}

func TestIMDbFetchUnknownPage(t *testing.T) {
	resetCooldown(t)

	body := paddedHTML(`<html><body>nothing useful here</body></html>`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer server.Close()

	_, err := NewIMDb(Options{HTTPClient: server.Client()}).Fetch(
		context.Background(), server.URL+"/list/ls123456789")
	if err == nil {
		t.Fatal("Fetch error = nil, want a parse error")
	}
	if errors.Is(err, ErrNotFound) {
		t.Errorf("Fetch error = %v, want a normal error, not ErrNotFound", err)
	}
}

func TestIMDbFetchWAFDetection(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name: "status 202",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusAccepted)
			},
		},
		{
			name: "challenge header",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("x-amzn-waf-action", "challenge")
				_, _ = w.Write([]byte(`<html>challenge</html>`))
			},
		},
		{
			name: "awswaf body",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`<html><script>window.awswaf = {}</script></html>`))
			},
		},
		{
			name: "AwsWafIntegration body",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`<html><script>AwsWafIntegration.check()</script></html>`))
			},
		},
		{
			name: "gokuProps body",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`<html><script>window.gokuProps = {}</script></html>`))
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetCooldown(t)
			server := httptest.NewServer(test.handler)
			defer server.Close()

			_, err := NewIMDb(Options{HTTPClient: server.Client()}).Fetch(
				context.Background(), server.URL+"/chart/top")
			if !errors.Is(err, ErrImdbBlocked) {
				t.Errorf("Fetch error = %v, want errors.Is ErrImdbBlocked", err)
			}
		})
	}
}

func TestIMDbFetchSanityRule(t *testing.T) {
	t.Run("short page without ids is a bot check", func(t *testing.T) {
		resetCooldown(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<html>too small</html>`))
		}))
		defer server.Close()

		_, err := NewIMDb(Options{HTTPClient: server.Client()}).Fetch(
			context.Background(), server.URL+"/list/ls123456789")
		if !errors.Is(err, ErrImdbBlocked) {
			t.Errorf("Fetch error = %v, want errors.Is ErrImdbBlocked", err)
		}
	})

	t.Run("short page with a title id is accepted", func(t *testing.T) {
		resetCooldown(t)
		body := nextDataHTML(`{"id":"tt0111161","title":"X"}`)
		if len(body) >= imdbInterstitialMax {
			t.Fatalf("test fixture is %d bytes, expected under %d", len(body), imdbInterstitialMax)
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(body)
		}))
		defer server.Close()

		items, err := NewIMDb(Options{HTTPClient: server.Client()}).Fetch(
			context.Background(), server.URL+"/list/ls123456789")
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if len(items) != 1 || items[0].IMDBID == nil || *items[0].IMDBID != "tt0111161" {
			t.Errorf("items = %+v, want one tt0111161", items)
		}
	})
}

func TestIMDbFetchNon200(t *testing.T) {
	resetCooldown(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "server error", http.StatusInternalServerError)
	}))
	defer server.Close()

	_, err := NewIMDb(Options{HTTPClient: server.Client()}).Fetch(
		context.Background(), server.URL+"/chart/top")
	if !errors.Is(err, ErrUnexpectedStatus) {
		t.Errorf("Fetch error = %v, want errors.Is ErrUnexpectedStatus", err)
	}
	if errors.Is(err, ErrImdbBlocked) {
		t.Errorf("Fetch error = %v, should not be ErrImdbBlocked", err)
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusInternalServerError {
		t.Errorf("Fetch error = %v, want *HTTPError with status 500", err)
	}
}

func TestIMDbFetchGzip(t *testing.T) {
	resetCooldown(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var compressed bytes.Buffer
		writer := gzip.NewWriter(&compressed)
		if _, err := writer.Write([]byte(contentPage)); err != nil {
			t.Errorf("gzip write: %v", err)
		}
		if err := writer.Close(); err != nil {
			t.Errorf("gzip close: %v", err)
		}
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(compressed.Bytes())
	}))
	defer server.Close()

	items, err := NewIMDb(Options{HTTPClient: server.Client()}).Fetch(
		context.Background(), server.URL+"/list/ls123456789")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 2 {
		t.Errorf("got %d items, want 2 from the gzip-decoded page", len(items))
	}
}

func TestIMDbCooldownUsesInjectedClock(t *testing.T) {
	resetCooldown(t)

	start := time.Date(2024, time.January, 1, 12, 0, 0, 0, time.UTC)
	clock := start

	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests == 1 {
			_, _ = w.Write([]byte(`<html><script>window.gokuProps = {}</script></html>`))
			return
		}
		_, _ = w.Write([]byte(contentPage))
	}))
	defer server.Close()

	provider := NewIMDb(Options{HTTPClient: server.Client()})
	provider.now = func() time.Time { return clock }

	// First call hits the WAF and starts the cool-down.
	if _, err := provider.Fetch(context.Background(), server.URL+"/chart/top"); !errors.Is(err, ErrImdbBlocked) {
		t.Fatalf("first Fetch error = %v, want ErrImdbBlocked", err)
	}
	if requests != 1 {
		t.Fatalf("requests = %d, want 1", requests)
	}

	// A call inside the window fails fast without a request.
	clock = start.Add(29 * time.Minute)
	_, err := provider.Fetch(context.Background(), server.URL+"/chart/top")
	if !errors.Is(err, ErrImdbBlocked) {
		t.Errorf("cool-down Fetch error = %v, want ErrImdbBlocked", err)
	}
	if !strings.Contains(err.Error(), "cooling down") {
		t.Errorf("cool-down error = %q, want it to mention cooling down", err)
	}
	if requests != 1 {
		t.Errorf("requests = %d after a cooled-down call, want 1", requests)
	}

	// Past the window the provider requests again.
	clock = start.Add(31 * time.Minute)
	items, err := provider.Fetch(context.Background(), server.URL+"/chart/top")
	if err != nil {
		t.Fatalf("post-cool-down Fetch: %v", err)
	}
	if requests != 2 {
		t.Errorf("requests = %d, want 2", requests)
	}
	if len(items) != 2 {
		t.Errorf("got %d items, want 2", len(items))
	}
}

func TestIMDbFetchCancellation(t *testing.T) {
	resetCooldown(t)

	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		_, _ = w.Write([]byte(contentPage))
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := NewIMDb(Options{HTTPClient: server.Client()}).Fetch(
		ctx, server.URL+"/user/ur123456789/watchlist")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Fetch error = %v, want context.Canceled", err)
	}
	if requests != 0 {
		t.Errorf("requests = %d, want 0 for a cancelled context", requests)
	}
}

func TestIMDbResolvesURLBeforeRequesting(t *testing.T) {
	resetCooldown(t)

	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		_, _ = w.Write([]byte(contentPage))
	}))
	defer server.Close()

	_, err := NewIMDb(Options{HTTPClient: server.Client()}).Fetch(context.Background(), "not-a-list")
	if !errors.Is(err, ErrInvalidListID) {
		t.Errorf("Fetch error = %v, want ErrInvalidListID", err)
	}
	if requests != 0 {
		t.Errorf("requests = %d, want 0 for an invalid id", requests)
	}
}

func TestIMDbRegistryRegistration(t *testing.T) {
	RegisterAll(Options{})
	if _, ok := Get("imdb"); !ok {
		t.Error(`Get("imdb") = false, want true`)
	}
	found := false
	for _, name := range Names() {
		if name == "imdb" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("Names() = %v, want it to include imdb", Names())
	}
}
