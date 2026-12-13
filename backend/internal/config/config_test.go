package config

import (
	"strings"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("LISTS_SYNC_HOST", "")
	t.Setenv("LISTS_SYNC_PORT", "")
	t.Setenv("LISTS_SYNC_DB", "")
	t.Setenv("LISTS_SYNC_ENV_FILE", "")
	t.Setenv("LISTS_SYNC_API_TOKEN", "")
	t.Setenv("CORS_ALLOWED_ORIGINS", "")
	t.Setenv("LISTS_SYNC_LEGACY_API_URL", "")
	t.Setenv("LISTS_SYNC_ENGINE_ENABLED", "")
	t.Setenv("LISTS_SYNC_DATA_DIR", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Addr() != "127.0.0.1:4222" {
		t.Fatalf("Addr() = %q, want 127.0.0.1:4222", cfg.Addr())
	}
	if cfg.DatabasePath != "data/list_sync.db" {
		t.Fatalf("DatabasePath = %q", cfg.DatabasePath)
	}
	if cfg.LegacyAPIURL != "" {
		t.Fatalf("LegacyAPIURL = %q, want empty", cfg.LegacyAPIURL)
	}
	if cfg.EngineEnabled {
		t.Fatal("EngineEnabled = true, want false by default")
	}
	if cfg.DataDir != "data" {
		t.Fatalf("DataDir = %q, want data", cfg.DataDir)
	}
}

func TestLoadParsesValues(t *testing.T) {
	t.Setenv("LISTS_SYNC_HOST", "0.0.0.0")
	t.Setenv("LISTS_SYNC_PORT", "4321")
	t.Setenv("LISTS_SYNC_DB", "/tmp/listsync.db")
	t.Setenv("LISTS_SYNC_API_TOKEN", "  secret  ")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://one.example, https://two.example ")
	t.Setenv("LISTS_SYNC_LEGACY_API_URL", "http://127.0.0.1:4223/")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Addr() != "0.0.0.0:4321" {
		t.Fatalf("Addr() = %q", cfg.Addr())
	}
	if cfg.APIToken != "secret" {
		t.Fatalf("APIToken = %q", cfg.APIToken)
	}
	if len(cfg.AllowedOrigins) != 2 {
		t.Fatalf("AllowedOrigins = %#v", cfg.AllowedOrigins)
	}
	if cfg.LegacyAPIURL != "http://127.0.0.1:4223" {
		t.Fatalf("LegacyAPIURL = %q", cfg.LegacyAPIURL)
	}
}

func TestLoadRejectsInvalidPort(t *testing.T) {
	t.Setenv("LISTS_SYNC_PORT", "not-a-port")
	if _, err := Load(); err == nil {
		t.Fatal("Load() expected an error for invalid port")
	}
}

func TestLoadRejectsInvalidLegacyURL(t *testing.T) {
	t.Setenv("LISTS_SYNC_LEGACY_API_URL", "ftp://example.com")
	if _, err := Load(); err == nil {
		t.Fatal("Load() expected an error for invalid legacy URL")
	}
}

func TestLoadEngineEnabledTruthiness(t *testing.T) {
	for _, value := range []string{"true", "TRUE", "1", "yes", "Yes"} {
		t.Setenv("LISTS_SYNC_ENGINE_ENABLED", value)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if !cfg.EngineEnabled {
			t.Errorf("LISTS_SYNC_ENGINE_ENABLED=%q: EngineEnabled = false, want true", value)
		}
	}
	for _, value := range []string{"false", "0", "no", "on", "", "enabled"} {
		t.Setenv("LISTS_SYNC_ENGINE_ENABLED", value)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if cfg.EngineEnabled {
			t.Errorf("LISTS_SYNC_ENGINE_ENABLED=%q: EngineEnabled = true, want false", value)
		}
	}
}

func TestLoadDataDirPrecedence(t *testing.T) {
	t.Setenv("LISTS_SYNC_DB", "/srv/listsync/db/list_sync.db")
	t.Setenv("LISTS_SYNC_DATA_DIR", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.DataDir != "/srv/listsync/db" {
		t.Fatalf("DataDir = %q, want the database directory", cfg.DataDir)
	}

	t.Setenv("LISTS_SYNC_DATA_DIR", "/var/lib/listsync")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.DataDir != "/var/lib/listsync" {
		t.Fatalf("DataDir = %q, want the explicit LISTS_SYNC_DATA_DIR", cfg.DataDir)
	}
}

func TestLoadAuthDefaults(t *testing.T) {
	t.Setenv("LISTS_SYNC_AUTH_MODE", "")
	t.Setenv("LISTS_SYNC_TRUSTED_PROXIES", "")
	t.Setenv("OIDC_ENABLED", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.AuthMode != "off" {
		t.Fatalf("AuthMode = %q, want off", cfg.AuthMode)
	}
	if len(cfg.TrustedProxies) != 0 {
		t.Fatalf("TrustedProxies = %#v, want empty", cfg.TrustedProxies)
	}
}

func TestLoadAuthForwardWithProxies(t *testing.T) {
	t.Setenv("LISTS_SYNC_AUTH_MODE", "forward")
	t.Setenv("LISTS_SYNC_TRUSTED_PROXIES", "10.0.0.0/8, 192.168.1.0/24")
	t.Setenv("OIDC_ENABLED", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.AuthMode != "forward" || len(cfg.TrustedProxies) != 2 {
		t.Fatalf("auth config = %q/%#v", cfg.AuthMode, cfg.TrustedProxies)
	}
}

func TestLoadAuthRejectsUnsafeConfigurations(t *testing.T) {
	cases := []struct {
		name      string
		mode      string
		proxies   string
		oidc      string
		wantError bool
	}{
		{"forward without proxies", "forward", "", "", true},
		{"ipv4 catch-all", "forward", "0.0.0.0/0", "", true},
		{"ipv6 catch-all", "forward", "::/0", "", true},
		{"invalid cidr", "forward", "not-a-cidr", "", true},
		{"invalid mode", "strict", "10.0.0.0/8", "", true},
		{"oidc enabled", "off", "", "true", true},
		{"oidc enabled forward", "forward", "10.0.0.0/8", "on", true},
		{"forward valid", "forward", "10.0.0.0/8", "false", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LISTS_SYNC_AUTH_MODE", tc.mode)
			t.Setenv("LISTS_SYNC_TRUSTED_PROXIES", tc.proxies)
			t.Setenv("OIDC_ENABLED", tc.oidc)
			_, err := Load()
			if tc.wantError && err == nil {
				t.Fatal("Load() succeeded, want error")
			}
			if !tc.wantError && err != nil {
				t.Fatalf("Load() error = %v", err)
			}
		})
	}
}

func setOIDCEnv(t *testing.T, enabled, issuer, clientID, secret, redirect, sessionKey string) {
	t.Helper()
	t.Setenv("OIDC_ENABLED", enabled)
	t.Setenv("OIDC_ISSUER", issuer)
	t.Setenv("OIDC_ISSUER_URL", "")
	t.Setenv("OIDC_CLIENT_ID", clientID)
	t.Setenv("OIDC_CLIENT_SECRET", secret)
	t.Setenv("OIDC_CLIENT_SECRET_FILE", "")
	t.Setenv("OIDC_REDIRECT_URI", redirect)
	t.Setenv("OIDC_SCOPES", "")
	t.Setenv("OIDC_ALLOWED_EMAILS", "")
	t.Setenv("OIDC_ALLOWED_EMAIL", "")
	t.Setenv("OIDC_SESSION_HOURS", "")
	t.Setenv("LISTS_SYNC_SESSION_KEY", sessionKey)
	t.Setenv("NUXT_SESSION_PASSWORD", "")
}

func TestLoadOIDCDisabledKeepsInert(t *testing.T) {
	for _, value := range []string{"", "false", "0", "no"} {
		setOIDCEnv(t, value, "", "", "", "", "")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("OIDC_ENABLED=%q: Load() error = %v", value, err)
		}
		if cfg.OIDC.Enabled {
			t.Fatalf("OIDC_ENABLED=%q: OIDC.Enabled = true, want false", value)
		}
	}
}

func TestLoadOIDCEnabledRequiresCompleteConfig(t *testing.T) {
	setOIDCEnv(t, "true", "https://issuer.example", "client", "secret", "https://listsync.example/auth/oidc/callback", strings.Repeat("k", 32))
	cfg, err := Load()
	if err != nil {
		t.Fatalf("complete OIDC config rejected: %v", err)
	}
	if !cfg.OIDC.Enabled || cfg.OIDC.Issuer != "https://issuer.example" || cfg.OIDC.ClientID != "client" {
		t.Fatalf("OIDC config = %#v", cfg.OIDC)
	}

	cases := []struct {
		name      string
		issuer    string
		clientID  string
		secret    string
		redirect  string
		session   string
		wantError string
	}{
		{"missing issuer", "", "client", "secret", "https://listsync.example/cb", strings.Repeat("k", 32), "OIDC_ISSUER"},
		{"missing client", "https://issuer.example", "", "secret", "https://listsync.example/cb", strings.Repeat("k", 32), "OIDC_CLIENT_ID"},
		{"missing secret", "https://issuer.example", "client", "", "https://listsync.example/cb", strings.Repeat("k", 32), "OIDC_CLIENT_SECRET"},
		{"missing redirect", "https://issuer.example", "client", "secret", "", strings.Repeat("k", 32), "OIDC_REDIRECT_URI"},
		{"missing session key", "https://issuer.example", "client", "secret", "https://listsync.example/cb", "", "SESSION_KEY"},
		{"short session key", "https://issuer.example", "client", "secret", "https://listsync.example/cb", "short", "at least 32 characters"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setOIDCEnv(t, "on", tc.issuer, tc.clientID, tc.secret, tc.redirect, tc.session)
			_, err := Load()
			if err == nil {
				t.Fatal("Load() succeeded, want error")
			}
			if !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("error = %q, want substring %q", err, tc.wantError)
			}
		})
	}
}

func TestLoadOIDCUsesLegacyEnvNames(t *testing.T) {
	setOIDCEnv(t, "yes", "", "client", "secret", "https://listsync.example/cb", "")
	t.Setenv("OIDC_ISSUER_URL", "https://legacy-issuer.example/")
	t.Setenv("NUXT_SESSION_PASSWORD", strings.Repeat("p", 32))
	t.Setenv("OIDC_SCOPES", "openid email")
	t.Setenv("OIDC_ALLOWED_EMAIL", "User@Example.Test")
	t.Setenv("OIDC_SESSION_HOURS", "4")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.OIDC.Issuer != "https://legacy-issuer.example" {
		t.Fatalf("Issuer = %q", cfg.OIDC.Issuer)
	}
	if cfg.OIDC.SessionKey != strings.Repeat("p", 32) {
		t.Fatal("NUXT_SESSION_PASSWORD fallback was not applied")
	}
	if cfg.OIDC.SessionHours != 4 {
		t.Fatalf("SessionHours = %v", cfg.OIDC.SessionHours)
	}
	if len(cfg.OIDC.AllowedEmails) != 1 || cfg.OIDC.AllowedEmails[0] != "user@example.test" {
		t.Fatalf("AllowedEmails = %#v", cfg.OIDC.AllowedEmails)
	}
}
