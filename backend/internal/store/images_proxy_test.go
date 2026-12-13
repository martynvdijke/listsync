package store

import (
	"context"
	"database/sql"
	"testing"
)

// TestCachedImageByURLMissing checks that a URL with no row is a clean miss.
func TestCachedImageByURLMissing(t *testing.T) {
	st := openImageStore(t, createImageCacheTestDB(t))

	record, err := st.CachedImageByURL(context.Background(), "https://example.com/none.webp")
	if err != nil {
		t.Fatalf("CachedImageByURL() error = %v", err)
	}
	if record != nil {
		t.Fatalf("CachedImageByURL() = %#v, want nil", record)
	}
}

// TestSaveCachedImageUpsert mirrors Python's ON CONFLICT(image_url) DO UPDATE:
// a second save replaces the file metadata and leaves cached_at alone.
func TestSaveCachedImageUpsert(t *testing.T) {
	st := openImageStore(t, createImageCacheTestDB(t))
	ctx := context.Background()
	url := "https://image.tmdb.org/t/p/w500/poster.jpg"

	if err := st.SaveCachedImage(ctx, SaveCachedImageParams{
		ImageURL:  url,
		LocalPath: "/data/images/abc.jpg",
		MimeType:  "image/jpeg",
		FileSize:  100,
		Source:    "tmdb",
	}); err != nil {
		t.Fatalf("SaveCachedImage() error = %v", err)
	}

	// Pin cached_at so the second save can prove it is preserved.
	if _, err := st.db.ExecContext(ctx,
		"UPDATE cached_images SET cached_at = '2000-01-01 00:00:00' WHERE image_url = ?", url,
	); err != nil {
		t.Fatalf("pin cached_at: %v", err)
	}

	if err := st.SaveCachedImage(ctx, SaveCachedImageParams{
		ImageURL:  url,
		LocalPath: "/data/images/def.jpg",
		MimeType:  "image/jpeg",
		FileSize:  200,
		Source:    "tmdb",
	}); err != nil {
		t.Fatalf("second SaveCachedImage() error = %v", err)
	}

	record, err := st.CachedImageByURL(ctx, url)
	if err != nil {
		t.Fatalf("CachedImageByURL() error = %v", err)
	}
	if record == nil {
		t.Fatal("CachedImageByURL() = nil, want the saved row")
	}
	if record.LocalPath == nil || *record.LocalPath != "/data/images/def.jpg" {
		t.Fatalf("local_path = %v, want /data/images/def.jpg", record.LocalPath)
	}
	if record.FileSize == nil || *record.FileSize != 200 {
		t.Fatalf("file_size = %v, want 200", record.FileSize)
	}
	if record.MimeType == nil || *record.MimeType != "image/jpeg" {
		t.Fatalf("mime_type = %v, want image/jpeg", record.MimeType)
	}
	if record.Source == nil || *record.Source != "tmdb" {
		t.Fatalf("source = %v, want tmdb", record.Source)
	}
	if record.CachedAt == nil || *record.CachedAt != "2000-01-01 00:00:00" {
		t.Fatalf("cached_at = %v, want the preserved 2000-01-01 00:00:00", record.CachedAt)
	}
	if record.Width != nil || record.Height != nil {
		t.Fatalf("width/height = %v/%v, want NULL", record.Width, record.Height)
	}

	var count int
	if err := st.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM cached_images WHERE image_url = ?", url).Scan(&count); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if count != 1 {
		t.Fatalf("cached_images rows = %d, want 1 (upsert, not insert)", count)
	}
}

// TestCachedImageByURLBlob covers the legacy image_data fallback: the row is
// returned with its blob when local_path is unset.
func TestCachedImageByURLBlob(t *testing.T) {
	path := createImageCacheTestDB(t)
	st := openImageStore(t, path)
	ctx := context.Background()
	url := "https://walter.trakt.us/images/poster.webp"
	blob := []byte{0x52, 0x49, 0x46, 0x46, 0x00, 0x00, 0x00, 0x00, 0x57, 0x45, 0x42, 0x50}

	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open side connection: %v", err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `
		INSERT INTO cached_images (image_url, image_data, mime_type, file_size, source)
		VALUES (?, ?, 'image/webp', ?, 'trakt')
	`, url, blob, len(blob)); err != nil {
		t.Fatalf("insert blob row: %v", err)
	}

	record, err := st.CachedImageByURL(ctx, url)
	if err != nil {
		t.Fatalf("CachedImageByURL() error = %v", err)
	}
	if record == nil {
		t.Fatal("CachedImageByURL() = nil, want the blob row")
	}
	if string(record.ImageData) != string(blob) {
		t.Fatalf("image_data = %v, want %v", record.ImageData, blob)
	}
	if record.LocalPath != nil {
		t.Fatalf("local_path = %v, want NULL", record.LocalPath)
	}
}

// TestTouchCachedImage checks the last_accessed bump.
func TestTouchCachedImage(t *testing.T) {
	st := openImageStore(t, createImageCacheTestDB(t))
	ctx := context.Background()
	url := "https://image.tmdb.org/t/p/w500/touch.jpg"

	if err := st.SaveCachedImage(ctx, SaveCachedImageParams{
		ImageURL:  url,
		LocalPath: "/data/images/touch.jpg",
		MimeType:  "image/jpeg",
		FileSize:  10,
		Source:    "tmdb",
	}); err != nil {
		t.Fatalf("SaveCachedImage() error = %v", err)
	}
	if _, err := st.db.ExecContext(ctx,
		"UPDATE cached_images SET last_accessed = '2000-01-01 00:00:00' WHERE image_url = ?", url,
	); err != nil {
		t.Fatalf("pin last_accessed: %v", err)
	}

	if err := st.TouchCachedImage(ctx, url); err != nil {
		t.Fatalf("TouchCachedImage() error = %v", err)
	}

	var lastAccessed string
	if err := st.db.QueryRowContext(ctx,
		"SELECT CAST(last_accessed AS TEXT) FROM cached_images WHERE image_url = ?", url,
	).Scan(&lastAccessed); err != nil {
		t.Fatalf("read last_accessed: %v", err)
	}
	if lastAccessed == "2000-01-01 00:00:00" {
		t.Fatal("last_accessed was not bumped")
	}
}

// TestTouchCachedImageMissingURLIsNotAnError matches the UPDATE semantics: no
// row matches, nothing changes, no error.
func TestTouchCachedImageMissingURLIsNotAnError(t *testing.T) {
	st := openImageStore(t, createImageCacheTestDB(t))
	if err := st.TouchCachedImage(context.Background(), "https://example.com/missing.webp"); err != nil {
		t.Fatalf("TouchCachedImage() error = %v", err)
	}
}
