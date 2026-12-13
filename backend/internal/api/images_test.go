package api_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/api"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

func TestImageCacheStatsRoute(t *testing.T) {
	fake := &fakeStore{imageCacheStats: store.ImageCacheStats{
		TotalImages:    3,
		ValidImages:    2,
		TotalSizeBytes: 180,
		TotalSizeMB:    0,
		SourceBreakdown: map[string]store.ImageCacheSourceStats{
			"trakt": {Count: 2, SizeBytes: 180},
		},
		OldestImage: ptr("2025-01-01 00:00:00"),
		NewestImage: ptr("2025-03-01 00:00:00"),
	}}
	handler := newHandler(t, fake, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/images/cache/stats", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["total_images"] != float64(3) || body["valid_images"] != float64(2) {
		t.Fatalf("counts = %#v", body)
	}
	if body["total_size_bytes"] != float64(180) || body["total_size_mb"] != float64(0) {
		t.Fatalf("sizes = %#v", body)
	}
	breakdown, ok := body["source_breakdown"].(map[string]any)
	if !ok {
		t.Fatalf("source_breakdown = %#v", body["source_breakdown"])
	}
	trakt, ok := breakdown["trakt"].(map[string]any)
	if !ok || trakt["count"] != float64(2) || trakt["size_bytes"] != float64(180) {
		t.Fatalf("trakt breakdown = %#v", breakdown["trakt"])
	}
	if body["oldest_image"] != "2025-01-01 00:00:00" || body["newest_image"] != "2025-03-01 00:00:00" {
		t.Fatalf("timestamps = %#v", body)
	}
	if body["oldest_cached_at"] != "2025-01-01 00:00:00" || body["newest_cached_at"] != "2025-03-01 00:00:00" {
		t.Fatalf("timestamp aliases = %#v", body)
	}
}

func TestImageCacheStatsFailure(t *testing.T) {
	handler := newHandler(t, &fakeStore{imageCacheErr: errors.New("db down")}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/images/cache/stats", nil))

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if body := decode(t, recorder); body["detail"] != "internal server error" {
		t.Fatalf("detail = %#v", body["detail"])
	}
}

func TestImageCacheCleanupPost(t *testing.T) {
	fake := &fakeStore{cleanupDeleted: 4}
	handler := newHandler(t, fake, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/images/cache/cleanup", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["success"] != true || body["deleted_count"] != float64(4) || body["hours"] != float64(720) {
		t.Fatalf("body = %#v", body)
	}
	if body["message"] != "Removed 4 expired images" {
		t.Fatalf("message = %#v", body["message"])
	}
	if fake.lastCleanupHours != 720 {
		t.Fatalf("hours passed to store = %d", fake.lastCleanupHours)
	}

	custom := httptest.NewRecorder()
	handler.ServeHTTP(custom, httptest.NewRequest(http.MethodPost, "/api/images/cache/cleanup?hours=48", nil))
	if custom.Code != http.StatusOK {
		t.Fatalf("custom status = %d, body = %s", custom.Code, custom.Body.String())
	}
	if body := decode(t, custom); body["hours"] != float64(48) {
		t.Fatalf("custom body = %#v", body)
	}
	if fake.lastCleanupHours != 48 {
		t.Fatalf("custom hours passed to store = %d", fake.lastCleanupHours)
	}
}

func TestImageCacheCleanupPostRejectsShortWindow(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/images/cache/cleanup?hours=23", nil))

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if body := decode(t, recorder); body["detail"] != "Hours must be at least 24" {
		t.Fatalf("detail = %#v", body["detail"])
	}
}

func TestImageCacheCleanupDelete(t *testing.T) {
	fake := &fakeStore{cleanupDeleted: 6}
	handler := newHandler(t, fake, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodDelete, "/api/images/cache/cleanup", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["deleted_count"] != float64(6) {
		t.Fatalf("deleted_count = %#v", body["deleted_count"])
	}
	if body["message"] != "Cleaned up 6 expired images" {
		t.Fatalf("message = %#v", body["message"])
	}
	if _, ok := body["success"]; ok {
		t.Fatalf("DELETE payload must not carry success: %#v", body)
	}
	if _, ok := body["hours"]; ok {
		t.Fatalf("DELETE payload must not carry hours: %#v", body)
	}
	if fake.lastCleanupHours != 24 {
		t.Fatalf("default hours passed to store = %d, want 24", fake.lastCleanupHours)
	}

	custom := httptest.NewRecorder()
	handler.ServeHTTP(custom, httptest.NewRequest(http.MethodDelete, "/api/images/cache/cleanup?hours=5", nil))
	if custom.Code != http.StatusOK {
		t.Fatalf("custom status = %d, body = %s", custom.Code, custom.Body.String())
	}
	if fake.lastCleanupHours != 5 {
		t.Fatalf("hours passed to store = %d, want 5 (no minimum on DELETE)", fake.lastCleanupHours)
	}
}

func TestImageCacheListRoute(t *testing.T) {
	fake := &fakeStore{cachedImages: []store.CachedImage{
		{ID: 1, ImageURL: "https://example.test/one.webp", LastAccessed: ptr("2025-01-01 00:00:00")},
		{ID: 2, ImageURL: "https://example.test/two.webp"},
	}}
	handler := newHandler(t, fake, api.Options{})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/images/cache/list", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	images, ok := body["images"].([]any)
	if !ok || len(images) != 2 {
		t.Fatalf("images = %#v", body["images"])
	}
	if body["total"] != float64(2) {
		t.Fatalf("total = %#v", body["total"])
	}
	if fake.lastImageLimit != 50 {
		t.Fatalf("default limit = %d, want 50", fake.lastImageLimit)
	}
	first := images[0].(map[string]any)
	if first["image_url"] != "https://example.test/one.webp" || first["last_accessed"] != "2025-01-01 00:00:00" {
		t.Fatalf("first image = %#v", first)
	}
}

func TestImageCacheListLimitValidation(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{})

	for _, tc := range []struct {
		query string
		code  int
	}{
		{"?limit=0", http.StatusBadRequest},
		{"?limit=1001", http.StatusBadRequest},
		{"?limit=1000", http.StatusOK},
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/images/cache/list"+tc.query, nil))
		if recorder.Code != tc.code {
			t.Fatalf("%s status = %d, body = %s", tc.query, recorder.Code, recorder.Body.String())
		}
	}
	if fake.lastImageLimit != 1000 {
		t.Fatalf("last limit = %d, want 1000", fake.lastImageLimit)
	}
}
