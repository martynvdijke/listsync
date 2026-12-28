package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/api"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

type fakeStore struct {
	lists      []store.List
	items      []store.Item
	latest     *store.SyncSummary
	setup      store.SetupStatus
	pingErr    error
	listsErr   error
	itemsErr   error
	latestErr  error
	setupErr   error
	lastType   string
	lastListID string

	sessions        store.SyncSessionsPage
	session         store.SyncSession
	historyStats    store.SyncHistoryStats
	syncStats       store.SyncStats
	quality         store.DataQuality
	breakdown       store.StatusBreakdown
	itemsPage       store.ItemsPage
	sessionsErr     error
	sessionErr      error
	historyStatsErr error
	syncStatsErr    error
	qualityErr      error
	breakdownErr    error
	itemsPageErr    error

	lastSessionsQuery store.SyncSessionsQuery
	lastSessionID     string
	lastItemsQuery    store.ItemsQuery

	seerrUsers    []store.SeerrUser
	seerrUsersErr error

	saveListParams []store.SaveListParams
	saveListErr    error

	updateListUserOK   bool
	updateListUserErr  error
	lastUpdateListType string
	lastUpdateListID   string
	lastUpdateUserID   string

	deleteListOK     bool
	deleteListErr    error
	lastDeleteType   string
	lastDeleteListID string

	// Browser push (FCM) registrations.
	fcmCounts         store.FCMTokenCounts
	fcmCountsErr      error
	lastFCMCountEmail string
	registerFCMErr    error
	lastFCMRegister   store.FCMTokenRegistration
	unregisterRemoved int
	unregisterErr     error
	lastUnregToken    string
	lastUnregEmail    string

	// Image cache administration.
	imageCacheStats  store.ImageCacheStats
	imageCacheErr    error
	cleanupDeleted   int
	cleanupErr       error
	lastCleanupHours int
	cachedImages     []store.CachedImage
	cachedImagesErr  error
	lastImageLimit   int

	// Seerr writes.
	savedSeerrUsers   []store.SeerrUser
	saveSeerrUsersErr error

	// Sync interval.
	syncInterval    float64
	syncIntervalErr error
	setIntervalErr  error
	setInterval     float64
	setIntervalOK   bool

	// Settings writes and setup wizard.
	savedSettings  []store.SaveSettingParams
	saveSettingErr error
	markSetupCalls int
	markSetupErr   error

	// Sync control recording stubs.
	startSyncID     int64
	startSyncParams store.StartSyncParams
	startSyncErr    error
	heartbeatErr    error
	cancelErr       error
	clearStaleCount int
	clearStaleErr   error
	endSyncErr      error
	updateListsErr  error
	addSyncItemID   int64
	addSyncItemErr  error
	currentSync     *store.CurrentSync
	currentSyncErr  error

	// Image proxy cache (phase 5).
	cachedImage      *store.CachedImageRecord
	cachedImageErr   error
	lastCachedURL    string
	savedCachedImage *store.SaveCachedImageParams
	saveCachedErr    error
	touchedURL       string
	touchCachedErr   error

	// Audit trail.
	auditEntries []store.AuditEntry
	auditErr     error
	auditQueries []store.AuditQuery
}

func (f *fakeStore) Ping(context.Context) error { return f.pingErr }

func (f *fakeStore) Lists(context.Context) ([]store.List, error) {
	return f.lists, f.listsErr
}

func (f *fakeStore) ListItems(_ context.Context, listType, listID string) ([]store.Item, error) {
	f.lastType, f.lastListID = listType, listID
	return f.items, f.itemsErr
}

func (f *fakeStore) LatestSync(context.Context) (*store.SyncSummary, error) {
	return f.latest, f.latestErr
}

func (f *fakeStore) SetupStatus(context.Context) (store.SetupStatus, error) {
	return f.setup, f.setupErr
}

func (f *fakeStore) SyncSessions(_ context.Context, q store.SyncSessionsQuery) (store.SyncSessionsPage, error) {
	f.lastSessionsQuery = q
	return f.sessions, f.sessionsErr
}

func (f *fakeStore) SyncSessionByID(_ context.Context, sessionID string) (store.SyncSession, error) {
	f.lastSessionID = sessionID
	return f.session, f.sessionErr
}

func (f *fakeStore) SyncHistoryStats(context.Context) (store.SyncHistoryStats, error) {
	return f.historyStats, f.historyStatsErr
}

func (f *fakeStore) SyncStats(context.Context) (store.SyncStats, error) {
	return f.syncStats, f.syncStatsErr
}

func (f *fakeStore) DataQuality(context.Context) (store.DataQuality, error) {
	return f.quality, f.qualityErr
}

func (f *fakeStore) StatusBreakdown(context.Context) (store.StatusBreakdown, error) {
	return f.breakdown, f.breakdownErr
}

func (f *fakeStore) Items(_ context.Context, q store.ItemsQuery) (store.ItemsPage, error) {
	f.lastItemsQuery = q
	return f.itemsPage, f.itemsPageErr
}

func (f *fakeStore) SeerrUsers(context.Context) ([]store.SeerrUser, error) {
	return f.seerrUsers, f.seerrUsersErr
}

func (f *fakeStore) SaveSeerrUsers(_ context.Context, users []store.SeerrUser) error {
	f.savedSeerrUsers = users
	return f.saveSeerrUsersErr
}

func (f *fakeStore) SyncInterval(context.Context) (float64, error) {
	return f.syncInterval, f.syncIntervalErr
}

func (f *fakeStore) SetSyncInterval(_ context.Context, hours float64) error {
	f.setInterval = hours
	f.setIntervalOK = true
	return f.setIntervalErr
}

func (f *fakeStore) SaveSetting(_ context.Context, p store.SaveSettingParams) error {
	f.savedSettings = append(f.savedSettings, p)
	return f.saveSettingErr
}

func (f *fakeStore) MarkSetupComplete(context.Context) error {
	f.markSetupCalls++
	return f.markSetupErr
}

func (f *fakeStore) StartSync(_ context.Context, p store.StartSyncParams) (int64, error) {
	f.startSyncParams = p
	return f.startSyncID, f.startSyncErr
}

func (f *fakeStore) HeartbeatSync(context.Context, string) error { return f.heartbeatErr }

func (f *fakeStore) CancelSync(context.Context, string) error { return f.cancelErr }

func (f *fakeStore) ClearStaleSyncs(context.Context, int) (int, error) {
	return f.clearStaleCount, f.clearStaleErr
}

func (f *fakeStore) EndSync(context.Context, string, *string) error { return f.endSyncErr }

func (f *fakeStore) UpdateSyncLists(context.Context, string, string, string) error {
	return f.updateListsErr
}

func (f *fakeStore) AddSyncItem(_ context.Context, _ store.AddSyncItemParams) (int64, error) {
	return f.addSyncItemID, f.addSyncItemErr
}

func (f *fakeStore) CurrentSync(context.Context, bool) (*store.CurrentSync, error) {
	return f.currentSync, f.currentSyncErr
}

func (f *fakeStore) SaveList(_ context.Context, p store.SaveListParams) error {
	f.saveListParams = append(f.saveListParams, p)
	return f.saveListErr
}

func (f *fakeStore) UpdateListUser(_ context.Context, listType, listID, userID string) (bool, error) {
	f.lastUpdateListType, f.lastUpdateListID, f.lastUpdateUserID = listType, listID, userID
	return f.updateListUserOK, f.updateListUserErr
}

func (f *fakeStore) DeleteList(_ context.Context, listType, listID string) (bool, error) {
	f.lastDeleteType, f.lastDeleteListID = listType, listID
	return f.deleteListOK, f.deleteListErr
}

func (f *fakeStore) RegisterFCMToken(_ context.Context, registration store.FCMTokenRegistration) error {
	f.lastFCMRegister = registration
	return f.registerFCMErr
}

func (f *fakeStore) UnregisterFCMToken(_ context.Context, token, userEmail string) (int, error) {
	f.lastUnregToken, f.lastUnregEmail = token, userEmail
	return f.unregisterRemoved, f.unregisterErr
}

func (f *fakeStore) FCMTokenCounts(_ context.Context, userEmail string) (store.FCMTokenCounts, error) {
	f.lastFCMCountEmail = userEmail
	return f.fcmCounts, f.fcmCountsErr
}

func (f *fakeStore) ImageCacheStats(context.Context) (store.ImageCacheStats, error) {
	return f.imageCacheStats, f.imageCacheErr
}

func (f *fakeStore) CleanupExpiredImages(_ context.Context, hours int) (int, error) {
	f.lastCleanupHours = hours
	return f.cleanupDeleted, f.cleanupErr
}

func (f *fakeStore) ImageCacheList(_ context.Context, limit int) ([]store.CachedImage, error) {
	f.lastImageLimit = limit
	return f.cachedImages, f.cachedImagesErr
}

// Image proxy cache (phase 5).

func (f *fakeStore) CachedImageByURL(_ context.Context, imageURL string) (*store.CachedImageRecord, error) {
	f.lastCachedURL = imageURL
	return f.cachedImage, f.cachedImageErr
}

func (f *fakeStore) SaveCachedImage(_ context.Context, p store.SaveCachedImageParams) error {
	f.savedCachedImage = &p
	return f.saveCachedErr
}

func (f *fakeStore) TouchCachedImage(_ context.Context, imageURL string) error {
	f.touchedURL = imageURL
	return f.touchCachedErr
}

func newHandler(t *testing.T, st api.Store, opts api.Options) http.Handler {
	t.Helper()
	handler, err := api.New(st, opts)
	if err != nil {
		t.Fatalf("api.New() error = %v", err)
	}
	return handler
}

func decode(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response %q: %v", recorder.Body.String(), err)
	}
	return body
}

func ptr[T any](value T) *T { return &value }

func TestHealth(t *testing.T) {
	handler := newHandler(t, &fakeStore{
		latest: &store.SyncSummary{
			SessionID: "session-1",
			Status:    ptr("completed"),
			StartTime: ptr("2026-11-03 12:00:00"),
			EndTime:   ptr("2026-11-03 12:01:00"),
		},
	}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/system/health", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["database"] != true || body["sync_status"] != "idle" || body["last_sync"] != "2026-11-03 12:01:00" {
		t.Fatalf("body = %#v", body)
	}
}

func TestHealthNextSync(t *testing.T) {
	handler := newHandler(t, &fakeStore{
		latest: &store.SyncSummary{
			SessionID: "session-1",
			Status:    ptr("completed"),
			StartTime: ptr("2026-11-03 12:00:00"),
			EndTime:   ptr("2026-11-03 12:01:00"),
		},
		syncInterval: 2,
	}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/system/health", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["next_sync"] != "2026-11-03T14:01:00" {
		t.Fatalf("next_sync = %#v", body["next_sync"])
	}
	if body["last_sync"] != "2026-11-03 12:01:00" {
		t.Fatalf("last_sync = %#v", body["last_sync"])
	}
}

func TestHealthNextSyncNullWithoutLastSync(t *testing.T) {
	handler := newHandler(t, &fakeStore{syncInterval: 2}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/system/health", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if value, ok := body["next_sync"]; !ok || value != nil {
		t.Fatalf("next_sync = %#v", body["next_sync"])
	}
}

func TestHealthNextSyncSuppressedWhileRunning(t *testing.T) {
	handler := newHandler(t, &fakeStore{
		latest: &store.SyncSummary{
			SessionID:  "session-1",
			Status:     ptr("running"),
			StartTime:  ptr("2026-11-03 12:00:00"),
			EndTime:    ptr("2026-11-03 12:01:00"),
			InProgress: true,
		},
		syncInterval: 2,
	}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/system/health", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if value, ok := body["next_sync"]; !ok || value != nil {
		t.Fatalf("next_sync = %#v", body["next_sync"])
	}
}

func TestListsShape(t *testing.T) {
	handler := newHandler(t, &fakeStore{
		lists: []store.List{{
			ListType:        "imdb",
			ListID:          "ur35378749",
			ListURL:         "https://www.imdb.com/user/ur35378749/watchlist",
			ItemCount:       228,
			LastSynced:      ptr("2026-11-03 12:00:00"),
			UserID:          "1",
			UserDisplayName: ptr("Martijn"),
		}},
	}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/lists", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	lists, ok := body["lists"].([]any)
	if !ok || len(lists) != 1 {
		t.Fatalf("lists = %#v", body["lists"])
	}
	list := lists[0].(map[string]any)
	if list["id"] != float64(1) || list["list_type"] != "imdb" || list["display_name"] != "watchlist" {
		t.Fatalf("list = %#v", list)
	}
	if list["user_display_name"] != "Martijn" || list["item_count"] != float64(228) {
		t.Fatalf("list = %#v", list)
	}
}

func TestListItemsDecodesEncodedURL(t *testing.T) {
	fake := &fakeStore{items: []store.Item{
		{ID: 1, Title: "Arrival", MediaType: "movie", PosterURL: ptr("https://img/arrival.jpg")},
		{ID: 2, Title: "Severance", MediaType: "tv"},
	}}
	handler := newHandler(t, fake, api.Options{})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/lists/imdb/https%3A%2F%2Fwww.imdb.com%2Flist%2Fls123/items?limit=1", nil)
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.lastType != "imdb" || fake.lastListID != "https://www.imdb.com/list/ls123" {
		t.Fatalf("parsed list = %q/%q", fake.lastType, fake.lastListID)
	}
	body := decode(t, recorder)
	items := body["items"].([]any)
	if len(items) != 1 || body["total"] != float64(2) || body["has_more"] != true {
		t.Fatalf("body = %#v", body)
	}
	if items[0].(map[string]any)["poster_url"] != "https://img/arrival.jpg" {
		t.Fatalf("item = %#v", items[0])
	}
}

func TestAuthToken(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{APIToken: "secret"})

	health := httptest.NewRecorder()
	handler.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/api/system/health", nil))
	if health.Code != http.StatusOK {
		t.Fatalf("public health status = %d", health.Code)
	}

	unauthorized := httptest.NewRecorder()
	handler.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, "/api/lists", nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status = %d", unauthorized.Code)
	}

	authorizedRequest := httptest.NewRequest(http.MethodGet, "/api/lists", nil)
	authorizedRequest.Header.Set("Authorization", "Bearer secret")
	authorized := httptest.NewRecorder()
	handler.ServeHTTP(authorized, authorizedRequest)
	if authorized.Code != http.StatusOK {
		t.Fatalf("authorized status = %d, body = %s", authorized.Code, authorized.Body.String())
	}
}

func TestListItemsUnknownTypeStillRoutesToHandler(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/lists/unknown/unknown/items", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.lastType != "unknown" || fake.lastListID != "unknown" {
		t.Fatalf("parsed list = %q/%q", fake.lastType, fake.lastListID)
	}
}

func TestUnknownAPIRouteIsJSON404(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/unknown?x=1", nil))

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content type = %q", got)
	}
	if body := decode(t, recorder); body["detail"] != "not found" {
		t.Fatalf("body = %#v", body)
	}
}

func TestUnknownListSubresourceIsJSON404(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/lists/imdb", nil))

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if body := decode(t, recorder); body["detail"] != "not found" {
		t.Fatalf("body = %#v", body)
	}
}

func TestCORSAllowedOrigin(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{AllowedOrigins: []string{"https://listsync.vandijke.xyz"}})
	request := httptest.NewRequest(http.MethodGet, "/api/lists", nil)
	request.Header.Set("Origin", "https://listsync.vandijke.xyz")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if got := recorder.Header().Get("Access-Control-Allow-Origin"); got != "https://listsync.vandijke.xyz" {
		t.Fatalf("Access-Control-Allow-Origin = %q", got)
	}
}

func TestSyncHistoryQueryParams(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet,
		"/api/sync-history?limit=10&offset=5&type=full&start_date=2026-01-01&end_date=2026-02-01", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	want := store.SyncSessionsQuery{
		Limit:     10,
		Offset:    5,
		SyncType:  "full",
		StartDate: "2026-01-01",
		EndDate:   "2026-02-01",
	}
	if fake.lastSessionsQuery != want {
		t.Fatalf("query = %#v, want %#v", fake.lastSessionsQuery, want)
	}
}

func TestSyncHistoryRejectsUnknownTypeAndBadLimit(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/sync-history?type=bogus", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	if fake.lastSessionsQuery.SyncType != "" {
		t.Fatalf("sync type = %q, want empty", fake.lastSessionsQuery.SyncType)
	}

	bad := httptest.NewRecorder()
	handler.ServeHTTP(bad, httptest.NewRequest(http.MethodGet, "/api/sync-history?limit=0", nil))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", bad.Code, bad.Body.String())
	}
	if body := decode(t, bad); body["detail"] != "limit must be between 1 and 100" {
		t.Fatalf("body = %#v", body)
	}
}

func TestSyncHistorySessionNotFound(t *testing.T) {
	fake := &fakeStore{sessionErr: store.ErrNotFound}
	handler := newHandler(t, fake, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/sync-history/session-42", nil))

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if body := decode(t, recorder); body["detail"] != "Sync session not found" {
		t.Fatalf("body = %#v", body)
	}
	if fake.lastSessionID != "session-42" {
		t.Fatalf("session id = %q", fake.lastSessionID)
	}
}

func TestStatsRoutesServeJSON(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})

	for _, path := range []string{"/api/stats/sync", "/api/stats/data-quality", "/api/stats/status-breakdown"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s status = %d, body = %s", path, recorder.Code, recorder.Body.String())
		}
		if ct := recorder.Header().Get("Content-Type"); ct != "application/json" {
			t.Fatalf("%s content type = %q", path, ct)
		}
		decode(t, recorder)
	}
}

func TestItemsQueryParams(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet,
		"/api/items?page=2&limit=10&search=arrival&media_type=movie&status=requested", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	want := store.ItemsQuery{Page: 2, Limit: 10, Search: "arrival", MediaType: "movie", Status: "requested"}
	if fake.lastItemsQuery != want {
		t.Fatalf("query = %#v, want %#v", fake.lastItemsQuery, want)
	}

	bad := httptest.NewRecorder()
	handler.ServeHTTP(bad, httptest.NewRequest(http.MethodGet, "/api/items?limit=0", nil))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", bad.Code, bad.Body.String())
	}
	if body := decode(t, bad); body["detail"] != "limit must be between 1 and 200" {
		t.Fatalf("body = %#v", body)
	}
}

func TestInternalErrorShape(t *testing.T) {
	handler := newHandler(t, &fakeStore{listsErr: errors.New("database down")}, api.Options{})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/lists", nil))

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", recorder.Code)
	}
	if body := decode(t, recorder); body["detail"] != "internal server error" {
		t.Fatalf("body = %#v", body)
	}
}

// --- Structured reporting views fake support (appended) ---

type fakeSyncItemsResult struct {
	page store.SyncItemsPage
	err  error
}

type fakeViewsState struct {
	syncResponses []fakeSyncItemsResult
	syncCalls     int
	syncQueries   []store.SyncItemsQuery

	requested      store.RequestedItemsPage
	requestedErr   error
	requestedQuery *store.RequestedItemsQuery

	enriched      store.EnrichedItemsPage
	enrichedErr   error
	enrichedQuery *store.EnrichedItemsQuery
}

var fakeViewsStates = map[*fakeStore]*fakeViewsState{}

func (f *fakeStore) SyncItems(_ context.Context, q store.SyncItemsQuery) (store.SyncItemsPage, error) {
	state := fakeViewsStates[f]
	if state == nil {
		return store.SyncItemsPage{Items: []store.SyncItemRow{}, Sessions: []string{}}, nil
	}
	state.syncQueries = append(state.syncQueries, q)
	var result fakeSyncItemsResult
	switch {
	case state.syncCalls < len(state.syncResponses):
		result = state.syncResponses[state.syncCalls]
	case len(state.syncResponses) > 0:
		result = state.syncResponses[len(state.syncResponses)-1]
	}
	state.syncCalls++
	if result.page.Items == nil {
		result.page.Items = []store.SyncItemRow{}
	}
	if result.page.Sessions == nil {
		result.page.Sessions = []string{}
	}
	return result.page, result.err
}

func (f *fakeStore) RequestedItems(_ context.Context, q store.RequestedItemsQuery) (store.RequestedItemsPage, error) {
	state := fakeViewsStates[f]
	if state == nil {
		return store.RequestedItemsPage{Items: []store.RequestedItemRow{}}, nil
	}
	state.requestedQuery = &q
	if state.requested.Items == nil {
		state.requested.Items = []store.RequestedItemRow{}
	}
	return state.requested, state.requestedErr
}

func (f *fakeStore) EnrichedItems(_ context.Context, q store.EnrichedItemsQuery) (store.EnrichedItemsPage, error) {
	state := fakeViewsStates[f]
	if state == nil {
		return store.EnrichedItemsPage{Items: []store.EnrichedItemRow{}}, nil
	}
	state.enrichedQuery = &q
	if state.enriched.Items == nil {
		state.enriched.Items = []store.EnrichedItemRow{}
	}
	return state.enriched, state.enrichedErr
}

// --- Live TMDB enrichment fake support (appended) ---

type fakePosterUpdate struct {
	itemID int64
	url    string
}

var fakePosterUpdates = map[*fakeStore][]fakePosterUpdate{}

func (f *fakeStore) UpdateItemPosterURL(_ context.Context, itemID int64, posterURL string) error {
	fakePosterUpdates[f] = append(fakePosterUpdates[f], fakePosterUpdate{itemID: itemID, url: posterURL})
	return nil
}

func (f *fakeStore) RecordAudit(_ context.Context, entry store.AuditEntry) (int64, error) {
	if f.auditErr != nil {
		return 0, f.auditErr
	}
	if entry.CreatedAt == "" {
		entry.CreatedAt = "2026-01-01T00:00:00Z"
	}
	entry.ID = int64(len(f.auditEntries) + 1)
	f.auditEntries = append(f.auditEntries, entry)
	return entry.ID, nil
}

func (f *fakeStore) ListAudit(_ context.Context, q store.AuditQuery) (store.AuditPage, error) {
	f.auditQueries = append(f.auditQueries, q)
	if f.auditErr != nil {
		return store.AuditPage{}, f.auditErr
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	// Newest first: reverse the append order.
	entries := make([]store.AuditEntry, 0, len(f.auditEntries))
	for i := len(f.auditEntries) - 1; i >= 0; i-- {
		entries = append(entries, f.auditEntries[i])
	}
	total := len(entries)
	start := q.Offset
	if start > total {
		start = total
	}
	end := start + limit
	if end > total {
		end = total
	}
	return store.AuditPage{Entries: entries[start:end], Total: total, Limit: limit, Offset: q.Offset}, nil
}

// --- /api route-miss 404 before auth (appended) ---

func TestUnknownAPIPathIs404BeforeAuth(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{APIToken: "secret"})

	withoutToken := httptest.NewRecorder()
	handler.ServeHTTP(withoutToken, httptest.NewRequest(http.MethodGet, "/api/does-not-exist", nil))
	if withoutToken.Code != http.StatusNotFound {
		t.Fatalf("no token: status = %d, want 404", withoutToken.Code)
	}
	if body := decode(t, withoutToken); body["detail"] != "not found" {
		t.Fatalf("no token: body = %#v", body)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/does-not-exist", nil)
	request.Header.Set("Authorization", "Bearer secret")
	withToken := httptest.NewRecorder()
	handler.ServeHTTP(withToken, request)
	if withToken.Code != http.StatusNotFound {
		t.Fatalf("with token: status = %d, want 404", withToken.Code)
	}
	if body := decode(t, withToken); body["detail"] != "not found" {
		t.Fatalf("with token: body = %#v", body)
	}
}

func TestKnownAPIRouteStillRequiresToken(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{APIToken: "secret"})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/lists", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestNonAPINavigationStillUsesGate(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, forwardOptions())

	request := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	request.Header.Set("Accept", "text/html")
	request.RemoteAddr = "10.1.2.3:4567"
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusFound {
		t.Fatalf("status = %d, want a login redirect", recorder.Code)
	}
	if location := recorder.Header().Get("Location"); !strings.HasPrefix(location, "/login?redirect=") {
		t.Fatalf("Location = %q, want the login redirect", location)
	}
}
