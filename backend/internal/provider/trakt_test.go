package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// newTraktForTest points a Trakt provider at srv.
func newTraktForTest(srv *httptest.Server, clientID string) *Trakt {
	provider := NewTrakt(Options{
		HTTPClient: srv.Client(),
		Settings: func(key string) string {
			if key == "trakt_client_id" {
				return clientID
			}
			return ""
		},
	})
	provider.baseURL = srv.URL
	return provider
}

const traktListPayload = `[
  {"type":"movie","movie":{"title":"Heat","year":1995,"ids":{"tmdb":949,"imdb":"tt0113277"}}},
  {"type":"show","show":{"title":"The Wire","year":2002,"ids":{"tmdb":1438,"imdb":"tt0306414"}}},
  {"type":"season","season":{"number":2},"show":{"title":"The Wire","year":2002,"ids":{"tmdb":1438,"imdb":"tt0306414"}}},
  {"type":"person","person":{"name":"Someone"}},
  {"type":"movie","movie":{"ids":{"tmdb":1}}}
]`

func TestTraktFetchParsesItemsAndHeaders(t *testing.T) {
	var gotPath string
	var gotHeaders http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotHeaders = r.Header.Clone()
		_, _ = w.Write([]byte(traktListPayload))
	}))
	defer srv.Close()

	items, err := newTraktForTest(srv, "client-id").Fetch(context.Background(), "https://trakt.tv/users/alice/lists/best")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if gotPath != "/users/alice/lists/best/items" {
		t.Errorf("path = %q, want /users/alice/lists/best/items", gotPath)
	}
	if got := gotHeaders.Get("trakt-api-version"); got != "2" {
		t.Errorf("trakt-api-version = %q, want 2", got)
	}
	if got := gotHeaders.Get("trakt-api-key"); got != "client-id" {
		t.Errorf("trakt-api-key = %q, want client-id", got)
	}
	if got := gotHeaders.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}

	if len(items) != 3 {
		t.Fatalf("got %d items, want 3 (person and untitled movie skipped)", len(items))
	}
	movie := items[0]
	if movie.Title != "Heat" || movie.MediaType != "movie" || movie.Year == nil || *movie.Year != 1995 {
		t.Errorf("movie = %+v, want Heat/1995/movie", movie)
	}
	if movie.TMDBID == nil || *movie.TMDBID != "949" || movie.IMDBID == nil || *movie.IMDBID != "tt0113277" {
		t.Errorf("movie ids = %v/%v", movie.TMDBID, movie.IMDBID)
	}

	season := items[2]
	if season.MediaType != "tv" || season.SeasonNumber == nil || *season.SeasonNumber != 2 {
		t.Errorf("season = %+v, want tv with season 2", season)
	}
	if season.Title != "The Wire" {
		t.Errorf("season title = %q, want The Wire", season.Title)
	}
}

func TestTraktStatusMapping(t *testing.T) {
	tests := []struct {
		status  int
		wantErr error
		wantMsg string
	}{
		{http.StatusNotFound, ErrNotFound, "Trakt list not found: 1234."},
		{http.StatusUnauthorized, ErrAuth, "Trakt API authentication failed"},
		{http.StatusInternalServerError, ErrUnexpectedStatus, "Trakt API error"},
	}
	for _, test := range tests {
		t.Run(http.StatusText(test.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(test.status)
			}))
			defer srv.Close()

			_, err := newTraktForTest(srv, "client-id").Fetch(context.Background(), "1234")
			if err == nil {
				t.Fatal("Fetch = nil error, want error")
			}
			if !errors.Is(err, test.wantErr) {
				t.Errorf("error = %v, want %v", err, test.wantErr)
			}
			if !strings.Contains(err.Error(), test.wantMsg) {
				t.Errorf("error = %q, want it to contain %q", err.Error(), test.wantMsg)
			}
			if httpErr, ok := err.(*HTTPError); ok && httpErr.StatusCode != test.status {
				t.Errorf("status = %d, want %d", httpErr.StatusCode, test.status)
			}
		})
	}
}

func TestTraktMissingClientIDDoesNotRequest(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	_, err := newTraktForTest(srv, "").Fetch(context.Background(), "1234")
	if err == nil {
		t.Fatal("Fetch = nil error, want error")
	}
	if !errors.Is(err, ErrInvalidListID) {
		t.Errorf("error = %v, want ErrInvalidListID", err)
	}
	if called {
		t.Error("a request was made without a client ID")
	}
}

func TestTraktInvalidIdentifierNoRequest(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	_, err := newTraktForTest(srv, "client-id").Fetch(context.Background(), "not a list")
	if !errors.Is(err, ErrInvalidListID) {
		t.Errorf("error = %v, want ErrInvalidListID", err)
	}
	if called {
		t.Error("a request was made for an invalid identifier")
	}
}

func TestTraktNonListPayloadIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer srv.Close()

	_, err := newTraktForTest(srv, "client-id").Fetch(context.Background(), "1234")
	if !errors.Is(err, ErrInvalidListID) {
		t.Errorf("error = %v, want ErrInvalidListID", err)
	}
}
