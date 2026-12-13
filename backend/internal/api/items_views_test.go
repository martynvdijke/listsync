package api_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/api"
	"github.com/martynvdijke/listsync/backend/internal/store"
	"github.com/martynvdijke/listsync/backend/internal/tmdb"
)

func newViewsHandler(t *testing.T, st *fakeStore) http.Handler {
	t.Helper()
	return newHandler(t, st, api.Options{})
}

func getJSON(t *testing.T, handler http.Handler, path string) map[string]any {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, body = %s", path, recorder.Code, recorder.Body.String())
	}
	return decode(t, recorder)
}

func assertKeys(t *testing.T, value map[string]any, want ...string) {
	t.Helper()
	got := make([]string, 0, len(value))
	for key := range value {
		got = append(got, key)
	}
	sort.Strings(got)
	sort.Strings(want)
	if len(got) != len(want) {
		t.Fatalf("keys = %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("keys = %v, want %v", got, want)
		}
	}
}

func TestProcessedItemsHappyPath(t *testing.T) {
	st := &fakeStore{}
	fakeViewsStates[st] = &fakeViewsState{
		syncResponses: []fakeSyncItemsResult{
			{page: store.SyncItemsPage{
				Items: []store.SyncItemRow{
					{
						ID: 1, Title: ptr("Dune"), MediaType: ptr("movie"), Year: ptr(int64(2021)),
						Status: ptr("requested"), ProcessedAt: ptr("2026-01-01T10:01:00"),
						ItemNumber: 1, TotalItems: 2, SyncSession: ptr("s1"), IMDbID: ptr("tt1"),
						OverseerrID: ptr(int64(10)), DBStatus: ptr("requested"),
						SourceListType: ptr("imdb"), SourceListID: ptr("ur1"),
					},
					{
						ID: 2, Title: ptr("Dark"), MediaType: ptr("tv"), Status: ptr("error"),
						ProcessedAt: ptr("2026-01-01T10:02:00"), ItemNumber: 2, TotalItems: 2,
						SyncSession: ptr("s1"), DBStatus: ptr("not_found"),
					},
				},
				Total: 2, Sessions: []string{"s1"}, MovieCount: 1, TVCount: 1,
				LastSyncComplete: ptr("2026-01-01T10:05:00"),
			}},
			{page: store.SyncItemsPage{Items: []store.SyncItemRow{}, Sessions: []string{}, Total: 5}},
		},
	}
	t.Setenv("OVERSEERR_URL", "http://seerr.local/")
	writeLogFile(t, sampleLog)

	body := getJSON(t, newViewsHandler(t, st), "/api/processed")
	assertKeys(t, body, "items", "total_count", "filtered_count", "sync_sessions", "log_file_exists", "filters", "pagination")

	if body["total_count"].(float64) != 5 || body["filtered_count"].(float64) != 2 {
		t.Errorf("counts = %v/%v, want 5/2", body["total_count"], body["filtered_count"])
	}
	if body["log_file_exists"] != true {
		t.Errorf("log_file_exists = %v", body["log_file_exists"])
	}
	if got := body["sync_sessions"].([]any); len(got) != 1 || got[0] != "s1" {
		t.Errorf("sync_sessions = %v", got)
	}
	assertKeys(t, body["filters"].(map[string]any), "search", "status_filter", "media_type_filter", "list_source")
	assertKeys(t, body["pagination"].(map[string]any), "page", "limit", "total_items", "total_pages", "has_next", "has_prev")
	pagination := body["pagination"].(map[string]any)
	if pagination["page"].(float64) != 1 || pagination["limit"].(float64) != 50 || pagination["total_items"].(float64) != 2 {
		t.Errorf("pagination = %#v", pagination)
	}

	items := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %d", len(items))
	}
	first := items[0].(map[string]any)
	assertKeys(t, first,
		"id", "title", "year", "media_type", "status", "category", "timestamp",
		"item_number", "total_items", "sync_session", "action", "imdb_id",
		"overseerr_id", "db_status", "source_list_type", "source_list_id",
		"overseerr_url", "list_sources",
	)
	if first["category"] != "successful" || first["action"] != "Requested" {
		t.Errorf("first category/action = %v/%v", first["category"], first["action"])
	}
	if first["overseerr_url"] != "http://seerr.local/movie/10" {
		t.Errorf("overseerr_url = %v", first["overseerr_url"])
	}
	sources := first["list_sources"].([]any)
	if len(sources) != 1 || sources[0].(map[string]any)["list_type"] != "imdb" {
		t.Errorf("list_sources = %v", sources)
	}
	second := items[1].(map[string]any)
	if second["category"] != "failed" || second["action"] != "Error" {
		t.Errorf("second category/action = %v/%v", second["category"], second["action"])
	}

	query := fakeViewsStates[st].syncQueries[0]
	if query.Limit == nil || *query.Limit != 50 || query.Offset == nil || *query.Offset != 0 {
		t.Errorf("default page/limit query = %#v", query)
	}
}

func TestProcessedItemsEmptyStore(t *testing.T) {
	body := getJSON(t, newViewsHandler(t, &fakeStore{}), "/api/processed")
	items, ok := body["items"].([]any)
	if !ok || len(items) != 0 {
		t.Fatalf("items = %#v, want empty array", body["items"])
	}
	if body["total_count"].(float64) != 0 || body["filtered_count"].(float64) != 0 {
		t.Errorf("counts = %v/%v", body["total_count"], body["filtered_count"])
	}
	sessions, ok := body["sync_sessions"].([]any)
	if !ok || len(sessions) != 0 {
		t.Errorf("sync_sessions = %#v, want empty array", body["sync_sessions"])
	}
}

func TestProcessedItemsFilters(t *testing.T) {
	st := &fakeStore{}
	fakeViewsStates[st] = &fakeViewsState{
		syncResponses: []fakeSyncItemsResult{
			{page: store.SyncItemsPage{Items: []store.SyncItemRow{}, Sessions: []string{}, Total: 0}},
			{page: store.SyncItemsPage{Items: []store.SyncItemRow{}, Sessions: []string{}, Total: 0}},
		},
	}
	body := getJSON(t, newViewsHandler(t, st),
		"/api/processed?status_filter=requested&media_type_filter=tv&search=Arr&list_source=imdb:https://www.imdb.com/list/ur1/&page=2&limit=10")
	assertKeys(t, body["filters"].(map[string]any), "search", "status_filter", "media_type_filter", "list_source")

	query := fakeViewsStates[st].syncQueries[0]
	if len(query.Statuses) != 1 || query.Statuses[0] != "requested" {
		t.Errorf("statuses = %v", query.Statuses)
	}
	if query.MediaType != "tv" || query.Search != "Arr" {
		t.Errorf("media/search = %q/%q", query.MediaType, query.Search)
	}
	if query.ListType != "imdb" || query.ListID != "ur1" {
		t.Errorf("list = %q/%q", query.ListType, query.ListID)
	}
	if query.Limit == nil || *query.Limit != 10 || query.Offset == nil || *query.Offset != 10 {
		t.Errorf("page/limit = %#v", query)
	}
}

func TestSuccessfulItemsHappyPath(t *testing.T) {
	st := &fakeStore{}
	fakeViewsStates[st] = &fakeViewsState{
		syncResponses: []fakeSyncItemsResult{
			{page: store.SyncItemsPage{
				Items: []store.SyncItemRow{{
					ID: 1, Title: ptr("Dune"), MediaType: ptr("movie"), Status: ptr("already_available"),
					ProcessedAt: ptr("2026-01-01T10:01:00"), ItemNumber: 1, TotalItems: 1,
				}},
				Total: 1, Sessions: []string{"s1"}, MovieCount: 3, TVCount: 2,
			}},
			{page: store.SyncItemsPage{Items: []store.SyncItemRow{}, Sessions: []string{}, Total: 4}},
		},
	}
	writeLogFile(t, sampleLog)

	body := getJSON(t, newViewsHandler(t, st), "/api/successful?status_filter=requested")
	assertKeys(t, body, "items", "total_count", "filtered_count", "movie_count", "tv_count",
		"sync_sessions", "log_file_exists", "filters", "pagination")
	if body["movie_count"].(float64) != 3 || body["tv_count"].(float64) != 2 {
		t.Errorf("movie/tv = %v/%v", body["movie_count"], body["tv_count"])
	}
	if body["total_count"].(float64) != 4 || body["filtered_count"].(float64) != 1 {
		t.Errorf("counts = %v/%v", body["total_count"], body["filtered_count"])
	}
	item := body["items"].([]any)[0].(map[string]any)
	assertKeys(t, item,
		"id", "title", "year", "media_type", "status", "category", "timestamp",
		"item_number", "total_items", "sync_session", "action", "imdb_id",
		"overseerr_id", "db_status", "source_list_type", "source_list_id", "overseerr_url",
	)
	if item["category"] != "successful" || item["action"] != "Already Available" {
		t.Errorf("category/action = %v/%v", item["category"], item["action"])
	}
	// status_filter is echoed but not applied: the query always uses the success set.
	query := fakeViewsStates[st].syncQueries[0]
	if len(query.Statuses) != len(reportingSuccessStatusesForTest()) {
		t.Errorf("statuses = %v", query.Statuses)
	}
	filters := body["filters"].(map[string]any)
	if filters["status_filter"] != "requested" {
		t.Errorf("echoed status_filter = %v", filters["status_filter"])
	}
}

func reportingSuccessStatusesForTest() []string {
	return []string{"requested", "already_available", "already_requested", "skipped", "available", "synced"}
}

func TestSuccessfulItemsEmptyStore(t *testing.T) {
	body := getJSON(t, newViewsHandler(t, &fakeStore{}), "/api/successful")
	if items, ok := body["items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("items = %#v", body["items"])
	}
	if body["movie_count"].(float64) != 0 || body["tv_count"].(float64) != 0 {
		t.Errorf("movie/tv = %v/%v", body["movie_count"], body["tv_count"])
	}
}

func TestRequestedItemsHappyPath(t *testing.T) {
	st := &fakeStore{}
	fakeViewsStates[st] = &fakeViewsState{
		requested: store.RequestedItemsPage{
			Items: []store.RequestedItemRow{{
				ID: 6, Title: "Dune", MediaType: "movie", IMDbID: ptr("tt1"),
				OverseerrID: ptr(int64(99)), Status: ptr("requested"), LastSynced: ptr("2026-01-05 10:00:00"),
			}},
			TotalItems: 3, TotalCount: 7,
		},
	}
	t.Setenv("OVERSEERR_URL", "http://seerr.local")

	body := getJSON(t, newViewsHandler(t, st), "/api/requested?search=dune&media_type_filter=movie&page=1&limit=10")
	assertKeys(t, body, "items", "total_count", "filtered_count", "database_exists", "filters", "pagination")
	if body["total_count"].(float64) != 7 || body["filtered_count"].(float64) != 3 || body["database_exists"] != true {
		t.Errorf("counts/db = %v/%v/%v", body["total_count"], body["filtered_count"], body["database_exists"])
	}
	item := body["items"].([]any)[0].(map[string]any)
	assertKeys(t, item, "id", "title", "media_type", "imdb_id", "overseerr_id", "status", "timestamp", "action", "overseerr_url")
	if item["action"] != "Requested" || item["overseerr_url"] != "http://seerr.local/movie/99" {
		t.Errorf("action/url = %v/%v", item["action"], item["overseerr_url"])
	}
	query := fakeViewsStates[st].requestedQuery
	if query == nil || query.Search != "dune" || query.MediaType != "movie" || query.Limit != 10 || query.Offset != 0 {
		t.Errorf("requested query = %#v", query)
	}
}

func TestRequestedItemsEmptyStore(t *testing.T) {
	body := getJSON(t, newViewsHandler(t, &fakeStore{}), "/api/requested")
	if items, ok := body["items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("items = %#v", body["items"])
	}
	if body["total_count"].(float64) != 0 || body["filtered_count"].(float64) != 0 {
		t.Errorf("counts = %v/%v", body["total_count"], body["filtered_count"])
	}
	if body["database_exists"] != true {
		t.Errorf("database_exists = %v", body["database_exists"])
	}
}

func TestFailedItemsHappyPath(t *testing.T) {
	st := &fakeStore{}
	fakeViewsStates[st] = &fakeViewsState{
		syncResponses: []fakeSyncItemsResult{
			{page: store.SyncItemsPage{
				Items: []store.SyncItemRow{
					{
						ID: 1, Title: ptr("Dark"), MediaType: ptr("tv"), Year: ptr(int64(2017)),
						Status: ptr("not_found"), ProcessedAt: ptr("2026-01-02T10:00:00"),
						ItemNumber: 1, TotalItems: 3, SyncSession: ptr("s1"),
					},
					{
						ID: 2, Title: ptr("Extra"), MediaType: ptr("movie"), Status: ptr("request_failed"),
						ProcessedAt: ptr("2026-01-02T10:01:00"), ItemNumber: 2, TotalItems: 3,
						ErrorDetails: ptr("boom"),
					},
				},
				Total: 2, Sessions: []string{"s1"}, LastSyncComplete: ptr("2026-01-05T10:00:00"),
			}},
			{page: store.SyncItemsPage{Items: []store.SyncItemRow{}, Sessions: []string{}, Total: 5}},
		},
	}

	writeLogFile(t, sampleLog)
	body := getJSON(t, newViewsHandler(t, st), "/api/failures")
	assertKeys(t, body, "not_found", "errors", "total_failures", "filtered_count", "last_sync_time",
		"log_file_exists", "filters", "pagination")
	if body["total_failures"].(float64) != 5 || body["filtered_count"].(float64) != 2 {
		t.Errorf("totals = %v/%v", body["total_failures"], body["filtered_count"])
	}
	if body["last_sync_time"] != "2026-01-05T10:00:00" {
		t.Errorf("last_sync_time = %v", body["last_sync_time"])
	}
	notFound := body["not_found"].([]any)
	errorsList := body["errors"].([]any)
	if len(notFound) != 1 || len(errorsList) != 1 {
		t.Fatalf("not_found/errors = %d/%d", len(notFound), len(errorsList))
	}
	item := notFound[0].(map[string]any)
	assertKeys(t, item, "name", "title", "media_type", "year", "timestamp", "item_number",
		"total_items", "sync_session", "error_type", "error_details", "error_message", "retryable", "failed_at")
	if item["error_type"] != "not_found" || item["retryable"] != false {
		t.Errorf("not_found item = %#v", item)
	}
	if item["error_details"] != "Item not found in Seerr database" {
		t.Errorf("default error details = %v", item["error_details"])
	}
	failed := errorsList[0].(map[string]any)
	if failed["error_type"] != "error" || failed["retryable"] != true || failed["error_details"] != "boom" {
		t.Errorf("error item = %#v", failed)
	}
}

func TestFailedItemsFilterAndEmpty(t *testing.T) {
	st := &fakeStore{}
	fakeViewsStates[st] = &fakeViewsState{
		syncResponses: []fakeSyncItemsResult{
			{page: store.SyncItemsPage{
				Items: []store.SyncItemRow{
					{ID: 1, Title: ptr("Dark"), Status: ptr("not_found")},
					{ID: 2, Title: ptr("Extra"), Status: ptr("error")},
				},
				Total: 2, Sessions: []string{},
			}},
			{page: store.SyncItemsPage{Items: []store.SyncItemRow{}, Sessions: []string{}, Total: 2}},
		},
	}
	body := getJSON(t, newViewsHandler(t, st), "/api/failures?failure_type_filter=not_found")
	if body["filtered_count"].(float64) != 1 {
		t.Errorf("filtered_count = %v, want 1", body["filtered_count"])
	}
	if len(body["not_found"].([]any)) != 1 || len(body["errors"].([]any)) != 0 {
		t.Errorf("split = %v/%v", body["not_found"], body["errors"])
	}
	filters := body["filters"].(map[string]any)
	if filters["failure_type_filter"] != "not_found" {
		t.Errorf("filters = %#v", filters)
	}

	empty := getJSON(t, newViewsHandler(t, &fakeStore{}), "/api/failures")
	if items, ok := empty["not_found"].([]any); !ok || len(items) != 0 {
		t.Errorf("empty not_found = %#v", empty["not_found"])
	}
	if items, ok := empty["errors"].([]any); !ok || len(items) != 0 {
		t.Errorf("empty errors = %#v", empty["errors"])
	}
}

func TestRecentActivityHappyPath(t *testing.T) {
	statuses := []string{"already_available", "requested", "requested", "requested", "requested", "error"}
	items := make([]store.SyncItemRow, 0, len(statuses))
	for i, status := range statuses {
		items = append(items, store.SyncItemRow{
			Title:       ptr("Item"),
			Status:      ptr(status),
			ProcessedAt: ptr("2026-01-02T10:00:00"),
			ItemNumber:  int64(i + 1),
			TotalItems:  int64(len(statuses)),
		})
	}
	st := &fakeStore{}
	fakeViewsStates[st] = &fakeViewsState{
		syncResponses: []fakeSyncItemsResult{{page: store.SyncItemsPage{Items: items}}},
	}

	body := getJSON(t, newViewsHandler(t, st), "/api/activity/recent")
	assertKeys(t, body, "items", "total_items", "page", "limit", "total_pages", "has_next", "has_prev", "log_file_used")
	if body["total_items"].(float64) != 6 || body["page"].(float64) != 1 || body["limit"].(float64) != 5 {
		t.Errorf("meta = %v/%v/%v", body["total_items"], body["page"], body["limit"])
	}
	if body["total_pages"].(float64) != 2 || body["has_next"] != true || body["has_prev"] != false {
		t.Errorf("pagination = %v/%v/%v", body["total_pages"], body["has_next"], body["has_prev"])
	}
	if body["log_file_used"] != "database" {
		t.Errorf("log_file_used = %v", body["log_file_used"])
	}
	paginated := body["items"].([]any)
	if len(paginated) != 5 {
		t.Fatalf("items = %d, want 5", len(paginated))
	}
	first := paginated[0].(map[string]any)
	assertKeys(t, first, "title", "status", "status_text", "timestamp", "position", "total")
	if first["status"] != "available" || first["status_text"] != "Already Available" {
		t.Errorf("available mapping = %v/%v", first["status"], first["status_text"])
	}
	if paginated[1].(map[string]any)["status_text"] != "Requested" {
		t.Errorf("requested mapping = %v", paginated[1])
	}
	if query := fakeViewsStates[st].syncQueries[0]; query.Limit == nil || *query.Limit != 500 {
		t.Errorf("recent fetch limit = %#v", query.Limit)
	}
}

func TestRecentActivityPagingAndEmpty(t *testing.T) {
	items := make([]store.SyncItemRow, 0, 3)
	for i := 0; i < 3; i++ {
		items = append(items, store.SyncItemRow{Title: ptr("Item"), Status: ptr("skipped")})
	}
	st := &fakeStore{}
	fakeViewsStates[st] = &fakeViewsState{
		syncResponses: []fakeSyncItemsResult{{page: store.SyncItemsPage{Items: items}}},
	}
	body := getJSON(t, newViewsHandler(t, st), "/api/activity/recent?page=2&limit=2")
	if body["page"].(float64) != 2 || body["limit"].(float64) != 2 || body["total_pages"].(float64) != 2 {
		t.Errorf("pagination = %#v", body)
	}
	if len(body["items"].([]any)) != 1 {
		t.Errorf("page 2 items = %v", body["items"])
	}
	if body["has_prev"] != true {
		t.Errorf("has_prev = %v", body["has_prev"])
	}

	empty := getJSON(t, newViewsHandler(t, &fakeStore{}), "/api/activity/recent")
	if items, ok := empty["items"].([]any); !ok || len(items) != 0 {
		t.Errorf("empty items = %#v", empty["items"])
	}
	if empty["total_pages"].(float64) != 0 || empty["has_next"] != false {
		t.Errorf("empty pagination = %#v", empty)
	}
}

func TestItemsEnrichedHappyPath(t *testing.T) {
	st := &fakeStore{}
	fakeViewsStates[st] = &fakeViewsState{
		enriched: store.EnrichedItemsPage{
			Items: []store.EnrichedItemRow{{
				ID: 6, Title: ptr("Dune"), MediaType: ptr("movie"), Year: ptr(int64(2021)),
				IMDbID: ptr("tt1"), TMDbID: int64(111), OverseerrID: ptr(int64(99)),
				Status: ptr("requested"), LastSynced: ptr("2026-01-05 10:00:00"),
				PosterURL: ptr("p6"),
				ListSources: []store.ItemListSource{{
					ListType: "imdb", ListID: "ur1", DisplayName: nil,
				}},
			}},
			Total: 4, Page: 1, Limit: 50, TotalPages: 1,
		},
	}
	t.Setenv("OVERSEERR_URL", "http://seerr.local/")

	body := getJSON(t, newViewsHandler(t, st), "/api/items/enriched")
	assertKeys(t, body, "items", "total", "page", "limit", "total_pages")
	if body["total"].(float64) != 4 || body["page"].(float64) != 1 || body["limit"].(float64) != 50 || body["total_pages"].(float64) != 1 {
		t.Errorf("meta = %#v", body)
	}
	item := body["items"].([]any)[0].(map[string]any)
	assertKeys(t, item, "id", "title", "media_type", "year", "imdb_id", "tmdb_id", "overseerr_id",
		"status", "last_synced", "poster_url", "rating", "overview", "genres", "overseerr_url", "list_sources")
	if item["tmdb_id"].(float64) != 111 {
		t.Errorf("tmdb_id = %#v", item["tmdb_id"])
	}
	if item["last_synced"] != "2026-01-05 10:00:00" {
		t.Errorf("last_synced = %v", item["last_synced"])
	}
	if rating, ok := item["rating"]; !ok || rating != nil {
		t.Errorf("rating = %#v (present=%v), want null", rating, ok)
	}
	if overview, ok := item["overview"]; !ok || overview != nil {
		t.Errorf("overview = %#v (present=%v), want null", overview, ok)
	}
	if genres, ok := item["genres"].([]any); !ok || len(genres) != 0 {
		t.Errorf("genres = %#v, want empty array", item["genres"])
	}
	if item["overseerr_url"] != "http://seerr.local/movie/99" {
		t.Errorf("overseerr_url = %v", item["overseerr_url"])
	}
	if sources := item["list_sources"].([]any); len(sources) != 1 {
		t.Errorf("list_sources = %v", sources)
	}
}

func TestItemsEnrichedFilterAndEmpty(t *testing.T) {
	st := &fakeStore{}
	fakeViewsStates[st] = &fakeViewsState{enriched: store.EnrichedItemsPage{Items: []store.EnrichedItemRow{}, Total: 0, Page: 1, Limit: 10, TotalPages: 0}}
	body := getJSON(t, newViewsHandler(t, st), "/api/items/enriched?list_source=imdb:https://www.imdb.com/list/ur1/&page=1&limit=10")
	if items, ok := body["items"].([]any); !ok || len(items) != 0 {
		t.Errorf("items = %#v", body["items"])
	}
	query := fakeViewsStates[st].enrichedQuery
	if query == nil || query.ListType != "imdb" || query.ListID != "https://www.imdb.com/list/ur1/" || query.NormalizedListID != "ur1" {
		t.Errorf("enriched query = %#v", query)
	}
	if query.Page != 1 || query.Limit != 10 {
		t.Errorf("enriched paging = %d/%d", query.Page, query.Limit)
	}

	empty := getJSON(t, newViewsHandler(t, &fakeStore{}), "/api/items/enriched")
	if items, ok := empty["items"].([]any); !ok || len(items) != 0 {
		t.Errorf("empty items = %#v", empty["items"])
	}
	if empty["total"].(float64) != 0 || empty["total_pages"].(float64) != 0 {
		t.Errorf("empty meta = %#v", empty)
	}
}

// --- Live TMDB enrichment (appended) ---

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func tmdbTransport(statusFor func(path string) int, bodyFor func(path string) string) http.RoundTripper {
	return roundTripFunc(func(request *http.Request) (*http.Response, error) {
		status := 200
		if statusFor != nil {
			status = statusFor(request.URL.Path)
		}
		body := "{}"
		if bodyFor != nil {
			body = bodyFor(request.URL.Path)
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    request,
		}, nil
	})
}

func TestItemsEnrichedFillsAndPersistsPoster(t *testing.T) {
	st := &fakeStore{}
	delete(fakePosterUpdates, st)
	fakeViewsStates[st] = &fakeViewsState{
		enriched: store.EnrichedItemsPage{
			Items: []store.EnrichedItemRow{{
				ID: 6, Title: ptr("Dune"), MediaType: ptr("movie"), Year: ptr(int64(2021)),
				IMDbID: ptr("tt1"), TMDbID: int64(111), Status: ptr("requested"),
				PosterURL: nil,
			}},
			Total: 1, Page: 1, Limit: 50, TotalPages: 1,
		},
	}

	client := tmdb.New(tmdb.Config{APIKey: "key", HTTPClient: &http.Client{
		Transport: tmdbTransport(nil, func(string) string {
			return `{"title":"Dune","release_date":"2021-10-22","overview":"Spice.","vote_average":8.2,"poster_path":"/poster.jpg","genres":[{"name":"Science Fiction"}]}`
		}),
	}})
	handler := newHandler(t, st, api.Options{TMDB: client})

	body := getJSON(t, handler, "/api/items/enriched")
	if body["total"].(float64) != 1 || body["page"].(float64) != 1 || body["limit"].(float64) != 50 {
		t.Errorf("pagination changed by enrichment: %#v", body)
	}
	item := body["items"].([]any)[0].(map[string]any)
	if item["overview"] != "Spice." {
		t.Errorf("overview = %#v", item["overview"])
	}
	if rating, ok := item["rating"].(float64); !ok || rating != 8.2 {
		t.Errorf("rating = %#v", item["rating"])
	}
	genres := item["genres"].([]any)
	if len(genres) != 1 || genres[0] != "Science Fiction" {
		t.Errorf("genres = %#v", genres)
	}
	poster, _ := item["poster_url"].(string)
	if !strings.HasPrefix(poster, "/api/images/proxy?url=") ||
		!strings.Contains(poster, "image.tmdb.org") {
		t.Errorf("poster_url = %q, want a proxy-wrapped TMDB poster", poster)
	}
	updates := fakePosterUpdates[st]
	if len(updates) != 1 || updates[0].itemID != 6 || updates[0].url != poster {
		t.Errorf("poster persistence = %#v, want item 6 -> %q", updates, poster)
	}
}

func TestItemsEnrichedWithoutTMDBKeyKeepsShape(t *testing.T) {
	st := &fakeStore{}
	delete(fakePosterUpdates, st)
	fakeViewsStates[st] = &fakeViewsState{
		enriched: store.EnrichedItemsPage{
			Items: []store.EnrichedItemRow{{
				ID: 1, Title: ptr("Dune"), MediaType: ptr("movie"), TMDbID: int64(111),
			}},
			Total: 1, Page: 1, Limit: 50, TotalPages: 1,
		},
	}
	called := false
	client := tmdb.New(tmdb.Config{HTTPClient: &http.Client{
		Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			called = true
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}),
	}})
	handler := newHandler(t, st, api.Options{TMDB: client})

	body := getJSON(t, handler, "/api/items/enriched")
	item := body["items"].([]any)[0].(map[string]any)
	if item["rating"] != nil || item["overview"] != nil {
		t.Errorf("item changed without a key: %#v", item)
	}
	if genres, ok := item["genres"].([]any); !ok || len(genres) != 0 {
		t.Errorf("genres = %#v", item["genres"])
	}
	if item["poster_url"] != nil {
		t.Errorf("poster = %#v", item["poster_url"])
	}
	if called {
		t.Error("TMDB was called without an API key")
	}
	if len(fakePosterUpdates[st]) != 0 {
		t.Errorf("poster was persisted without a key: %#v", fakePosterUpdates[st])
	}
}

func TestItemsEnrichedDegradesPerItemOnTMDBError(t *testing.T) {
	st := &fakeStore{}
	delete(fakePosterUpdates, st)
	fakeViewsStates[st] = &fakeViewsState{
		enriched: store.EnrichedItemsPage{
			Items: []store.EnrichedItemRow{
				{ID: 1, Title: ptr("Broken"), MediaType: ptr("movie"), TMDbID: int64(1)},
				{ID: 2, Title: ptr("Working"), MediaType: ptr("movie"), TMDbID: int64(2)},
			},
			Total: 2, Page: 1, Limit: 50, TotalPages: 1,
		},
	}
	client := tmdb.New(tmdb.Config{APIKey: "key", HTTPClient: &http.Client{
		Transport: tmdbTransport(func(path string) int {
			if strings.Contains(path, "/1") {
				return http.StatusInternalServerError
			}
			return http.StatusOK
		}, func(string) string {
			return `{"title":"Working","release_date":"2021-01-01","overview":"ok","vote_average":7,"poster_path":"/p.jpg","genres":[{"name":"Drama"}]}`
		}),
	}})
	handler := newHandler(t, st, api.Options{TMDB: client})

	body := getJSON(t, handler, "/api/items/enriched")
	items := body["items"].([]any)
	broken := items[0].(map[string]any)
	working := items[1].(map[string]any)
	if broken["overview"] != nil || broken["rating"] != nil {
		t.Errorf("broken item should keep its cached shape: %#v", broken)
	}
	if working["overview"] != "ok" {
		t.Errorf("working item not enriched: %#v", working)
	}
}

func TestItemsEnrichedBoundsConcurrency(t *testing.T) {
	st := &fakeStore{}
	delete(fakePosterUpdates, st)
	const itemCount = 40
	rows := make([]store.EnrichedItemRow, 0, itemCount)
	for i := 1; i <= itemCount; i++ {
		id := int64(i)
		rows = append(rows, store.EnrichedItemRow{
			ID: id, Title: ptr("Item"), MediaType: ptr("movie"), TMDbID: id,
		})
	}
	fakeViewsStates[st] = &fakeViewsState{
		enriched: store.EnrichedItemsPage{Items: rows, Total: itemCount, Page: 1, Limit: 50, TotalPages: 1},
	}

	var mu sync.Mutex
	active, maxActive, calls := 0, 0, 0
	client := tmdb.New(tmdb.Config{APIKey: "key", HTTPClient: &http.Client{
		Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			mu.Lock()
			active++
			calls++
			if active > maxActive {
				maxActive = active
			}
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			active--
			mu.Unlock()
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"title":"Item","overview":"x","vote_average":1}`)),
				Request:    request,
			}, nil
		}),
	}})
	handler := newHandler(t, st, api.Options{TMDB: client})

	body := getJSON(t, handler, "/api/items/enriched")
	if body["total"].(float64) != itemCount {
		t.Errorf("total = %v", body["total"])
	}
	if maxActive > 5 {
		t.Errorf("max concurrent TMDB calls = %d, want <= 5", maxActive)
	}
	if calls > itemCount {
		t.Errorf("TMDB calls = %d, want at most one per item (%d)", calls, itemCount)
	}
}
