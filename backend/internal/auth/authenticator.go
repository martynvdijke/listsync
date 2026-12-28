package auth

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// DiscoveryTimeout bounds the startup discovery request so an unreachable
// provider fails the process with a clear message instead of hanging.
const DiscoveryTimeout = 15 * time.Second

// Authenticator owns the discovered OIDC provider, the oauth2 client and the
// key used to seal cookies. When the feature is disabled it is a cheap inert
// value: Enabled reports false and no network call is made.
type Authenticator struct {
	cfg      Config
	oauth    *oauth2.Config
	verifier *oidc.IDTokenVerifier
	key      [32]byte
	audit    func(*http.Request, AuditEvent)
}

// AuditEvent is a safe account/auth event emitted for the audit trail. It
// never carries tokens, cookies, authorization codes or client secrets.
type AuditEvent struct {
	Action  string
	Email   string
	Name    string
	Reason  string
	Outcome string
}

// SetAuditHook installs the sink for auth audit events. It may be nil.
func (a *Authenticator) SetAuditHook(hook func(*http.Request, AuditEvent)) {
	if a != nil {
		a.audit = hook
	}
}

func (a *Authenticator) emit(r *http.Request, event AuditEvent) {
	if a != nil && a.audit != nil {
		a.audit(r, event)
	}
}

// NewAuthenticator validates cfg and, when enabled, performs provider discovery
// with a bounded timeout. The provider's endpoints and JWKS are thereafter used
// for every login and callback.
func NewAuthenticator(cfg Config) (*Authenticator, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	authenticator := &Authenticator{cfg: cfg}
	authenticator.key = deriveKey(cfg.SessionKey)
	if !cfg.Enabled {
		return authenticator, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), DiscoveryTimeout)
	defer cancel()

	provider, err := oidc.NewProvider(ctx, cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("OIDC discovery for issuer %q failed: %w", cfg.Issuer, err)
	}

	authenticator.oauth = &oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  cfg.RedirectURI,
		Scopes:       cfg.Scopes,
	}
	authenticator.verifier = provider.Verifier(&oidc.Config{ClientID: cfg.ClientID})
	return authenticator, nil
}

// Enabled reports whether OIDC login and the session gate are active.
func (a *Authenticator) Enabled() bool {
	return a != nil && a.cfg.Enabled
}

// Config returns the configuration the authenticator was built with.
func (a *Authenticator) Config() Config {
	if a == nil {
		return Config{}
	}
	return a.cfg
}

// Secure reports whether auth cookies should carry the Secure flag. The direct
// peer must be a trusted proxy asserting X-Forwarded-Proto=https (or the
// connection itself must be TLS), so a browser cannot talk the service into a
// Secure cookie over plain HTTP.
func Secure(r *http.Request, peerTrusted func(string) bool) bool {
	if r.TLS != nil {
		return true
	}
	if peerTrusted == nil || !peerTrusted(r.RemoteAddr) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}
