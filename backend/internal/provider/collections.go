package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	stdsync "sync"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/sync"
)

// CollectionsFileName is the bundled catalogue's filename, as shipped in
// list_sync/providers/popular-collections-revised.json. The caller supplies the
// directory via Options.DataDir.
const CollectionsFileName = "popular-collections-revised.json"

// Collections serves franchise movie lists from the bundled JSON catalogue. It
// performs no network I/O.
//
// Deliberate divergences from list_sync/providers/collections.py:
//   - sync.Item stores TMDBID as *string, so the catalogue's integer id is
//     rendered as a decimal string (Python emits an int).
//   - The parsed catalogue is cached per resolved file path instead of one
//     module-global entry; Python has a single constant path, so this is a
//     superset that lets several data directories coexist.
//   - A cancelled context ends the fetch with an empty slice; Python has no
//     cancellation check in this provider.
type Collections struct {
	path string
}

// NewCollections builds the collections provider, reading
// <DataDir>/popular-collections-revised.json.
func NewCollections(opts Options) *Collections {
	return &Collections{path: filepath.Join(opts.DataDir, CollectionsFileName)}
}

// catalogue is the on-disk shape the provider reads. Only the fields it uses
// are declared; json decoding ignores the rest.
type catalogue struct {
	Collections      []collection `json:"collections"`
	TotalCollections int          `json:"totalCollections"`
}

type collection struct {
	Franchise    string            `json:"franchise"`
	MovieIDs     []json.RawMessage `json:"movieIds"`
	MovieRatings []movieRating     `json:"movieRatings"`
}

type movieRating struct {
	ID          int    `json:"id"`
	Title       string `json:"title"`
	ReleaseDate string `json:"releaseDate"`
	IMDBID      string `json:"imdb_id"`
}

// emptyCatalogue is what every load failure degrades to, matching Python's
// {"collections": [], "totalCollections": 0}.
func emptyCatalogue() *catalogue {
	return &catalogue{Collections: []collection{}, TotalCollections: 0}
}

// collectionsCache mirrors the Python module globals _collections_cache and
// _cache_file_mtime, keyed by absolute path so several providers (or tests) can
// coexist. Python has a single path constant and therefore a single entry.
type collectionsCacheEntry struct {
	mtime time.Time
	data  *catalogue
}

var (
	collectionsCacheMu stdsync.Mutex
	collectionsCache   = make(map[string]*collectionsCacheEntry)
)

// loadCatalogue returns the parsed catalogue, re-reading it only when the file
// modification time changed since the last load. Every failure (missing file,
// unreadable or malformed JSON) degrades to an empty catalogue with no error,
// exactly as Python's _load_collections does.
func (c *Collections) loadCatalogue() *catalogue {
	info, err := os.Stat(c.path)
	if err != nil {
		log.Printf("provider/collections: catalogue not found: %s", c.path)
		return emptyCatalogue()
	}

	collectionsCacheMu.Lock()
	defer collectionsCacheMu.Unlock()

	if entry, ok := collectionsCache[c.path]; ok && entry.mtime.Equal(info.ModTime()) {
		return entry.data
	}

	raw, err := os.ReadFile(c.path)
	if err != nil {
		log.Printf("provider/collections: reading catalogue failed: %v", err)
		return emptyCatalogue()
	}

	data := emptyCatalogue()
	if err := json.Unmarshal(raw, data); err != nil {
		log.Printf("provider/collections: parsing catalogue failed: %v", err)
		return emptyCatalogue()
	}
	if data.Collections == nil {
		data.Collections = []collection{}
	}
	// Python recomputes the count from the array length on every load.
	data.TotalCollections = len(data.Collections)

	collectionsCache[c.path] = &collectionsCacheEntry{mtime: info.ModTime(), data: data}
	return data
}

// find returns the named franchise, or nil.
func (cat *catalogue) find(franchise string) *collection {
	for i := range cat.Collections {
		if cat.Collections[i].Franchise == franchise {
			return &cat.Collections[i]
		}
	}
	return nil
}

// resetCollectionsCache clears the shared cache (used by tests).
func resetCollectionsCache() {
	collectionsCacheMu.Lock()
	collectionsCache = make(map[string]*collectionsCacheEntry)
	collectionsCacheMu.Unlock()
}

// Fetch returns a franchise's movies in the catalogue's movieIds order. An
// unknown franchise yields an empty slice and no error.
func (c *Collections) Fetch(ctx context.Context, franchise string) ([]sync.Item, error) {
	items := make([]sync.Item, 0)
	if err := ctx.Err(); err != nil {
		// Python has no cancellation check here; honour context anyway.
		return items, nil
	}

	col := c.loadCatalogue().find(franchise)
	if col == nil {
		log.Printf("provider/collections: collection not found: %s", franchise)
		return items, nil
	}

	ratings := make(map[int]*movieRating, len(col.MovieRatings))
	for i := range col.MovieRatings {
		rating := &col.MovieRatings[i]
		ratings[rating.ID] = rating
	}

	for _, raw := range col.MovieIDs {
		movieID, ok := rawInt(raw)
		if !ok {
			log.Printf("provider/collections: invalid movie ID in collection %q: %s", franchise, raw)
			continue
		}

		title := fmt.Sprintf("Movie %d", movieID)
		var year *int
		var imdbID *string
		if rating, ok := ratings[movieID]; ok {
			if rating.Title != "" {
				title = rating.Title
			}
			year = yearFromDate(rating.ReleaseDate)
			imdbID = stringPtr(rating.IMDBID)
		}

		items = append(items, sync.Item{
			Title:     title,
			MediaType: "movie",
			Year:      year,
			IMDBID:    imdbID,
			TMDBID:    stringPtr(strconv.Itoa(movieID)),
		})
	}

	return items, nil
}
