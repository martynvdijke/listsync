// Image proxy cache access.
//
// Python's get_cached_image / save_cached_image (database.py, the
// "Image Caching Functions" block) own the cached_images table. The proxy route
// needs three things from it: the full row for one URL (including local_path
// and the legacy image_data blob), an upsert that mirrors Python's
// ON CONFLICT(image_url) DO UPDATE, and a last_accessed touch on every hit.
//
// Only this feature uses these methods, so they live here rather than in
// images.go, which holds the cache administration projections.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// CachedImageRecord is one full cached_images row.
//
// It is deliberately separate from CachedImage (the GET
// /api/images/cache/list projection): the proxy also needs local_path and the
// image_data blob, which that listing does not select.
type CachedImageRecord struct {
	ID           int64
	ImageURL     string
	LocalPath    *string
	ImageData    []byte
	MimeType     *string
	FileSize     *int64
	CachedAt     *string
	LastAccessed *string
	Source       *string
	Width        *int64
	Height       *int64
}

// SaveCachedImageParams is the row save_cached_image writes. Width and Height
// are nil for the proxy route, which does not measure the image, exactly as
// Python calls it.
type SaveCachedImageParams struct {
	ImageURL  string
	LocalPath string
	MimeType  string
	FileSize  int64
	Source    string
	Width     *int64
	Height    *int64
}

// CachedImageByURL returns the cached_images row for image_url, or (nil, nil)
// when the URL has never been cached.
//
// Unlike Python's get_cached_image it does not treat a missing file as a miss;
// the caller needs the row to fall back to image_data and to decide whether to
// re-download.
func (s *Store) CachedImageByURL(ctx context.Context, imageURL string) (*CachedImageRecord, error) {
	var (
		record    CachedImageRecord
		imageData sql.Null[[]byte]
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT id, image_url, local_path, image_data, mime_type, file_size,
		       CAST(cached_at AS TEXT), CAST(last_accessed AS TEXT), source,
		       width, height
		FROM cached_images
		WHERE image_url = ?
	`, imageURL).Scan(
		&record.ID,
		&record.ImageURL,
		&record.LocalPath,
		&imageData,
		&record.MimeType,
		&record.FileSize,
		&record.CachedAt,
		&record.LastAccessed,
		&record.Source,
		&record.Width,
		&record.Height,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query cached image by url: %w", err)
	}
	if imageData.Valid {
		record.ImageData = imageData.V
	}
	return &record, nil
}

// SaveCachedImage inserts or updates the cached_images row for p.ImageURL.
//
// The statement is Python's verbatim: cached_at is preserved on conflict (only
// last_accessed is bumped), and image_data is left untouched so a row migrated
// away from the blob does not regain one.
func (s *Store) SaveCachedImage(ctx context.Context, p SaveCachedImageParams) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO cached_images
			(image_url, local_path, mime_type, file_size, cached_at, last_accessed, source, width, height)
		VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, ?, ?, ?)
		ON CONFLICT(image_url) DO UPDATE SET
			local_path = excluded.local_path,
			mime_type = excluded.mime_type,
			file_size = excluded.file_size,
			last_accessed = CURRENT_TIMESTAMP,
			source = excluded.source,
			width = excluded.width,
			height = excluded.height
	`, p.ImageURL, p.LocalPath, p.MimeType, p.FileSize, p.Source, p.Width, p.Height)
	if err != nil {
		return fmt.Errorf("save cached image: %w", err)
	}
	return nil
}

// TouchCachedImage bumps last_accessed for image_url, matching the UPDATE
// get_cached_image runs when it serves a cached image.
func (s *Store) TouchCachedImage(ctx context.Context, imageURL string) error {
	_, err := s.db.ExecContext(ctx,
		"UPDATE cached_images SET last_accessed = CURRENT_TIMESTAMP WHERE image_url = ?", imageURL)
	if err != nil {
		return fmt.Errorf("touch cached image: %w", err)
	}
	return nil
}
