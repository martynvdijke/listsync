package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// createImageCacheTestDB creates a temp SQLite database with the Python
// cached_images schema (plus the lists table Open requires) and returns its path.
func createImageCacheTestDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "list_sync.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	defer db.Close()

	schema := `
		CREATE TABLE lists (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			list_type TEXT NOT NULL,
			list_id TEXT NOT NULL,
			list_url TEXT,
			item_count INTEGER DEFAULT 0,
			last_synced TIMESTAMP,
			user_id TEXT DEFAULT '1'
		);
		CREATE TABLE cached_images (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			image_url TEXT NOT NULL UNIQUE,
			local_path TEXT,
			image_data BLOB,
			mime_type TEXT,
			file_size INTEGER,
			cached_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			last_accessed TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			source TEXT,
			width INTEGER,
			height INTEGER
		);
		CREATE INDEX idx_cached_images_url ON cached_images(image_url);
		CREATE INDEX idx_cached_images_accessed ON cached_images(last_accessed);
		CREATE INDEX idx_cached_images_source ON cached_images(source);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	return path
}

func openImageStore(t *testing.T, path string) *Store {
	t.Helper()
	st, err := Open(path, "")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// writeCacheFile writes size bytes to a temp file and returns its path.
func writeCacheFile(t *testing.T, dir, name string, size int) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatalf("write cache file %s: %v", name, err)
	}
	return path
}

func TestImageCacheStats(t *testing.T) {
	dir := t.TempDir()
	st := openImageStore(t, createImageCacheTestDB(t))
	ctx := context.Background()

	traktFile := writeCacheFile(t, dir, "trakt.webp", 100)
	tmdbFile := writeCacheFile(t, dir, "tmdb.webp", 50)
	missingFile := filepath.Join(dir, "missing.webp")

	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO cached_images
			(image_url, local_path, mime_type, file_size, cached_at, last_accessed, source)
		VALUES
			('https://walter.trakt.tv/a.webp', ?, 'image/webp', 999, '2025-01-01 00:00:00', '2025-01-02 00:00:00', 'trakt'),
			('https://image.tmdb.org/b.webp', ?, 'image/webp', 999, '2025-02-01 00:00:00', '2025-02-02 00:00:00', 'tmdb'),
			('https://example.test/c.webp', ?, 'image/webp', 30, '2025-03-01 00:00:00', '2025-03-02 00:00:00', NULL);
	`, traktFile, tmdbFile, missingFile); err != nil {
		t.Fatalf("seed cached images: %v", err)
	}

	stats, err := st.ImageCacheStats(ctx)
	if err != nil {
		t.Fatalf("ImageCacheStats() error = %v", err)
	}
	if stats.TotalImages != 3 || stats.ValidImages != 2 {
		t.Fatalf("counts = %#v, want total 3 / valid 2", stats)
	}
	// Two real files (100 + 50) plus the stored size of the missing one (30).
	if stats.TotalSizeBytes != 180 {
		t.Fatalf("TotalSizeBytes = %d, want 180", stats.TotalSizeBytes)
	}
	if stats.TotalSizeMB != 0 {
		t.Fatalf("TotalSizeMB = %v, want 0 (180 bytes rounds to 0.00)", stats.TotalSizeMB)
	}
	if got := stats.SourceBreakdown["trakt"]; got.Count != 1 || got.SizeBytes != 100 {
		t.Fatalf("trakt breakdown = %#v", got)
	}
	if got := stats.SourceBreakdown["tmdb"]; got.Count != 1 || got.SizeBytes != 50 {
		t.Fatalf("tmdb breakdown = %#v", got)
	}
	if _, ok := stats.SourceBreakdown["unknown"]; ok {
		t.Fatalf("missing-file row leaked into the source breakdown: %#v", stats.SourceBreakdown)
	}
	if stats.OldestImage == nil || *stats.OldestImage != "2025-01-01 00:00:00" {
		t.Fatalf("OldestImage = %#v", stats.OldestImage)
	}
	if stats.NewestImage == nil || *stats.NewestImage != "2025-03-01 00:00:00" {
		t.Fatalf("NewestImage = %#v", stats.NewestImage)
	}
}

func TestImageCacheStatsEmpty(t *testing.T) {
	st := openImageStore(t, createImageCacheTestDB(t))

	stats, err := st.ImageCacheStats(context.Background())
	if err != nil {
		t.Fatalf("ImageCacheStats() error = %v", err)
	}
	if stats.TotalImages != 0 || stats.ValidImages != 0 || stats.TotalSizeBytes != 0 {
		t.Fatalf("stats = %#v, want zeroes", stats)
	}
	if stats.SourceBreakdown == nil || len(stats.SourceBreakdown) != 0 {
		t.Fatalf("SourceBreakdown = %#v, want non-nil empty map", stats.SourceBreakdown)
	}
	if stats.OldestImage != nil || stats.NewestImage != nil {
		t.Fatalf("timestamps = %#v/%#v, want nil", stats.OldestImage, stats.NewestImage)
	}
}

func TestCleanupExpiredImages(t *testing.T) {
	dir := t.TempDir()
	st := openImageStore(t, createImageCacheTestDB(t))
	ctx := context.Background()

	oldFile := writeCacheFile(t, dir, "old.webp", 10)
	keepFile := writeCacheFile(t, dir, "keep.webp", 10)
	missingFile := filepath.Join(dir, "gone.webp")

	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO cached_images
			(image_url, local_path, mime_type, file_size, cached_at, last_accessed, source)
		VALUES
			('https://example.test/old.webp', ?, 'image/webp', 10, '2000-01-01 00:00:00', '2000-01-01 00:00:00', 'trakt'),
			('https://example.test/gone.webp', ?, 'image/webp', 10, '2000-01-01 00:00:00', '2000-01-01 00:00:00', 'trakt'),
			('https://example.test/keep.webp', ?, 'image/webp', 10, '2099-01-01 00:00:00', '2099-01-01 00:00:00', 'tmdb');
	`, oldFile, missingFile, keepFile); err != nil {
		t.Fatalf("seed cached images: %v", err)
	}

	deleted, err := st.CleanupExpiredImages(ctx, 24)
	if err != nil {
		t.Fatalf("CleanupExpiredImages() error = %v", err)
	}
	if deleted != 2 {
		t.Fatalf("deleted = %d, want 2", deleted)
	}

	var remaining int
	if err := st.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM cached_images").Scan(&remaining); err != nil {
		t.Fatalf("count remaining images: %v", err)
	}
	if remaining != 1 {
		t.Fatalf("remaining rows = %d, want 1", remaining)
	}
	var keepURL string
	if err := st.db.QueryRowContext(ctx, "SELECT image_url FROM cached_images").Scan(&keepURL); err != nil {
		t.Fatalf("read remaining image: %v", err)
	}
	if keepURL != "https://example.test/keep.webp" {
		t.Fatalf("remaining image = %q", keepURL)
	}

	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("old file still present: err = %v", err)
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("keep file removed: %v", err)
	}

	// Nothing left to expire.
	deleted, err = st.CleanupExpiredImages(ctx, 24)
	if err != nil {
		t.Fatalf("CleanupExpiredImages() repeat error = %v", err)
	}
	if deleted != 0 {
		t.Fatalf("repeat deleted = %d, want 0", deleted)
	}
}

func TestImageCacheListOrderingAndLimit(t *testing.T) {
	st := openImageStore(t, createImageCacheTestDB(t))
	ctx := context.Background()

	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO cached_images
			(image_url, mime_type, file_size, cached_at, last_accessed, source)
		VALUES
			('https://example.test/one.webp', 'image/webp', 1, '2025-01-01 00:00:00', '2025-01-01 00:00:00', 'trakt'),
			('https://example.test/two.webp', NULL, NULL, '2025-02-01 00:00:00', '2025-02-01 00:00:00', NULL),
			('https://example.test/three.webp', 'image/png', 3, '2025-03-01 00:00:00', '2025-03-01 00:00:00', 'tmdb');
	`); err != nil {
		t.Fatalf("seed cached images: %v", err)
	}

	images, err := st.ImageCacheList(ctx, 2)
	if err != nil {
		t.Fatalf("ImageCacheList() error = %v", err)
	}
	if len(images) != 2 {
		t.Fatalf("len(images) = %d, want 2", len(images))
	}
	if images[0].ImageURL != "https://example.test/three.webp" ||
		images[1].ImageURL != "https://example.test/two.webp" {
		t.Fatalf("order = %q, %q", images[0].ImageURL, images[1].ImageURL)
	}
	if images[0].LastAccessed == nil || *images[0].LastAccessed != "2025-03-01 00:00:00" {
		t.Fatalf("LastAccessed = %#v, want raw SQLite text", images[0].LastAccessed)
	}
	if images[1].MimeType != nil || images[1].FileSize != nil || images[1].Source != nil {
		t.Fatalf("nullable fields = %#v", images[1])
	}

	all, err := st.ImageCacheList(ctx, 50)
	if err != nil {
		t.Fatalf("ImageCacheList(all) error = %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("len(all) = %d, want 3", len(all))
	}
}

func TestImageCacheListEmptyIsNonNil(t *testing.T) {
	st := openImageStore(t, createImageCacheTestDB(t))

	images, err := st.ImageCacheList(context.Background(), 50)
	if err != nil {
		t.Fatalf("ImageCacheList() error = %v", err)
	}
	if images == nil {
		t.Fatal("ImageCacheList() = nil, want non-nil empty slice")
	}
	if len(images) != 0 {
		t.Fatalf("len(images) = %d, want 0", len(images))
	}
}
