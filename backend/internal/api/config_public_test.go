package api_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/api"
)

func TestPublicRuntimeConfigShape(t *testing.T) {
	t.Setenv("NUXT_PUBLIC_FCM_ENABLED", "true")
	t.Setenv("NUXT_PUBLIC_FCM_API_KEY", "api-key")
	t.Setenv("NUXT_PUBLIC_FCM_APP_ID", "app-id")
	t.Setenv("NUXT_PUBLIC_FCM_PROJECT_ID", "project-id")
	t.Setenv("NUXT_PUBLIC_FCM_STORAGE_BUCKET", "bucket")
	t.Setenv("NUXT_PUBLIC_FCM_AUTH_DOMAIN", "auth.example.test")
	t.Setenv("NUXT_PUBLIC_FCM_MESSAGING_SENDER_ID", "sender")
	t.Setenv("NUXT_PUBLIC_FCM_MEASUREMENT_ID", "measurement")
	t.Setenv("NUXT_PUBLIC_FCM_VAPID_KEY", "vapid")

	handler := newHandler(t, &fakeStore{}, api.Options{})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/config/public", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if recorder.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("cache-control = %q", recorder.Header().Get("Cache-Control"))
	}
	body := decode(t, recorder)
	assertKeys(t, body, "apiBase", "authMode", "oidcEnabled", "fcm")
	if body["apiBase"] != "/api" || body["authMode"] != "off" || body["oidcEnabled"] != false {
		t.Errorf("runtime = %#v", body)
	}
	fcm := body["fcm"].(map[string]any)
	assertKeys(t, fcm, "enabled", "apiKey", "appId", "projectId", "storageBucket", "authDomain", "messagingSenderId", "measurementId", "vapidKey")
	if fcm["enabled"] != true || fcm["apiKey"] != "api-key" || fcm["appId"] != "app-id" || fcm["projectId"] != "project-id" {
		t.Errorf("fcm = %#v", fcm)
	}
	if fcm["storageBucket"] != "bucket" || fcm["authDomain"] != "auth.example.test" || fcm["messagingSenderId"] != "sender" || fcm["measurementId"] != "measurement" || fcm["vapidKey"] != "vapid" {
		t.Errorf("fcm = %#v", fcm)
	}
}

func TestPublicRuntimeConfigDefaults(t *testing.T) {
	for _, key := range []string{
		"NUXT_PUBLIC_FCM_ENABLED", "NUXT_PUBLIC_FCM_API_KEY", "NUXT_PUBLIC_FCM_APP_ID",
		"NUXT_PUBLIC_FCM_PROJECT_ID", "NUXT_PUBLIC_FCM_STORAGE_BUCKET", "NUXT_PUBLIC_FCM_AUTH_DOMAIN",
		"NUXT_PUBLIC_FCM_MESSAGING_SENDER_ID", "NUXT_PUBLIC_FCM_MEASUREMENT_ID", "NUXT_PUBLIC_FCM_VAPID_KEY",
		"OIDC_ENABLED",
	} {
		t.Setenv(key, "")
	}
	handler := newHandler(t, &fakeStore{}, api.Options{})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/config/public", nil))
	body := decode(t, recorder)
	fcm := body["fcm"].(map[string]any)
	if fcm["enabled"] != false || fcm["projectId"] != "apps-c1341" || fcm["apiKey"] != "" {
		t.Errorf("defaults = %#v", fcm)
	}
}
