package provider

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const sampleCatalogue = `{
  "generatedAt": "2026-01-01",
  "totalCollections": 999,
  "collections": [
    {
      "franchise": "Test Collection",
      "movieIds": [2, "3", 999],
      "movieRatings": [
        {"id": 1, "title": "First", "releaseDate": "2001-11-16", "imdb_id": "tt0000001"},
        {"id": 2, "title": "Second", "releaseDate": "2002-12-25", "imdb_id": "tt0000002"}
      ]
    },
    {
      "franchise": "Bare Collection",
      "movieIds": [7]
    }
  ]
}`

func writeCatalogue(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, CollectionsFileName)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write catalogue: %v", err)
	}
	return path
}

func TestCollectionsLookup(t *testing.T) {
	dir := t.TempDir()
	writeCatalogue(t, dir, sampleCatalogue)

	items, err := NewCollections(Options{DataDir: dir}).Fetch(context.Background(), "Test Collection")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3 (id 999 has no rating but must still be included)", len(items))
	}

	first := items[0]
	if first.Title != "Second" || first.MediaType != "movie" {
		t.Errorf("items[0] = %+v, want title Second / movie", first)
	}
	if first.TMDBID == nil || *first.TMDBID != "2" {
		t.Errorf("items[0].TMDBID = %v, want \"2\"", first.TMDBID)
	}
	if first.IMDBID == nil || *first.IMDBID != "tt0000002" {
		t.Errorf("items[0].IMDBID = %v, want tt0000002", first.IMDBID)
	}
	if first.Year == nil || *first.Year != 2002 {
		t.Errorf("items[0].Year = %v, want 2002", first.Year)
	}

	// movieIds order is preserved: the string id "3" comes second and has no
	// rating entry, so it gets the fallback title.
	if items[1].TMDBID == nil || *items[1].TMDBID != "3" {
		t.Errorf("items[1].TMDBID = %v, want \"3\"", items[1].TMDBID)
	}
	if items[1].Title != "Movie 3" {
		t.Errorf("items[1].Title = %q, want fallback %q", items[1].Title, "Movie 3")
	}
	if items[1].Year != nil || items[1].IMDBID != nil {
		t.Errorf("items[1] extras = %v/%v, want nil/nil", items[1].Year, items[1].IMDBID)
	}

	if items[2].TMDBID == nil || *items[2].TMDBID != "999" || items[2].Title != "Movie 999" {
		t.Errorf("items[2] = %+v, want unrated id 999 included in order", items[2])
	}
}

func TestCollectionsUnknownFranchise(t *testing.T) {
	dir := t.TempDir()
	writeCatalogue(t, dir, sampleCatalogue)

	items, err := NewCollections(Options{DataDir: dir}).Fetch(context.Background(), "Nope")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if items == nil || len(items) != 0 {
		t.Errorf("items = %#v, want non-nil empty slice", items)
	}
}

func TestCollectionsMissingFile(t *testing.T) {
	items, err := NewCollections(Options{DataDir: t.TempDir()}).Fetch(context.Background(), "Test Collection")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if items == nil || len(items) != 0 {
		t.Errorf("items = %#v, want non-nil empty slice", items)
	}
}

func TestCollectionsCacheReuseAndInvalidation(t *testing.T) {
	dir := t.TempDir()
	resetCollectionsCache()

	path := writeCatalogue(t, dir, sampleCatalogue)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	firstMtime := info.ModTime()

	provider := NewCollections(Options{DataDir: dir})
	if items, err := provider.Fetch(context.Background(), "Test Collection"); err != nil || len(items) != 3 {
		t.Fatalf("initial Fetch = %d items, %v; want 3, nil", len(items), err)
	}

	// Replace the file with invalid JSON but restore the recorded mtime: the
	// cached parse must be reused, so the invalid body is never read.
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if err := os.Chtimes(path, firstMtime, firstMtime); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	items, err := provider.Fetch(context.Background(), "Test Collection")
	if err != nil || len(items) != 3 {
		t.Fatalf("cached Fetch = %d items, %v; want cached 3, nil", len(items), err)
	}

	// A newer mtime invalidates the cache: the (now valid) new body is read.
	changed := `{"collections":[{"franchise":"Test Collection","movieIds":[42],
		"movieRatings":[{"id":42,"title":"Forty Two","releaseDate":"1999-01-01"}]}]}`
	if err := os.WriteFile(path, []byte(changed), 0o644); err != nil {
		t.Fatalf("rewrite v2: %v", err)
	}
	newMtime := firstMtime.Add(2 * time.Second)
	if err := os.Chtimes(path, newMtime, newMtime); err != nil {
		t.Fatalf("chtimes v2: %v", err)
	}
	items, err = provider.Fetch(context.Background(), "Test Collection")
	if err != nil {
		t.Fatalf("reload Fetch: %v", err)
	}
	if len(items) != 1 || items[0].Title != "Forty Two" {
		t.Fatalf("reload Fetch = %+v, want the single new item", items)
	}
}

// TestCollectionsBundledCatalogue is a smoke test against the real catalogue
// when the repository layout is available.
func TestCollectionsBundledCatalogue(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "list_sync", "providers")
	if _, err := os.Stat(filepath.Join(dir, CollectionsFileName)); err != nil {
		t.Skip("bundled catalogue not present")
	}
	items, err := NewCollections(Options{DataDir: dir}).Fetch(context.Background(), "Harry Potter Collection")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) == 0 {
		t.Fatal("Harry Potter Collection returned no movies")
	}
	if items[0].TMDBID == nil || items[0].Title == "" {
		t.Errorf("first item incomplete: %+v", items[0])
	}
}
