package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/api"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

// pngBytes starts with the PNG signature so sniff_image_type recognises it.
var pngBytes = []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("payload", 8))

// jpegBytes starts with the JPEG signature.
var jpegBytes = []byte{0xff, 0xd8, 0xff, 0xe0, 'x', 'y', 'z'}

// proxyStore is the two-method store fake the ImageProxy needs.
type proxyStore struct {
	record    *store.CachedImageRecord
	lookupErr error
	lookups   []string

	saved   *store.SaveCachedImageParams
	saveErr error

	touched  []string
	touchErr error
}

func (p *proxyStore) CachedImageByURL(_ context.Context, imageURL string) (*store.CachedImageRecord, error) {
	p.lookups = append(p.lookups, imageURL)
	return p.record, p.lookupErr
}

func (p *proxyStore) SaveCachedImage(_ context.Context, params store.SaveCachedImageParams) error {
	p.saved = &params
	return p.saveErr
}

func (p *proxyStore) TouchCachedImage(_ context.Context, imageURL string) error {
	p.touched = append(p.touched, imageURL)
	return p.touchErr
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newProxy builds an ImageProxy with URL validation relaxed (the initial URL in
// these tests is the httptest server on 127.0.0.1) and an isolated data dir.
func newProxy(st api.ImageProxyStore) *api.ImageProxy {
	return &api.ImageProxy{
		Store:    st,
		DataDir:  "", // replaced by each caller that needs files
		Validate: func(string, bool) error { return nil },
		Client:   &http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		Logger:   discardLogger(),
	}
}

func serveImage(t *testing.T, contentType string, body []byte) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server
}

func proxyRequest(t *testing.T, handler http.Handler, rawURL string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/images/proxy?url="+rawURL, nil)
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestImageProxyMissingURLIs422(t *testing.T) {
	recorder := httptest.NewRecorder()
	newProxy(&proxyStore{}).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/images/proxy", nil))

	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body = %s", recorder.Code, recorder.Body.String())
	}
	var body struct {
		Detail []struct {
			Type  string `json:"type"`
			Loc   []any  `json:"loc"`
			Msg   string `json:"msg"`
			Input any    `json:"input"`
		} `json:"detail"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", recorder.Body.String(), err)
	}
	if len(body.Detail) != 1 {
		t.Fatalf("detail = %#v, want one entry", body.Detail)
	}
	detail := body.Detail[0]
	if detail.Type != "missing" || detail.Msg != "Field required" || detail.Input != nil {
		t.Fatalf("detail = %#v", detail)
	}
	if len(detail.Loc) != 2 || detail.Loc[0] != "query" || detail.Loc[1] != "url" {
		t.Fatalf("loc = %#v, want [query url]", detail.Loc)
	}
}

func TestImageProxyEmptyURLIs400(t *testing.T) {
	proxy := &api.ImageProxy{Store: &proxyStore{}, DataDir: t.TempDir(), Logger: discardLogger()}
	recorder := proxyRequest(t, proxy, "")
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", recorder.Code, recorder.Body.String())
	}
	if detail := proxyErrorDetail(t, recorder); detail != "Invalid image URL: No URL supplied" {
		t.Fatalf("detail = %q", detail)
	}
}

func TestImageProxyBlockedURLIs400(t *testing.T) {
	st := &proxyStore{}
	proxy := &api.ImageProxy{Store: st, DataDir: t.TempDir(), Logger: discardLogger()}
	recorder := proxyRequest(t, proxy, "http%3A%2F%2F127.0.0.1%3A9%2Fposter.png")

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", recorder.Code, recorder.Body.String())
	}
	detail := proxyErrorDetail(t, recorder)
	if !strings.HasPrefix(detail, "Invalid image URL: ") || !strings.Contains(detail, "private or reserved network") {
		t.Fatalf("detail = %q", detail)
	}
	if len(st.lookups) != 0 {
		t.Fatalf("store was queried for a blocked URL: %v", st.lookups)
	}
}

func TestImageProxyCacheHitFromDisk(t *testing.T) {
	dir := t.TempDir()
	images := filepath.Join(dir, "images")
	if err := os.MkdirAll(images, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(images, "cached.png")
	if err := os.WriteFile(path, pngBytes, 0o600); err != nil {
		t.Fatalf("write cached file: %v", err)
	}
	modTime := time.Unix(1_760_000_000, 0)
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	st := &proxyStore{record: &store.CachedImageRecord{
		ImageURL:  "https://image.tmdb.org/t/p/w500/poster.png",
		LocalPath: &path,
		MimeType:  ptr("image/png"),
		Source:    ptr("tmdb"),
	}}
	proxy := newProxy(st)
	proxy.DataDir = dir

	recorder := proxyRequest(t, proxy, "https%3A%2F%2Fimage.tmdb.org%2Ft%2Fp%2Fw500%2Fposter.png")

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if !bytes.Equal(recorder.Body.Bytes(), pngBytes) {
		t.Fatalf("body = %q, want the cached bytes", recorder.Body.String())
	}
	header := recorder.Header()
	if got := header.Get("Content-Type"); got != "image/png" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := header.Get("X-Image-Source"); got != "tmdb" {
		t.Fatalf("X-Image-Source = %q", got)
	}
	if got := header.Get("X-Image-Cached"); got != "true" {
		t.Fatalf("X-Image-Cached = %q", got)
	}
	if got, want := header.Get("ETag"), fmt.Sprintf(`W/"%d"`, modTime.Unix()); got != want {
		t.Fatalf("ETag = %q, want %q", got, want)
	}
	if got := header.Get("Last-Modified"); got == "" {
		t.Fatal("Last-Modified is empty")
	}
	if len(st.touched) != 1 || st.touched[0] != st.record.ImageURL {
		t.Fatalf("touched = %v", st.touched)
	}
	if st.saved != nil {
		t.Fatalf("SaveCachedImage was called on a cache hit: %#v", st.saved)
	}
}

func TestImageProxyCacheHitFromBlob(t *testing.T) {
	st := &proxyStore{record: &store.CachedImageRecord{
		ImageURL:  "https://walter.trakt.us/images/poster.png",
		ImageData: pngBytes,
		MimeType:  ptr("image/png"),
	}}
	recorder := proxyRequest(t, newProxy(st), "https%3A%2F%2Fwalter.trakt.us%2Fimages%2Fposter.png")

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if !bytes.Equal(recorder.Body.Bytes(), pngBytes) {
		t.Fatalf("body = %q, want the blob", recorder.Body.String())
	}
	header := recorder.Header()
	if got := header.Get("Content-Type"); got != "image/png" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := header.Get("X-Image-Source"); got != "unknown" {
		t.Fatalf("X-Image-Source = %q, want unknown", got)
	}
	if got := header.Get("ETag"); got != "" {
		t.Fatalf("ETag = %q, want none for a blob", got)
	}
	if len(st.touched) != 1 {
		t.Fatalf("touched = %v", st.touched)
	}
}

func TestImageProxy304HonoursIfNoneMatch(t *testing.T) {
	dir := t.TempDir()
	images := filepath.Join(dir, "images")
	if err := os.MkdirAll(images, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(images, "cached.png")
	if err := os.WriteFile(path, pngBytes, 0o600); err != nil {
		t.Fatalf("write cached file: %v", err)
	}

	st := &proxyStore{record: &store.CachedImageRecord{ImageURL: "https://image.tmdb.org/x.png", LocalPath: &path}}
	proxy := newProxy(st)
	proxy.DataDir = dir

	first := proxyRequest(t, proxy, "https%3A%2F%2Fimage.tmdb.org%2Fx.png")
	etag := first.Header().Get("ETag")
	if etag == "" {
		t.Fatal("first response has no ETag")
	}

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/images/proxy?url=https%3A%2F%2Fimage.tmdb.org%2Fx.png", nil)
	request.Header.Set("If-None-Match", etag)
	proxy.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want 304; body = %s", recorder.Code, recorder.Body.String())
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("304 body = %q, want empty", recorder.Body.String())
	}
	if got := recorder.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("Cache-Control = %q", got)
	}
}

func TestImageProxyMissFetchesStoresAndServes(t *testing.T) {
	upstream := serveImage(t, "image/png", pngBytes)
	st := &proxyStore{}
	proxy := newProxy(st)
	proxy.DataDir = t.TempDir()
	imageURL := upstream.URL + "/poster.png"

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/images/proxy?url="+imageURL, nil)
	proxy.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if !bytes.Equal(recorder.Body.Bytes(), pngBytes) {
		t.Fatalf("body = %q, want the fetched bytes", recorder.Body.String())
	}
	header := recorder.Header()
	if got := header.Get("Content-Type"); got != "image/png" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := header.Get("X-Image-Cached"); got != "false" {
		t.Fatalf("X-Image-Cached = %q, want false", got)
	}
	if got := header.Get("X-Image-Source"); got != "unknown" {
		t.Fatalf("X-Image-Source = %q", got)
	}
	if got := header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := header.Get("ETag"); got == "" {
		t.Fatal("ETag is empty for a freshly saved file")
	}

	if st.saved == nil {
		t.Fatal("SaveCachedImage was not called")
	}
	if st.saved.ImageURL != imageURL {
		t.Fatalf("saved URL = %q", st.saved.ImageURL)
	}
	if st.saved.MimeType != "image/png" || st.saved.FileSize != int64(len(pngBytes)) || st.saved.Source != "unknown" {
		t.Fatalf("saved = %#v", st.saved)
	}

	// Python's filename: sha256(url)[:32] + the MIME extension.
	sum := sha256.Sum256([]byte(imageURL))
	wantName := hex.EncodeToString(sum[:])[:32] + ".png"
	if got := filepath.Base(st.saved.LocalPath); got != wantName {
		t.Fatalf("filename = %q, want %q", got, wantName)
	}
	if filepath.Dir(st.saved.LocalPath) != filepath.Join(proxy.DataDir, "images") {
		t.Fatalf("path = %q, want it under <data>/images", st.saved.LocalPath)
	}
	onDisk, err := os.ReadFile(st.saved.LocalPath)
	if err != nil {
		t.Fatalf("read saved file: %v", err)
	}
	if !bytes.Equal(onDisk, pngBytes) {
		t.Fatalf("file bytes = %q", onDisk)
	}
}

func TestImageProxySniffedTypeWinsOverUpstreamContentType(t *testing.T) {
	upstream := serveImage(t, "text/plain", pngBytes)
	st := &proxyStore{}
	proxy := newProxy(st)
	proxy.DataDir = t.TempDir()

	recorder := httptest.NewRecorder()
	proxy.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/images/proxy?url="+upstream.URL+"/a", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png from the sniffed bytes", got)
	}
}

func TestImageProxyContentTypeFallback(t *testing.T) {
	unknown := []byte("not-an-image-at-all")
	upstream := serveImage(t, "image/jpeg", unknown)
	st := &proxyStore{}
	proxy := newProxy(st)
	proxy.DataDir = t.TempDir()

	recorder := httptest.NewRecorder()
	proxy.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/images/proxy?url="+upstream.URL+"/a", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Fatalf("Content-Type = %q, want the upstream image/jpeg fallback", got)
	}
	if st.saved == nil || st.saved.MimeType != "image/jpeg" {
		t.Fatalf("saved = %#v", st.saved)
	}
}

func TestImageProxyUpstreamNon2xx(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
			}))
			defer upstream.Close()

			st := &proxyStore{}
			proxy := newProxy(st)
			proxy.DataDir = t.TempDir()

			recorder := httptest.NewRecorder()
			proxy.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/images/proxy?url="+upstream.URL+"/x", nil))

			if recorder.Code != status {
				t.Fatalf("status = %d, want %d; body = %s", recorder.Code, status, recorder.Body.String())
			}
			if detail := proxyErrorDetail(t, recorder); detail != fmt.Sprintf("Failed to fetch image: %d", status) {
				t.Fatalf("detail = %q", detail)
			}
			if st.saved != nil {
				t.Fatal("a failed fetch was cached")
			}
			entries, err := os.ReadDir(filepath.Join(proxy.DataDir, "images"))
			if err != nil && !os.IsNotExist(err) {
				t.Fatalf("read images dir: %v", err)
			}
			if len(entries) != 0 {
				t.Fatalf("images dir = %v, want empty", entries)
			}
		})
	}
}

func TestImageProxyEmptyUpstreamBody(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer upstream.Close()

	proxy := newProxy(&proxyStore{})
	recorder := httptest.NewRecorder()
	proxy.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/images/proxy?url="+upstream.URL+"/empty", nil))

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body = %s", recorder.Code, recorder.Body.String())
	}
	if detail := proxyErrorDetail(t, recorder); detail != "Empty image data received" {
		t.Fatalf("detail = %q", detail)
	}
}

// TestImageProxyDoesNotFollowRedirects locks the phase-5 policy: a 3xx never
// becomes a second fetch. Its Location is still validated, exactly like
// Python's unsafe-redirect branch.
func TestImageProxyDoesNotFollowRedirects(t *testing.T) {
	t.Run("unsafe location", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "http://127.0.0.1/private.png")
			w.WriteHeader(http.StatusFound)
		}))
		defer upstream.Close()

		st := &proxyStore{}
		recorder := httptest.NewRecorder()
		newProxy(st).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/images/proxy?url="+upstream.URL+"/r", nil))

		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body = %s", recorder.Code, recorder.Body.String())
		}
		detail := proxyErrorDetail(t, recorder)
		if !strings.HasPrefix(detail, "Unsafe redirect: ") || !strings.Contains(detail, "private or reserved network") {
			t.Fatalf("detail = %q", detail)
		}
		if len(st.lookups) != 1 || st.saved != nil {
			t.Fatalf("lookups = %v, saved = %#v", st.lookups, st.saved)
		}
	})

	t.Run("no location", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusFound)
		}))
		defer upstream.Close()

		recorder := httptest.NewRecorder()
		newProxy(&proxyStore{}).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/images/proxy?url="+upstream.URL+"/r", nil))

		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body = %s", recorder.Code, recorder.Body.String())
		}
		if detail := proxyErrorDetail(t, recorder); detail != "Unsafe redirect: No URL supplied" {
			t.Fatalf("detail = %q", detail)
		}
	})

	t.Run("redirect target is never fetched", func(t *testing.T) {
		var hits int
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits++
			_, _ = w.Write(pngBytes)
		}))
		defer target.Close()
		// The redirect target is a reserved address, so it can never be
		// considered safe; this asserts only that no second request is made.
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", target.URL)
			w.WriteHeader(http.StatusFound)
		}))
		defer upstream.Close()

		recorder := httptest.NewRecorder()
		newProxy(&proxyStore{}).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/images/proxy?url="+upstream.URL+"/r", nil))

		if recorder.Code == http.StatusOK {
			t.Fatalf("status = 200, body = %s; the redirect was followed", recorder.Body.String())
		}
		if hits != 0 {
			t.Fatalf("redirect target was fetched %d times", hits)
		}
	})
}

func TestImageProxyTransportErrorIs500(t *testing.T) {
	// A closed port on loopback: the connection is refused immediately.
	proxy := newProxy(&proxyStore{})
	recorder := httptest.NewRecorder()
	proxy.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/images/proxy?url=http://127.0.0.1:1/x.png", nil))

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body = %s", recorder.Code, recorder.Body.String())
	}
	if detail := proxyErrorDetail(t, recorder); !strings.HasPrefix(detail, "Failed to fetch image: ") {
		t.Fatalf("detail = %q", detail)
	}
}

func TestImageProxyMissingFileRedownloads(t *testing.T) {
	upstream := serveImage(t, "image/png", pngBytes)
	imageURL := upstream.URL + "/missing.png"
	st := &proxyStore{record: &store.CachedImageRecord{
		ImageURL:  imageURL,
		LocalPath: ptr(filepath.Join(t.TempDir(), "gone.png")),
	}}
	proxy := newProxy(st)
	proxy.DataDir = t.TempDir()

	recorder := httptest.NewRecorder()
	proxy.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/images/proxy?url="+imageURL, nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if st.saved == nil || st.saved.ImageURL != imageURL {
		t.Fatalf("saved = %#v", st.saved)
	}
}

// TestImageProxyRouteIsRegistered goes through api.New so the route,
// the Store interface method set and the handler wiring are all exercised.
func TestImageProxyRouteIsRegistered(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "poster.png")
	if err := os.WriteFile(path, pngBytes, 0o600); err != nil {
		t.Fatalf("write cached file: %v", err)
	}
	st := &fakeStore{cachedImage: &store.CachedImageRecord{
		ImageURL:  "https://image.tmdb.org/t/p/w500/poster.png",
		LocalPath: &path,
		MimeType:  ptr("image/png"),
		Source:    ptr("tmdb"),
	}}
	handler := newHandler(t, st, api.Options{})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet,
		"/api/images/proxy?url=https%3A%2F%2Fimage.tmdb.org%2Ft%2Fp%2Fw500%2Fposter.png", nil)
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if !bytes.Equal(recorder.Body.Bytes(), pngBytes) {
		t.Fatalf("body = %q", recorder.Body.String())
	}
	if st.lastCachedURL != "https://image.tmdb.org/t/p/w500/poster.png" {
		t.Fatalf("looked up %q", st.lastCachedURL)
	}
}

// proxyErrorDetail decodes the {"detail": ...} body the handlers use.
func proxyErrorDetail(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", recorder.Body.String(), err)
	}
	return body.Detail
}
