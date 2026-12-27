package api

import (
	"context"
	"encoding/json"
	"github.com/martynvdijke/listsync/backend/internal/store"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// intervalTestStore implements the two interval methods; the embedded nil
// Store covers the rest of the API interface.
type intervalTestStore struct {
	Store

	hours    float64
	loadErr  error
	setErr   error
	setCalls int
	setValue float64
}

func (s *intervalTestStore) SyncInterval(context.Context) (float64, error) {
	return s.hours, s.loadErr
}

func (s *intervalTestStore) SetSyncInterval(_ context.Context, hours float64) error {
	s.setCalls++
	s.setValue = hours
	return s.setErr
}

func intervalRequest(t *testing.T, handler http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, target, reader)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

// unsetSyncIntervalEnv guarantees no ambient SYNC_INTERVAL leaks into a test.
func unsetSyncIntervalEnv(t *testing.T) {
	t.Helper()
	old, ok := os.LookupEnv("SYNC_INTERVAL")
	t.Cleanup(func() {
		if ok {
			_ = os.Setenv("SYNC_INTERVAL", old)
		} else {
			_ = os.Unsetenv("SYNC_INTERVAL")
		}
	})
	if err := os.Unsetenv("SYNC_INTERVAL"); err != nil {
		t.Fatalf("unset SYNC_INTERVAL: %v", err)
	}
}

func TestGetSyncIntervalFromDatabase(t *testing.T) {
	unsetSyncIntervalEnv(t)
	fake := &intervalTestStore{hours: 24}
	handler := seerrHandler(t, fake, nil)

	recorder := intervalRequest(t, handler, http.MethodGet, "/api/sync-interval", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	raw := recorder.Body.String()
	if !strings.Contains(raw, `"interval_hours":24.0`) {
		t.Fatalf("body = %s, want interval_hours 24.0", raw)
	}
	body := seerrDecode(t, recorder)
	if body["source"] != "database" || body["last_updated"] != nil {
		t.Fatalf("body = %#v", body)
	}
	if fake.setCalls != 0 {
		t.Fatalf("persisted an interval that already existed")
	}
}

func TestGetSyncIntervalInitialisesFromEnvironment(t *testing.T) {
	t.Setenv("SYNC_INTERVAL", "6.5")
	fake := &intervalTestStore{hours: 0}
	handler := seerrHandler(t, fake, nil)

	recorder := intervalRequest(t, handler, http.MethodGet, "/api/sync-interval", "")
	body := seerrDecode(t, recorder)
	if body["source"] != "environment_initialized" || body["interval_hours"] != 6.5 {
		t.Fatalf("body = %#v", body)
	}
	if !strings.Contains(recorder.Body.String(), `"interval_hours":6.5`) {
		t.Fatalf("body = %s", recorder.Body.String())
	}
	if fake.setCalls != 1 || fake.setValue != 6.5 {
		t.Fatalf("persist calls/value = %d/%v", fake.setCalls, fake.setValue)
	}
}

func TestGetSyncIntervalDefault(t *testing.T) {
	unsetSyncIntervalEnv(t)
	fake := &intervalTestStore{hours: 0}
	handler := seerrHandler(t, fake, nil)

	recorder := intervalRequest(t, handler, http.MethodGet, "/api/sync-interval", "")
	body := seerrDecode(t, recorder)
	if body["source"] != "default" || body["interval_hours"] != 12.0 {
		t.Fatalf("body = %#v", body)
	}
	if !strings.Contains(recorder.Body.String(), `"interval_hours":12.0`) {
		t.Fatalf("body = %s, want 12.0", recorder.Body.String())
	}
	if fake.setCalls != 0 {
		t.Fatalf("persisted the default interval")
	}
}

func TestGetSyncIntervalStoreError(t *testing.T) {
	unsetSyncIntervalEnv(t)
	handler := seerrHandler(t, &intervalTestStore{loadErr: context.DeadlineExceeded}, nil)
	recorder := intervalRequest(t, handler, http.MethodGet, "/api/sync-interval", "")
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", recorder.Code)
	}
}

func TestPutSyncInterval(t *testing.T) {
	fake := &intervalTestStore{}
	handler := seerrHandler(t, fake, nil)

	recorder := intervalRequest(t, handler, http.MethodPut, "/api/sync-interval", `{"interval_hours": 24}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	raw := recorder.Body.String()
	if !strings.Contains(raw, `"interval_hours":24.0`) {
		t.Fatalf("body = %s, want 24.0", raw)
	}
	body := seerrDecode(t, recorder)
	if body["success"] != true || body["source"] != "database" ||
		body["message"] != "Sync interval updated to 24.0 hours" ||
		body["interval_hours"] != 24.0 {
		t.Fatalf("body = %#v", body)
	}
	if fake.setCalls != 1 || fake.setValue != 24 {
		t.Fatalf("persist calls/value = %d/%v", fake.setCalls, fake.setValue)
	}
}

func TestPutSyncIntervalAcceptsFractionAndNoBounds(t *testing.T) {
	// Python does no bounds validation; 0 and negatives are stored as given.
	for _, value := range []string{"0.5", "0", "-3"} {
		t.Run(value, func(t *testing.T) {
			fake := &intervalTestStore{}
			handler := seerrHandler(t, fake, nil)
			recorder := intervalRequest(t, handler, http.MethodPut, "/api/sync-interval", `{"interval_hours": `+value+`}`)
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
			}
			if fake.setCalls != 1 {
				t.Fatalf("persist calls = %d", fake.setCalls)
			}
		})
	}
}

func TestPutSyncIntervalValidation(t *testing.T) {
	fake := &intervalTestStore{}
	handler := seerrHandler(t, fake, nil)

	cases := []struct {
		name string
		body string
	}{
		{"missing", `{}`},
		{"null", `{"interval_hours": null}`},
		{"string", `{"interval_hours": "soon"}`},
		{"bad json", `{not json`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := intervalRequest(t, handler, http.MethodPut, "/api/sync-interval", tc.body)
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", recorder.Code)
			}
			body := seerrDecode(t, recorder)
			if _, ok := body["detail"]; !ok {
				t.Fatalf("no detail in %#v", body)
			}
		})
	}
	if fake.setCalls != 0 {
		t.Fatalf("persisted an invalid body")
	}
}

func TestPutSyncIntervalStoreError(t *testing.T) {
	handler := seerrHandler(t, &intervalTestStore{setErr: context.DeadlineExceeded}, nil)
	recorder := intervalRequest(t, handler, http.MethodPut, "/api/sync-interval", `{"interval_hours": 24}`)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", recorder.Code)
	}
}

func TestSyncIntervalFromEnv(t *testing.T) {
	t.Setenv("SYNC_INTERVAL", "36.5")
	fake := &intervalTestStore{}
	handler := seerrHandler(t, fake, nil)

	recorder := intervalRequest(t, handler, http.MethodPost, "/api/sync-interval/sync-from-env", "")
	body := seerrDecode(t, recorder)
	if body["success"] != true || body["source"] != "environment" || body["interval_hours"] != 36.5 {
		t.Fatalf("body = %#v", body)
	}
	if body["message"] != "Sync interval populated from environment: 36.5 hours" {
		t.Fatalf("message = %#v", body["message"])
	}
	if fake.setCalls != 1 || fake.setValue != 36.5 {
		t.Fatalf("persist calls/value = %d/%v", fake.setCalls, fake.setValue)
	}
}

func TestSyncIntervalFromEnvMissing(t *testing.T) {
	unsetSyncIntervalEnv(t)
	fake := &intervalTestStore{}
	handler := seerrHandler(t, fake, nil)

	recorder := intervalRequest(t, handler, http.MethodPost, "/api/sync-interval/sync-from-env", "")
	body := seerrDecode(t, recorder)
	if body["success"] != false || body["source"] != "none" ||
		body["message"] != "No sync interval found in environment" ||
		body["interval_hours"] != float64(0) {
		t.Fatalf("body = %#v", body)
	}
	// Python returns the integer 0 in this branch.
	if !strings.Contains(recorder.Body.String(), `"interval_hours":0,`) {
		t.Fatalf("body = %s, want integer 0", recorder.Body.String())
	}
	if fake.setCalls != 0 {
		t.Fatalf("persisted without an environment value")
	}
}

func TestSyncIntervalFromEnvStoreError(t *testing.T) {
	t.Setenv("SYNC_INTERVAL", "8")
	handler := seerrHandler(t, &intervalTestStore{setErr: context.DeadlineExceeded}, nil)
	recorder := intervalRequest(t, handler, http.MethodPost, "/api/sync-interval/sync-from-env", "")
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", recorder.Code)
	}
}

// guard against an accidental compile-time drift in the response type.
var _ json.Marshaler = jsonFloat(0)

func (*intervalTestStore) RecordAudit(context.Context, store.AuditEntry) (int64, error) {
	return 0, nil
}

func (*intervalTestStore) ListAudit(context.Context, store.AuditQuery) (store.AuditPage, error) {
	return store.AuditPage{}, nil
}
