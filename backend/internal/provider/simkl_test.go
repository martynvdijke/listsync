package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// newSIMKLForTest points the provider at srv and short-circuits rate-limit waits.
func newSIMKLForTest(srv *httptest.Server, clientID, token string, waits *[]time.Duration) *SIMKL {
	provider := NewSIMKL(Options{
		HTTPClient: srv.Client(),
		Settings: func(key string) string {
			switch key {
			case "simkl_client_id":
				return clientID
			case "simkl_user_token":
				return token
			}
			return ""
		},
	})
	provider.baseURL = srv.URL
	provider.sleep = func(ctx context.Context, d time.Duration) error {
		if waits != nil {
			*waits = append(*waits, d)
		}
		return ctx.Err()
	}
	return provider
}

func TestSIMKLListProviderDisabled(t *testing.T) {
	items, err := NewSIMKL(Options{}).Fetch(context.Background(), "anything")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if items == nil || len(items) != 0 {
		t.Errorf("items = %#v, want non-nil empty slice", items)
	}
}

func TestSIMKLWatchlistParsesItems(t *testing.T) {
	var gotPath, gotKey, gotAuth, gotExtended string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("simkl-api-key")
		gotAuth = r.Header.Get("Authorization")
		gotExtended = r.URL.Query().Get("extended")
		_, _ = w.Write([]byte(`[
		  {"title":"Movie One","year":2001,"status":"completed","ids":{"tmdb":10,"imdb":"tt10","tvdb":99}},
		  {"title":"Movie Two","year":2002,"status":"watching","ids":{"tmdb":11}},
		  {"title":"Dropped One","year":2003,"status":"dropped","ids":{"tmdb":12}},
		  {"title":"Unknown Status","year":2004,"status":"listening","ids":{"tmdb":13}}
		]`))
	}))
	defer srv.Close()

	items, err := newSIMKLForTest(srv, "key", "token", nil).FetchWatchlist(context.Background(), "movies")
	if err != nil {
		t.Fatalf("FetchWatchlist: %v", err)
	}
	if gotPath != "/sync/all-items/movies" {
		t.Errorf("path = %q, want /sync/all-items/movies", gotPath)
	}
	if gotKey != "key" {
		t.Errorf("simkl-api-key = %q, want key", gotKey)
	}
	if gotAuth != "Bearer token" {
		t.Errorf("Authorization = %q, want Bearer token", gotAuth)
	}
	if gotExtended != "full" {
		t.Errorf("extended = %q, want full", gotExtended)
	}

	if len(items) != 3 {
		t.Fatalf("got %d items, want 3 (unknown status filtered)", len(items))
	}
	if items[0].MediaType != "movie" || items[0].Title != "Movie One" {
		t.Errorf("items[0] = %+v, want movie Movie One", items[0])
	}
	if items[0].TMDBID == nil || *items[0].TMDBID != "10" {
		t.Errorf("items[0].TMDBID = %v, want 10", items[0].TMDBID)
	}
	if items[0].IMDBID == nil || *items[0].IMDBID != "tt10" {
		t.Errorf("items[0].IMDBID = %v, want tt10", items[0].IMDBID)
	}
	if items[1].Year == nil || *items[1].Year != 2002 {
		t.Errorf("items[1].Year = %v, want 2002", items[1].Year)
	}
}

func TestSIMKLShowsUseShowMediaType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"title":"A Show","status":"watching","ids":{"tmdb":30}}]`))
	}))
	defer srv.Close()

	items, err := newSIMKLForTest(srv, "key", "token", nil).FetchWatchlist(context.Background(), "shows")
	if err != nil {
		t.Fatalf("FetchWatchlist: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}
	// Python emits "show", not "tv"; that value is reproduced verbatim.
	if items[0].MediaType != "show" {
		t.Errorf("MediaType = %q, want show", items[0].MediaType)
	}
}

func TestSIMKLRateLimitRetriesOnce(t *testing.T) {
	var mu sync.Mutex
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		count := requests
		mu.Unlock()
		if count == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`[{"title":"After Retry","status":"completed","ids":{"tmdb":77}}]`))
	}))
	defer srv.Close()

	var waits []time.Duration
	items, err := newSIMKLForTest(srv, "key", "token", &waits).FetchWatchlist(context.Background(), "movies")
	if err != nil {
		t.Fatalf("FetchWatchlist: %v", err)
	}
	if requests != 2 {
		t.Errorf("requests = %d, want 2", requests)
	}
	if len(waits) != 1 || waits[0] != time.Second {
		t.Errorf("waits = %v, want one 1s wait from Retry-After", waits)
	}
	if len(items) != 1 || items[0].Title != "After Retry" {
		t.Errorf("items = %+v, want the retried payload", items)
	}
}

func TestSIMKLMissingCredentials(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	items, err := newSIMKLForTest(srv, "", "token", nil).FetchWatchlist(context.Background(), "movies")
	if err != nil {
		t.Fatalf("FetchWatchlist: %v", err)
	}
	if items == nil || len(items) != 0 {
		t.Errorf("items = %#v, want non-nil empty slice", items)
	}
	if called {
		t.Error("a request was made without credentials")
	}
}

func TestSIMKLServerErrorSwallowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	items, err := newSIMKLForTest(srv, "key", "token", nil).FetchWatchlist(context.Background(), "movies")
	if err != nil {
		t.Fatalf("FetchWatchlist error = %v, want nil", err)
	}
	if items == nil || len(items) != 0 {
		t.Errorf("items = %#v, want non-nil empty slice", items)
	}
}

func TestSIMKLCancelledWaitReturnsEmpty(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	items, err := newSIMKLForTest(srv, "key", "token", nil).FetchWatchlist(ctx, "movies")
	if err != nil {
		t.Fatalf("FetchWatchlist error = %v, want nil", err)
	}
	if items == nil || len(items) != 0 {
		t.Errorf("items = %#v, want non-nil empty slice", items)
	}
}
