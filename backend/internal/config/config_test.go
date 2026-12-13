package config

import "testing"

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
