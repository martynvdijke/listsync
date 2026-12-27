package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/store"
)

type collectionsTestStore struct {
	Store
	lists    []store.List
	listsErr error
}

func (c *collectionsTestStore) Lists(context.Context) ([]store.List, error) {
	return c.lists, c.listsErr
}

const collectionsFixture = `{
  "generatedAt": "2026-01-01T00:00:00.000Z",
  "globalAverage": 6.5,
  "totalCollections": 5,
  "collections": [
    {
      "franchise": "Harry Potter Collection",
      "popularityScore": 7.1702,
      "averageRating": 7.82,
      "totalMovies": 8,
      "totalVotes": 177711,
      "collectionId": 1241,
      "poster_path": "/hp.jpg",
      "backdrop_path": "/hpb.jpg",
      "overview": "Wizards.",
      "highestRatedMovie": {"id": 12445, "title": "Deathly Hallows 2", "rating": 8.083},
      "lowestRatedMovie": {"id": 675, "title": "Order of the Phoenix", "rating": 7.674},
      "movieIds": [671, 12445],
      "movieRatings": [
        {"id": 671, "title": "Philosopher's Stone", "original_title": "Philosopher's Stone", "rating": 7.9, "voteCount": 28812, "releaseDate": "2001-11-16", "poster_path": "/a.jpg", "imdb_id": "tt0241527"},
        {"id": 12445, "title": "Deathly Hallows 2", "original_title": "Deathly Hallows 2", "rating": 8.1, "voteCount": 30000, "releaseDate": "2011-07-07", "poster_path": "/b.jpg"}
      ]
    },
    {
      "franchise": "Marvel Cinematic Universe",
      "popularityScore": 9.1,
      "averageRating": 7.1,
      "totalMovies": 3,
      "totalVotes": 500,
      "movieIds": [100, 200],
      "movieRatings": [
        {"id": 100, "title": "Iron Man", "voteCount": 100, "releaseDate": "2008-05-02"},
        {"id": 200, "title": "The Avengers", "voteCount": 50, "releaseDate": "2012-05-04"}
      ]
    },
    {
      "franchise": "Small Collection",
      "popularityScore": 1.5,
      "averageRating": 6.0,
      "totalMovies": 2,
      "totalVotes": 10,
      "movieIds": [1],
      "movieRatings": [
        {"id": 1, "title": "Small Movie", "voteCount": 5, "releaseDate": "1999-01-01"}
      ]
    },
    {
      "franchise": "Fallback Collection",
      "totalMovies": 2,
      "totalVotes": 20,
      "movieIds": [11, 12],
      "movieRatings": []
    },
    {
      "franchise": "Empty Collection",
      "totalMovies": 0,
      "totalVotes": 0,
      "movieIds": [],
      "movieRatings": []
    }
  ]
}`

func writeCollectionsFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "popular-collections-revised.json")
	if err := os.WriteFile(path, []byte(collectionsFixture), 0o644); err != nil {
		t.Fatalf("write catalogue: %v", err)
	}
	return path
}

func useCollectionsCatalogue(t *testing.T, path string) {
	t.Helper()
	old := collectionsCatalogueFile
	collectionsCatalogueFile = func() string { return path }
	t.Cleanup(func() { collectionsCatalogueFile = old })
}

func newCollectionsHandler(t *testing.T, st *collectionsTestStore) http.Handler {
	t.Helper()
	handler, err := New(st, Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return handler
}

func collectionStringPtr(value string) *string { return &value }

func syncedList() *collectionsTestStore {
	return &collectionsTestStore{lists: []store.List{
		{ListType: "collections", ListID: "Harry Potter Collection", ItemCount: 8, LastSynced: collectionStringPtr("2026-01-01 10:00:00")},
		{ListType: "collections", ListID: "Small Collection", ItemCount: 0},
		{ListType: "imdb", ListID: "ur1", ItemCount: 3},
	}}
}

func collectionsJSON(t *testing.T, handler http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(method, path, reader))
	decoded := map[string]any{}
	if recorder.Body.Len() > 0 {
		if err := json.Unmarshal(recorder.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("decode %q: %v", recorder.Body.String(), err)
		}
	}
	return recorder.Code, decoded
}

func assertJSONKeys(t *testing.T, value map[string]any, want ...string) {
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

func franchiseOrder(collections []any) []string {
	order := make([]string, 0, len(collections))
	for _, raw := range collections {
		order = append(order, raw.(map[string]any)["franchise"].(string))
	}
	return order
}

func TestCollectionsListSortSearchPaging(t *testing.T) {
	useCollectionsCatalogue(t, writeCollectionsFixture(t))
	handler := newCollectionsHandler(t, syncedList())

	status, body := collectionsJSON(t, handler, http.MethodGet, "/api/collections", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %#v", status, body)
	}
	assertJSONKeys(t, body, "collections", "total", "page", "total_pages", "limit")
	if body["total"].(float64) != 5 || body["page"].(float64) != 1 || body["limit"].(float64) != 50 || body["total_pages"].(float64) != 1 {
		t.Errorf("meta = %#v", body)
	}
	order := franchiseOrder(body["collections"].([]any))
	want := []string{"Harry Potter Collection", "Marvel Cinematic Universe", "Fallback Collection", "Small Collection", "Empty Collection"}
	if strings.Join(order, "|") != strings.Join(want, "|") {
		t.Errorf("order = %v, want %v", order, want)
	}
	harry := body["collections"].([]any)[0].(map[string]any)
	info := harry["_synced_info"].(map[string]any)
	if info["item_count"].(float64) != 8 || info["last_synced"] != "2026-01-01 10:00:00" {
		t.Errorf("synced info = %#v", info)
	}
	if harry["totalVotes"].(float64) != 177711 || harry["collectionId"].(float64) != 1241 {
		t.Errorf("raw collection fields = %#v", harry)
	}
	if len(harry["movieRatings"].([]any)) != 2 {
		t.Errorf("movieRatings dropped = %#v", harry["movieRatings"])
	}
	if body["collections"].([]any)[1].(map[string]any)["_synced_info"] != nil {
		t.Errorf("un_synced info = %#v", body["collections"].([]any)[1])
	}

	_, body = collectionsJSON(t, handler, http.MethodGet, "/api/collections?search=MARVEL", "")
	if body["total"].(float64) != 1 || franchiseOrder(body["collections"].([]any))[0] != "Marvel Cinematic Universe" {
		t.Errorf("search = %#v", body)
	}

	_, body = collectionsJSON(t, handler, http.MethodGet, "/api/collections?sort=name", "")
	order = franchiseOrder(body["collections"].([]any))
	want = []string{"Empty Collection", "Fallback Collection", "Harry Potter Collection", "Marvel Cinematic Universe", "Small Collection"}
	if strings.Join(order, "|") != strings.Join(want, "|") {
		t.Errorf("name order = %v, want %v", order, want)
	}

	_, body = collectionsJSON(t, handler, http.MethodGet, "/api/collections?page=2&limit=2", "")
	order = franchiseOrder(body["collections"].([]any))
	want = []string{"Fallback Collection", "Small Collection"}
	if strings.Join(order, "|") != strings.Join(want, "|") {
		t.Errorf("page 2 = %v, want %v", order, want)
	}
	if body["total_pages"].(float64) != 3 {
		t.Errorf("total_pages = %v", body["total_pages"])
	}

	status, _ = collectionsJSON(t, handler, http.MethodGet, "/api/collections?sort=nope", "")
	if status != http.StatusBadRequest {
		t.Errorf("invalid sort status = %d", status)
	}
}

func TestCollectionsPopular(t *testing.T) {
	useCollectionsCatalogue(t, writeCollectionsFixture(t))
	handler := newCollectionsHandler(t, syncedList())

	status, body := collectionsJSON(t, handler, http.MethodGet, "/api/collections/popular", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	assertJSONKeys(t, body, "collections")
	order := franchiseOrder(body["collections"].([]any))
	want := []string{"Harry Potter Collection", "Marvel Cinematic Universe", "Fallback Collection", "Small Collection", "Empty Collection"}
	if strings.Join(order, "|") != strings.Join(want, "|") {
		t.Errorf("order = %v, want %v", order, want)
	}
	if body["collections"].([]any)[0].(map[string]any)["_synced_info"] == nil {
		t.Errorf("popular missing synced info")
	}
}

func TestCollectionsRandom(t *testing.T) {
	useCollectionsCatalogue(t, writeCollectionsFixture(t))
	handler := newCollectionsHandler(t, syncedList())

	status, body := collectionsJSON(t, handler, http.MethodGet, "/api/collections/random", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	assertJSONKeys(t, body, "collections")
	collections := body["collections"].([]any)
	if len(collections) != 2 {
		t.Fatalf("random = %d, want the two collections with 3+ movies", len(collections))
	}
	for _, raw := range collections {
		collection := raw.(map[string]any)
		assertJSONKeys(t, collection, "franchise", "totalMovies", "totalVotes", "averageRating", "popularityScore", "poster_url")
		if collection["poster_url"] != nil {
			t.Errorf("poster_url = %v, want null", collection["poster_url"])
		}
	}

	oldSample := collectionsRandomSample
	collectionsRandomSample = func(items []map[string]any, count int) []map[string]any {
		return items[:count]
	}
	t.Cleanup(func() { collectionsRandomSample = oldSample })
	_, body = collectionsJSON(t, handler, http.MethodGet, "/api/collections/random?count=1", "")
	if len(body["collections"].([]any)) != 1 {
		t.Errorf("count=1 returned %d", len(body["collections"].([]any)))
	}

	for _, path := range []string{"/api/collections/random?count=0", "/api/collections/random?count=21"} {
		status, _ = collectionsJSON(t, handler, http.MethodGet, path, "")
		if status != http.StatusBadRequest {
			t.Errorf("%s status = %d", path, status)
		}
	}
}

func TestCollectionsRandomEmptyCatalogue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(path, []byte(`{"collections": []}`), 0o644); err != nil {
		t.Fatalf("write empty catalogue: %v", err)
	}
	useCollectionsCatalogue(t, path)
	handler := newCollectionsHandler(t, &collectionsTestStore{})

	status, body := collectionsJSON(t, handler, http.MethodGet, "/api/collections/random", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if collections, ok := body["collections"].([]any); !ok || len(collections) != 0 {
		t.Errorf("collections = %#v", body["collections"])
	}
	_, body = collectionsJSON(t, handler, http.MethodGet, "/api/collections", "")
	if body["total"].(float64) != 0 || body["total_pages"].(float64) != 0 || len(body["collections"].([]any)) != 0 {
		t.Errorf("empty list = %#v", body)
	}
	_, body = collectionsJSON(t, handler, http.MethodGet, "/api/collections/popular", "")
	if len(body["collections"].([]any)) != 0 {
		t.Errorf("empty popular = %#v", body)
	}
}

func TestCollectionsSynced(t *testing.T) {
	useCollectionsCatalogue(t, writeCollectionsFixture(t))
	handler := newCollectionsHandler(t, syncedList())

	status, body := collectionsJSON(t, handler, http.MethodGet, "/api/collections/synced", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	assertJSONKeys(t, body, "synced_collections")
	synced := body["synced_collections"].(map[string]any)
	if len(synced) != 2 {
		t.Fatalf("synced = %#v", synced)
	}
	harry := synced["Harry Potter Collection"].(map[string]any)
	if harry["last_synced"] != "2026-01-01 10:00:00" || harry["item_count"].(float64) != 8 {
		t.Errorf("harry = %#v", harry)
	}
	small := synced["Small Collection"].(map[string]any)
	if small["last_synced"] != nil || small["item_count"].(float64) != 0 {
		t.Errorf("small = %#v", small)
	}
}

func TestCollectionsDetail(t *testing.T) {
	useCollectionsCatalogue(t, writeCollectionsFixture(t))
	handler := newCollectionsHandler(t, &collectionsTestStore{})

	status, body := collectionsJSON(t, handler, http.MethodGet, "/api/collections/Harry%20Potter%20Collection", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %#v", status, body)
	}
	if body["franchise"] != "Harry Potter Collection" || body["totalVotes"].(float64) != 177711 {
		t.Errorf("detail = %#v", body)
	}
	if _, ok := body["_synced_info"]; ok {
		t.Errorf("detail should not include _synced_info: %#v", body["_synced_info"])
	}
	if len(body["movieRatings"].([]any)) != 2 {
		t.Errorf("detail lost movieRatings")
	}

	status, body = collectionsJSON(t, handler, http.MethodGet, "/api/collections/Unknown", "")
	if status != http.StatusNotFound || body["detail"] != "Collection not found: Unknown" {
		t.Fatalf("unknown = %d/%#v", status, body)
	}
}

func TestCollectionMovies(t *testing.T) {
	useCollectionsCatalogue(t, writeCollectionsFixture(t))
	handler := newCollectionsHandler(t, &collectionsTestStore{})

	status, body := collectionsJSON(t, handler, http.MethodGet, "/api/collections/Harry%20Potter%20Collection/movies", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	assertJSONKeys(t, body, "franchise", "movies", "total")
	if body["franchise"] != "Harry Potter Collection" || body["total"].(float64) != 2 {
		t.Errorf("body = %#v", body)
	}
	movies := body["movies"].([]any)
	if movies[0].(map[string]any)["id"].(float64) != 671 || movies[1].(map[string]any)["id"].(float64) != 12445 {
		t.Errorf("movie order = %#v", movies)
	}

	_, body = collectionsJSON(t, handler, http.MethodGet, "/api/collections/Fallback%20Collection/movies", "")
	movies = body["movies"].([]any)
	if len(movies) != 2 {
		t.Fatalf("fallback movies = %#v", movies)
	}
	first := movies[0].(map[string]any)
	assertJSONKeys(t, first, "title", "media_type", "year", "tmdb_id", "imdb_id")
	if first["title"] != "Movie 11" || first["media_type"] != "movie" || first["tmdb_id"].(float64) != 11 || first["year"] != nil || first["imdb_id"] != nil {
		t.Errorf("fallback item = %#v", first)
	}
	if movies[1].(map[string]any)["tmdb_id"].(float64) != 12 {
		t.Errorf("fallback order = %#v", movies)
	}

	status, body = collectionsJSON(t, handler, http.MethodGet, "/api/collections/Unknown/movies", "")
	if status != http.StatusNotFound || body["detail"] != "Collection not found: Unknown" {
		t.Fatalf("unknown movies = %d/%#v", status, body)
	}
}

func TestCollectionPoster(t *testing.T) {
	useCollectionsCatalogue(t, writeCollectionsFixture(t))
	handler := newCollectionsHandler(t, &collectionsTestStore{})

	var requested int
	oldPoster := collectionsPosterURL
	collectionsPosterURL = func(_ *server, _ context.Context, tmdbID int) (string, error) {
		requested = tmdbID
		return "/api/images/proxy?url=https%3A%2F%2Fimage.tmdb.org%2Ft%2Fp%2Fw500%2Fposter.jpg", nil
	}
	t.Cleanup(func() { collectionsPosterURL = oldPoster })

	status, body := collectionsJSON(t, handler, http.MethodGet, "/api/collections/Harry%20Potter%20Collection/poster", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	assertJSONKeys(t, body, "poster_url", "movie_id")
	if requested != 12445 {
		t.Errorf("poster movie id = %d, want most-voted 12445", requested)
	}
	if !strings.HasPrefix(body["poster_url"].(string), "/api/images/proxy?url=") || !strings.Contains(body["poster_url"].(string), "w500") {
		t.Errorf("poster_url = %v", body["poster_url"])
	}
	if body["movie_id"].(float64) != 12445 {
		t.Errorf("movie_id = %v", body["movie_id"])
	}

	// Marvel Cinematic Universe uses the second most-voted movie.
	_, _ = collectionsJSON(t, handler, http.MethodGet, "/api/collections/Marvel%20Cinematic%20Universe/poster", "")
	if requested != 200 {
		t.Errorf("Marvel poster id = %d, want 200 (second most voted)", requested)
	}

	// No movie ids at all: Python returns only poster_url.
	status, body = collectionsJSON(t, handler, http.MethodGet, "/api/collections/Empty%20Collection/poster", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	assertJSONKeys(t, body, "poster_url")
	if body["poster_url"] != nil {
		t.Errorf("empty poster = %v", body["poster_url"])
	}

	status, body = collectionsJSON(t, handler, http.MethodGet, "/api/collections/Unknown/poster", "")
	if status != http.StatusNotFound || body["detail"] != "Collection not found: Unknown" {
		t.Fatalf("unknown poster = %d/%#v", status, body)
	}
}

func TestCollectionsPostersBatch(t *testing.T) {
	useCollectionsCatalogue(t, writeCollectionsFixture(t))
	handler := newCollectionsHandler(t, &collectionsTestStore{})

	oldPoster := collectionsPosterURL
	collectionsPosterURL = func(_ *server, _ context.Context, tmdbID int) (string, error) {
		if tmdbID == 200 {
			return "", errors.New("tmdb down")
		}
		return "/api/images/proxy?url=https%3A%2F%2Fimage.tmdb.org%2Ft%2Fp%2Fw500%2Fb.jpg", nil
	}
	t.Cleanup(func() { collectionsPosterURL = oldPoster })

	status, body := collectionsJSON(t, handler, http.MethodPost, "/api/collections/posters/batch",
		`{"franchise_names":["Harry Potter Collection","Missing","Empty Collection","Marvel Cinematic Universe"]}`)
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %#v", status, body)
	}
	assertJSONKeys(t, body, "posters")
	posters := body["posters"].([]any)
	if len(posters) != 4 {
		t.Fatalf("posters = %d", len(posters))
	}
	harry := posters[0].(map[string]any)
	assertJSONKeys(t, harry, "franchise", "poster_url", "movie_id")
	if harry["movie_id"].(float64) != 12445 || !strings.Contains(harry["poster_url"].(string), "w500") {
		t.Errorf("harry poster = %#v", harry)
	}
	missing := posters[1].(map[string]any)
	assertJSONKeys(t, missing, "franchise", "poster_url", "error")
	if missing["error"] != "Collection not found" || missing["poster_url"] != nil {
		t.Errorf("missing = %#v", missing)
	}
	empty := posters[2].(map[string]any)
	assertJSONKeys(t, empty, "franchise", "poster_url", "movie_id")
	if empty["movie_id"] != nil {
		t.Errorf("empty movie_id = %v, want null", empty["movie_id"])
	}
	marvel := posters[3].(map[string]any)
	assertJSONKeys(t, marvel, "franchise", "poster_url", "error")
	if marvel["error"] != "tmdb down" || marvel["poster_url"] != nil {
		t.Errorf("marvel = %#v", marvel)
	}

	// Partially invalid / invalid bodies.
	for _, tc := range []struct {
		body   string
		status int
		detail string
	}{
		{`{"franchise_names":[]}`, http.StatusBadRequest, "franchise_names must be a non-empty list"},
		{`{"franchise_names":"Harry"}`, http.StatusBadRequest, "franchise_names must be a non-empty list"},
		{`{}`, http.StatusBadRequest, "franchise_names must be a non-empty list"},
		{`not json`, http.StatusInternalServerError, "internal server error"},
	} {
		status, body = collectionsJSON(t, handler, http.MethodPost, "/api/collections/posters/batch", tc.body)
		if status != tc.status || body["detail"] != tc.detail {
			t.Errorf("body %q = %d/%#v, want %d/%q", tc.body, status, body, tc.status, tc.detail)
		}
	}

	tooMany := make([]string, 21)
	for i := range tooMany {
		tooMany[i] = "Small Collection"
	}
	payload, _ := json.Marshal(map[string]any{"franchise_names": tooMany})
	status, body = collectionsJSON(t, handler, http.MethodPost, "/api/collections/posters/batch", string(payload))
	if status != http.StatusBadRequest || body["detail"] != "Maximum 20 franchise names per batch" {
		t.Errorf("too many = %d/%#v", status, body)
	}
}

func TestCollectionsStoreError(t *testing.T) {
	useCollectionsCatalogue(t, writeCollectionsFixture(t))
	handler := newCollectionsHandler(t, &collectionsTestStore{listsErr: errors.New("db down")})

	for _, path := range []string{"/api/collections", "/api/collections/popular", "/api/collections/synced"} {
		status, body := collectionsJSON(t, handler, http.MethodGet, path, "")
		if status != http.StatusInternalServerError || body["detail"] != "internal server error" {
			t.Errorf("%s = %d/%#v", path, status, body)
		}
	}
}

func TestCollectionsMissingCatalogue(t *testing.T) {
	useCollectionsCatalogue(t, filepath.Join(t.TempDir(), "absent.json"))
	handler := newCollectionsHandler(t, &collectionsTestStore{})

	status, body := collectionsJSON(t, handler, http.MethodGet, "/api/collections", "")
	if status != http.StatusOK || body["total"].(float64) != 0 {
		t.Fatalf("list = %d/%#v", status, body)
	}
	status, body = collectionsJSON(t, handler, http.MethodGet, "/api/collections/Nope", "")
	if status != http.StatusNotFound {
		t.Errorf("detail status = %d", status)
	}
}

func (*collectionsTestStore) RecordAudit(context.Context, store.AuditEntry) (int64, error) {
	return 0, nil
}

func (*collectionsTestStore) ListAudit(context.Context, store.AuditQuery) (store.AuditPage, error) {
	return store.AuditPage{}, nil
}
