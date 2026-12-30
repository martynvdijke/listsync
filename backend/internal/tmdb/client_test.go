package tmdb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// newTestClient points a client at srv and returns it.
func newTestClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	c := New(Config{APIKey: "test-key", HTTPClient: srv.Client()})
	c.baseURL = srv.URL
	return c
}

// capture records the last request's path, query and Authorization header.
type capture struct {
	path  string
	query url.Values
	auth  string
}

// server answers every request with body/status and records the request.
func server(t *testing.T, status int, body string) (*httptest.Server, *capture) {
	t.Helper()
	cap := &capture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.path = r.URL.Path
		cap.query = r.URL.Query()
		cap.auth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func TestUnavailableNoRequest(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	c := New(Config{HTTPClient: srv.Client()})
	c.baseURL = srv.URL
	if c.Available() {
		t.Fatal("Available() = true with empty key")
	}

	ctx := context.Background()
	if f, err := c.ResolveIMDBID(ctx, "tt0111161", "movie"); f != nil || err != nil {
		t.Errorf("ResolveIMDBID = %v, %v; want nil, nil", f, err)
	}
	year := 1994
	if f, err := c.SearchByTitle(ctx, "The Shawshank Redemption", &year, "movie"); f != nil || err != nil {
		t.Errorf("SearchByTitle = %v, %v; want nil, nil", f, err)
	}
	if d, err := c.GetDetails(ctx, 278, "movie"); d != nil || err != nil {
		t.Errorf("GetDetails = %v, %v; want nil, nil", d, err)
	}
	if p, err := c.PosterURL(ctx, 278, "movie"); p != "" || err != nil {
		t.Errorf("PosterURL = %q, %v; want empty, nil", p, err)
	}
	if y, err := c.GetYear(ctx, 278, "", "movie"); y != nil || err != nil {
		t.Errorf("GetYear = %v, %v; want nil, nil", y, err)
	}
	if called {
		t.Error("a request was made with no API key configured")
	}
}

func TestResolveIMDBIDMovie(t *testing.T) {
	srv, cap := server(t, http.StatusOK, `{
		"movie_results": [{"id": 278, "title": "The Shawshank Redemption"}],
		"tv_results": []
	}`)
	c := newTestClient(t, srv)

	found, err := c.ResolveIMDBID(context.Background(), "tt0111161", "movie")
	if err != nil {
		t.Fatalf("ResolveIMDBID error: %v", err)
	}
	if found == nil || found.TMDBID != 278 || found.MediaType != "movie" {
		t.Fatalf("ResolveIMDBID = %+v; want {278 movie}", found)
	}

	if cap.path != "/find/tt0111161" {
		t.Errorf("path = %q; want /find/tt0111161", cap.path)
	}
	if got := cap.query.Get("external_source"); got != "imdb_id" {
		t.Errorf("external_source = %q; want imdb_id", got)
	}
	if got := cap.query.Get("api_key"); got != "test-key" {
		t.Errorf("api_key = %q; want test-key", got)
	}
	if got := cap.query.Get("language"); got != "en-US" {
		t.Errorf("language = %q; want en-US", got)
	}
}

func TestV4ReadTokenUsesBearerAuth(t *testing.T) {
	token := "eyJhbGciOiJIUzI1NiJ9.eyJzY29wZXMiOlsiYXBpX3JlYWQiXX0.c2lnbmF0dXJl"
	type request struct {
		path  string
		query url.Values
		auth  string
	}
	var requests []request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, request{path: r.URL.Path, query: r.URL.Query(), auth: r.Header.Get("Authorization")})
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/find/tt1568921":
			_, _ = w.Write([]byte(`{"movie_results":[{"id":51739,"title":"Arrietty"}],"tv_results":[]}`))
		case "/search/movie":
			_, _ = w.Write([]byte(`{"results":[{"id":51739,"title":"Arrietty","release_date":"2010-07-17"}]}`))
		case "/movie/51739":
			_, _ = w.Write([]byte(`{"id":51739,"title":"The Secret World of Arrietty","release_date":"2010-07-17"}`))
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := New(Config{APIKey: token, HTTPClient: srv.Client()})
	c.baseURL = srv.URL
	ctx := context.Background()

	found, err := c.ResolveIMDBID(ctx, "tt1568921", "movie")
	if err != nil || found == nil || found.TMDBID != 51739 {
		t.Fatalf("ResolveIMDBID = %+v, %v; want 51739", found, err)
	}
	year := 2010
	found, err = c.SearchByTitle(ctx, "Arrietty", &year, "movie")
	if err != nil || found == nil || found.TMDBID != 51739 {
		t.Fatalf("SearchByTitle = %+v, %v; want 51739", found, err)
	}
	details, err := c.GetDetails(ctx, 51739, "movie")
	if err != nil || details == nil || details.Title == "" {
		t.Fatalf("GetDetails = %+v, %v; want details", details, err)
	}

	if len(requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(requests))
	}
	for _, req := range requests {
		if req.auth != "Bearer "+token {
			t.Errorf("%s Authorization = %q, want Bearer token", req.path, req.auth)
		}
		if req.query.Has("api_key") {
			t.Errorf("%s sent api_key query param with a v4 token", req.path)
		}
	}
}

func TestResolveIMDBIDTVFallsBackToOtherGroup(t *testing.T) {
	srv, _ := server(t, http.StatusOK, `{
		"movie_results": [],
		"tv_results": [{"id": 1396, "name": "Breaking Bad"}]
	}`)
	c := newTestClient(t, srv)

	found, err := c.ResolveIMDBID(context.Background(), "tt0903747", "tv")
	if err != nil {
		t.Fatalf("ResolveIMDBID error: %v", err)
	}
	if found == nil || found.TMDBID != 1396 || found.MediaType != "tv" {
		t.Fatalf("ResolveIMDBID = %+v; want {1396 tv}", found)
	}
}

func TestResolveIMDBIDPrefersRequestedGroup(t *testing.T) {
	srv, _ := server(t, http.StatusOK, `{
		"movie_results": [{"id": 1, "title": "As Movie"}],
		"tv_results": [{"id": 2, "name": "As TV"}]
	}`)
	c := newTestClient(t, srv)

	found, err := c.ResolveIMDBID(context.Background(), "tt0000001", "tv")
	if err != nil {
		t.Fatalf("ResolveIMDBID error: %v", err)
	}
	if found == nil || found.TMDBID != 2 || found.MediaType != "tv" {
		t.Fatalf("ResolveIMDBID = %+v; want {2 tv}", found)
	}
}

func TestResolveIMDBIDNoMatch(t *testing.T) {
	srv, _ := server(t, http.StatusOK, `{"movie_results": [], "tv_results": []}`)
	c := newTestClient(t, srv)

	found, err := c.ResolveIMDBID(context.Background(), "tt9999999", "movie")
	if err != nil {
		t.Fatalf("ResolveIMDBID error: %v", err)
	}
	if found != nil {
		t.Fatalf("ResolveIMDBID = %+v; want nil", found)
	}
}

func TestResolveIMDBIDRejectsNonIMDbID(t *testing.T) {
	srv, cap := server(t, http.StatusOK, `{"movie_results": [{"id": 1}]}`)
	c := newTestClient(t, srv)

	found, err := c.ResolveIMDBID(context.Background(), "nm0000001", "movie")
	if err != nil || found != nil {
		t.Fatalf("ResolveIMDBID = %+v, %v; want nil, nil", found, err)
	}
	if cap.path != "" {
		t.Errorf("a request was made for a non-IMDb ID: %q", cap.path)
	}
}

func TestSearchByTitleWithYear(t *testing.T) {
	srv, cap := server(t, http.StatusOK, `{
		"results": [
			{"id": 111, "title": "Remake", "release_date": "2005-01-01"},
			{"id": 278, "title": "The Shawshank Redemption", "release_date": "1994-10-14"}
		]
	}`)
	c := newTestClient(t, srv)

	year := 1994
	found, err := c.SearchByTitle(context.Background(), "The Shawshank Redemption", &year, "movie")
	if err != nil {
		t.Fatalf("SearchByTitle error: %v", err)
	}
	if found == nil || found.TMDBID != 278 || found.MediaType != "movie" {
		t.Fatalf("SearchByTitle = %+v; want {278 movie}", found)
	}

	if cap.path != "/search/movie" {
		t.Errorf("path = %q; want /search/movie", cap.path)
	}
	if got := cap.query.Get("query"); got != "The Shawshank Redemption" {
		t.Errorf("query = %q", got)
	}
	if got := cap.query.Get("year"); got != "1994" {
		t.Errorf("year = %q; want 1994", got)
	}
	if got := cap.query.Get("include_adult"); got != "false" {
		t.Errorf("include_adult = %q; want false", got)
	}
	if got := cap.query.Get("language"); got != "en-US" {
		t.Errorf("language = %q; want en-US", got)
	}
}

func TestSearchByTitleWithoutYear(t *testing.T) {
	srv, cap := server(t, http.StatusOK, `{
		"results": [{"id": 1396, "name": "Breaking Bad", "first_air_date": "2008-01-20"}]
	}`)
	c := newTestClient(t, srv)

	found, err := c.SearchByTitle(context.Background(), "Breaking Bad", nil, "tv")
	if err != nil {
		t.Fatalf("SearchByTitle error: %v", err)
	}
	if found == nil || found.TMDBID != 1396 || found.MediaType != "tv" {
		t.Fatalf("SearchByTitle = %+v; want {1396 tv}", found)
	}
	if cap.path != "/search/tv" {
		t.Errorf("path = %q; want /search/tv", cap.path)
	}
	if _, ok := cap.query["year"]; ok {
		t.Errorf("year sent without a year: %v", cap.query["year"])
	}
	if _, ok := cap.query["first_air_date_year"]; ok {
		t.Errorf("first_air_date_year sent without a year: %v", cap.query["first_air_date_year"])
	}
}

func TestSearchByTitleTVYearParam(t *testing.T) {
	srv, cap := server(t, http.StatusOK, `{"results": [{"id": 1396, "name": "Breaking Bad"}]}`)
	c := newTestClient(t, srv)

	year := 2008
	found, err := c.SearchByTitle(context.Background(), "Breaking Bad", &year, "tv")
	if err != nil || found == nil {
		t.Fatalf("SearchByTitle = %+v, %v", found, err)
	}
	if got := cap.query.Get("first_air_date_year"); got != "2008" {
		t.Errorf("first_air_date_year = %q; want 2008", got)
	}
	if _, ok := cap.query["year"]; ok {
		t.Errorf("year sent for a TV search: %v", cap.query["year"])
	}
}

func TestSearchByTitleEmptyResults(t *testing.T) {
	srv, _ := server(t, http.StatusOK, `{"results": []}`)
	c := newTestClient(t, srv)

	found, err := c.SearchByTitle(context.Background(), "Nothing", nil, "movie")
	if err != nil || found != nil {
		t.Fatalf("SearchByTitle = %+v, %v; want nil, nil", found, err)
	}
}

func TestGetDetailsMovieYear(t *testing.T) {
	srv, cap := server(t, http.StatusOK, `{
		"id": 278,
		"title": "The Shawshank Redemption",
		"release_date": "1994-10-14",
		"overview": "Two imprisoned men bond.",
		"vote_average": 8.7,
		"poster_path": "/abc.jpg",
		"imdb_id": "tt0111161",
		"runtime": 142,
		"status": "Released",
		"genres": [{"name": "Drama"}, {"name": "Crime"}]
	}`)
	c := newTestClient(t, srv)

	d, err := c.GetDetails(context.Background(), 278, "movie")
	if err != nil {
		t.Fatalf("GetDetails error: %v", err)
	}
	if d == nil {
		t.Fatal("GetDetails = nil")
	}
	if d.Year == nil || *d.Year != 1994 {
		t.Errorf("Year = %v; want 1994", d.Year)
	}
	if d.Title != "The Shawshank Redemption" {
		t.Errorf("Title = %q", d.Title)
	}
	if d.IMDBID != "tt0111161" {
		t.Errorf("IMDBID = %q", d.IMDBID)
	}
	if d.Rating == nil || *d.Rating != 8.7 {
		t.Errorf("Rating = %v; want 8.7", d.Rating)
	}
	if len(d.Genres) != 2 || d.Genres[1] != "Crime" {
		t.Errorf("Genres = %v", d.Genres)
	}
	if d.Runtime == nil || *d.Runtime != 142 {
		t.Errorf("Runtime = %v; want 142", d.Runtime)
	}
	if d.Status != "Released" {
		t.Errorf("Status = %q", d.Status)
	}
	if cap.path != "/movie/278" {
		t.Errorf("path = %q; want /movie/278", cap.path)
	}
	if got := cap.query.Get("api_key"); got != "test-key" {
		t.Errorf("api_key = %q", got)
	}
}

func TestGetDetailsTVYear(t *testing.T) {
	srv, cap := server(t, http.StatusOK, `{
		"id": 1396,
		"name": "Breaking Bad",
		"first_air_date": "2008-01-20",
		"vote_average": 9.3,
		"networks": [{"name": "AMC"}],
		"genres": [{"name": "Drama"}]
	}`)
	c := newTestClient(t, srv)

	d, err := c.GetDetails(context.Background(), 1396, "tv")
	if err != nil {
		t.Fatalf("GetDetails error: %v", err)
	}
	if d == nil {
		t.Fatal("GetDetails = nil")
	}
	if d.Year == nil || *d.Year != 2008 {
		t.Errorf("Year = %v; want 2008", d.Year)
	}
	if d.Title != "Breaking Bad" {
		t.Errorf("Title = %q", d.Title)
	}
	if d.Network != "AMC" {
		t.Errorf("Network = %q; want AMC", d.Network)
	}
	if d.FirstAirDate != "2008-01-20" {
		t.Errorf("FirstAirDate = %q", d.FirstAirDate)
	}
	if cap.path != "/tv/1396" {
		t.Errorf("path = %q; want /tv/1396", cap.path)
	}
}

func TestGetDetailsMissingDateHasNoYear(t *testing.T) {
	srv, _ := server(t, http.StatusOK, `{"id": 1, "title": "Unknown"}`)
	c := newTestClient(t, srv)

	d, err := c.GetDetails(context.Background(), 1, "movie")
	if err != nil || d == nil {
		t.Fatalf("GetDetails = %+v, %v", d, err)
	}
	if d.Year != nil {
		t.Errorf("Year = %v; want nil", d.Year)
	}
}

func TestPosterURLStrictEncoding(t *testing.T) {
	srv, _ := server(t, http.StatusOK, `{"poster_path": "/abc123.jpg"}`)
	c := newTestClient(t, srv)

	got, err := c.PosterURL(context.Background(), 278, "movie")
	if err != nil {
		t.Fatalf("PosterURL error: %v", err)
	}
	want := "/api/images/proxy?url=https%3A%2F%2Fimage.tmdb.org%2Ft%2Fp%2Fw500%2Fabc123.jpg"
	if got != want {
		t.Errorf("PosterURL =\n %q\nwant\n %q", got, want)
	}
}

func TestPosterURLNoPoster(t *testing.T) {
	srv, _ := server(t, http.StatusOK, `{"poster_path": null}`)
	c := newTestClient(t, srv)

	got, err := c.PosterURL(context.Background(), 278, "movie")
	if err != nil {
		t.Fatalf("PosterURL error: %v", err)
	}
	if got != "" {
		t.Errorf("PosterURL = %q; want empty", got)
	}
}

func TestHTTPFailuresReturnNil(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"not found", http.StatusNotFound, `{"status_message": "Not found"}`},
		{"server error", http.StatusInternalServerError, `oops`},
		{"unauthorized", http.StatusUnauthorized, `{"status_message": "Invalid API key"}`},
		{"malformed json", http.StatusOK, `{"results": [`},
		{"empty body", http.StatusOK, ``},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := server(t, tc.status, tc.body)
			c := newTestClient(t, srv)
			ctx := context.Background()

			if f, err := c.ResolveIMDBID(ctx, "tt0111161", "movie"); f != nil || err != nil {
				t.Errorf("ResolveIMDBID = %+v, %v; want nil, nil", f, err)
			}
			if f, err := c.SearchByTitle(ctx, "Title", nil, "movie"); f != nil || err != nil {
				t.Errorf("SearchByTitle = %+v, %v; want nil, nil", f, err)
			}
			if d, err := c.GetDetails(ctx, 278, "movie"); d != nil || err != nil {
				t.Errorf("GetDetails = %+v, %v; want nil, nil", d, err)
			}
			if p, err := c.PosterURL(ctx, 278, "movie"); p != "" || err != nil {
				t.Errorf("PosterURL = %q, %v; want empty, nil", p, err)
			}
		})
	}
}

func TestGetYearFromTMDBID(t *testing.T) {
	srv, _ := server(t, http.StatusOK, `{"release_date": "1994-10-14"}`)
	c := newTestClient(t, srv)

	year, err := c.GetYear(context.Background(), 278, "", "movie")
	if err != nil {
		t.Fatalf("GetYear error: %v", err)
	}
	if year == nil || *year != 1994 {
		t.Fatalf("GetYear = %v; want 1994", year)
	}
}

func TestGetYearResolvesIMDbID(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/find/tt0111161":
			_, _ = w.Write([]byte(`{"movie_results": [{"id": 278}], "tv_results": []}`))
		case "/movie/278":
			_, _ = w.Write([]byte(`{"title": "The Shawshank Redemption", "release_date": "1994-10-14"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := newTestClient(t, srv)

	year, err := c.GetYear(context.Background(), 0, "tt0111161", "movie")
	if err != nil {
		t.Fatalf("GetYear error: %v", err)
	}
	if year == nil || *year != 1994 {
		t.Fatalf("GetYear = %v; want 1994", year)
	}
	if len(paths) != 2 || paths[0] != "/find/tt0111161" || paths[1] != "/movie/278" {
		t.Errorf("paths = %v; want [/find/tt0111161 /movie/278]", paths)
	}
}

func TestGetYearUnresolvable(t *testing.T) {
	srv, _ := server(t, http.StatusOK, `{"movie_results": [], "tv_results": []}`)
	c := newTestClient(t, srv)

	year, err := c.GetYear(context.Background(), 0, "tt9999999", "movie")
	if err != nil || year != nil {
		t.Fatalf("GetYear = %v, %v; want nil, nil", year, err)
	}
}

func TestStrictQuote(t *testing.T) {
	got := strictQuote("https://image.tmdb.org/t/p/w500/a b+c~d.jpg")
	want := "https%3A%2F%2Fimage.tmdb.org%2Ft%2Fp%2Fw500%2Fa%20b%2Bc~d.jpg"
	if got != want {
		t.Errorf("strictQuote = %q; want %q", got, want)
	}
}
