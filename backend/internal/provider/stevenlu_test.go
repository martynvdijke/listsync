package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStevenLuFetchEnrichesYear(t *testing.T) {
	const payload = `[
	  {"title": "  First Movie  ", "imdb_id": "tt0000101", "tmdb_id": 101},
	  {"title": "", "imdb_id": "tt0000102", "tmdb_id": 102},
	  {"title": "No IDs"}
	]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Errorf("path = %q, want /", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	meta := &fakeMetadata{
		available: true,
		getYear: func(_ context.Context, tmdbID int, imdbID, mediaType string) (*int, error) {
			if tmdbID != 101 || imdbID != "tt0000101" || mediaType != "movie" {
				t.Errorf("GetYear(%d, %q, %q), want (101, tt0000101, movie)", tmdbID, imdbID, mediaType)
			}
			year := 1999
			return &year, nil
		},
	}

	// The full-URL shape points the provider at the test server.
	items, err := NewStevenLu(Options{HTTPClient: srv.Client(), TMDB: meta}).Fetch(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2 (empty title skipped)", len(items))
	}
	if items[0].Title != "First Movie" || items[0].MediaType != "movie" {
		t.Errorf("items[0] = %+v, want trimmed title / movie", items[0])
	}
	if items[0].Year == nil || *items[0].Year != 1999 {
		t.Errorf("items[0].Year = %v, want enriched 1999", items[0].Year)
	}
	if items[0].TMDBID == nil || *items[0].TMDBID != "101" {
		t.Errorf("items[0].TMDBID = %v, want \"101\"", items[0].TMDBID)
	}
	if items[0].IMDBID == nil || *items[0].IMDBID != "tt0000101" {
		t.Errorf("items[0].IMDBID = %v, want tt0000101", items[0].IMDBID)
	}
	if items[1].Year != nil || items[1].TMDBID != nil || items[1].IMDBID != nil {
		t.Errorf("items[1] = %+v, want no ids and no year", items[1])
	}
	if len(meta.yearCalls) != 1 {
		t.Errorf("GetYear called %d times, want 1 (only the entry with an ID)", len(meta.yearCalls))
	}
}

func TestStevenLuNoTMDBStillReturns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"title":"Solo","tmdb_id":5}]`))
	}))
	defer srv.Close()

	items, err := NewStevenLu(Options{HTTPClient: srv.Client()}).Fetch(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 1 || items[0].Year != nil {
		t.Fatalf("items = %+v, want one item with no year", items)
	}
}

func TestStevenLuHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	_, err := NewStevenLu(Options{HTTPClient: srv.Client()}).Fetch(context.Background(), srv.URL)
	if err == nil {
		t.Fatal("Fetch = nil error, want error")
	}
	if !errors.Is(err, ErrUnexpectedStatus) {
		t.Errorf("error = %v, want ErrUnexpectedStatus", err)
	}
}

func TestStevenLuObjectPayloadIsEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"not":"a list"}`))
	}))
	defer srv.Close()

	items, err := NewStevenLu(Options{HTTPClient: srv.Client()}).Fetch(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if items == nil || len(items) != 0 {
		t.Errorf("items = %#v, want non-nil empty slice", items)
	}
}
