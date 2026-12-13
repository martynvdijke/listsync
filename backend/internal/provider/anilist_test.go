package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/tmdb"
)

const aniListPayload = `{
  "data": {"MediaListCollection": {"lists": [
    {"name": "Watching", "status": "CURRENT", "isCustomList": false, "entries": [
      {"id": 1, "status": "CURRENT", "media": {
        "id": 10, "idMal": 20,
        "title": {"english": "Attack on Titan", "romaji": "Shingeki no Kyojin"},
        "startDate": {"year": 2013}}},
      {"id": 2, "status": "PLANNING", "media": {
        "id": 11, "title": {"romaji": "Only Romaji"},
        "startDate": {"year": 2015}}}
    ]},
    {"name": "Custom", "status": null, "isCustomList": true, "entries": [
      {"id": 3, "status": "CURRENT", "media": {
        "id": 12, "title": {"english": "Custom Show", "romaji": "Custom"},
        "startDate": {"year": 2020}}},
      {"id": 4, "status": "COMPLETED", "media": {
        "id": 13, "title": {"english": "Done"}, "startDate": {"year": 2010}}}
    ]}
  ]}}
}`

func TestAniListFetch(t *testing.T) {
	var captured struct {
		Query     string            `json:"query"`
		Variables map[string]string `json:"variables"`
	}
	contentType := ""
	method := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		contentType = r.Header.Get("Content-Type")
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_, _ = w.Write([]byte(aniListPayload))
	}))
	defer srv.Close()

	meta := &fakeMetadata{
		available: true,
		searchBy: func(_ context.Context, title string, year *int, mediaType string) (*tmdb.Found, error) {
			if mediaType != "tv" {
				t.Errorf("SearchByTitle mediaType = %q, want tv", mediaType)
			}
			switch title {
			case "Attack on Titan":
				return &tmdb.Found{TMDBID: 500, MediaType: "tv"}, nil
			case "Only Romaji":
				return &tmdb.Found{TMDBID: 501, MediaType: "tv"}, nil
			case "Custom Show":
				return &tmdb.Found{TMDBID: 502, MediaType: "tv"}, nil
			default:
				return nil, nil
			}
		},
	}

	provider := NewAniList(Options{HTTPClient: srv.Client(), TMDB: meta})
	provider.baseURL = srv.URL

	items, err := provider.Fetch(context.Background(), "demo")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if method != http.MethodPost {
		t.Errorf("method = %q, want POST", method)
	}
	if contentType != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", contentType)
	}
	if !strings.Contains(captured.Query, "MediaListCollection") {
		t.Errorf("query = %q, want the GraphQL document", captured.Query)
	}
	if captured.Variables["userName"] != "demo" || captured.Variables["type"] != "ANIME" {
		t.Errorf("variables = %v, want userName demo / type ANIME", captured.Variables)
	}

	if len(items) != 4 {
		t.Fatalf("got %d items, want 4", len(items))
	}
	if items[0].Title != "Attack on Titan" || items[0].MediaType != "tv" {
		t.Errorf("items[0] = %+v, want English title / tv", items[0])
	}
	if items[0].Year == nil || *items[0].Year != 2013 {
		t.Errorf("items[0].Year = %v, want 2013", items[0].Year)
	}
	if items[0].TMDBID == nil || *items[0].TMDBID != "500" {
		t.Errorf("items[0].TMDBID = %v, want 500", items[0].TMDBID)
	}
	if items[1].Title != "Only Romaji" || items[1].TMDBID == nil || *items[1].TMDBID != "501" {
		t.Errorf("items[1] = %+v, want romaji fallback with TMDB 501", items[1])
	}
	if items[2].TMDBID == nil || *items[2].TMDBID != "502" {
		t.Errorf("items[2].TMDBID = %v, want 502", items[2].TMDBID)
	}
	if items[3].TMDBID != nil {
		t.Errorf("items[3].TMDBID = %v, want nil for an unresolved title", items[3].TMDBID)
	}
}

func TestAniListStatusFilter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(aniListPayload))
	}))
	defer srv.Close()

	provider := NewAniList(Options{HTTPClient: srv.Client()})
	provider.baseURL = srv.URL

	items, err := provider.Fetch(context.Background(), "https://anilist.co/user/demo/animelist/Watching")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	// The CURRENT list contributes all its entries (2), plus the entry with
	// status CURRENT in the custom list (1). PLANNING/COMPLETED are excluded.
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3", len(items))
	}
	titles := []string{items[0].Title, items[1].Title, items[2].Title}
	want := []string{"Attack on Titan", "Only Romaji", "Custom Show"}
	for i := range want {
		if titles[i] != want[i] {
			t.Errorf("title %d = %q, want %q", i, titles[i], want[i])
		}
	}
}

func TestAniListGraphQLErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"errors":[{"message":"Invalid user"},{"message":"Rate limited"}],"data":null}`))
	}))
	defer srv.Close()

	provider := NewAniList(Options{HTTPClient: srv.Client()})
	provider.baseURL = srv.URL

	_, err := provider.Fetch(context.Background(), "demo")
	if err == nil {
		t.Fatal("Fetch = nil error, want error")
	}
	if !errors.Is(err, ErrGraphQL) {
		t.Errorf("error = %v, want ErrGraphQL", err)
	}
	for _, want := range []string{"Invalid user", "Rate limited"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err.Error(), want)
		}
	}
}

func TestAniListUserNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	provider := NewAniList(Options{HTTPClient: srv.Client()})
	provider.baseURL = srv.URL

	_, err := provider.Fetch(context.Background(), "ghost")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("error = %v, want ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "AniList user 'ghost' not found") {
		t.Errorf("error = %q, want the Python message", err.Error())
	}
}

func TestAniListNoTMDBNoLookup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"MediaListCollection":{"lists":[
		  {"name":"Watching","status":"CURRENT","entries":[
		    {"id":1,"status":"CURRENT","media":{"id":10,"title":{"english":"Some Show"},"startDate":{"year":2001}}}
		  ]}
		]}}}`))
	}))
	defer srv.Close()

	meta := &fakeMetadata{available: false}
	provider := NewAniList(Options{HTTPClient: srv.Client(), TMDB: meta})
	provider.baseURL = srv.URL

	items, err := provider.Fetch(context.Background(), "demo")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 1 || items[0].TMDBID != nil {
		t.Errorf("items = %+v, want one item without a TMDB id", items)
	}
	if len(meta.searchHits) != 0 {
		t.Errorf("SearchByTitle called %d times with TMDB unavailable", len(meta.searchHits))
	}
}
