package api_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/api"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

func postJSON(t *testing.T, handler http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestAddListSuccess(t *testing.T) {
	fake := &fakeStore{seerrUsers: []store.SeerrUser{{ID: "1", DisplayName: "Martijn"}}}
	handler := newHandler(t, fake, api.Options{})

	recorder := postJSON(t, handler, http.MethodPost, "/api/lists",
		`{"list_type":"imdb","list_id":"ls123"}`)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["success"] != true ||
		body["message"] != "Added imdb list: ls123" ||
		body["list_url"] != "https://www.imdb.com/list/ls123" ||
		body["item_count"] != float64(0) ||
		body["user_id"] != "1" ||
		body["user_display_name"] != "Martijn" {
		t.Fatalf("body = %#v", body)
	}

	want := store.SaveListParams{
		ListType: "imdb",
		ListID:   "ls123",
		ListURL:  "https://www.imdb.com/list/ls123",
		UserID:   "1",
	}
	if len(fake.saveListParams) != 1 || fake.saveListParams[0] != want {
		t.Fatalf("save params = %#v, want %#v", fake.saveListParams, want)
	}
}

func TestAddListRewritesSpecialTrakt(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{})

	recorder := postJSON(t, handler, http.MethodPost, "/api/lists",
		`{"list_type":"trakt","list_id":"trending:movies","user_id":"2"}`)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["message"] != "Added trakt_special list: trending:movies" ||
		body["list_url"] != "https://trakt.tv/movies/trending" ||
		body["user_id"] != "2" {
		t.Fatalf("body = %#v", body)
	}
	if len(fake.saveListParams) != 1 || fake.saveListParams[0].ListType != "trakt_special" {
		t.Fatalf("save params = %#v", fake.saveListParams)
	}
}

func TestAddListMissingFieldIs422(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})

	recorder := postJSON(t, handler, http.MethodPost, "/api/lists", `{"list_type":"imdb"}`)

	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	detail, ok := body["detail"].([]any)
	if !ok || len(detail) != 1 {
		t.Fatalf("detail = %#v", body["detail"])
	}
	issue := detail[0].(map[string]any)
	if issue["type"] != "missing" || issue["msg"] != "Field required" || issue["input"] != nil {
		t.Fatalf("issue = %#v", issue)
	}
	loc, ok := issue["loc"].([]any)
	if !ok || len(loc) != 2 || loc[0] != "body" || loc[1] != "list_id" {
		t.Fatalf("loc = %#v", issue["loc"])
	}
}

func TestAddListNonStringFieldIs422(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})

	recorder := postJSON(t, handler, http.MethodPost, "/api/lists", `{"list_type":1,"list_id":"ls1"}`)

	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	detail := decode(t, recorder)["detail"].([]any)
	issue := detail[0].(map[string]any)
	if issue["type"] != "string_type" || issue["msg"] != "Input should be a valid string" {
		t.Fatalf("issue = %#v", issue)
	}
	if loc := issue["loc"].([]any); loc[1] != "list_type" {
		t.Fatalf("loc = %#v", issue["loc"])
	}
}

func TestAddListUnknownUserIs400(t *testing.T) {
	fake := &fakeStore{seerrUsers: []store.SeerrUser{{ID: "2", DisplayName: "Other"}}}
	handler := newHandler(t, fake, api.Options{})

	recorder := postJSON(t, handler, http.MethodPost, "/api/lists",
		`{"list_type":"imdb","list_id":"ls1","user_id":"9"}`)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	want := "Seerr user ID 9 does not exist. Known users: 2 (Other). " +
		"Re-sync users from Settings if this looks out of date."
	if body := decode(t, recorder); body["detail"] != want {
		t.Fatalf("body = %#v", body)
	}
	if len(fake.saveListParams) != 0 {
		t.Fatalf("SaveList should not be called, got %#v", fake.saveListParams)
	}
}

func TestAddListAllowsEmptyUserCache(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, api.Options{})

	recorder := postJSON(t, handler, http.MethodPost, "/api/lists",
		`{"list_type":"imdb","list_id":"ls1","user_id":"42"}`)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["success"] != true || body["user_id"] != "42" || body["user_display_name"] != nil {
		t.Fatalf("body = %#v", body)
	}
	if len(fake.saveListParams) != 1 {
		t.Fatalf("save params = %#v", fake.saveListParams)
	}
}

func TestUpdateListUserDecodesEncodedURL(t *testing.T) {
	fake := &fakeStore{
		seerrUsers:       []store.SeerrUser{{ID: "3", DisplayName: "Sam"}},
		updateListUserOK: true,
	}
	handler := newHandler(t, fake, api.Options{})

	recorder := postJSON(t, handler, http.MethodPatch,
		"/api/lists/imdb/https%3A%2F%2Fwww.imdb.com%2Flist%2Fls123/user",
		`{"user_id":"3"}`)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["success"] != true ||
		body["list_type"] != "imdb" ||
		body["list_id"] != "https://www.imdb.com/list/ls123" ||
		body["user_id"] != "3" ||
		body["user_display_name"] != "Sam" ||
		body["message"] != "imdb list now requests as Sam" {
		t.Fatalf("body = %#v", body)
	}
	if fake.lastUpdateListType != "imdb" ||
		fake.lastUpdateListID != "https://www.imdb.com/list/ls123" ||
		fake.lastUpdateUserID != "3" {
		t.Fatalf("args = %q/%q/%q", fake.lastUpdateListType, fake.lastUpdateListID, fake.lastUpdateUserID)
	}
}

func TestUpdateListUserNotFound(t *testing.T) {
	fake := &fakeStore{updateListUserOK: false}
	handler := newHandler(t, fake, api.Options{})

	recorder := postJSON(t, handler, http.MethodPatch, "/api/lists/imdb/ls1/user", `{"user_id":"1"}`)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if body := decode(t, recorder); body["detail"] != "No imdb list found matching 'ls1'" {
		t.Fatalf("body = %#v", body)
	}
}

func TestUpdateListUserBlankUserID(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})

	recorder := postJSON(t, handler, http.MethodPatch, "/api/lists/imdb/ls1/user", `{"user_id":"   "}`)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if body := decode(t, recorder); body["detail"] != "user_id is required" {
		t.Fatalf("body = %#v", body)
	}
}

func TestDeleteListSuccess(t *testing.T) {
	fake := &fakeStore{deleteListOK: true}
	handler := newHandler(t, fake, api.Options{})

	recorder := postJSON(t, handler, http.MethodDelete,
		"/api/lists/trakt/https%3A%2F%2Ftrakt.tv%2Fusers%2Fme%2Flists%2Fwatch", "")

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	want := "Deleted trakt list: https://trakt.tv/users/me/lists/watch"
	if body := decode(t, recorder); body["success"] != true || body["message"] != want {
		t.Fatalf("body = %#v", body)
	}
	if fake.lastDeleteType != "trakt" ||
		fake.lastDeleteListID != "https://trakt.tv/users/me/lists/watch" {
		t.Fatalf("args = %q/%q", fake.lastDeleteType, fake.lastDeleteListID)
	}
}

func TestDeleteListNotFoundIncludesAvailableHint(t *testing.T) {
	fake := &fakeStore{
		deleteListOK: false,
		lists: []store.List{
			{ListType: "imdb", ListID: "ls1"},
			{ListType: "letterboxd", ListID: "someone/watchlist"},
			{ListType: "imdb", ListID: "ls2"},
		},
	}
	handler := newHandler(t, fake, api.Options{})

	recorder := postJSON(t, handler, http.MethodDelete, "/api/lists/imdb/bogus", "")

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	want := "List not found: imdb/bogus. Available imdb lists: imdb: ls1, imdb: ls2"
	if body := decode(t, recorder); body["detail"] != want {
		t.Fatalf("body = %#v", body)
	}
}
