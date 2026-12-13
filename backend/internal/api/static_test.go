package api_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/martynvdijke/listsync/backend/internal/api"
)

func TestStaticServesAssetWithETagAndCacheHeaders(t *testing.T) {
	staticFS := fstest.MapFS{
		"index.html":   &fstest.MapFile{Data: []byte("<html>index</html>")},
		"200.html":     &fstest.MapFile{Data: []byte("<html>200</html>")},
		"_nuxt/app.js": &fstest.MapFile{Data: []byte("console.log('app')")},
		"favicon.ico":  &fstest.MapFile{Data: []byte{0x00, 0x01}},
		"data.json":    &fstest.MapFile{Data: []byte(`{"ok":true}`)},
		"logo.png":     &fstest.MapFile{Data: []byte{0x89, 'P', 'N', 'G'}},
	}
	handler := newHandler(t, &fakeStore{}, api.Options{StaticFS: staticFS})

	for _, tc := range []struct {
		path        string
		cache       string
		contentType string
	}{
		{"/_nuxt/app.js", "public, max-age=31536000, immutable", "javascript"},
		{"/index.html", "no-cache", "html"},
		{"/data.json", "no-cache", "json"},
		{"/favicon.ico", "public, max-age=3600", ""},
		{"/logo.png", "public, max-age=3600", "png"},
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s status = %d", tc.path, recorder.Code)
		}
		if got := recorder.Header().Get("Cache-Control"); got != tc.cache {
			t.Errorf("%s cache-control = %q, want %q", tc.path, got, tc.cache)
		}
		if recorder.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s missing nosniff", tc.path)
		}
		if recorder.Header().Get("ETag") == "" {
			t.Errorf("%s missing ETag", tc.path)
		}
		if tc.contentType != "" && !strings.Contains(recorder.Header().Get("Content-Type"), tc.contentType) {
			t.Errorf("%s content-type = %q", tc.path, recorder.Header().Get("Content-Type"))
		}
	}

	// Conditional request honours the ETag.
	first := httptest.NewRecorder()
	handler.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/_nuxt/app.js", nil))
	etag := first.Header().Get("ETag")
	request := httptest.NewRequest(http.MethodGet, "/_nuxt/app.js", nil)
	request.Header.Set("If-None-Match", etag)
	second := httptest.NewRecorder()
	handler.ServeHTTP(second, request)
	if second.Code != http.StatusNotModified {
		t.Errorf("conditional status = %d, want 304", second.Code)
	}

	// HEAD keeps headers but no body.
	head := httptest.NewRecorder()
	handler.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/index.html", nil))
	if head.Code != http.StatusOK || head.Body.Len() != 0 {
		t.Errorf("HEAD = %d body %q", head.Code, head.Body.String())
	}
}

func TestStaticShellFallback(t *testing.T) {
	with200 := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("<html>index</html>")},
		"200.html":   &fstest.MapFile{Data: []byte("<html>200</html>")},
	}
	handler := newHandler(t, &fakeStore{}, api.Options{StaticFS: with200})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/some/route", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "<html>200</html>") {
		t.Fatalf("fallback = %d %q", recorder.Code, recorder.Body.String())
	}
	if recorder.Header().Get("Cache-Control") != "no-cache" || recorder.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("shell headers = %#v", recorder.Header())
	}

	without200 := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("<html>index</html>")},
	}
	handler = newHandler(t, &fakeStore{}, api.Options{StaticFS: without200})
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/deep/link", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "<html>index</html>") {
		t.Fatalf("index fallback = %d %q", recorder.Code, recorder.Body.String())
	}
}

func TestStaticMissingExtensionIsPlain404(t *testing.T) {
	staticFS := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html/>")}}
	handler := newHandler(t, &fakeStore{}, api.Options{StaticFS: staticFS})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/missing.js", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d", recorder.Code)
	}
	if !strings.HasPrefix(recorder.Header().Get("Content-Type"), "text/plain") {
		t.Errorf("content-type = %q", recorder.Header().Get("Content-Type"))
	}
	if recorder.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("missing nosniff")
	}
	if strings.Contains(recorder.Body.String(), "<html") {
		t.Errorf("served HTML: %q", recorder.Body.String())
	}
}

func TestStaticAPIUnknownStaysJSON(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{StaticFS: fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("<html/>")},
	}})

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/unknown", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d", recorder.Code)
	}
	if !strings.HasPrefix(recorder.Header().Get("Content-Type"), "application/json") {
		t.Errorf("content-type = %q", recorder.Header().Get("Content-Type"))
	}
	body := decode(t, recorder)
	if body["detail"] != "not found" {
		t.Errorf("body = %#v", body)
	}
}

func TestStaticMethodNotAllowed(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{StaticFS: fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("<html/>")},
	}})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/", nil))
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d", recorder.Code)
	}
	if recorder.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("allow = %q", recorder.Header().Get("Allow"))
	}
}

func TestStaticNilFS(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d", recorder.Code)
	}
}
