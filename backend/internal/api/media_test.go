package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/settings"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

// mediaPost sends a raw JSON body to /api/media/request.
func mediaPost(t *testing.T, handler http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/media/request", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func mediaSettings4K(baseURL string) *settings.Reader {
	return settings.NewReader(&seerrTestSettings{rows: []store.SettingRow{
		seerrSetting("overseerr_url", baseURL),
		seerrSetting("overseerr_api_key", "secret-key"),
		seerrSetting("overseerr_user_id", "7"),
		seerrSetting("overseerr_4k", "true"),
	}}, nil, nil)
}

func TestMediaRequestMovieSuccess(t *testing.T) {
	var gets int
	var posted map[string]any
	seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/movie/550":
			gets++
			if r.Header.Get("X-Api-Key") != "secret-key" {
				t.Errorf("GET X-Api-Key = %q", r.Header.Get("X-Api-Key"))
			}
			fmt.Fprint(w, `{"id": 123456, "mediaInfo": {"status": 0}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/request":
			if r.Header.Get("X-Api-User") != "7" {
				t.Errorf("POST X-Api-User = %q", r.Header.Get("X-Api-User"))
			}
			raw, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(raw, &posted); err != nil {
				t.Fatalf("decode request payload %q: %v", raw, err)
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id": 99}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer seerr.Close()

	handler := seerrHandler(t, &seerrTestStore{}, configuredSeerrSettings(seerr.URL, "secret-key"))
	recorder := mediaPost(t, handler, `{"tmdb_id": 550}`)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := seerrDecode(t, recorder)
	if body["success"] != true || body["status"] != "requested" ||
		body["message"] != "Media successfully requested in Seerr" {
		t.Fatalf("body = %#v", body)
	}
	if body["overseerr_id"] != float64(550) {
		t.Fatalf("overseerr_id = %#v, want 550 (Python uses the TMDB id)", body["overseerr_id"])
	}
	// Python does a lookup GET, then a status GET, then the POST.
	if gets != 2 {
		t.Fatalf("GET count = %d, want 2", gets)
	}
	if posted["mediaId"] != float64(550) || posted["mediaType"] != "movie" || posted["is4k"] != false {
		t.Fatalf("posted payload = %#v", posted)
	}
}

func TestMediaRequestTV4K(t *testing.T) {
	var posted map[string]any
	seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet:
			if r.URL.Path != "/api/v1/tv/1399" {
				t.Errorf("GET path = %q", r.URL.Path)
			}
			fmt.Fprint(w, `{"mediaInfo": {"status": 1}}`)
		case r.Method == http.MethodPost:
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &posted)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer seerr.Close()

	handler := seerrHandler(t, &seerrTestStore{}, configuredSeerrSettings(seerr.URL, "secret-key"))
	recorder := mediaPost(t, handler, `{"tmdb_id": 1399, "media_type": "tv", "is_4k": true}`)

	body := seerrDecode(t, recorder)
	if recorder.Code != http.StatusOK || body["status"] != "already_requested" || body["success"] != true {
		t.Fatalf("code = %d, body = %#v", recorder.Code, body)
	}
	if posted != nil {
		t.Fatalf("posted a request for already-requested media: %#v", posted)
	}
}

func TestMediaRequestTVPayload(t *testing.T) {
	var posted map[string]any
	seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"mediaInfo": {"status": 0}}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &posted)
		w.WriteHeader(http.StatusCreated)
	}))
	defer seerr.Close()

	handler := seerrHandler(t, &seerrTestStore{}, configuredSeerrSettings(seerr.URL, "secret-key"))
	recorder := mediaPost(t, handler, `{"tmdb_id": 1399, "media_type": "tv", "is_4k": true}`)
	if body := seerrDecode(t, recorder); body["status"] != "requested" {
		t.Fatalf("body = %#v", body)
	}
	if posted["mediaType"] != "tv" || posted["is4k"] != true {
		t.Fatalf("posted payload = %#v", posted)
	}
}

func TestMediaRequestAlreadyAvailable(t *testing.T) {
	seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"mediaInfo": {"status": 5}}`)
	}))
	defer seerr.Close()

	handler := seerrHandler(t, &seerrTestStore{}, configuredSeerrSettings(seerr.URL, "secret-key"))
	recorder := mediaPost(t, handler, `{"tmdb_id": 550}`)

	body := seerrDecode(t, recorder)
	if body["success"] != true || body["status"] != "already_available" ||
		body["message"] != "Media is already available in Seerr" {
		t.Fatalf("body = %#v", body)
	}
	if body["overseerr_id"] != float64(550) {
		t.Fatalf("overseerr_id = %#v", body["overseerr_id"])
	}
}

func TestMediaRequestNotFound(t *testing.T) {
	seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer seerr.Close()

	handler := seerrHandler(t, &seerrTestStore{}, configuredSeerrSettings(seerr.URL, "secret-key"))
	recorder := mediaPost(t, handler, `{"tmdb_id": 999}`)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := seerrDecode(t, recorder)
	if body["success"] != false || body["status"] != "not_found" ||
		body["message"] != "Media with TMDB ID 999 not found in Seerr" {
		t.Fatalf("body = %#v", body)
	}
	if _, ok := body["overseerr_id"]; ok {
		t.Fatalf("not_found body leaked overseerr_id: %#v", body)
	}
}

func TestMediaRequestConflictIsAlreadyRequested(t *testing.T) {
	seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			fmt.Fprint(w, `{"mediaInfo": {"status": 0}}`)
		case http.MethodPost:
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"message":"Request for this media already exists"}`)
		}
	}))
	defer seerr.Close()

	handler := seerrHandler(t, &seerrTestStore{}, configuredSeerrSettings(seerr.URL, "secret-key"))
	recorder := mediaPost(t, handler, `{"tmdb_id": 550}`)

	body := seerrDecode(t, recorder)
	if body["success"] != true || body["status"] != "already_requested" ||
		body["message"] != "Media is already requested in Seerr" {
		t.Fatalf("body = %#v", body)
	}
}

func TestMediaRequestSubmitFailure(t *testing.T) {
	seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			fmt.Fprint(w, `{"mediaInfo": {"status": 0}}`)
		case http.MethodPost:
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"message":"boom"}`)
		}
	}))
	defer seerr.Close()

	handler := seerrHandler(t, &seerrTestStore{}, configuredSeerrSettings(seerr.URL, "secret-key"))
	recorder := mediaPost(t, handler, `{"tmdb_id": 550}`)

	body := seerrDecode(t, recorder)
	if body["success"] != false || body["status"] != "error" ||
		body["message"] != "Failed to request media: error" || body["overseerr_id"] != float64(550) {
		t.Fatalf("body = %#v", body)
	}
}

func TestMediaRequestValidation(t *testing.T) {
	seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Errorf("Seerr must not be called for invalid input")
	}))
	defer seerr.Close()

	handler := seerrHandler(t, &seerrTestStore{}, configuredSeerrSettings(seerr.URL, "secret-key"))
	cases := []struct {
		name       string
		body       string
		wantDetail string
	}{
		{"missing id", `{}`, "tmdb_id is required"},
		{"null id", `{"tmdb_id": null}`, "tmdb_id is required"},
		{"zero id", `{"tmdb_id": 0}`, "tmdb_id is required"},
		{"non-numeric id", `{"tmdb_id": "abc"}`, "tmdb_id must be a valid integer"},
		{"float string id", `{"tmdb_id": "12.5"}`, "tmdb_id must be a valid integer"},
		{"bad media type", `{"tmdb_id": 550, "media_type": "anime"}`, "media_type must be 'movie' or 'tv'"},
		{"null media type", `{"tmdb_id": 550, "media_type": null}`, "media_type must be 'movie' or 'tv'"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := mediaPost(t, handler, tc.body)
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %s)", recorder.Code, recorder.Body.String())
			}
			body := seerrDecode(t, recorder)
			if body["detail"] != tc.wantDetail {
				t.Fatalf("detail = %#v, want %q", body["detail"], tc.wantDetail)
			}
		})
	}
}

func TestMediaRequestNotConfigured(t *testing.T) {
	t.Setenv("OVERSEERR_URL", "")
	t.Setenv("OVERSEERR_API_KEY", "")

	handler := seerrHandler(t, &seerrTestStore{}, settings.NewReader(&seerrTestSettings{}, nil, nil))
	recorder := mediaPost(t, handler, `{"tmdb_id": 550}`)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", recorder.Code)
	}
	if body := seerrDecode(t, recorder); body["detail"] != "Seerr not configured" {
		t.Fatalf("detail = %#v", body["detail"])
	}
}

func TestMediaRequestNull4KUsesConfig(t *testing.T) {
	var posted map[string]any
	seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"mediaInfo": {"status": 0}}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &posted)
		w.WriteHeader(http.StatusCreated)
	}))
	defer seerr.Close()

	handler := seerrHandler(t, &seerrTestStore{}, mediaSettings4K(seerr.URL))
	recorder := mediaPost(t, handler, `{"tmdb_id": 550, "is_4k": null}`)
	if body := seerrDecode(t, recorder); body["status"] != "requested" {
		t.Fatalf("body = %#v", body)
	}
	if posted["is4k"] != true {
		t.Fatalf("is4k = %#v, want the configured true", posted["is4k"])
	}
}
