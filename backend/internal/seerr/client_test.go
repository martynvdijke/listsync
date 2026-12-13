package seerr

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestClient(t *testing.T, baseURL string) *Client {
	t.Helper()
	client, err := New(Config{
		BaseURL:       baseURL + "/",
		APIKey:        "test-key",
		DefaultUserID: "2",
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return client
}

func TestNewValidation(t *testing.T) {
	if _, err := New(Config{APIKey: "key"}); err == nil {
		t.Fatalf("New() without URL should fail")
	}
	if _, err := New(Config{BaseURL: "https://seerr.example"}); err == nil {
		t.Fatalf("New() without API key should fail")
	}
	client, err := New(Config{BaseURL: "https://seerr.example/", APIKey: "key"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if client.baseURL != "https://seerr.example" {
		t.Fatalf("baseURL = %q, want trailing slash trimmed", client.baseURL)
	}
	if client.defaultUserID != "1" {
		t.Fatalf("defaultUserID = %q, want 1", client.defaultUserID)
	}
}

func TestReadHeadersAndPaths(t *testing.T) {
	var sawKey, sawContentType, sawUser string
	var sawQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawKey = r.Header.Get("X-Api-Key")
		sawContentType = r.Header.Get("Content-Type")
		sawUser = r.Header.Get("X-Api-User")
		sawQuery = r.URL.RawQuery
		if r.URL.Path != "/api/v1/user" {
			t.Errorf("path = %q", r.URL.Path)
		}
		fmt.Fprint(w, `{"results":[]}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	if _, err := client.Users(context.Background()); err != nil {
		t.Fatalf("Users() error = %v", err)
	}
	if sawKey != "test-key" || sawContentType != "application/json" {
		t.Fatalf("headers key=%q content-type=%q", sawKey, sawContentType)
	}
	if sawUser != "" {
		t.Fatalf("read call sent X-Api-User = %q", sawUser)
	}
	if sawQuery != "take=200" {
		t.Fatalf("query = %q, want take=200", sawQuery)
	}
}

func TestUsersCaches(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		fmt.Fprint(w, `{"results":[{"id":7,"displayName":"Alice","username":"alice","permissions":2}]}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	users, err := client.Users(context.Background())
	if err != nil {
		t.Fatalf("Users() error = %v", err)
	}
	if len(users) != 1 || users[0].ID != "7" || users[0].DisplayName != "Alice" || users[0].Permissions != 2 {
		t.Fatalf("users = %#v", users)
	}
	if _, err := client.Users(context.Background()); err != nil {
		t.Fatalf("cached Users() error = %v", err)
	}
	if calls != 1 {
		t.Fatalf("user endpoint called %d times, want 1 (cached)", calls)
	}
}

func TestTestConnection(t *testing.T) {
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if r.Header.Get("X-Api-Key") != "test-key" {
			t.Errorf("missing API key header")
		}
		fmt.Fprint(w, `{"version":"1.0.0"}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	if err := client.TestConnection(context.Background()); err != nil {
		t.Fatalf("TestConnection() error = %v", err)
	}
	if path != "/api/v1/status" {
		t.Fatalf("path = %q", path)
	}

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, "boom")
	}))
	defer failing.Close()
	if err := newTestClient(t, failing.URL).TestConnection(context.Background()); err == nil {
		t.Fatalf("TestConnection() should fail on 500")
	}
}

func TestMediaByTMDBID(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		fmt.Fprint(w, `{"id":603,"title":"The Matrix","releaseDate":"1999-03-31"}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	match, err := client.MediaByTMDBID(context.Background(), 603, "movie")
	if err != nil {
		t.Fatalf("MediaByTMDBID() error = %v", err)
	}
	if gotPath != "/api/v1/movie/603" {
		t.Fatalf("path = %q", gotPath)
	}
	if match == nil || match.TMDBID != 603 || match.MediaType != "movie" || match.Title != "The Matrix" {
		t.Fatalf("match = %#v", match)
	}
	if match.Year == nil || *match.Year != 1999 {
		t.Fatalf("year = %#v", match.Year)
	}
}

func TestMediaByTMDBIDTV(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/tv/1399" {
			t.Errorf("path = %q", r.URL.Path)
		}
		fmt.Fprint(w, `{"id":1399,"name":"Game of Thrones","firstAirDate":"2011-04-17"}`)
	}))
	defer server.Close()

	match, err := newTestClient(t, server.URL).MediaByTMDBID(context.Background(), 1399, "tv")
	if err != nil || match == nil || match.Title != "Game of Thrones" {
		t.Fatalf("match = %#v, err = %v", match, err)
	}
}

func TestMediaByTMDBIDNoMatch(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusInternalServerError} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
			}))
			defer server.Close()

			match, err := newTestClient(t, server.URL).MediaByTMDBID(context.Background(), 1, "movie")
			if err != nil || match != nil {
				t.Fatalf("match/err = %#v/%v, want nil/nil", match, err)
			}
		})
	}
}

func TestMediaByTMDBIDBadJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{not json`)
	}))
	defer server.Close()

	if _, err := newTestClient(t, server.URL).MediaByTMDBID(context.Background(), 1, "movie"); err == nil {
		t.Fatalf("expected a decode error")
	}
}

func TestSearchMediaPagingAndScoring(t *testing.T) {
	var pages []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		if got := r.URL.Query().Get("query"); got != "a b/c:d" {
			t.Errorf("query = %q", got)
		}
		if r.URL.RawQuery != "query=a%20b%2Fc%3Ad&page="+page+"&language=en" {
			t.Errorf("raw query = %q", r.URL.RawQuery)
		}
		if page == "1" {
			// Too dissimilar to accept, plus a tv lookalike that must be filtered.
			fmt.Fprint(w, `{"results":[
				{"id":1,"mediaType":"movie","title":"zzzzzzzz","releaseDate":"2000-01-01"},
				{"id":2,"mediaType":"tv","name":"a b/c:d","firstAirDate":"2000-01-01"}
			],"totalPages":2}`)
			return
		}
		fmt.Fprint(w, `{"results":[
			{"id":42,"mediaType":"movie","title":"A B/C:D","releaseDate":"2000-05-01"}
		],"totalPages":2}`)
	}))
	defer server.Close()

	year := 2000
	match, err := newTestClient(t, server.URL).SearchMedia(context.Background(), "a b/c:d", "movie", &year)
	if err != nil {
		t.Fatalf("SearchMedia() error = %v", err)
	}
	if match == nil || match.TMDBID != 42 || match.MediaType != "movie" || match.Title != "A B/C:D" {
		t.Fatalf("match = %#v", match)
	}
	if match.Year == nil || *match.Year != 2000 {
		t.Fatalf("year = %#v", match.Year)
	}
	if len(pages) != 2 || pages[0] != "1" || pages[1] != "2" {
		t.Fatalf("pages = %#v", pages)
	}
}

func TestSearchMediaStopsEarly(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		fmt.Fprint(w, `{"results":[{"id":5,"mediaType":"movie","title":"Alpha","releaseDate":"2000-01-01"}],"totalPages":9}`)
	}))
	defer server.Close()

	year := 2000
	match, err := newTestClient(t, server.URL).SearchMedia(context.Background(), "Alpha", "movie", &year)
	if err != nil || match == nil {
		t.Fatalf("match = %#v, err = %v", match, err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want early stop after exact-title/year score 2", calls)
	}
}

func TestSearchMediaThresholds(t *testing.T) {
	cases := []struct {
		name      string
		query     string
		year      *int
		title     string
		date      string
		wantMatch bool
	}{
		// 0.6 similarity without a year match is below the 0.7 threshold.
		{"below threshold", "Alpha", nil, "Alpx", "1990-01-01", false},
		// Same 0.6 similarity with an exact year clears the 0.5 threshold.
		{"exact year lowers threshold", "Alpha", ptr(2000), "Alpx", "2000-01-01", true},
		// Near year (off by one) uses 1.5x but keeps the 0.7 threshold.
		{"off by one year", "Alpha", ptr(2000), "Alpx", "2001-01-01", false},
		// Wrong year far away cannot rescue an otherwise accepted 1.0 score.
		{"wrong year accepted", "Alpha", ptr(2000), "Alpha", "1990-01-01", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"results":[{"id":9,"mediaType":"movie","title":%q,"releaseDate":%q}],"totalPages":1}`,
					tc.title, tc.date)
			}))
			defer server.Close()

			match, err := newTestClient(t, server.URL).SearchMedia(context.Background(), tc.query, "movie", tc.year)
			if err != nil {
				t.Fatalf("SearchMedia() error = %v", err)
			}
			if tc.wantMatch && match == nil {
				t.Fatalf("expected a match")
			}
			if !tc.wantMatch && match != nil {
				t.Fatalf("expected no match, got %#v", match)
			}
		})
	}
}

func TestSearchMediaRateLimitRetry(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		fmt.Fprint(w, `{"results":[{"id":1,"mediaType":"movie","title":"Alpha","releaseDate":"2000-01-01"}],"totalPages":1}`)
	}))
	defer server.Close()

	var slept time.Duration
	old := searchRateLimitSleep
	searchRateLimitSleep = func(d time.Duration) { slept = d }
	t.Cleanup(func() { searchRateLimitSleep = old })

	match, err := newTestClient(t, server.URL).SearchMedia(context.Background(), "Alpha", "movie", nil)
	if err != nil || match == nil {
		t.Fatalf("match = %#v, err = %v", match, err)
	}
	if calls != 2 || slept != 5*time.Second {
		t.Fatalf("calls = %d, slept = %v", calls, slept)
	}
}

func TestSearchMediaForbiddenAndNoMatch(t *testing.T) {
	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer forbidden.Close()
	match, err := newTestClient(t, forbidden.URL).SearchMedia(context.Background(), "x", "movie", nil)
	if err != nil || match != nil {
		t.Fatalf("403 match/err = %#v/%v", match, err)
	}

	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"results":[],"totalPages":1}`)
	}))
	defer empty.Close()
	match, err = newTestClient(t, empty.URL).SearchMedia(context.Background(), "x", "movie", nil)
	if err != nil || match != nil {
		t.Fatalf("empty match/err = %#v/%v", match, err)
	}
}

func TestMediaState(t *testing.T) {
	cases := []struct {
		status    string
		available bool
		requested bool
	}{
		{"null", false, false},
		{"0", false, false},
		{"1", false, true},
		{"2", false, true},
		{"3", false, true},
		{"4", true, false},
		{"5", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"numberOfSeasons":3,"mediaInfo":{"status":%s,"requests":[]}}`, tc.status)
			}))
			defer server.Close()

			state, err := newTestClient(t, server.URL).MediaState(context.Background(), 1, "tv", false)
			if err != nil {
				t.Fatalf("MediaState() error = %v", err)
			}
			if state.Available != tc.available || state.Requested != tc.requested {
				t.Fatalf("state = %#v, want available=%v requested=%v", state, tc.available, tc.requested)
			}
			if state.NumberOfSeasons != 3 {
				t.Fatalf("seasons = %d", state.NumberOfSeasons)
			}
		})
	}
}

func TestMediaStateDefaultsAnd4KFiltering(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{
			"mediaInfo": {"status": 2, "requests": [
				{"is4k": false, "requestedBy": {"id": 1}},
				{"is4k": false, "requestedBy": {"id": 7}},
				{"is4k": true, "requestedBy": {"id": 9}},
				{"is4k": "false", "requestedBy": {"id": 11}},
				{"is4k": false, "requestedBy": null},
				"not-a-request"
			]}
		}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	state, err := client.MediaState(context.Background(), 5, "movie", false)
	if err != nil {
		t.Fatalf("MediaState() error = %v", err)
	}
	if state.NumberOfSeasons != 1 {
		t.Fatalf("default seasons = %d, want 1", state.NumberOfSeasons)
	}
	if !state.Requested || state.Available {
		t.Fatalf("state = %#v", state)
	}
	want := []string{"1", "7"}
	if strings.Join(state.RequestedByUserIDs, ",") != strings.Join(want, ",") {
		t.Fatalf("requested ids = %#v, want %#v", state.RequestedByUserIDs, want)
	}

	state4k, err := client.MediaState(context.Background(), 5, "movie", true)
	if err != nil {
		t.Fatalf("MediaState(4k) error = %v", err)
	}
	if strings.Join(state4k.RequestedByUserIDs, ",") != "9,11" {
		t.Fatalf("4k ids = %#v", state4k.RequestedByUserIDs)
	}
}

func TestSubmitStatusMapping(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		body        string
		wantStatus  RequestStatus
		wantMessage string
	}{
		{"success", http.StatusCreated, `{}`, StatusSuccess, ""},
		{"conflict", http.StatusConflict, `{"message":"exists"}`, StatusAlreadyRequested, "exists"},
		{"bad request already", http.StatusBadRequest, `{"message":"Request Already Exists"}`, StatusAlreadyRequested, "Request Already Exists"},
		{"bad request duplicate", http.StatusBadRequest, "duplicate request", StatusAlreadyRequested, "duplicate request"},
		{"bad request other", http.StatusBadRequest, `{"message":"bad"}`, StatusError, "bad request (400) - bad"},
		{"unauthorized", http.StatusUnauthorized, `{}`, StatusError, "401"},
		{"forbidden quota", http.StatusForbidden, `{"message":"quota exceeded"}`, StatusError, "quota"},
		{"forbidden permission", http.StatusForbidden, `{"message":"no permission"}`, StatusError, "Request permission"},
		{"server error", http.StatusInternalServerError, "boom", StatusError, "HTTP 500"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sawUser, sawContentType string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/request" || r.Method != http.MethodPost {
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				}
				sawUser = r.Header.Get("X-Api-User")
				sawContentType = r.Header.Get("Content-Type")
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Errorf("decode payload: %v", err)
				}
				if payload["mediaId"] != float64(603) || payload["mediaType"] != "movie" || payload["is4k"] != false {
					t.Errorf("payload = %#v", payload)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()

			result, err := newTestClient(t, server.URL).RequestMovie(context.Background(), 603, "4", false)
			if err != nil {
				t.Fatalf("RequestMovie() error = %v", err)
			}
			if result.Status != tc.wantStatus {
				t.Fatalf("status = %q, want %q (message %q)", result.Status, tc.wantStatus, result.Message)
			}
			if tc.wantMessage != "" && !strings.Contains(result.Message, tc.wantMessage) {
				t.Fatalf("message = %q, want it to contain %q", result.Message, tc.wantMessage)
			}
			if sawUser != "4" || sawContentType != "application/json" {
				t.Fatalf("headers user=%q content-type=%q", sawUser, sawContentType)
			}
		})
	}
}

func TestSubmitNetworkError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	result, err := newTestClient(t, url).RequestMovie(context.Background(), 1, "", false)
	if err != nil {
		t.Fatalf("RequestMovie() error = %v", err)
	}
	if result.Status != StatusError || !strings.Contains(result.Message, "could not reach Seerr") {
		t.Fatalf("result = %#v", result)
	}
}

func TestTVPayloadShapes(t *testing.T) {
	var payloads []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		payloads = append(payloads, payload)
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	ctx := context.Background()
	if result, _ := client.RequestTV(ctx, 1399, 3, "", false); result.Status != StatusSuccess {
		t.Fatalf("RequestTV status = %q", result.Status)
	}
	if result, _ := client.RequestSeason(ctx, 1399, 2, "5", true); result.Status != StatusSuccess {
		t.Fatalf("RequestSeason status = %q", result.Status)
	}

	if len(payloads) != 2 {
		t.Fatalf("payloads = %#v", payloads)
	}
	series := payloads[0]
	if series["mediaId"] != float64(1399) || series["mediaType"] != "tv" || series["is4k"] != false {
		t.Fatalf("series payload = %#v", series)
	}
	if seasons, ok := series["seasons"].([]any); !ok || len(seasons) != 3 || seasons[0] != float64(1) || seasons[2] != float64(3) {
		t.Fatalf("series seasons = %#v", series["seasons"])
	}
	season := payloads[1]
	if season["mediaId"] != float64(1399) || season["is4k"] != true {
		t.Fatalf("season payload = %#v", season)
	}
	if seasons, ok := season["seasons"].([]any); !ok || len(seasons) != 1 || seasons[0] != float64(2) {
		t.Fatalf("season seasons = %#v", season["seasons"])
	}
}

func TestValidateRequester(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		userID  string
		wantErr string
	}{
		{"present admin", http.StatusOK, `{"results":[{"id":1,"displayName":"Alice","permissions":2}]}`, "1", ""},
		{"present request bit", http.StatusOK, `{"results":[{"id":1,"username":"alice","permissions":32}]}`, "1", ""},
		{"no permissions key", http.StatusOK, `{"results":[{"id":1,"displayName":"Alice"}]}`, "1", ""},
		{"absent", http.StatusOK, `{"results":[{"id":1,"displayName":"Alice"},{"id":2,"displayName":"Bob"}]}`, "9", "Seerr has no user with ID 9. Known users: 1 (Alice), 2 (Bob)"},
		{"missing permission", http.StatusOK, `{"results":[{"id":3,"displayName":"Carol","permissions":0}]}`, "3", "does not have the Request permission"},
		{"lookup failure", http.StatusInternalServerError, `boom`, "1", ""},
		{"empty list", http.StatusOK, `{"results":[]}`, "1", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()

			err := newTestClient(t, server.URL).ValidateRequester(context.Background(), tc.userID)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateRequester() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

func TestSearchSimilarity(t *testing.T) {
	client := &Client{}
	cases := []struct {
		a, b string
		want float64
	}{
		{"The Matrix", "the matrix", 1},
		{"The Matrix", "The Matrix Reloaded", 1 - 9.0/19.0},
		{"", "", 0},
		{"abc", "xyz", 0},
		{"Café", "Cafe", 1 - 1.0/4.0},
	}
	for _, tc := range cases {
		if got := client.SearchSimilarity(tc.a, tc.b); math.Abs(got-tc.want) > 1e-9 {
			t.Fatalf("SearchSimilarity(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func ptr(value int) *int { return &value }
