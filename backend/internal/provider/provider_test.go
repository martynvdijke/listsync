package provider

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/tmdb"
)

// fakeMetadata is a controllable Metadata for tests.
type fakeMetadata struct {
	available  bool
	getYear    func(ctx context.Context, tmdbID int, imdbID, mediaType string) (*int, error)
	searchBy   func(ctx context.Context, title string, year *int, mediaType string) (*tmdb.Found, error)
	yearCalls  []string
	searchHits []string
}

func (f *fakeMetadata) Available() bool { return f.available }

func (f *fakeMetadata) GetYear(ctx context.Context, tmdbID int, imdbID, mediaType string) (*int, error) {
	f.yearCalls = append(f.yearCalls, imdbID)
	if f.getYear != nil {
		return f.getYear(ctx, tmdbID, imdbID, mediaType)
	}
	return nil, nil
}

func (f *fakeMetadata) SearchByTitle(ctx context.Context, title string, year *int, mediaType string) (*tmdb.Found, error) {
	f.searchHits = append(f.searchHits, title)
	if f.searchBy != nil {
		return f.searchBy(ctx, title, year, mediaType)
	}
	return nil, nil
}

func TestRegistryGetAndNames(t *testing.T) {
	RegisterAll(Options{Settings: func(string) string { return "" }})

	want := []string{"anilist", "collections", "imdb", "simkl", "stevenlu", "trakt", "trakt_special"}
	for _, name := range want {
		if _, ok := Get(name); !ok {
			t.Errorf("Get(%q) = false, want true", name)
		}
	}
	if got := Names(); !reflect.DeepEqual(got, want) {
		t.Errorf("Names() = %v, want %v", got, want)
	}
	if got := Names(); !reflect.DeepEqual(got, want) {
		t.Errorf("Names() second call = %v, want stable %v", got, want)
	}
	if _, ok := Get("letterboxd"); ok {
		t.Error("Get(letterboxd) = true, want false (not ported in this lane)")
	}
}

func TestParseTraktListURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"watchlist", "https://trakt.tv/users/alice/watchlist", "/users/alice/watchlist"},
		{"watchlist with query", "https://trakt.tv/users/alice/watchlist?ref=1", "/users/alice/watchlist"},
		{"watchlist trailing slash", "https://trakt.tv/users/alice/watchlist/", "/users/alice/watchlist"},
		{"user list", "https://trakt.tv/users/alice/lists/best-of", "/users/alice/lists/best-of/items"},
		{"user list trailing slash", "https://trakt.tv/users/alice/lists/best-of/", "/users/alice/lists/best-of/items"},
		{"user list with query", "https://trakt.tv/users/alice/lists/best-of?x=1", "/users/alice/lists/best-of/items"},
		{"numeric list url", "https://trakt.tv/lists/1234", "/lists/1234/items"},
		{"numeric id", "1234", "/lists/1234/items"},
		{"http watchlist", "http://trakt.tv/users/bob/watchlist", "/users/bob/watchlist"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseTraktListURL(test.in)
			if err != nil {
				t.Fatalf("parseTraktListURL(%q) error: %v", test.in, err)
			}
			if got != test.want {
				t.Errorf("parseTraktListURL(%q) = %q, want %q", test.in, got, test.want)
			}
		})
	}

	for _, bad := range []string{"not-a-list", "https://trakt.tv/about", "https://trakt.tv/users/x"} {
		if _, err := parseTraktListURL(bad); err == nil {
			t.Errorf("parseTraktListURL(%q) = nil error, want error", bad)
		}
	}
}

func TestParseSpecialListURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"trending movies", "trending:movies", "/movies/trending"},
		{"movie singular", "popular:movie", "/movies/popular"},
		{"shows", "anticipated:shows", "/shows/anticipated"},
		{"tv alias", "watched:tv", "/shows/watched"},
		{"movie url", "https://trakt.tv/movies/boxoffice", "/movies/boxoffice"},
		{"show url trailing slash", "https://trakt.tv/shows/trending/", "/shows/trending"},
		{"unknown list type allowed", "whatever:movies", "/movies/whatever"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseSpecialListURL(test.in)
			if err != nil {
				t.Fatalf("parseSpecialListURL(%q) error: %v", test.in, err)
			}
			if got != test.want {
				t.Errorf("parseSpecialListURL(%q) = %q, want %q", test.in, got, test.want)
			}
		})
	}

	badInputs := []string{
		"trending:pods",         // invalid media type
		"trending:movies:extra", // too many parts
		"https://trakt.tv/movies/unknown",
		"https://trakt.tv/shows/boxoffice", // boxoffice is movies-only
		"nonsense",
	}
	for _, bad := range badInputs {
		if _, err := parseSpecialListURL(bad); err == nil {
			t.Errorf("parseSpecialListURL(%q) = nil error, want error", bad)
		}
	}
}

func TestParseAniListURL(t *testing.T) {
	tests := []struct {
		name       string
		in         string
		wantUser   string
		wantStatus string
	}{
		{"full url", "https://anilist.co/user/demo/animelist", "demo", ""},
		{"status planning", "https://anilist.co/user/demo/animelist/Planning", "demo", "PLANNING"},
		{"status watching", "https://anilist.co/user/demo/animelist/watching", "demo", "WATCHING"},
		{"status completed", "https://anilist.co/user/demo/animelist/completed", "demo", "COMPLETED"},
		{"status paused", "https://anilist.co/user/demo/animelist/Paused", "demo", "PAUSED"},
		{"status dropped", "https://anilist.co/user/demo/animelist/dropped", "demo", "DROPPED"},
		{"unknown status capitalized", "https://anilist.co/user/demo/animelist/customLIST", "demo", "Customlist"},
		{"www", "https://www.anilist.co/user/demo/animelist", "demo", ""},
		{"http", "http://anilist.co/user/demo/animelist", "demo", ""},
		{"username", "demo", "demo", ""},
		{"username dashes", "demo-user_1", "demo-user_1", ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseAniListURL(test.in)
			if err != nil {
				t.Fatalf("parseAniListURL(%q) error: %v", test.in, err)
			}
			if got.Username != test.wantUser || got.Status != test.wantStatus {
				t.Errorf("parseAniListURL(%q) = %+v, want username %q status %q",
					test.in, got, test.wantUser, test.wantStatus)
			}
		})
	}

	for _, bad := range []string{"https://anilist.co/user/demo", "bad name!", ""} {
		if _, err := parseAniListURL(bad); err == nil {
			t.Errorf("parseAniListURL(%q) = nil error, want error", bad)
		}
	}
}

func TestStevenLuURLResolution(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", "https://s3.amazonaws.com/popular-movies/movies.json"},
		{"stevenlu", "https://s3.amazonaws.com/popular-movies/movies.json"},
		{"https://example.com/list.json", "https://example.com/list.json"},
		{"http://example.com/list.json", "http://example.com/list.json"},
		{"movies-metacritic-min70.json", "https://movies.stevenlu.com/movies-metacritic-min70.json"},
		{"top250", "https://movies.stevenlu.com/top250.json"},
	}
	for _, test := range tests {
		if got := stevenLuURL(test.in); got != test.want {
			t.Errorf("stevenLuURL(%q) = %q, want %q", test.in, got, test.want)
		}
	}
}

func TestInvalidListIDMessageAndSentinel(t *testing.T) {
	err := invalidListID("Invalid format: %s", "x")
	if !strings.Contains(err.Error(), "Invalid format: x") {
		t.Errorf("message = %q, want it to contain the Python text", err.Error())
	}
	if !errors.Is(err, ErrInvalidListID) {
		t.Error("expected ErrInvalidListID to be wrapped")
	}
}
