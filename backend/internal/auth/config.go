package auth

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// DefaultScopes is what the Nuxt implementation requested when OIDC_SCOPES was
// unset. The static frontend only needs an email and a display name.
const DefaultScopes = "openid profile email"

// DefaultSessionHours matches OIDC_SESSION_HOURS' default in the Nuxt helper.
const DefaultSessionHours = 8

// Config is the OIDC surface read from the environment. It is inert when
// Enabled is false, exactly like the Nuxt getAuthSettings() result.
type Config struct {
	Enabled       bool
	Issuer        string
	ClientID      string
	ClientSecret  string
	RedirectURI   string
	Scopes        []string
	AllowedEmails []string
	// SessionKey seals both the short-lived transaction cookie and the session
	// cookie. It comes from LISTS_SYNC_SESSION_KEY, falling back to the old
	// NUXT_SESSION_PASSWORD.
	SessionKey   string
	SessionHours float64
}

// LoadConfig reads the OIDC environment through getenv (normally os.Getenv) and
// validates it. When OIDC is disabled it never fails and never requires a
// session key; when enabled every required value must be present and usable.
func LoadConfig(getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	get := func(name string) string { return strings.TrimSpace(getenv(name)) }

	cfg := Config{
		Enabled:     truthy(get("OIDC_ENABLED")),
		Issuer:      strings.TrimRight(firstNonEmpty(get("OIDC_ISSUER"), get("OIDC_ISSUER_URL")), "/"),
		ClientID:    get("OIDC_CLIENT_ID"),
		RedirectURI: get("OIDC_REDIRECT_URI"),
		Scopes:      SplitList(defaultIfBlank(get("OIDC_SCOPES"), DefaultScopes)),
		AllowedEmails: lowerAll(SplitList(firstNonEmpty(
			get("OIDC_ALLOWED_EMAILS"),
			get("OIDC_ALLOWED_EMAIL"),
		))),
		SessionKey:   firstNonEmpty(get("LISTS_SYNC_SESSION_KEY"), get("NUXT_SESSION_PASSWORD")),
		SessionHours: parseSessionHours(get("OIDC_SESSION_HOURS")),
	}

	cfg.ClientSecret = get("OIDC_CLIENT_SECRET")
	if cfg.ClientSecret == "" {
		if file := get("OIDC_CLIENT_SECRET_FILE"); file != "" {
			data, err := os.ReadFile(file)
			if err != nil {
				if cfg.Enabled {
					return Config{}, fmt.Errorf("OIDC_CLIENT_SECRET_FILE %q could not be read: %w", file, err)
				}
			} else {
				cfg.ClientSecret = strings.TrimSpace(string(data))
			}
		}
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks the enabled configuration. It is exported so the API can
// re-check an Options-supplied config, because New is also callable in tests
// without going through config.Load.
func (c Config) Validate() error {
	if !c.Enabled {
		return nil
	}

	var problems []string
	if c.Issuer == "" {
		problems = append(problems, "OIDC_ISSUER (or OIDC_ISSUER_URL) is required when OIDC_ENABLED is set")
	} else if !validHTTPURL(c.Issuer) {
		problems = append(problems, fmt.Sprintf("OIDC_ISSUER must be an absolute http(s) URL, got %q", c.Issuer))
	}
	if c.ClientID == "" {
		problems = append(problems, "OIDC_CLIENT_ID is required when OIDC_ENABLED is set")
	}
	if c.ClientSecret == "" {
		problems = append(problems, "OIDC_CLIENT_SECRET or OIDC_CLIENT_SECRET_FILE is required when OIDC_ENABLED is set")
	}
	if c.RedirectURI == "" {
		problems = append(problems, "OIDC_REDIRECT_URI is required when OIDC_ENABLED is set")
	} else if !validHTTPURL(c.RedirectURI) {
		problems = append(problems, fmt.Sprintf("OIDC_REDIRECT_URI must be an absolute http(s) URL, got %q", c.RedirectURI))
	}
	if c.SessionKey == "" {
		problems = append(problems, "LISTS_SYNC_SESSION_KEY (or NUXT_SESSION_PASSWORD) is required when OIDC_ENABLED is set")
	} else if len(c.SessionKey) < 32 {
		problems = append(problems, "LISTS_SYNC_SESSION_KEY (or NUXT_SESSION_PASSWORD) must be at least 32 characters when OIDC_ENABLED is set")
	}
	if c.SessionHours <= 0 {
		problems = append(problems, "OIDC_SESSION_HOURS must be a positive number")
	}
	if len(problems) > 0 {
		return fmt.Errorf("invalid OIDC configuration: %s", strings.Join(problems, "; "))
	}
	return nil
}

// EmailAllowed reports whether email passes OIDC_ALLOWED_EMAILS. An empty list
// allows any email, matching the Nuxt resolveAuth/isEmailAllowed behaviour.
func (c Config) EmailAllowed(email string) bool {
	if len(c.AllowedEmails) == 0 {
		return true
	}
	candidate := strings.ToLower(strings.TrimSpace(email))
	for _, allowed := range c.AllowedEmails {
		if allowed == candidate {
			return true
		}
	}
	return false
}

func truthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// SplitList mirrors the Nuxt splitList: whitespace, commas and semicolons all
// separate entries.
func SplitList(value string) []string {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	entries := make([]string, 0, len(fields))
	for _, field := range fields {
		if trimmed := strings.TrimSpace(field); trimmed != "" {
			entries = append(entries, trimmed)
		}
	}
	return entries
}

func lowerAll(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	lowered := make([]string, len(values))
	for i, value := range values {
		lowered[i] = strings.ToLower(value)
	}
	return lowered
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func defaultIfBlank(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func parseSessionHours(value string) float64 {
	if value == "" {
		return DefaultSessionHours
	}
	hours, err := strconv.ParseFloat(value, 64)
	if err != nil || hours <= 0 {
		return DefaultSessionHours
	}
	return hours
}

func validHTTPURL(value string) bool {
	parsed, err := url.Parse(value)
	if err != nil {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return parsed.Host != ""
}
