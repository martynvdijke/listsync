package api

import (
	"context"
	"encoding/json"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/tmdb"
)

// Collection browse endpoints. They mirror list_sync/web/routers/collections.py
// and list_sync/providers/collections.py.
//
// Catalogue access: internal/provider parses the JSON into a typed struct that
// only keeps movieIds/movieRatings and renders sync.Items for one franchise.
// These routes must return the whole catalogue record verbatim (franchise,
// totalVotes, movieRatings with every field, collectionId, poster_path, ...),
// so the API parses the JSON itself and keeps every key. The catalogue lives
// beside the Python provider; the search order is:
//  1. $LISTS_SYNC_COLLECTIONS_FILE (explicit override, used by tests);
//  2. <data dir>/popular-collections-revised.json;
//  3. <data dir>/providers/popular-collections-revised.json;
//  4. list_sync/providers/popular-collections-revised.json (running from repo root);
//  5. ../list_sync/providers/popular-collections-revised.json (running from backend/).
//
// If none exists the catalogue is treated as empty, exactly like Python's
// _load_collections when the file is missing.

var (
	collectionsCatalogueFile = resolveCollectionsCatalogueFile
	collectionsRandomSample  = sampleCollections
	collectionsPosterURL     = defaultCollectionPosterURL
)

// resolveCollectionsCatalogueFile applies the documented search order.
func resolveCollectionsCatalogueFile() string {
	if path := strings.TrimSpace(os.Getenv("LISTS_SYNC_COLLECTIONS_FILE")); path != "" {
		return path
	}
	dataDir := resolveSyncControlDataDir()
	candidates := []string{
		filepath.Join(dataDir, "popular-collections-revised.json"),
		filepath.Join(dataDir, "providers", "popular-collections-revised.json"),
		filepath.Join("list_sync", "providers", "popular-collections-revised.json"),
		filepath.Join("..", "list_sync", "providers", "popular-collections-revised.json"),
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return candidates[0]
}

type collectionsCatalogueCacheEntry struct {
	mtime       time.Time
	collections []map[string]any
}

var (
	collectionsCatalogueMu    sync.Mutex
	collectionsCatalogueCache = make(map[string]*collectionsCatalogueCacheEntry)
)

// loadCollectionsCatalogue mirrors _load_collections: missing/unreadable/bad
// JSON degrades to an empty list, and a changed mtime reloads the file.
func loadCollectionsCatalogue() []map[string]any {
	path := collectionsCatalogueFile()
	info, err := os.Stat(path)
	if err != nil {
		return []map[string]any{}
	}

	collectionsCatalogueMu.Lock()
	defer collectionsCatalogueMu.Unlock()
	if entry, ok := collectionsCatalogueCache[path]; ok && entry.mtime.Equal(info.ModTime()) {
		return entry.collections
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return []map[string]any{}
	}
	var data struct {
		Collections []map[string]any `json:"collections"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return []map[string]any{}
	}
	if data.Collections == nil {
		data.Collections = []map[string]any{}
	}
	collectionsCatalogueCache[path] = &collectionsCatalogueCacheEntry{
		mtime:       info.ModTime(),
		collections: data.Collections,
	}
	return data.Collections
}

// findCollection is get_collection_by_name: first exact franchise match.
func findCollection(collections []map[string]any, franchise string) map[string]any {
	for _, collection := range collections {
		if name, _ := collection["franchise"].(string); name == franchise {
			return collection
		}
	}
	return nil
}

// cloneCollection keeps the cached catalogue immutable while the list routes
// attach _synced_info.
func cloneCollection(collection map[string]any) map[string]any {
	cloned := make(map[string]any, len(collection)+1)
	for key, value := range collection {
		cloned[key] = value
	}
	return cloned
}

func collectionFloat(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case float32:
		return float64(typed)
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case json.Number:
		if parsed, err := typed.Float64(); err == nil {
			return parsed
		}
	}
	return 0
}

func collectionInt(value any) (int, bool) {
	switch typed := value.(type) {
	case float64:
		return int(typed), true
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed), true
		}
	}
	return 0, false
}

func collectionString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// decodeFranchisePath applies Python's urllib.parse.unquote to a path segment.
func decodeFranchisePath(raw string) string {
	if !strings.Contains(raw, "%") {
		return raw
	}
	if decoded, err := url.PathUnescape(raw); err == nil {
		return decoded
	}
	return raw
}

// sortCollections applies the Python sort keys; sort.SliceStable matches
// list.sort stability for equal keys.
func sortCollections(collections []map[string]any, sortKey string) {
	sort.SliceStable(collections, func(i, j int) bool {
		left, right := collections[i], collections[j]
		switch sortKey {
		case "name":
			return strings.ToLower(collectionString(left["franchise"])) < strings.ToLower(collectionString(right["franchise"]))
		case "popularity":
			return collectionFloat(left["popularityScore"]) > collectionFloat(right["popularityScore"])
		case "rating":
			return collectionFloat(left["averageRating"]) > collectionFloat(right["averageRating"])
		case "movie_count":
			return collectionFloat(left["totalMovies"]) > collectionFloat(right["totalMovies"])
		default: // total_votes
			return collectionFloat(left["totalVotes"]) > collectionFloat(right["totalVotes"])
		}
	})
}

// syncedCollections is the collections slice of load_list_ids, built from the
// lists table the store already exposes.
func (s *server) syncedCollections(ctx context.Context) (map[string]any, error) {
	lists, err := s.store.Lists(ctx)
	if err != nil {
		return nil, err
	}
	synced := make(map[string]any)
	for _, list := range lists {
		if list.ListType != "collections" || list.ListID == "" {
			continue
		}
		synced[list.ListID] = map[string]any{
			"last_synced": list.LastSynced,
			"item_count":  list.ItemCount,
		}
	}
	return synced, nil
}

func attachSyncedInfo(collections []map[string]any, synced map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(collections))
	for _, collection := range collections {
		cloned := cloneCollection(collection)
		franchise, _ := cloned["franchise"].(string)
		if info, ok := synced[franchise]; ok {
			cloned["_synced_info"] = info
		} else {
			cloned["_synced_info"] = nil
		}
		out = append(out, cloned)
	}
	return out
}

func sliceCollections(collections []map[string]any, start, end int) []map[string]any {
	if start > len(collections) {
		start = len(collections)
	}
	if end > len(collections) {
		end = len(collections)
	}
	if start > end {
		start = end
	}
	out := collections[start:end]
	if out == nil {
		return []map[string]any{}
	}
	return out
}

type collectionsListResponse struct {
	Collections []map[string]any `json:"collections"`
	Total       int              `json:"total"`
	Page        int              `json:"page"`
	TotalPages  int              `json:"total_pages"`
	Limit       int              `json:"limit"`
}

// handleCollections serves GET /api/collections.
func (s *server) handleCollections(w http.ResponseWriter, r *http.Request) {
	page, ok := parseBoundedInt(r, "page", 1, 1, 1<<31-1)
	if !ok {
		writeError(w, http.StatusBadRequest, "page must be one or greater")
		return
	}
	limit, ok := parseBoundedInt(r, "limit", 50, 1, 100)
	if !ok {
		writeError(w, http.StatusBadRequest, "limit must be between 1 and 100")
		return
	}

	query := r.URL.Query()
	search := query.Get("search")
	sortKey := query.Get("sort")
	if sortKey == "" {
		sortKey = "total_votes"
	}
	switch sortKey {
	case "total_votes", "popularity", "rating", "movie_count", "name":
	default:
		writeError(w, http.StatusBadRequest, "sort must be one of popularity, rating, movie_count, name, total_votes")
		return
	}

	collections := append([]map[string]any{}, loadCollectionsCatalogue()...)
	synced, err := s.syncedCollections(r.Context())
	if err != nil {
		s.logger.Error("load synced collections", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	if trimmed := strings.TrimSpace(search); trimmed != "" {
		lowered := strings.ToLower(trimmed)
		filtered := make([]map[string]any, 0, len(collections))
		for _, collection := range collections {
			if strings.Contains(strings.ToLower(collectionString(collection["franchise"])), lowered) {
				filtered = append(filtered, collection)
			}
		}
		collections = filtered
	}
	sortCollections(collections, sortKey)

	total := len(collections)
	totalPages := 0
	if total > 0 {
		totalPages = (total + limit - 1) / limit
	}
	start := (page - 1) * limit
	pageCollections := attachSyncedInfo(sliceCollections(collections, start, start+limit), synced)

	writeJSON(w, http.StatusOK, collectionsListResponse{
		Collections: pageCollections,
		Total:       total,
		Page:        page,
		TotalPages:  totalPages,
		Limit:       limit,
	})
}

// handleCollectionsPopular serves GET /api/collections/popular.
func (s *server) handleCollectionsPopular(w http.ResponseWriter, r *http.Request) {
	collections := append([]map[string]any{}, loadCollectionsCatalogue()...)
	sortCollections(collections, "total_votes")
	if len(collections) > 20 {
		collections = collections[:20]
	}

	synced, err := s.syncedCollections(r.Context())
	if err != nil {
		s.logger.Error("load synced collections", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"collections": attachSyncedInfo(collections, synced),
	})
}

// sampleCollections is random.sample for the random route.
func sampleCollections(collections []map[string]any, count int) []map[string]any {
	if count >= len(collections) {
		return append([]map[string]any{}, collections...)
	}
	shuffled := append([]map[string]any{}, collections...)
	rand.Shuffle(len(shuffled), func(i, j int) {
		shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
	})
	return shuffled[:count]
}

// handleCollectionsRandom serves GET /api/collections/random.
func (s *server) handleCollectionsRandom(w http.ResponseWriter, r *http.Request) {
	count, ok := parseBoundedInt(r, "count", 5, 1, 20)
	if !ok {
		writeError(w, http.StatusBadRequest, "count must be between 1 and 20")
		return
	}

	filtered := make([]map[string]any, 0)
	for _, collection := range loadCollectionsCatalogue() {
		if collection == nil || collectionString(collection["franchise"]) == "" {
			continue
		}
		if collectionFloat(collection["totalMovies"]) >= 3 {
			filtered = append(filtered, collection)
		}
	}

	if len(filtered) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"collections": []map[string]any{}})
		return
	}

	selected := filtered
	if len(filtered) > count {
		selected = collectionsRandomSample(filtered, count)
	}

	validated := make([]map[string]any, 0, len(selected))
	for _, collection := range selected {
		if collection == nil || collectionString(collection["franchise"]) == "" {
			continue
		}
		validated = append(validated, map[string]any{
			"franchise":       collection["franchise"],
			"totalMovies":     collectionValueOrZero(collection, "totalMovies"),
			"totalVotes":      collectionValueOrZero(collection, "totalVotes"),
			"averageRating":   collectionValueOrZero(collection, "averageRating"),
			"popularityScore": collectionValueOrZero(collection, "popularityScore"),
			"poster_url":      nil,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"collections": validated})
}

func collectionValueOrZero(collection map[string]any, key string) any {
	if value, ok := collection[key]; ok {
		return value
	}
	return 0
}

// handleCollectionsSynced serves GET /api/collections/synced.
func (s *server) handleCollectionsSynced(w http.ResponseWriter, r *http.Request) {
	synced, err := s.syncedCollections(r.Context())
	if err != nil {
		s.logger.Error("load synced collections", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"synced_collections": synced})
}

// collectionForRequest resolves the {franchise} path value and writes the 404
// body Python uses when it is unknown.
func (s *server) collectionForRequest(w http.ResponseWriter, r *http.Request) (string, map[string]any, bool) {
	decoded := decodeFranchisePath(r.PathValue("franchise"))
	collection := findCollection(loadCollectionsCatalogue(), decoded)
	if collection == nil {
		writeError(w, http.StatusNotFound, "Collection not found: "+decoded)
		return decoded, nil, false
	}
	return decoded, collection, true
}

// handleCollectionDetail serves GET /api/collections/{franchise}.
func (s *server) handleCollectionDetail(w http.ResponseWriter, r *http.Request) {
	_, collection, ok := s.collectionForRequest(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, collection)
}

// collectionMovieFallback is fetch_collection: movieIds order, details from the
// rating map, with Python's placeholder title and year fallbacks.
func collectionMovieFallback(collection map[string]any) []any {
	ratings := make(map[int]map[string]any)
	if list, ok := collection["movieRatings"].([]any); ok {
		for _, raw := range list {
			rating, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if id, ok := collectionInt(rating["id"]); ok {
				ratings[id] = rating
			}
		}
	}

	movieIDs, _ := collection["movieIds"].([]any)
	movies := make([]any, 0, len(movieIDs))
	for _, raw := range movieIDs {
		movieID, ok := collectionInt(raw)
		if !ok {
			continue
		}
		title := ""
		var year *int
		var imdbID *string
		if rating, found := ratings[movieID]; found {
			title = collectionString(rating["title"])
			if release := collectionString(rating["releaseDate"]); release != "" {
				if part, _, _ := strings.Cut(release, "-"); part != "" {
					if parsed, err := strconv.Atoi(part); err == nil {
						year = &parsed
					}
				}
			}
			if imdb, exists := rating["imdb_id"]; exists {
				if text, ok := imdb.(string); ok {
					imdbID = &text
				}
			}
		}
		if title == "" {
			title = "Movie " + strconv.Itoa(movieID)
		}
		movies = append(movies, collectionMovieItem{
			Title:     title,
			MediaType: "movie",
			Year:      year,
			TMDbID:    movieID,
			IMDbID:    imdbID,
		})
	}
	return movies
}

type collectionMovieItem struct {
	Title     string  `json:"title"`
	MediaType string  `json:"media_type"`
	Year      *int    `json:"year"`
	TMDbID    int     `json:"tmdb_id"`
	IMDbID    *string `json:"imdb_id"`
}

// handleCollectionMovies serves GET /api/collections/{franchise}/movies.
func (s *server) handleCollectionMovies(w http.ResponseWriter, r *http.Request) {
	decoded, collection, ok := s.collectionForRequest(w, r)
	if !ok {
		return
	}

	movies, _ := collection["movieRatings"].([]any)
	if len(movies) == 0 {
		movies = collectionMovieFallback(collection)
	}
	if movies == nil {
		movies = []any{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"franchise": decoded,
		"movies":    movies,
		"total":     len(movies),
	})
}

// collectionMostVotedMovieID is get_oldest_movie_id: most-voted movie, except
// the second most-voted for Marvel Cinematic Universe; falls back to movieIds[0].
func collectionMostVotedMovieID(collection map[string]any) (int, bool) {
	ratings, _ := collection["movieRatings"].([]any)
	if len(ratings) == 0 {
		return firstCollectionMovieID(collection)
	}

	withVotes := make([]map[string]any, 0, len(ratings))
	for _, raw := range ratings {
		rating, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if collectionFloat(rating["voteCount"]) > 0 {
			withVotes = append(withVotes, rating)
		}
	}
	if len(withVotes) == 0 {
		return firstCollectionMovieID(collection)
	}

	sort.SliceStable(withVotes, func(i, j int) bool {
		return collectionFloat(withVotes[i]["voteCount"]) > collectionFloat(withVotes[j]["voteCount"])
	})
	index := 0
	if collectionString(collection["franchise"]) == "Marvel Cinematic Universe" && len(withVotes) > 1 {
		index = 1
	}
	id, ok := collectionInt(withVotes[index]["id"])
	if !ok || id == 0 {
		return 0, false
	}
	return id, true
}

func firstCollectionMovieID(collection map[string]any) (int, bool) {
	movieIDs, _ := collection["movieIds"].([]any)
	if len(movieIDs) == 0 {
		return 0, false
	}
	id, ok := collectionInt(movieIDs[0])
	if !ok || id == 0 {
		return 0, false
	}
	return id, true
}

// defaultCollectionPosterURL mirrors tmdb.get_metadata's poster_url: the TMDB
// w500 image wrapped in the same-origin image proxy.
func defaultCollectionPosterURL(s *server, ctx context.Context, tmdbID int) (string, error) {
	if s.settings == nil {
		return "", nil
	}
	values, err := s.settings.Raw(ctx)
	if err != nil {
		return "", err
	}
	client := tmdb.New(tmdb.Config{APIKey: values.TmdbKey})
	return client.PosterURL(ctx, tmdbID, "movie")
}

// handleCollectionPoster serves GET /api/collections/{franchise}/poster.
func (s *server) handleCollectionPoster(w http.ResponseWriter, r *http.Request) {
	_, collection, ok := s.collectionForRequest(w, r)
	if !ok {
		return
	}

	movieID, found := collectionMostVotedMovieID(collection)
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"poster_url": nil})
		return
	}

	poster, err := collectionsPosterURL(s, r.Context(), movieID)
	if err != nil {
		s.logger.Debug("fetch collection poster", "error", err)
	}
	var posterURL *string
	if poster != "" {
		posterURL = &poster
	}
	writeJSON(w, http.StatusOK, struct {
		PosterURL *string `json:"poster_url"`
		MovieID   int     `json:"movie_id"`
	}{PosterURL: posterURL, MovieID: movieID})
}

// handleCollectionsPostersBatch serves POST /api/collections/posters/batch.
func (s *server) handleCollectionsPostersBatch(w http.ResponseWriter, r *http.Request) {
	var body any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.logger.Error("decode collection poster batch", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	object, ok := body.(map[string]any)
	if !ok {
		s.logger.Error("decode collection poster batch", "path", r.URL.Path, "error", "body is not an object")
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	rawNames, present := object["franchise_names"]
	names, isList := rawNames.([]any)
	if !present || rawNames == nil || !isList || len(names) == 0 {
		writeError(w, http.StatusBadRequest, "franchise_names must be a non-empty list")
		return
	}
	if len(names) > 20 {
		writeError(w, http.StatusBadRequest, "Maximum 20 franchise names per batch")
		return
	}

	catalogue := loadCollectionsCatalogue()
	results := make([]map[string]any, 0, len(names))
	for _, rawName := range names {
		name, isString := rawName.(string)
		if !isString {
			results = append(results, map[string]any{
				"franchise":  rawName,
				"poster_url": nil,
				"error":      "franchise name must be a string",
			})
			continue
		}
		decoded := decodeFranchisePath(name)
		collection := findCollection(catalogue, decoded)
		if collection == nil {
			results = append(results, map[string]any{
				"franchise":  name,
				"poster_url": nil,
				"error":      "Collection not found",
			})
			continue
		}
		movieID, found := collectionMostVotedMovieID(collection)
		if !found {
			results = append(results, map[string]any{
				"franchise":  name,
				"poster_url": nil,
				"movie_id":   nil,
			})
			continue
		}
		poster, err := collectionsPosterURL(s, r.Context(), movieID)
		if err != nil {
			results = append(results, map[string]any{
				"franchise":  name,
				"poster_url": nil,
				"error":      err.Error(),
			})
			continue
		}
		var posterURL any
		if poster != "" {
			posterURL = poster
		}
		results = append(results, map[string]any{
			"franchise":  name,
			"poster_url": posterURL,
			"movie_id":   movieID,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{"posters": results})
}
