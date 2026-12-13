// Image proxy: GET /api/images/proxy.
//
// Every poster and avatar in the UI renders through this route, which makes it
// the single hottest migration blocker. It ports list_sync/web/routers/images.py
// (proxy_image) together with the cached_images helpers it calls in
// database.py (save_cached_image / get_cached_image).
//
// Behaviour kept from Python:
//   - the caller-supplied URL is validated with validate_outbound_url
//     (allow_private=False) before it is used, even on a cache hit;
//   - a cache hit is served from data/images/, falling back to the legacy
//     image_data blob;
//   - a miss fetches with a 30s timeout, a "ListSync/1.0.0" User-Agent and no
//     implicit redirect following, then sniffs the image type, writes the file
//     atomically and upserts the row;
//   - responses carry a one-year Cache-Control plus an ETag/Last-Modified pair.
//
// Data directory: the same precedence as the rest of the API
// (LISTS_SYNC_DATA_DIR, else the directory of LISTS_SYNC_DB, else "data").
package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/store"
	"github.com/martynvdijke/listsync/backend/internal/validate"
)

const (
	// imageProxyMaxBytes is Python's 10 MiB cache limit.
	imageProxyMaxBytes = 10 * 1024 * 1024
	// imageProxyUserAgent is Python's literal User-Agent header.
	imageProxyUserAgent = "ListSync/1.0.0"
	// imageProxyCacheControl is Python's "1 year - aggressive caching" header.
	imageProxyCacheControl = "public, max-age=31536000, immutable"
)

// imageProxyHTTPClient is the production fetch client. Redirects are never
// followed implicitly: the handler inspects a 3xx itself.
var imageProxyHTTPClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// imageProxyMediaTypes maps Python's mime-to-extension table.
var imageProxyMediaTypes = map[string]string{
	"image/webp":    "webp",
	"image/jpeg":    "jpg",
	"image/jpg":     "jpg",
	"image/png":     "png",
	"image/gif":     "gif",
	"image/bmp":     "bmp",
	"image/svg+xml": "svg",
}

// imageProxySignatures is Python's _IMAGE_SIGNATURES table, in order.
var imageProxySignatures = []struct {
	prefix []byte
	format string
}{
	{[]byte{0xff, 0xd8, 0xff}, "jpeg"},
	{[]byte("\x89PNG\r\n\x1a\n"), "png"},
	{[]byte("GIF87a"), "gif"},
	{[]byte("GIF89a"), "gif"},
	{[]byte("BM"), "bmp"},
	{[]byte("II*\x00"), "tiff"},
	{[]byte("MM\x00*"), "tiff"},
}

// ImageProxyStore is the slice of the store the proxy needs. *store.Store
// implements it; tests supply a small fake.
type ImageProxyStore interface {
	CachedImageByURL(ctx context.Context, imageURL string) (*store.CachedImageRecord, error)
	SaveCachedImage(ctx context.Context, p store.SaveCachedImageParams) error
	TouchCachedImage(ctx context.Context, imageURL string) error
}

// ImageProxy serves GET /api/images/proxy.
//
// The fields are exported so tests can point it at a fake upstream (Client),
// relax URL validation (Validate) and isolate the file cache (DataDir). The
// server fills them from its own dependencies.
type ImageProxy struct {
	Store    ImageProxyStore
	DataDir  string
	Client   *http.Client
	Validate func(raw string, allowPrivate bool) error
	Logger   *slog.Logger
}

// handleImageProxy wires the route's dependencies.
func (s *server) handleImageProxy(w http.ResponseWriter, r *http.Request) {
	proxy := &ImageProxy{
		Store:   s.store,
		DataDir: resolveSyncControlDataDir(),
		Logger:  s.logger,
	}
	proxy.ServeHTTP(w, r)
}

// missingURLBody is FastAPI's 422 body for a required query parameter, in the
// same key order.
type missingURLBody struct {
	Detail []missingURLDetail `json:"detail"`
}

type missingURLDetail struct {
	Type  string `json:"type"`
	Loc   []any  `json:"loc"`
	Msg   string `json:"msg"`
	Input any    `json:"input"`
}

func (p *ImageProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	values, present := r.URL.Query()["url"]
	if !present || len(values) == 0 {
		// FastAPI rejects a missing required query parameter with 422. An
		// empty value is present and falls through to the URL validation
		// below, which is what Python's validate_outbound_url reports.
		writeJSON(w, http.StatusUnprocessableEntity, missingURLBody{
			Detail: []missingURLDetail{{
				Type:  "missing",
				Loc:   []any{"query", "url"},
				Msg:   "Field required",
				Input: nil,
			}},
		})
		return
	}
	imageURL := values[0]

	check := p.Validate
	if check == nil {
		check = validate.CheckOutboundURL
	}
	if err := check(imageURL, false); err != nil {
		p.log("blocked image proxy request", "url", imageURL, "reason", err)
		writeError(w, http.StatusBadRequest, "Invalid image URL: "+err.Error())
		return
	}

	record, err := p.Store.CachedImageByURL(r.Context(), imageURL)
	if err != nil {
		p.fail(w, r, "look up cached image", err)
		return
	}
	if record != nil && p.serveCached(w, r, record) {
		return
	}

	p.fetchAndCache(w, r, imageURL)
}

// serveCached serves a cached row from disk, then from the legacy blob. It
// reports whether a response was written; false means the caller must fetch.
func (p *ImageProxy) serveCached(w http.ResponseWriter, r *http.Request, record *store.CachedImageRecord) bool {
	if record.LocalPath != nil && *record.LocalPath != "" {
		info, statErr := os.Stat(*record.LocalPath)
		if statErr == nil {
			data, readErr := os.ReadFile(*record.LocalPath)
			if readErr == nil {
				if err := p.Store.TouchCachedImage(r.Context(), record.ImageURL); err != nil {
					p.log("touch cached image", "url", record.ImageURL, "error", err)
				}
				p.writeImage(w, r, data, cachedMimeType(record), cachedSource(record), true,
					info.ModTime(), weakETag(info.ModTime()))
				return true
			}
			p.log("read cached image", "path", *record.LocalPath, "error", readErr)
		} else {
			p.log("cached image file missing, re-downloading", "path", *record.LocalPath, "url", record.ImageURL)
		}
	}

	// Python never serves the blob (it migrated them to files), but rows can
	// still carry one; serve it rather than re-downloading.
	if len(record.ImageData) > 0 {
		if err := p.Store.TouchCachedImage(r.Context(), record.ImageURL); err != nil {
			p.log("touch cached image", "url", record.ImageURL, "error", err)
		}
		p.writeImage(w, r, record.ImageData, cachedMimeType(record), cachedSource(record), true,
			time.Time{}, "")
		return true
	}

	return false
}

// fetchAndCache downloads the image, stores it and serves it.
func (p *ImageProxy) fetchAndCache(w http.ResponseWriter, r *http.Request, imageURL string) {
	client := p.Client
	if client == nil {
		client = imageProxyHTTPClient
	}

	request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, imageURL, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to fetch image: "+err.Error())
		return
	}
	request.Header.Set("User-Agent", imageProxyUserAgent)

	response, err := client.Do(request)
	if err != nil {
		p.log("fetch image", "url", imageURL, "error", err)
		writeError(w, http.StatusInternalServerError, "Failed to fetch image: "+err.Error())
		return
	}
	defer func() { _ = response.Body.Close() }()

	// Redirects are not followed. Python validates the Location before taking
	// one hop; this port refuses the hop but keeps the same rejection for an
	// unsafe target.
	if response.StatusCode >= 300 && response.StatusCode <= 399 {
		location := response.Header.Get("Location")
		if err := validate.CheckOutboundURL(location, false); err != nil {
			p.log("blocked image proxy redirect", "url", imageURL, "location", location, "reason", err)
			writeError(w, http.StatusBadRequest, "Unsafe redirect: "+err.Error())
			return
		}
		writeError(w, response.StatusCode, fmt.Sprintf("Failed to fetch image: %d", response.StatusCode))
		return
	}

	if response.StatusCode != http.StatusOK {
		writeError(w, response.StatusCode, fmt.Sprintf("Failed to fetch image: %d", response.StatusCode))
		return
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, imageProxyMaxBytes+1))
	if err != nil {
		p.log("read image body", "url", imageURL, "error", err)
		writeError(w, http.StatusInternalServerError, "Failed to fetch image: "+err.Error())
		return
	}
	if len(body) == 0 {
		writeError(w, http.StatusInternalServerError, "Empty image data received")
		return
	}
	if len(body) > imageProxyMaxBytes {
		// Python serves the whole oversized body without caching. The read is
		// capped at limit+1 bytes here so a hostile response cannot exhaust
		// memory; the served prefix is what was read.
		p.log("image too large, skipping cache", "url", imageURL, "bytes", len(body))
		w.Header().Set("Content-Type", "image/webp")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
		return
	}

	mimeType := detectImageMimeType(body, response.Header.Get("Content-Type"))
	source := imageSource(imageURL)

	path, err := p.saveImageFile(imageURL, mimeType, body)
	if err != nil {
		p.log("save image file", "url", imageURL, "error", err)
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if err := p.Store.SaveCachedImage(r.Context(), store.SaveCachedImageParams{
		ImageURL:  imageURL,
		LocalPath: path,
		MimeType:  mimeType,
		FileSize:  int64(len(body)),
		Source:    source,
	}); err != nil {
		p.fail(w, r, "save cached image", err)
		return
	}

	var modTime time.Time
	var etag string
	if info, statErr := os.Stat(path); statErr == nil {
		modTime = info.ModTime()
		etag = weakETag(modTime)
	}

	// Python saves the file and then serves it back through FileResponse, so
	// the file (not the downloaded buffer) is what the client receives. Fall
	// back to the in-memory bytes with a one-day cache if it cannot be read.
	if fileData, readErr := os.ReadFile(path); readErr == nil {
		p.writeImage(w, r, fileData, mimeType, source, false, modTime, etag)
		return
	}
	p.writeImageWithCacheControl(w, r, body, mimeType, source, false, time.Time{}, "", "public, max-age=86400")
}

// writeImage writes the bytes with the caching headers Python sends. A zero
// modTime omits Last-Modified; an empty etag omits ETag.
func (p *ImageProxy) writeImage(w http.ResponseWriter, r *http.Request, data []byte, mimeType, source string, cached bool, modTime time.Time, etag string) {
	p.writeImageWithCacheControl(w, r, data, mimeType, source, cached, modTime, etag, imageProxyCacheControl)
}

func (p *ImageProxy) writeImageWithCacheControl(w http.ResponseWriter, r *http.Request, data []byte, mimeType, source string, cached bool, modTime time.Time, etag, cacheControl string) {
	headers := w.Header()
	headers.Set("Content-Type", mimeType)
	headers.Set("Cache-Control", cacheControl)
	headers.Set("X-Image-Source", source)
	if cached {
		headers.Set("X-Image-Cached", "true")
	} else {
		headers.Set("X-Image-Cached", "false")
	}
	if etag != "" {
		headers.Set("ETag", etag)
	}
	// ServeContent adds Last-Modified from modTime, honours If-None-Match
	// against the ETag above (304) and sets Content-Length for us.
	http.ServeContent(w, r, "", modTime, bytes.NewReader(data))
}

// saveImageFile writes the image under <data>/images/ with Python's
// hash-based name and an atomic rename.
func (p *ImageProxy) saveImageFile(imageURL, mimeType string, data []byte) (string, error) {
	dir := filepath.Join(p.DataDir, "images")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create images directory: %w", err)
	}

	path := filepath.Join(dir, imageCacheFilename(imageURL, mimeType))
	if _, err := os.Stat(path); err == nil {
		// Python skips the rewrite when the file is already there.
		return path, nil
	}

	temp, err := os.CreateTemp(dir, ".image-*")
	if err != nil {
		return "", fmt.Errorf("create image file: %w", err)
	}
	tempPath := temp.Name()
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempPath)
		return "", fmt.Errorf("write image file: %w", err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return "", fmt.Errorf("close image file: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return "", fmt.Errorf("rename image file: %w", err)
	}
	return path, nil
}

// imageCacheFilename reproduces _generate_image_filename: the first 32 hex
// characters of the URL's SHA-256 plus an extension derived from the MIME type.
func imageCacheFilename(imageURL, mimeType string) string {
	sum := sha256.Sum256([]byte(imageURL))
	extension := "webp"
	if mapped, ok := imageProxyMediaTypes[strings.ToLower(mimeType)]; ok {
		extension = mapped
	}
	return hex.EncodeToString(sum[:])[:32] + "." + extension
}

// detectImageMimeType mirrors the Python sniff-then-Content-Type-then-webp
// chain.
func detectImageMimeType(data []byte, contentType string) string {
	if format := sniffImageType(data); format != "" {
		return "image/" + format
	}
	lowered := strings.ToLower(contentType)
	switch {
	case strings.Contains(lowered, "webp"):
		return "image/webp"
	case strings.Contains(lowered, "jpeg"), strings.Contains(lowered, "jpg"):
		return "image/jpeg"
	case strings.Contains(lowered, "png"):
		return "image/png"
	default:
		return "image/webp"
	}
}

// sniffImageType ports services/images.sniff_image_type.
func sniffImageType(data []byte) string {
	// WebP is a RIFF container, so its marker is not at the start.
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "webp"
	}
	for _, signature := range imageProxySignatures {
		if bytes.HasPrefix(data, signature.prefix) {
			return signature.format
		}
	}
	return ""
}

// imageSource reproduces Python's URL-based source classification.
func imageSource(imageURL string) string {
	switch {
	case strings.Contains(imageURL, "trakt.tv"), strings.Contains(imageURL, "walter"):
		return "trakt"
	case strings.Contains(imageURL, "tmdb.org"), strings.Contains(imageURL, "themoviedb.org"):
		return "tmdb"
	default:
		return "unknown"
	}
}

func cachedMimeType(record *store.CachedImageRecord) string {
	if record.MimeType != nil && *record.MimeType != "" {
		return *record.MimeType
	}
	return "image/webp"
}

func cachedSource(record *store.CachedImageRecord) string {
	if record.Source != nil && *record.Source != "" {
		return *record.Source
	}
	return "unknown"
}

// weakETag is Python's f'W/"{int(mtime)}"'.
func weakETag(modTime time.Time) string {
	if modTime.IsZero() {
		return ""
	}
	return fmt.Sprintf(`W/"%d"`, modTime.Unix())
}

func (p *ImageProxy) log(message string, args ...any) {
	if p.Logger != nil {
		p.Logger.Debug(message, args...)
	}
}

func (p *ImageProxy) fail(w http.ResponseWriter, r *http.Request, operation string, err error) {
	if p.Logger != nil {
		p.Logger.Error(operation, "path", r.URL.Path, "error", err)
	}
	writeError(w, http.StatusInternalServerError, "internal server error")
}
