package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config is the runtime configuration for the Go API process.
//
// It deliberately mirrors the environment variables the Python service already
// uses so the Go process can be dropped in beside it without changing the Nuxt
// proxy or the container layout.
type Config struct {
	Host            string
	Port            int
	DatabasePath    string
	EnvFile         string
	APIToken        string
	AllowedOrigins  []string
	LegacyAPIURL    string
	ShutdownTimeout time.Duration

	// EngineEnabled turns on the in-process sync engine. It defaults to false
	// because a Python core may still be running the same syncs against the
	// same database; enabling it requires stopping that process first.
	EngineEnabled bool

	// DataDir holds sync request/cancel files and the image cache. It follows
	// the same precedence internal/api and internal/sync already use:
	// LISTS_SYNC_DATA_DIR, then the directory of LISTS_SYNC_DB, then "data".
	DataDir string

	// AuthMode is "off" (default, open) or "forward" (trust the configured
	// reverse proxies' remote-* headers). Native OIDC is not served by this
	// build, so OIDC_ENABLED is rejected at startup.
	AuthMode string

	// TrustedProxies is the validated CIDR list from
	// LISTS_SYNC_TRUSTED_PROXIES. Only a direct peer inside one of these
	// prefixes may assert identity through remote-email/remote-name.
	TrustedProxies []string
}

// Addr returns the host:port the HTTP server should bind.
func (c Config) Addr() string {
	return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
}

// Load reads configuration from the environment.
func Load() (Config, error) {
	cfg := Config{
		Host:            envOr("LISTS_SYNC_HOST", "127.0.0.1"),
		DatabasePath:    envOr("LISTS_SYNC_DB", "data/list_sync.db"),
		EnvFile:         envOr("LISTS_SYNC_ENV_FILE", ".env"),
		APIToken:        strings.TrimSpace(os.Getenv("LISTS_SYNC_API_TOKEN")),
		AllowedOrigins:  splitList(os.Getenv("CORS_ALLOWED_ORIGINS")),
		LegacyAPIURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("LISTS_SYNC_LEGACY_API_URL")), "/"),
		ShutdownTimeout: 10 * time.Second,
		EngineEnabled:   envBool("LISTS_SYNC_ENGINE_ENABLED"),
		AuthMode:        strings.ToLower(envOr("LISTS_SYNC_AUTH_MODE", "off")),
	}

	switch cfg.AuthMode {
	case "off", "forward":
	default:
		return Config{}, fmt.Errorf(`LISTS_SYNC_AUTH_MODE must be "off" or "forward", got %q`, cfg.AuthMode)
	}

	trusted, err := parseTrustedProxies(os.Getenv("LISTS_SYNC_TRUSTED_PROXIES"))
	if err != nil {
		return Config{}, err
	}
	cfg.TrustedProxies = trusted
	if cfg.AuthMode == "forward" && len(cfg.TrustedProxies) == 0 {
		return Config{}, fmt.Errorf("LISTS_SYNC_AUTH_MODE=forward requires LISTS_SYNC_TRUSTED_PROXIES")
	}
	if envTruthy("OIDC_ENABLED") {
		return Config{}, fmt.Errorf("OIDC_ENABLED is set, but native OIDC is not served by this build; use LISTS_SYNC_AUTH_MODE=forward behind your proxy")
	}

	cfg.DataDir = resolveDataDir(cfg.DatabasePath)

	rawPort := envOr("LISTS_SYNC_PORT", "4222")
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > 65535 {
		return Config{}, fmt.Errorf("LISTS_SYNC_PORT must be a number between 1 and 65535, got %q", rawPort)
	}
	cfg.Port = port

	if cfg.DatabasePath == "" {
		return Config{}, fmt.Errorf("LISTS_SYNC_DB must not be empty")
	}

	if cfg.LegacyAPIURL != "" {
		parsed, err := url.Parse(cfg.LegacyAPIURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return Config{}, fmt.Errorf("LISTS_SYNC_LEGACY_API_URL must be an absolute http(s) URL, got %q", cfg.LegacyAPIURL)
		}
	}

	return cfg, nil
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

// envBool applies the boolean convention already used for settings values in
// internal/settings (whose truthy helper is unexported): "true", "1" and "yes",
// case-insensitive, are true; everything else, including unset, is false.
func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "true", "1", "yes":
		return true
	}
	return false
}

// resolveDataDir is the precedence internal/api's sync-control helpers and
// internal/sync's scheduler apply: an explicit LISTS_SYNC_DATA_DIR wins, then
// the database's own directory (so the files always sit beside the DB).
func resolveDataDir(databasePath string) string {
	if dir := strings.TrimSpace(os.Getenv("LISTS_SYNC_DATA_DIR")); dir != "" {
		return dir
	}
	return filepath.Dir(databasePath)
}

// parseTrustedProxies validates the comma-separated CIDR list and rejects a
// catch-all prefix, which would make every direct peer trusted.
func parseTrustedProxies(value string) ([]string, error) {
	proxies := splitList(value)
	for _, proxy := range proxies {
		_, network, err := net.ParseCIDR(proxy)
		if err != nil {
			return nil, fmt.Errorf("LISTS_SYNC_TRUSTED_PROXIES entry %q is not a valid CIDR: %w", proxy, err)
		}
		if ones, _ := network.Mask.Size(); ones == 0 {
			return nil, fmt.Errorf("LISTS_SYNC_TRUSTED_PROXIES must not contain %q", proxy)
		}
	}
	return proxies, nil
}

// envTruthy is the application-wide boolean convention, including "on" which
// OIDC deployments historically use.
func envTruthy(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func splitList(value string) []string {
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}
