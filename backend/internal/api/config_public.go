package api

import (
	"net/http"
	"os"
	"strings"
)

// publicFCMConfig is the browser-safe Firebase web configuration. These values
// are shipped to every browser by design; no server secret belongs here.
type publicFCMConfig struct {
	Enabled           bool   `json:"enabled"`
	APIKey            string `json:"apiKey"`
	AppID             string `json:"appId"`
	ProjectID         string `json:"projectId"`
	StorageBucket     string `json:"storageBucket"`
	AuthDomain        string `json:"authDomain"`
	MessagingSenderID string `json:"messagingSenderId"`
	MeasurementID     string `json:"measurementId"`
	VAPIDKey          string `json:"vapidKey"`
}

// publicRuntimeConfig is GET /api/config/public.
type publicRuntimeConfig struct {
	APIBase     string          `json:"apiBase"`
	AuthMode    string          `json:"authMode"`
	OIDCEnabled bool            `json:"oidcEnabled"`
	FCM         publicFCMConfig `json:"fcm"`
}

// currentPublicConfig reads the public runtime configuration from the
// environment on every request, matching Nuxt runtimeConfig for the FCM keys.
func (s *server) currentPublicConfig() publicRuntimeConfig {
	mode := s.authMode
	if mode == "" {
		mode = authModeOff
	}
	return publicRuntimeConfig{
		APIBase:     "/api",
		AuthMode:    mode,
		OIDCEnabled: truthyEnvironment("OIDC_ENABLED"),
		FCM: publicFCMConfig{
			Enabled:           truthyEnvironment("NUXT_PUBLIC_FCM_ENABLED"),
			APIKey:            publicEnv("NUXT_PUBLIC_FCM_API_KEY", ""),
			AppID:             publicEnv("NUXT_PUBLIC_FCM_APP_ID", ""),
			ProjectID:         publicEnv("NUXT_PUBLIC_FCM_PROJECT_ID", "apps-c1341"),
			StorageBucket:     publicEnv("NUXT_PUBLIC_FCM_STORAGE_BUCKET", ""),
			AuthDomain:        publicEnv("NUXT_PUBLIC_FCM_AUTH_DOMAIN", ""),
			MessagingSenderID: publicEnv("NUXT_PUBLIC_FCM_MESSAGING_SENDER_ID", ""),
			MeasurementID:     publicEnv("NUXT_PUBLIC_FCM_MEASUREMENT_ID", ""),
			VAPIDKey:          publicEnv("NUXT_PUBLIC_FCM_VAPID_KEY", ""),
		},
	}
}

func publicEnv(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

// handlePublicConfig serves GET /api/config/public without authentication.
func (s *server) handlePublicConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.currentPublicConfig())
}
