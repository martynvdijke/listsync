package api

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

// handleStatic serves the embedded, statically exported Nuxt frontend. It is
// registered at "/" and therefore only sees paths not claimed by a more
// specific route: /api/*, /auth/*, /healthz, /firebase-messaging-sw.js and
// /api/config/public are routed before this handler.
//
// Rules:
//   - an existing file is served with http.ServeContent (ETag/ranges/HEAD);
//   - a GET/HEAD without an extension falls back to 200.html, then index.html;
//   - a path with an extension but no file is a plain-text 404 (never HTML);
//   - other methods are 405;
//   - a nil StaticFS answers 404 rather than panicking.
func (s *server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writePlain(w, http.StatusMethodNotAllowed, "method not allowed\n")
		return
	}
	if s.staticFS == nil {
		writePlain(w, http.StatusNotFound, "404 page not found\n")
		return
	}

	urlPath := r.URL.Path
	if urlPath == "" {
		urlPath = "/"
	}
	if staticReserved(urlPath) {
		writePlain(w, http.StatusNotFound, "404 page not found\n")
		return
	}

	name := strings.TrimPrefix(urlPath, "/")
	cache := staticCacheControl(urlPath)
	if name != "" && fs.ValidPath(name) {
		if s.serveStaticFile(w, r, name, cache) {
			return
		}
	}

	if path.Ext(name) != "" {
		writePlain(w, http.StatusNotFound, "404 page not found\n")
		return
	}

	// SPA shell fallback.
	if s.serveStaticFile(w, r, "200.html", "no-cache") {
		return
	}
	if s.serveStaticFile(w, r, "index.html", "no-cache") {
		return
	}
	writePlain(w, http.StatusNotFound, "404 page not found\n")
}

// staticReserved keeps the handler from ever serving the API/auth/service
// worker surface even if route precedence changes.
func staticReserved(urlPath string) bool {
	switch urlPath {
	case "/healthz", "/firebase-messaging-sw.js", "/api/config/public":
		return true
	}
	if strings.HasPrefix(urlPath, "/api/") || urlPath == "/api" {
		return true
	}
	if strings.HasPrefix(urlPath, "/auth/") || urlPath == "/auth" {
		return true
	}
	return false
}

// staticCacheControl implements the documented caching policy.
func staticCacheControl(urlPath string) string {
	if strings.HasPrefix(urlPath, "/_nuxt/") {
		return "public, max-age=31536000, immutable"
	}
	base := path.Base(urlPath)
	if base == "index.html" || base == "200.html" || strings.HasSuffix(base, ".json") {
		return "no-cache"
	}
	return "public, max-age=3600"
}

// serveStaticFile returns false when the name is not a regular file.
func (s *server) serveStaticFile(w http.ResponseWriter, r *http.Request, name, cacheControl string) bool {
	file, err := s.staticFS.Open(name)
	if err != nil {
		return false
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil || info.IsDir() {
		return false
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return false
	}

	sum := sha256.Sum256(data)
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sum[:16]))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", cacheControl)
	if contentType := mime.TypeByExtension(path.Ext(name)); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	http.ServeContent(w, r, name, info.ModTime(), bytes.NewReader(data))
	return true
}

// writePlain answers with an explicit text/plain body and nosniff, so a missing
// asset can never be mistaken for an HTML page.
func writePlain(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}
