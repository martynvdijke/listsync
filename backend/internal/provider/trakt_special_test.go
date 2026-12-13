package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// newSpecialForTest points a TraktSpecial provider at srv with the given limit.
func newSpecialForTest(srv *httptest.Server, limit string) *TraktSpecial {
	provider := NewTraktSpecial(Options{
		HTTPClient: srv.Client(),
		Settings: func(key string) string {
			switch key {
			case "trakt_client_id":
				return "client-id"
			case "trakt_special_items_limit":
				return limit
			}
			return ""
		},
	})
	provider.baseURL = srv.URL
	return provider
}

// specialRequest records one page request.
type specialRequest struct {
	page  string
	limit string
}

func TestSpecialTrendingWrappedStopsAtLimit(t *testing.T) {
	var requests []specialRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, specialRequest{
			page:  r.URL.Query().Get("page"),
			limit: r.URL.Query().Get("limit"),
		})
		_, _ = w.Write([]byte(`[
		  {"watchers":10,"movie":{"title":"A","year":2001,"ids":{"tmdb":1,"imdb":"tt1"}}},
		  {"watchers":9,"movie":{"title":"B","year":2002,"ids":{"tmdb":2}}},
		  {"watchers":8,"movie":{"title":"C","year":2003,"ids":{"tmdb":3}}}
		]`))
	}))
	defer srv.Close()

	items, err := newSpecialForTest(srv, "3").Fetch(context.Background(), "trending:movies")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3", len(items))
	}
	if len(requests) != 1 {
		t.Fatalf("made %d requests, want 1 (limit reached on the first page)", len(requests))
	}
	if requests[0].page != "1" || requests[0].limit != "3" {
		t.Errorf("request = %+v, want page 1 limit 3", requests[0])
	}
	if items[0].Title != "A" || items[0].MediaType != "movie" || items[0].TMDBID == nil || *items[0].TMDBID != "1" {
		t.Errorf("items[0] = %+v, want wrapped trending movie A", items[0])
	}
}

func TestSpecialShortPageStops(t *testing.T) {
	var requests []specialRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, specialRequest{
			page:  r.URL.Query().Get("page"),
			limit: r.URL.Query().Get("limit"),
		})
		_, _ = w.Write([]byte(`[
		  {"title":"Direct A","year":2001,"ids":{"tmdb":11}},
		  {"title":"Direct B","year":2002,"ids":{"tmdb":12}}
		]`))
	}))
	defer srv.Close()

	items, err := newSpecialForTest(srv, "20").Fetch(context.Background(), "popular:shows")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	// Popular responses are not wrapped; the endpoint decides the media type.
	if items[0].MediaType != "tv" || items[0].Title != "Direct A" {
		t.Errorf("items[0] = %+v, want direct-format tv item", items[0])
	}
	if len(requests) != 1 || requests[0].limit != "20" {
		t.Errorf("requests = %+v, want a single request with limit 20", requests)
	}
}

func TestSpecialEmptyPageStops(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	items, err := newSpecialForTest(srv, "20").Fetch(context.Background(), "trending:movies")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if items == nil || len(items) != 0 {
		t.Errorf("items = %#v, want non-nil empty slice", items)
	}
	if requests != 1 {
		t.Errorf("requests = %d, want 1", requests)
	}
}

func TestSpecialPaginatesWithCappedLimits(t *testing.T) {
	var mu sync.Mutex
	var requests []specialRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		limit := r.URL.Query().Get("limit")
		mu.Lock()
		requests = append(requests, specialRequest{page: page, limit: limit})
		mu.Unlock()

		count := 100
		switch page {
		case "2":
			count = 100
		case "3":
			count = 2
		}
		var builder strings.Builder
		builder.WriteString("[")
		for i := 0; i < count; i++ {
			if i > 0 {
				builder.WriteString(",")
			}
			fmt.Fprintf(&builder, `{"title":"P%s-%d","year":2000,"ids":{"tmdb":%d}}`, page, i, i+1)
		}
		builder.WriteString("]")
		_, _ = w.Write([]byte(builder.String()))
	}))
	defer srv.Close()

	items, err := newSpecialForTest(srv, "250").Fetch(context.Background(), "https://trakt.tv/movies/popular")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 202 {
		t.Fatalf("got %d items, want 202", len(items))
	}
	want := []specialRequest{{"1", "100"}, {"2", "100"}, {"3", "50"}}
	if len(requests) != len(want) {
		t.Fatalf("requests = %+v, want %+v", requests, want)
	}
	for i := range want {
		if requests[i] != want[i] {
			t.Errorf("request %d = %+v, want %+v", i, requests[i], want[i])
		}
	}
}

func TestSpecialDefaultLimit(t *testing.T) {
	var limits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limits = append(limits, r.URL.Query().Get("limit"))
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	if _, err := newSpecialForTest(srv, "").Fetch(context.Background(), "trending:movies"); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(limits) != 1 || limits[0] != "20" {
		t.Errorf("limits = %v, want [20] (default)", limits)
	}
}

func TestSpecialAuthError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	_, err := newSpecialForTest(srv, "20").Fetch(context.Background(), "trending:movies")
	if !errors.Is(err, ErrAuth) {
		t.Errorf("error = %v, want ErrAuth", err)
	}
}

func TestSpecialInvalidSpecNoRequest(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	_, err := newSpecialForTest(srv, "20").Fetch(context.Background(), "trending:pods")
	if !errors.Is(err, ErrInvalidListID) {
		t.Errorf("error = %v, want ErrInvalidListID", err)
	}
	if called {
		t.Error("a request was made for an invalid spec")
	}
}
