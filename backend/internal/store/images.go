package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
)

// ImageCacheSourceStats is the per-source slice of the cache statistics.
type ImageCacheSourceStats struct {
	Count     int   `json:"count"`
	SizeBytes int64 `json:"size_bytes"`
}

// ImageCacheStats mirrors GET /api/images/cache/stats. Sizes are measured from
// the filesystem where the file still exists, falling back to the stored
// file_size, exactly as get_cached_image_stats does.
type ImageCacheStats struct {
	TotalImages     int                              `json:"total_images"`
	ValidImages     int                              `json:"valid_images"`
	TotalSizeBytes  int64                            `json:"total_size_bytes"`
	TotalSizeMB     float64                          `json:"total_size_mb"`
	SourceBreakdown map[string]ImageCacheSourceStats `json:"source_breakdown"`
	OldestImage     *string                          `json:"oldest_image"`
	NewestImage     *string                          `json:"newest_image"`
}

// CachedImage is one row of GET /api/images/cache/list.
type CachedImage struct {
	ID           int64   `json:"id"`
	ImageURL     string  `json:"image_url"`
	MimeType     *string `json:"mime_type"`
	FileSize     *int64  `json:"file_size"`
	CachedAt     *string `json:"cached_at"`
	LastAccessed *string `json:"last_accessed"`
	Source       *string `json:"source"`
}

// ImageCacheStats returns GET /api/images/cache/stats.
func (s *Store) ImageCacheStats(ctx context.Context) (ImageCacheStats, error) {
	stats := ImageCacheStats{SourceBreakdown: make(map[string]ImageCacheSourceStats)}

	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM cached_images").Scan(&stats.TotalImages); err != nil {
		return ImageCacheStats{}, fmt.Errorf("count cached images: %w", err)
	}

	rows, err := s.db.QueryContext(ctx,
		"SELECT local_path, file_size, source FROM cached_images")
	if err != nil {
		return ImageCacheStats{}, fmt.Errorf("query cached images: %w", err)
	}

	type imageRow struct {
		localPath *string
		fileSize  *int64
		source    *string
	}
	images := make([]imageRow, 0)
	for rows.Next() {
		var image imageRow
		if err := rows.Scan(&image.localPath, &image.fileSize, &image.source); err != nil {
			rows.Close()
			return ImageCacheStats{}, fmt.Errorf("scan cached image: %w", err)
		}
		images = append(images, image)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return ImageCacheStats{}, fmt.Errorf("iterate cached images: %w", err)
	}
	rows.Close()

	for _, image := range images {
		source := "unknown"
		if image.source != nil && *image.source != "" {
			source = *image.source
		}

		if image.localPath != nil && *image.localPath != "" {
			if info, statErr := os.Stat(*image.localPath); statErr == nil {
				size := info.Size()
				stats.TotalSizeBytes += size
				stats.ValidImages++

				entry := stats.SourceBreakdown[source]
				entry.Count++
				entry.SizeBytes += size
				stats.SourceBreakdown[source] = entry
				continue
			}
		}

		// File missing: fall back to the stored size, and leave the image out of
		// the valid count and the source breakdown, as Python does.
		if image.fileSize != nil {
			stats.TotalSizeBytes += *image.fileSize
		}
	}

	var oldest, newest sql.NullString
	if err := s.db.QueryRowContext(ctx,
		"SELECT CAST(MIN(cached_at) AS TEXT), CAST(MAX(cached_at) AS TEXT) FROM cached_images",
	).Scan(&oldest, &newest); err != nil {
		return ImageCacheStats{}, fmt.Errorf("query cached image timestamps: %w", err)
	}
	if oldest.Valid {
		value := oldest.String
		stats.OldestImage = &value
	}
	if newest.Valid {
		value := newest.String
		stats.NewestImage = &value
	}

	stats.TotalSizeMB = math.Round(float64(stats.TotalSizeBytes)/(1024*1024)*100) / 100
	return stats, nil
}

// CleanupExpiredImages deletes cached image rows and their files for images not
// accessed within hours. A missing or unremovable file never aborts the pass;
// the row is still deleted and only rows actually deleted are counted, matching
// cleanup_expired_images.
func (s *Store) CleanupExpiredImages(ctx context.Context, hours int) (int, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, local_path
		FROM cached_images
		WHERE last_accessed < datetime('now', ?)
	`, fmt.Sprintf("-%d hours", hours))
	if err != nil {
		return 0, fmt.Errorf("query expired cached images: %w", err)
	}

	type expiredImage struct {
		id        int64
		localPath *string
	}
	expired := make([]expiredImage, 0)
	for rows.Next() {
		var image expiredImage
		if err := rows.Scan(&image.id, &image.localPath); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan expired cached image: %w", err)
		}
		expired = append(expired, image)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("iterate expired cached images: %w", err)
	}
	rows.Close()

	if len(expired) == 0 {
		return 0, nil
	}

	// Remove files first; the database rows go in a single transaction.
	for _, image := range expired {
		if image.localPath == nil || *image.localPath == "" {
			continue
		}
		if err := os.Remove(*image.localPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			// Python logs a warning and keeps going; a file the process cannot
			// delete must not stop the row from being cleaned up.
			continue
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin image cleanup transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	deleted := 0
	for _, image := range expired {
		result, err := tx.ExecContext(ctx, "DELETE FROM cached_images WHERE id = ?", image.id)
		if err != nil {
			return 0, fmt.Errorf("delete expired cached image: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("delete expired cached image rows affected: %w", err)
		}
		if affected > 0 {
			deleted += int(affected)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit image cleanup: %w", err)
	}
	return deleted, nil
}

// ImageCacheList returns cached images newest-accessed first, mirroring
// fetch_cached_images.
func (s *Store) ImageCacheList(ctx context.Context, limit int) ([]CachedImage, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, image_url, mime_type, file_size,
		       CAST(cached_at AS TEXT), CAST(last_accessed AS TEXT), source
		FROM cached_images
		ORDER BY last_accessed DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("query cached image list: %w", err)
	}
	defer rows.Close()

	images := make([]CachedImage, 0)
	for rows.Next() {
		var image CachedImage
		if err := rows.Scan(
			&image.ID,
			&image.ImageURL,
			&image.MimeType,
			&image.FileSize,
			&image.CachedAt,
			&image.LastAccessed,
			&image.Source,
		); err != nil {
			return nil, fmt.Errorf("scan cached image list row: %w", err)
		}
		images = append(images, image)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cached image list: %w", err)
	}
	return images, nil
}
